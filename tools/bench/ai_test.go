package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// 假的 im-server：第二次看时出字，第五次看时写完；另一个人的一直排队以后出错。
func TestAILoad(t *testing.T) {
	var mu sync.Mutex
	looks, stops := map[string]int{}, []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if strings.HasSuffix(r.URL.Path, "/stop") {
			mu.Lock()
			stops = append(stops, r.URL.Path)
			mu.Unlock()
			_, _ = fmt.Fprint(w, `{"state":"stopped"}`)
			return
		}
		if r.Method == http.MethodPost {
			_, _ = fmt.Fprintf(w, `{"task_id":"ait_%s","state":"queued"}`, who)
			return
		}
		mu.Lock()
		looks[who]++
		n := looks[who]
		mu.Unlock()
		switch {
		case who == "c" && n > 1:
			_, _ = fmt.Fprint(w, `{"state":"error","err":{"code":"ai_unavailable"}}`)
		case n < 2:
			_, _ = fmt.Fprint(w, `{"state":"queued","text":""}`)
		case n < 5:
			_, _ = fmt.Fprint(w, `{"state":"streaming","text":"一二三"}`)
		default:
			_, _ = fmt.Fprint(w, `{"state":"done","text":"`+strings.Repeat("字", 33)+`"}`)
		}
	}))
	defer srv.Close()
	s, err := aiOne(t.Context(), srv.URL, "a")
	if err != nil || s.first < 2*aiPoll || s.first > 5*aiPoll || s.speed > 100 || s.speed < 30 { // 0.3 秒出了 30 个字
		t.Errorf("= %+v %v", s, err)
	}
	if _, err := aiOne(t.Context(), srv.URL, "c"); err == nil || !strings.Contains(err.Error(), "ai_unavailable") {
		t.Errorf("出错的 = %v", err)
	}
	// 中断时停掉没写完的，已经结束的不管。
	ctx, cancel := context.WithTimeout(t.Context(), 2*aiPoll+aiPoll/2)
	defer cancel()
	if _, err := aiOne(ctx, srv.URL, "f"); !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(stops, []string{"/api/v1/ai/tasks/ait_f/stop"}) {
		t.Errorf("中断 = %v，停掉了 %q", err, stops)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "devices.json"), []byte(`[{"user":1,"token":"d"},{"user":1,"token":"e"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := aiLoad(t.Context(), srv.URL, dir, 2, 1); err == nil || !strings.Contains(err.Error(), "只有 1 个账号") {
		t.Errorf("账号不够 = %v", err)
	}
	if err := aiLoad(t.Context(), srv.URL, dir, 1, 1); err != nil {
		t.Error(err)
	}
}

func TestAIReport(t *testing.T) {
	shots := func(slow int, first time.Duration, speed float64) []aiShot {
		out := make([]aiShot, 100)
		for i := range out {
			if out[i] = (aiShot{time.Second, 40}); i < slow {
				out[i] = aiShot{first, speed}
			}
		}
		return out
	}
	for _, c := range []struct {
		name   string
		shots  []aiShot
		failed []error
		ok     bool
	}{
		{"都快", shots(0, 0, 0), nil, true},
		{"4% 慢一些", shots(4, 9*time.Second, 1), nil, true},
		{"首字慢", shots(6, 3100*time.Millisecond, 40), nil, false},
		{"出字慢", shots(6, time.Second, 14.9), nil, false},
		{"有失败的", shots(0, 0, 0), []error{errors.New("断了")}, false},
		{"都失败", nil, []error{errors.New("断了")}, false},
	} {
		var b strings.Builder
		if err := aiReport(&b, 50, c.shots, c.failed); (err == nil) != c.ok {
			t.Errorf("%s = %v\n%s", c.name, err, &b)
		}
	}
}

func TestAIModel(t *testing.T) {
	w := httptest.NewRecorder()
	begin := time.Now()
	aiModel(200*time.Millisecond, 40, 10).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")))
	if s := w.Body.String(); strings.Count(s, "字") != 10 || strings.Count(s, "data:") != 6 || !strings.HasSuffix(s, "data: [DONE]\n\n") || time.Since(begin) < 400*time.Millisecond {
		t.Errorf("用了 %s：%s", time.Since(begin), s)
	}
	for _, speed := range []int{5, 15, 19} { // 不是 10 的倍数也按这个速度出：出完要 1 秒，头一批不用等
		begin := time.Now()
		aiModel(0, speed, speed).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader("{}")))
		if d := time.Since(begin); d < 750*time.Millisecond || d > 1300*time.Millisecond {
			t.Errorf("每秒 %d 个字，出 %d 个用了 %s", speed, speed, d)
		}
	}
}

// 收到停止信号要退出：server.sh 等着它。
func TestAIModelStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"ai-model", "-listen", "127.0.0.1:0"}) }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Error("没有退出")
	}
	if err := run(t.Context(), []string{"ai-model", "-speed", "0"}); err == nil {
		t.Error("速度为 0 应该报错")
	}
}
