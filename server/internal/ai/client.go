package ai

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// 大模型的客户端：OpenAI 兼容的 Chat Completions，流式（docs/api/http/ai.md「规则 · 提示词」）。

const (
	connectTimeout = 10 * time.Second
	streamMax      = 16 << 20 // 一次回答最多读这么多字节
	lineMax        = 1 << 20  // 一个片段的长度
)

// Message 是发给模型的一条消息。
type Message struct {
	Role    string `json:"role"` // system、user、assistant
	Content string `json:"content"`
}

// endpoint 是一次请求发往哪里。
type endpoint struct {
	baseURL, key, model string
	proxy               string // 出网代理，空为直连
	public              bool
	timeout             time.Duration // 等首个片段的时间，等满了算提供方的一次失败
	early               time.Duration // 等到这时就先换备选，不算失败；0 是不提前
}

// tokens 是一次请求的用量。
type tokens struct{ in, out int64 }

// callError 是调用没有成功。reason 会显示在后台，只写状态码和错误码：模型服务返回的说明里可能带着密钥或提问。
type callError struct {
	reason string
	next   bool // 提供方的问题：还没输出文字时换下一个候选
	fault  bool // 算提供方的一次失败，连续几次就暂时不用它
}

func (e *callError) Error() string { return e.reason }

func faulty(format string, args ...any) *callError {
	return &callError{reason: fmt.Sprintf(format, args...), next: true, fault: true}
}

// client 发请求。不用环境变量里的代理，不跟随跳转：内容只能发往登记的地址。
type client struct{ intranet, public *http.Client }

type proxyKey struct{}

var errPublicAddress = errors.New("不是内网地址")

// intranetOnly 在建立连接以前检查解析出来的地址，不是内网的不连：公网地址登记成内网平台时，总开关、脱敏和开放范围都管不到它。
func intranetOnly(_, address string, _ syscall.RawConn) error {
	at, err := netip.ParseAddrPort(address)
	if err != nil || !intranetIP(at.Addr()) {
		return errPublicAddress
	}
	return nil
}

// newClient 返回 client。内网提供方只连内网地址，另外信任内网根证书 root（可空）；公网提供方只信任系统证书。
func newClient(root *x509.Certificate) *client {
	build := func(root *x509.Certificate, dialer *net.Dialer) *http.Client {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if root != nil {
			pool.AddCert(root)
		}
		return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: connectTimeout, DisableCompression: true,
				TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, MaxIdleConnsPerHost: 16, IdleConnTimeout: time.Minute,
				Proxy: func(r *http.Request) (*url.URL, error) {
					if p, _ := r.Context().Value(proxyKey{}).(string); p != "" {
						return url.Parse(p)
					}
					return nil, nil
				}}}
	}
	return &client{intranet: build(root, &net.Dialer{Timeout: connectTimeout, Control: intranetOnly}), public: build(nil, &net.Dialer{Timeout: connectTimeout})}
}

// chunk 是流里的一个片段，只取用得到的字段。
type chunk struct {
	Choices []struct {
		Delta        delta  `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		In  int64 `json:"prompt_tokens"`
		Out int64 `json:"completion_tokens"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

// delta 是片段里的文字。推理模型的思考过程不给用户看，但说明模型在工作；有的服务放在 reasoning_content，有的放在 reasoning。
type delta struct {
	Content          string          `json:"content"`
	ReasoningContent json.RawMessage `json:"reasoning_content"`
	Reasoning        json.RawMessage `json:"reasoning"`
}

// thinking 是思考过程；两个字段都有时内容一样，只取一个。不是文字的不要。
func (d delta) thinking() string {
	for _, raw := range []json.RawMessage{d.ReasoningContent, d.Reasoning} {
		var s string
		if len(raw) > 0 && json.Unmarshal(raw, &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

// gaveUp 是模型服务自己中途停下时给的 finish_reason：回答不完整，按失败处理。
var gaveUp = []string{"insufficient_system_resource", "error", "abort"}

var (
	errFirstTimeout = errors.New("首个片段超时")
	errFirstEarly   = errors.New("没等满就换备选") // 还没到 timeout_s
)

// stream 发一次请求，每收到一段文字就调 text；模型在思考时文字为空。返回用量，失败时也返回：模型给了的照用；
// 没有给的，输出过内容（含思考过程）按字数估算，什么都没输出的不计。用户停止的只要请求发出去了就计输入，不然反复发起再停止可以绕过额度；关闭公网断开的不是用户停止。
// ctx 取消时返回 ctx 的错误；其余的错误都是 *callError。
func (c *client) stream(ctx context.Context, to endpoint, msgs []Message, text func(string)) (tokens, error) {
	body, err := json.Marshal(map[string]any{"model": to.model, "messages": msgs, "stream": true, "stream_options": map[string]bool{"include_usage": true}})
	if err != nil {
		return tokens{}, err
	}
	call, cancel := context.WithCancelCause(context.WithValue(ctx, proxyKey{}, to.proxy))
	defer cancel(nil)
	var sent atomic.Bool
	call = httptrace.WithClientTrace(call, &httptrace.ClientTrace{WroteRequest: func(i httptrace.WroteRequestInfo) { sent.Store(i.Err == nil) }})
	var used tokens
	var said strings.Builder // 收到的全部文字，含思考过程，用来估算用量
	estimate := func() tokens {
		if used == (tokens{}) && (said.Len() > 0 || errors.Is(context.Cause(ctx), context.Canceled) && sent.Load()) {
			for _, m := range msgs {
				used.in += estimateTokens(m.Content)
			}
			used.out = estimateTokens(said.String())
		}
		return used
	}
	wait, late := to.timeout, errFirstTimeout
	if to.early > 0 && to.early < wait {
		wait, late = to.early, errFirstEarly
	}
	first := time.AfterFunc(wait, func() { cancel(late) })
	defer first.Stop()
	req, err := http.NewRequestWithContext(call, http.MethodPost, strings.TrimRight(to.baseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return tokens{}, faulty("地址不对")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if to.key != "" {
		req.Header.Set("Authorization", "Bearer "+to.key)
	}
	hc := c.intranet
	if to.public {
		hc = c.public
	}
	resp, err := hc.Do(req) //nolint:gosec // 地址由系统管理员登记，只发往这个地址
	if err != nil {
		return estimate(), broken(ctx, call, err, "连接失败")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return tokens{}, refused(resp)
	}

	answered, finished, broke := false, false, ""
	blank := "" // 开头的空白先攒着：只有空白不算回答
	lines := bufio.NewScanner(io.LimitReader(resp.Body, streamMax))
	lines.Buffer(nil, lineMax)
	for lines.Scan() {
		data, ok := bytes.CutPrefix(lines.Bytes(), []byte("data:"))
		if !ok { // 空行、注释和 event 等其他字段
			continue
		}
		if data = bytes.TrimSpace(data); string(data) == "[DONE]" {
			finished = true
			break
		}
		var v chunk
		if err := json.Unmarshal(data, &v); err != nil {
			return estimate(), faulty("返回的内容不是 OpenAI 兼容的格式")
		}
		if len(v.Error) > 0 && string(v.Error) != "null" {
			return estimate(), faulty("模型服务出错%s", errorCode(v.Error))
		}
		if v.Usage != nil {
			used = tokens{v.Usage.In, v.Usage.Out}
		}
		for _, x := range v.Choices {
			if thinking := x.Delta.thinking(); x.Delta.Content != "" || thinking != "" {
				first.Stop()
				said.WriteString(thinking)
				said.WriteString(x.Delta.Content)
				out := x.Delta.Content
				if !answered {
					blank += out
					if out = ""; strings.TrimSpace(blank) != "" {
						out, answered = blank, true
					}
				}
				text(out)
			}
			if finished = finished || x.FinishReason != ""; slices.Contains(gaveUp, x.FinishReason) {
				broke = x.FinishReason // 后面可能还有用量
			}
		}
	}
	switch err := lines.Err(); {
	case broke != "":
		return estimate(), faulty("模型服务中途停止（%s）", broke)
	case err != nil && !finished:
		return estimate(), broken(ctx, call, err, "连接中断")
	case !finished:
		return estimate(), faulty("回答没有结束就断开了")
	case !answered:
		return estimate(), &callError{reason: "模型没有返回文字", next: true}
	}
	return estimate(), nil
}

// broken 说明请求为什么断了：调用方取消的返回 ctx 的错误，首个片段超时和网络错误算提供方的失败。
func broken(ctx, call context.Context, err error, what string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(context.Cause(call), errFirstTimeout) {
		return faulty("等待首个片段超时")
	} else if errors.Is(context.Cause(call), errFirstEarly) { // 是这边等不及，不算它的失败
		return &callError{reason: "时间不够，没有等到首个片段就换了备选", next: true}
	}
	if errors.Is(err, bufio.ErrTooLong) {
		return faulty("返回的内容不是 OpenAI 兼容的格式")
	}
	if errors.Is(err, errPublicAddress) {
		return faulty("不是内网地址，请登记为第三方公网")
	}
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return faulty("服务器证书不受信任")
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return faulty("找不到主机")
	}
	return faulty("%s", what)
}

// refused 是模型服务没有接受请求。地址、密钥、模型名不对（401–404）也算提供方的失败：换个人问也一样不通。
// 其余的 4xx 是这次的内容不合适，不换候选。
func refused(resp *http.Response) *callError {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var v struct {
		Error json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal(raw, &v)
	e := faulty("返回 %d%s", resp.StatusCode, errorCode(v.Error))
	switch code := resp.StatusCode; {
	case code < 400, code >= 500, code == http.StatusTooManyRequests, code == http.StatusRequestTimeout:
	case code >= http.StatusUnauthorized && code <= http.StatusNotFound:
	default:
		e.next, e.fault = false, false
	}
	return e
}

var codeText = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

// errorCode 取出错误里的 code 或 type，写成“（code）”；不像错误码的不要。
func errorCode(raw json.RawMessage) string {
	var v struct {
		Code any `json:"code"`
		Type any `json:"type"`
	}
	_ = json.Unmarshal(raw, &v)
	for _, x := range []any{v.Code, v.Type} {
		if s, ok := x.(string); ok && codeText.MatchString(s) {
			return "（" + s + "）"
		}
	}
	return ""
}

// estimateTokens 按字数估算 token 数：汉字等每个算 1，英文、数字和符号每 4 个算 1。
func estimateTokens(s string) int64 {
	var wide, narrow int64
	for _, r := range s {
		if r < 0x80 {
			narrow++
		} else {
			wide++
		}
	}
	return wide + (narrow+3)/4
}
