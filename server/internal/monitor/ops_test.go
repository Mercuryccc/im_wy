package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"im/server/internal/health"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

var opsToken = strings.Repeat("ops-", 10)

// opsCall 用正确的令牌请求运维接口，out 为 nil 时不解析响应。
func (e *env) opsCall(t *testing.T, method, path, body string, out any) int {
	t.Helper()
	return opsDo(t, httpapi.NewRouter(NewOpsHandler(e.svc, opsToken).Register), "Bearer "+opsToken, method, path, body, out)
}

func opsDo(t *testing.T, h http.Handler, auth, method, path, body string, out any) int {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/ops"+path, strings.NewReader(body))
	req.Header.Set("Authorization", auth)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s：%s", method, path, w.Body)
		}
	}
	return w.Code
}

// 令牌不对、没有令牌的一律 401；后台的路由上没有运维接口。
func TestOpsAuth(t *testing.T) {
	e := newEnv(t)
	h := httpapi.NewRouter(NewOpsHandler(e.svc, opsToken).Register)
	raw, err := json.Marshal(report(nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, auth := range []string{"", opsToken, "Bearer ", "Bearer " + opsToken[1:], "Basic " + opsToken} {
		var body protocol.ErrorBody
		if code := opsDo(t, h, auth, "PUT", "/cluster", string(raw), &body); code != 401 || body.Err.Code != protocol.CodeUnauthorized {
			t.Errorf("Authorization %q = %d %+v", auth, code, body)
		}
	}
	if row, err := e.svc.loadCluster(t.Context()); row != nil || err != nil {
		t.Errorf("被拒绝的上报存下来了：%v %v", row, err)
	}
	if code := e.opsCall(t, "PUT", "/cluster", string(raw), nil); code != 204 {
		t.Errorf("上报 = %d", code)
	}
	if row, err := e.svc.loadCluster(t.Context()); row == nil || err != nil || row.report.Reporter != "server-a" {
		t.Errorf("上报没有存下来：%v %v", row, err)
	}
	for _, path := range []string{"/health", "/metrics", "/cluster"} {
		if code := opsDo(t, e.h, "Bearer "+opsToken, "GET", path, "", nil); code != 404 {
			t.Errorf("443 上的 %s = %d", path, code)
		}
	}
}

// 令牌文件：没有、太短都不行，首尾的空白去掉。
func TestLoadOpsToken(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		text string
		ok   bool
	}{{"", false}, {"\n", false}, {"short", false}, {opsToken + "\n", true}} {
		if c.text != "" {
			if err := os.WriteFile(filepath.Join(dir, "keys", "ops-token"), []byte(c.text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := LoadOpsToken(dir); (err == nil) != c.ok || (c.ok && got != opsToken) {
			t.Errorf("%q = %q %v", c.text, got, err)
		}
	}
}

// 套接字：能通过它访问；上次留下的套接字文件不碍事，别的文件不删。
func TestListenOps(t *testing.T) {
	dir, err := os.MkdirTemp("", "ops") // 套接字的路径不能太长，t.TempDir 带着测试名
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "ops.sock")
	first, err := ListenOps(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close() // 文件还在
	l, err := ListenOps(path)
	if err != nil {
		t.Fatalf("上次的套接字还在时：%v", err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }), ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()
	cl := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://ops/", nil)
	resp, err := cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	plain := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(plain, []byte("别删"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := ListenOps(plain); err == nil {
		_ = l.Close()
		t.Error("在普通文件上监听成功了")
	}
	raw, _ := os.ReadFile(plain) //nolint:gosec // 测试的临时目录
	if string(raw) != "别删" {
		t.Error("普通文件被删了")
	}
}

// 逐项检查：不计入就绪的坏了仍是 ready；说明里没有连接地址。
func TestOpsHealth(t *testing.T) {
	e := newEnv(t)
	e.svc.DataDir = t.TempDir()
	var redis error
	e.svc.Health = health.New(health.Check{Name: health.MySQL, Required: true, Probe: func(context.Context) error { return nil }},
		health.Check{Name: health.Redis, Required: true, Probe: func(context.Context) error { return redis }})
	e.index.st.Health = "yellow"
	get := func() (string, string) {
		t.Helper()
		var v protocol.MonitorHealthResponse
		if code := e.opsCall(t, "GET", "/health", "", &v); code != 200 {
			t.Fatalf("GET /health = %d", code)
		}
		var parts []string
		for _, c := range v.Components {
			parts = append(parts, strings.TrimSpace(fmt.Sprint(c.Name, " ", c.Status, " ", c.Msg)))
		}
		return v.Status, strings.Join(parts, "；")
	}
	if st, parts := get(); st != "ready" || parts != "mysql ok；redis ok；elasticsearch degraded yellow：有分片没有分配；data_disk down 数据目录写不进去" {
		t.Errorf("= %s %s", st, parts)
	}
	if err := os.Mkdir(filepath.Join(e.svc.DataDir, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	redis, e.index.st.Health = errors.New("dial tcp 192.0.2.1:6379: refused"), "green"
	e.svc.Health = health.New(health.Check{Name: health.Redis, Required: true, Probe: func(context.Context) error { return redis }})
	if st, parts := get(); st != "not_ready" || !strings.HasPrefix(parts, "redis down 连不上；elasticsearch ok；data_disk ") || strings.Contains(parts, "写不进去") {
		t.Errorf("Redis 停着 = %s %s", st, parts)
	}
}
