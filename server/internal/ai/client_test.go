package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeModel 是假的模型服务：按顺序用 replies 应答，用完后一直用最后一个。
type fakeModel struct {
	*httptest.Server
	replies []http.HandlerFunc
	got     chan modelRequest
}

// modelRequest 是模型服务收到的一次请求。
type modelRequest struct {
	Path, Auth    string
	Model         string    `json:"model"`
	Messages      []Message `json:"messages"`
	Stream        bool      `json:"stream"`
	StreamOptions struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

func newModel(t *testing.T, replies ...http.HandlerFunc) *fakeModel {
	m := &fakeModel{replies: replies, got: make(chan modelRequest, 1000)}
	next := make(chan int, 1)
	next <- 0
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := modelRequest{Path: r.URL.Path, Auth: r.Header.Get("Authorization")}
		_ = json.NewDecoder(r.Body).Decode(&v)
		m.got <- v
		i := <-next
		next <- min(i+1, len(replies)-1)
		m.replies[i](w, r)
	}))
	t.Cleanup(m.Close)
	return m
}

// limits 记下每次调内网模型时的期限：到什么时候、发出去时还剩多久。电脑慢时剩下的只会少，不会多。
type limits struct {
	http.RoundTripper
	mu   sync.Mutex
	at   []time.Time
	left []time.Duration
}

func watchLimits(e *env) *limits {
	l := &limits{RoundTripper: e.svc.models.intranet.Transport}
	e.svc.models.intranet.Transport = l
	return l
}

func (l *limits) RoundTrip(r *http.Request) (*http.Response, error) {
	at, _ := r.Context().Deadline()
	l.mu.Lock()
	l.at, l.left = append(l.at, at), append(l.left, time.Until(at))
	l.mu.Unlock()
	return l.RoundTripper.RoundTrip(r)
}

func (l *limits) last() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.left[len(l.left)-1]
}

// says 逐段输出 parts，再给用量。
func says(parts ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for _, p := range parts {
			raw, _ := json.Marshal(p)
			send(w, `{"choices":[{"index":0,"delta":{"content":`+string(raw)+`}}]}`)
		}
		send(w, `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		send(w, `{"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":12}}`)
		send(w, "[DONE]")
	}
}

// starts 输出一段后就停住，直到对方断开。
func starts(text string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		send(w, `{"choices":[{"index":0,"delta":{"content":"`+text+`"}}]}`)
		hang(w, r)
	}
}

func send(w http.ResponseWriter, data string) {
	_, _ = io.WriteString(w, "data: "+data+"\n\n")
	w.(http.Flusher).Flush()
}

func status4(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func hang(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

func moved(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusTemporaryRedirect)
}

func TestStream(t *testing.T) {
	c := newClient(nil)
	msgs := []Message{{"system", "你是助手"}, {"user", "hello"}}
	raw := func(lines ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			for _, l := range lines {
				_, _ = io.WriteString(w, l+"\n")
			}
		}
	}
	const hi = `data: {"choices":[{"delta":{"content":"你好"}}]}`
	for name, x := range map[string]struct {
		reply http.HandlerFunc
		text  string
		used  tokens
		err   string // 空为成功
		next  bool
		fault bool
	}{
		"正常":       {says("你好", "，李想"), "你好，李想", tokens{30, 12}, "", false, false},
		"没有给用量时估算": {raw(": 心跳", "event: message", hi, `data:{"choices":[{"delta":{},"finish_reason":"stop"}]}`), "你好", tokens{6, 2}, "", false, false},
		"思考过程不输出":  {raw(`data: {"choices":[{"delta":{"reasoning_content":"想一想"}}]}`, hi, "data: [DONE]"), "你好", tokens{6, 5}, "", false, false},
		"思考过程在 reasoning 里": {raw(`data: {"choices":[{"delta":{"reasoning":"想一想"}}]}`, `data: {"choices":[{"delta":{"reasoning_content":"想","reasoning":"想"}}]}`,
			`data: {"choices":[{"delta":{"reasoning":{"x":1},"content":null}}]}`, hi, "data: [DONE]"), "你好", tokens{6, 6}, "", false, false},
		"模型服务中途停止": {raw(hi, `data: {"choices":[{"delta":{},"finish_reason":"insufficient_system_resource"}]}`, `data: {"choices":[],"usage":{"prompt_tokens":9,"completion_tokens":1}}`, "data: [DONE]"),
			"你好", tokens{9, 1}, "模型服务中途停止（insufficient_system_resource）", true, true},
		"思考后断开":     {raw(`data: {"choices":[{"delta":{"reasoning":"想一想"}}]}`), "", tokens{6, 3}, "回答没有结束就断开了", true, true},
		"没有文字但给了用量": {raw(`data: {"choices":[{"delta":{},"finish_reason":"abort"}],"usage":{"prompt_tokens":30,"completion_tokens":0}}`), "", tokens{30, 0}, "模型服务中途停止（abort）", true, true},
		"断在中间":      {raw(hi), "你好", tokens{6, 2}, "回答没有结束就断开了", true, true},
		"没有文字":      {raw(`data: {"choices":[{"delta":{},"finish_reason":"content_filter"}]}`), "", tokens{}, "模型没有返回文字", true, false},
		"只有空白":      {says("\n", "\n "), "", tokens{30, 12}, "模型没有返回文字", true, false},
		"空白后有正文":    {says("\n", "\n你", "好"), "\n\n你好", tokens{30, 12}, "", false, false},
		"流里报错":      {raw(`data: {"error":{"message":"key sk-1234 busy","type":"overloaded_error"}}`), "", tokens{}, "模型服务出错（overloaded_error）", true, true},
		"不是流式":      {raw(`{"choices":[{"message":{"content":"你好"}}]}`), "", tokens{}, "回答没有结束就断开了", true, true},
		"格式不对":      {raw("data: <html>"), "", tokens{}, "返回的内容不是 OpenAI 兼容的格式", true, true},
		"一行太长":      {raw("data: " + strings.Repeat("x", lineMax)), "", tokens{}, "返回的内容不是 OpenAI 兼容的格式", true, true},
		"500":       {status4(500, "oops"), "", tokens{}, "返回 500", true, true},
		"429":       {status4(429, `{"error":{"code":"rate_limit_exceeded"}}`), "", tokens{}, "返回 429（rate_limit_exceeded）", true, true},
		"401":       {status4(401, `{"error":{"message":"Incorrect API key provided: sk-1234","code":"invalid api key: sk-1234","type":"auth_error"}}`), "", tokens{}, "返回 401（auth_error）", true, true},
		"400":       {status4(400, `{"error":{"code":"context_length_exceeded"}}`), "", tokens{}, "返回 400（context_length_exceeded）", false, false},
		"跳转":        {moved, "", tokens{}, "返回 307", true, true},
		"首个片段超时":    {hang, "", tokens{}, "等待首个片段超时", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newModel(t, x.reply)
			var text strings.Builder
			used, err := c.stream(t.Context(), endpoint{baseURL: m.URL + "/v1/", key: "sk-1234", model: "qwen", timeout: 2 * time.Second}, msgs, func(s string) { text.WriteString(s) })
			var e *callError
			if got := errors.As(err, &e); got != (x.err != "") || got && (e.reason != x.err || e.next != x.next || e.fault != x.fault) || !got && err != nil {
				t.Errorf("错误 = %+v %v", e, err)
			}
			if text.String() != x.text || used != x.used {
				t.Errorf("文字 = %q，用量 = %+v", text.String(), used)
			}
			if r := <-m.got; r.Path != "/v1/chat/completions" || r.Auth != "Bearer sk-1234" || r.Model != "qwen" || !r.Stream || !r.StreamOptions.IncludeUsage || len(r.Messages) != 2 || r.Messages[1] != msgs[1] {
				t.Errorf("请求 = %+v", r)
			}
		})
	}
}

func TestStreamConnection(t *testing.T) {
	c := newClient(nil)
	msgs := []Message{{"user", "hi"}}
	reason := func(ctx context.Context, to endpoint) string {
		to.timeout = 5 * time.Second
		_, err := c.stream(ctx, to, msgs, func(string) {})
		return fmt.Sprint(err)
	}
	// 经代理时请求发给代理，地址是完整的；没有密钥时不带 Authorization。
	proxied := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied <- r.URL.String() + r.Header.Get("Authorization")
		says("ok")(w, r)
	}))
	defer proxy.Close()
	if got := reason(t.Context(), endpoint{baseURL: "http://model.example.local/v1", proxy: proxy.URL, public: true}); got != "<nil>" || <-proxied != "http://model.example.local/v1/chat/completions" {
		t.Errorf("经代理 = %s", got)
	}
	tls := httptest.NewTLSServer(says("ok"))
	defer tls.Close()
	if got := reason(t.Context(), endpoint{baseURL: tls.URL}); got != "服务器证书不受信任" {
		t.Errorf("证书不受信任 = %s", got)
	}
	c = newClient(tls.Certificate())
	if got := reason(t.Context(), endpoint{baseURL: tls.URL}); got != "<nil>" {
		t.Errorf("内网提供方信任内网根证书 = %s", got)
	}
	if got := reason(t.Context(), endpoint{baseURL: tls.URL, public: true}); got != "服务器证书不受信任" {
		t.Errorf("公网提供方不信任内网根证书 = %s", got)
	}
	gone := httptest.NewServer(nil)
	gone.Close()
	if got := reason(t.Context(), endpoint{baseURL: gone.URL}); got != "连接失败" {
		t.Errorf("连不上 = %s", got)
	}
	// 为了换备选提前不等了：不算提供方的失败。
	stuck, e := newModel(t, hang), (*callError)(nil)
	if _, err := c.stream(t.Context(), endpoint{baseURL: stuck.URL, timeout: 5 * time.Second, early: 100 * time.Millisecond}, msgs, func(string) {}); !errors.As(err, &e) || !e.next || e.fault {
		t.Errorf("提前不等了 = %+v", err)
	}
	// 内网提供方只连内网地址，公网地址在建立连接以前就停下。
	if got := reason(t.Context(), endpoint{baseURL: "http://8.8.8.8/v1"}); got != "不是内网地址，请登记为第三方公网" {
		t.Errorf("公网地址当成内网 = %s", got)
	}
	for at, want := range map[string]bool{"127.0.0.1:80": true, "10.1.2.3:80": true, "172.31.0.1:80": true, "192.168.1.1:443": true, "[::1]:80": true, "[fd00::1]:80": true, "[::ffff:10.0.0.1]:80": true,
		"8.8.8.8:80": false, "172.32.0.1:80": false, "169.254.169.254:80": false, "100.64.0.1:80": false, "0.0.0.0:80": false, "[2001:db8::1]:80": false, "[::ffff:8.8.8.8]:80": false, "[fe80::1%1]:80": false, "x": false} {
		if got := intranetOnly("tcp", at, nil) == nil; got != want {
			t.Errorf("%s 算内网 = %v", at, got)
		}
	}
	// 用户停止：返回 ctx 的错误，用量按已输出的估算。
	ctx, cancel := context.WithCancel(t.Context())
	m := newModel(t, starts("一二三"))
	used, err := c.stream(ctx, endpoint{baseURL: m.URL, timeout: 5 * time.Second}, msgs, func(string) { cancel() })
	if !errors.Is(err, context.Canceled) || used != (tokens{1, 3}) {
		t.Errorf("停止 = %v %+v", err, used)
	}
	// 一个字都没有输出就停止：请求已经发出去，输入照计。
	ctx, cancel = context.WithCancel(t.Context())
	m = newModel(t, hang)
	go func() { <-m.got; cancel() }()
	used, err = c.stream(ctx, endpoint{baseURL: m.URL, timeout: 5 * time.Second}, msgs, func(string) {})
	if !errors.Is(err, context.Canceled) || used != (tokens{1, 0}) {
		t.Errorf("没有输出就停止 = %v %+v", err, used)
	}
}
