package sso

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
	"im/server/internal/task"
)

const home = "https://test.example.local/home"

// visit 在浏览器里打开 path，返回跳去的地址和下发的 im_sso。
func (e *sessionEnv) visit(t *testing.T, path, cookie, ip string) (to, sso string) {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	r.AddCookie(&http.Cookie{Name: "im_sso", Value: cookie}) //nolint:gosec // 请求里带的 Cookie，没有这些属性
	r.RemoteAddr = ip + ":40000"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if h := w.Header(); w.Code != 302 || h.Get("Referrer-Policy") != "no-referrer" || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("%s = %d %v", path, w.Code, h)
	}
	for _, c := range w.Result().Cookies() { //nolint:bodyclose // 测试的响应没有连接
		sso = c.Value
	}
	return w.Header().Get("Location"), sso
}

func TestWorkbench(t *testing.T) {
	const ip = "10.10.3.21"
	e := newLoginEnv(t)
	e.st.v.WorkbenchLoginEnabled = true
	id := e.app(t, "test", false)
	e.app(t, "other", false)
	e.exec(t, "UPDATE apps SET home_url = ?", home)
	win := e.login(t, "IT0021", "windows", "", "")
	issue := func() string {
		t.Helper()
		code, path, err := e.svc.IssueWorkbenchCode(httptest.NewRequest("POST", "https://10.10.1.5/", nil), WorkbenchCode{UserID: li, AppID: id, DeviceID: win.device, IP: ip})
		if err != nil || !strings.HasPrefix(code, "wl_") || !strings.HasPrefix(path, e.svc.Issuer+"/sso/workbench?code=wl_") || e.ttl["workbench:"+code] != time.Minute {
			t.Fatalf("登录码 = %q %v", code, err)
		}
		return path
	}
	// open 打开 path，检查有没有建立会话、日志里的结果（为空表示不写）。
	open := func(path, cookie, from, want string) string {
		t.Helper()
		e.audits = nil
		to, sso := e.visit(t, path, cookie, from)
		if to != home || (sso != "") != (want == protocol.SSOResultSuccess) {
			t.Errorf("跳到 %s，会话 %q，应为 %q", to, sso, want)
		}
		last := ""
		for _, a := range e.audits {
			if a.Action == "sso.login" {
				if last = a.Detail["result"].(string); a.Detail["method"] != "workbench" || a.ActorID != li || a.IP != from {
					t.Errorf("日志 = %+v", a)
				}
			}
		}
		if last != want {
			t.Errorf("日志的结果 = %q，应为 %q", last, want)
		}
		return sso
	}

	path := issue()
	cookie := open(path, "", ip, "success")
	if via, device := e.device(t, e.find(t, cookie)); via != "workbench" || device != win.device {
		t.Errorf("会话 = %s %s", via, device)
	}
	client{e, "test", "secret-test", false, "10.10.2.15"}.code(t, cookie, "") // 接入系统跳来时不用输密码
	open(path, "", ip, "")                                                    // 只能用一次
	e.now = t0.Add(time.Hour)
	if again := open(issue(), cookie, ip, "success"); again != cookie || !e.find(t, cookie).authAt.Equal(t0) {
		t.Error("同一个人的会话应沿用，登录时间不变")
	}
	other, _, _ := e.open(t, login{userID: wang, via: viaChat})
	open(issue(), other, ip, "success")
	e.alive(t, false, other)

	path = issue()
	open(path, "", "10.10.3.22", "") // 来源 IP 不同，码也作废
	open(path, "", ip, "")
	path = issue()
	open(strings.Replace(path, fmt.Sprintf("app_id=%d", id), fmt.Sprintf("app_id=%d", id+1), 1), "", ip, "") // 别的应用的码
	open(path, "", ip, "")
	e.st.v.WorkbenchLoginEnabled = false
	open(issue(), "", ip, "")
	e.st.v.WorkbenchLoginEnabled = true
	for _, x := range []struct{ set, back, want string }{
		{"UPDATE users SET status = 'disabled'", "UPDATE users SET status = 'active'", "account_disabled"},
		{"UPDATE apps SET visible_scope = '{\"user_ids\":[35]}'", "UPDATE apps SET visible_scope = '{\"all\":true}'", "out_of_scope"},
	} {
		path = issue()
		e.exec(t, x.set)
		open(path, "", ip, x.want)
		e.exec(t, x.back)
	}

	path = issue()
	e.chat(t, "logout", "", win.token, nil, nil) // 打开以前那个终端退出了
	open(path, "", ip, "")

	win = e.login(t, "IT0021", "windows", "", "")
	path = issue()
	e.down = http.ErrServerClosed // Redis 出错：照样跳过去
	open(path, "", ip, "")
	e.down = nil
	for _, x := range []string{"UPDATE apps SET home_url = ''", "UPDATE apps SET home_url = 'https://x', status = 'disabled'"} {
		e.exec(t, x)
		if to, sso := e.visit(t, issue(), "", ip); to != "/login?sso_error=app_unavailable" || sso != "" {
			t.Errorf("应用不能用时 = %s", to)
		}
	}
	if to, _ := e.visit(t, "/sso/workbench?app_id=x", "", ip); to != "/login?sso_error=app_unavailable" {
		t.Errorf("没有这个应用时 = %s", to)
	}
	if strings.Contains(e.logs.String(), "wl_") {
		t.Error("服务日志里有登录码")
	}
}

// 跨源只对启用中的公开客户端登记的来源开放。
func TestCORS(t *testing.T) {
	e := newLoginEnv(t)
	id := e.app(t, "spa", true)
	ask := func(method, path, origin string, want bool) {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "GET")
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		h := w.Header()
		if got := h.Get("Access-Control-Allow-Origin"); (got == origin) != want || (got == "") == want || h.Get("Access-Control-Allow-Credentials") != "" || h.Get("Vary") != "Origin" {
			t.Errorf("%s %s %s = %v", method, path, origin, h)
		}
		if method == "OPTIONS" && (w.Code != 204 || strings.Contains(h.Get("Access-Control-Allow-Headers"), "Authorization") != want) {
			t.Errorf("预检 %s = %d %v", path, w.Code, h)
		}
	}
	const site = "https://test.example.local"
	for _, p := range []string{"/oauth2/userinfo", "/oauth2/token", "/oauth2/jwks", "/.well-known/openid-configuration"} {
		ask("OPTIONS", p, site, true)
		ask("OPTIONS", p, "https://evil.example", false)
	}
	ask("GET", "/oauth2/userinfo", site, true)
	ask("POST", "/oauth2/token", site, true)
	ask("GET", "/oauth2/jwks", "http://test.example.local", false)
	for _, x := range []string{"status = 'disabled'", "status = 'active', oidc_public_client = 0"} {
		e.exec(t, "UPDATE apps SET "+x+" WHERE id = ?", id)
		ask("GET", "/oauth2/jwks", site, false)
	}
	r := httptest.NewRequest("GET", "/oauth2/authorize", nil)
	r.Header.Set("Origin", site)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("授权入口是整页跳转，不应开放跨源")
	}
}

func TestCleanup(t *testing.T) {
	e := newSessionEnv(t)
	reg := task.NewRegistry()
	c := NewCleaner(e.conn, e)
	c.now = func() time.Time { return e.now }
	c.RegisterTasks(reg)
	old, _, _ := e.open(t, login{userID: li, via: viaChat})
	e.now = t0.Add(4 * time.Hour)
	fresh, _, _ := e.open(t, login{userID: li, via: viaChat})
	e.now = t0.Add(8*time.Hour + time.Second)
	e.st.v.IdleTimeout = 24 * 3600
	for _, want := range []int64{0, 1, 0} {
		res, err := c.run(t.Context(), nil)
		if err != nil || res.Stats["sessions_deleted"] != want {
			t.Errorf("清理 = %+v %v，应为 %d", res, err, want)
		}
		c.now = func() time.Time { return e.now.Add(7 * 24 * time.Hour) } // 过期满 7 天才删
	}
	e.alive(t, false, old)
	e.alive(t, true, fresh)
	if len(e.audits) != 1 || e.audits[0].Action != "sso.session.cleanup" || e.audits[0].Role != "system" || e.audits[0].Summary != "清理过期的单点登录会话 1 个" {
		t.Errorf("没有删除时不写日志：%+v", e.audits)
	}
}
