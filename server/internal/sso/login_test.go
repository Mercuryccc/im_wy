package sso

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

const password = "Test1234"

func newLoginEnv(t *testing.T) *sessionEnv {
	e := newOIDCEnv(t)
	hash, err := hasher.Hash(password)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "UPDATE users SET password_hash = ?", hash)
	return e
}

// api 调统一登录页的接口，返回新的 Cookie（没有下发时为 nil）；want 是错误码，为空表示成功。
func (e *sessionEnv) api(t *testing.T, method, path, body, cookie, want string, out any) *http.Cookie {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1/sso/"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	r.AddCookie(&http.Cookie{Name: "im_sso", Value: cookie}) //nolint:gosec // 请求里带的 Cookie，没有这些属性
	r.RemoteAddr = "10.10.3.21:40000"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	var fail protocol.ErrorBody
	if err := json.Unmarshal(w.Body.Bytes(), &fail); err != nil || fail.Err.Code != want || (w.Code == 200) != (want == "") {
		t.Fatalf("%s %s = %d %s，应为 %q", path, body, w.Code, w.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range w.Result().Cookies() { //nolint:bodyclose // 测试的响应没有连接
		return c
	}
	return nil
}

// request 从接入系统跳来，返回登录请求的编号。
func (e *sessionEnv) request(t *testing.T, cookie, more string) string {
	t.Helper()
	to := e.browse(t, "GET", "/oauth2/authorize?response_type=code&client_id=test&scope=openid&state=s1&redirect_uri="+url.QueryEscape(callback)+more, "", cookie)
	id := to.Query().Get("sso_req")
	if id == "" {
		t.Fatalf("应去统一登录页：%s", to)
	}
	return id
}

func loginBody(id, username, password string) string {
	return fmt.Sprintf(`{"req_id":%q,"username":%q,"password":%q}`, id, username, password)
}

func TestLogin(t *testing.T) {
	e := newLoginEnv(t)
	app := e.app(t, "test", false)
	others, old, _ := e.open(t, login{userID: wang, via: viaChat})

	// 换了别人登录：先结束原来的会话。
	id := e.request(t, others, "&prompt=login&login_hint=IT0021")
	var info protocol.SSORequestInfo
	e.api(t, "GET", "requests/"+id, "", "", "", &info)
	if info.Status != "login_required" || info.App.ID != app || info.App.Name != "测试系统 test" || info.Protocol != "oidc" || info.LoginHint != "IT0021" || info.User != nil {
		t.Errorf("登录请求 = %+v", info)
	}
	if e.api(t, "GET", "requests/"+e.request(t, others, ""), "", others, "", &info); info.Status != "access_denied" || info.User == nil || info.User.ID != wang || info.User.DisplayName != "王强" {
		t.Errorf("不在范围内 = %+v", info)
	}
	e.now = t0.Add(time.Second)
	for _, r := range []string{id, e.request(t, others, "&max_age=0")} { // 要求重新输密码的可以换账号，不管现在是谁的会话
		info = protocol.SSORequestInfo{}
		if e.api(t, "GET", "requests/"+r, "", others, "", &info); info.Status != "login_required" || info.User != nil {
			t.Errorf("要求重新登录 = %+v", info)
		}
	}
	e.audits = nil
	e.now = t0.Add(time.Minute)
	var got protocol.SSOLoginResponse
	c := e.api(t, "POST", "login", loginBody(id, "IT0021", password), others, "", &got)
	if c == nil || c.Name != "im_sso" || c.Path != "/" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 8*3600 || c.Value == others {
		t.Fatalf("Cookie = %+v", c)
	}
	to, _ := url.Parse(got.RedirectURL)
	var g grant
	e.stored(t, "oidc_code:"+to.Query().Get("code"), codeTTL, &g)
	sess := e.find(t, c.Value)
	if !strings.HasPrefix(got.RedirectURL, callback+"&code=") || to.Query().Get("state") != "s1" || g.UserID != li || string(g.SessionID) != string(sess.id) || !g.AuthAt.Equal(e.now) || e.find(t, others) != nil {
		t.Errorf("跳回 = %s %+v", to, g)
	}
	if len(e.audits) != 2 || e.audits[0].Action != "sso.logout" || e.audits[0].ActorID != wang || e.audits[0].Detail["reason"] != "switched" || e.audits[0].Target != "user:35" ||
		e.audits[1].Action != "sso.login" || e.audits[1].ActorID != li || e.audits[1].Detail["method"] != "password" || e.audits[1].Detail["result"] != "success" {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	e.api(t, "POST", "login", loginBody(id, "IT0021", password), "", "sso_request_not_found", nil) // 用过了
	e.api(t, "GET", "requests/"+id, "", "", "sso_request_not_found", nil)

	// 同一个人再输一次密码：沿用，重新下发 Cookie。
	e.now = t0.Add(time.Hour)
	if c2 := e.api(t, "POST", "login", loginBody(e.request(t, c.Value, "&max_age=60"), "IT0021", password), c.Value, "", nil); c2.Value != c.Value || c2.MaxAge != 8*3600 || e.find(t, c.Value).sid() != sess.sid() {
		t.Errorf("沿用 = %+v", c2)
	}
	if e.find(t, others) != nil || old == nil {
		t.Error("结束了的会话不应恢复")
	}
}

// 接入系统用 id_token_hint 指定了人：换了别人登录时会话照样建立，但不签发授权码。
func TestLoginHint(t *testing.T) {
	e := newLoginEnv(t)
	e.app(t, "test", false)
	e.exec(t, "UPDATE apps SET visible_scope = '{\"all\":true}'")
	mine, _, _ := e.open(t, login{userID: li, via: viaChat})
	id := e.request(t, mine, "&id_token_hint="+hint(wang))
	var info protocol.SSORequestInfo
	if e.api(t, "GET", "requests/"+id, "", mine, "", &info); info.Status != "login_required" {
		t.Errorf("登录请求 = %+v", info)
	}
	var got protocol.SSOLoginResponse
	c := e.api(t, "POST", "login", loginBody(id, "IT0021", password), mine, "", &got)
	if to, _ := url.Parse(got.RedirectURL); c == nil || !strings.HasPrefix(got.RedirectURL, callback+"&error=login_required") || to.Query().Get("state") != "s1" || to.Query().Get("code") != "" {
		t.Errorf("换了别人 = %s", got.RedirectURL)
	}
	l := e.audits[len(e.audits)-1]
	if l.Action != "sso.login" || l.Detail["result"] != "wrong_account" || !strings.HasSuffix(l.Summary, "不是接入系统指定的账号") || len(e.find(t, mine).apps) != 0 {
		t.Errorf("操作日志 = %+v", l)
	}
	if e.api(t, "POST", "login", loginBody(e.request(t, mine, "&prompt=login&id_token_hint="+hint(li)), "IT0021", password), mine, "", &got); !strings.HasPrefix(got.RedirectURL, callback+"&code=") {
		t.Errorf("就是这个人 = %s", got.RedirectURL)
	}
}

func TestLoginRejected(t *testing.T) {
	e := newLoginEnv(t)
	app := e.app(t, "test", false)
	others, _, _ := e.open(t, login{userID: wang, via: viaChat})
	id := e.request(t, "", "")
	for _, x := range []struct{ body, code string }{
		{"{", "invalid_request"}, {`{"req_id":"","username":"","password":""}`, "invalid_request"}, {loginBody(id, strings.Repeat("a", 65), "x"), "invalid_request"},
		{loginBody("sr_x", "IT0021", password), "sso_request_not_found"},
	} {
		e.api(t, "POST", "login", x.body, "", x.code, nil)
	}
	if len(e.audits) != 0 {
		t.Errorf("请求不对时不写日志：%+v", e.audits)
	}
	reject := func(username, pw, code, result string, actor int64) {
		t.Helper()
		e.audits = nil
		if c := e.api(t, "POST", "login", loginBody(id, username, pw), others, code, nil); c != nil {
			t.Errorf("%s 不应下发 Cookie：%+v", code, c)
		}
		if l := e.audits[len(e.audits)-1]; l.Action != "sso.login" || l.ActorID != actor || l.Detail["result"] != result || l.Detail["method"] != "password" || l.Detail["username"] != username || l.Target != fmt.Sprintf("app:%d", app) {
			t.Errorf("%s 的日志 = %+v", code, e.audits)
		}
	}
	reject("NOBODY", "x", "wrong_password", "wrong_password", 0)
	reject("IT0035", password, "sso_access_denied", "out_of_scope", wang)
	e.exec(t, "UPDATE users SET must_change_password = TRUE WHERE id = ?", li)
	reject("IT0021", password, "password_change_required", "password_change_required", li)
	e.exec(t, "UPDATE users SET must_change_password = FALSE WHERE id = ?", li)
	for range 4 {
		reject("IT0021", "x", "wrong_password", "wrong_password", li)
	}
	reject("IT0021", "x", "account_locked", "account_locked", li)
	if len(e.audits) != 2 || e.audits[0].Action != "auth.locked" {
		t.Errorf("锁定的日志 = %+v", e.audits)
	}
	e.exec(t, "UPDATE users SET locked_until = NULL, failed_count = 0, status = 'disabled' WHERE id = ?", li)
	reject("IT0021", password, "account_disabled", "account_disabled", li)
	if e.find(t, others) == nil {
		t.Error("登录失败不应动浏览器里原有的会话")
	}
	e.exec(t, "UPDATE apps SET status = 'disabled'")
	reject("IT0021", password, "sso_app_unavailable", "app_unavailable", 0)
	e.exec(t, "UPDATE apps SET redirect_uris = '[]'")
	e.api(t, "GET", "requests/"+id, "", "", "sso_request_not_found", nil)

	raw, _ := json.Marshal(e.audits)
	if strings.Contains(string(raw)+e.logs.String(), password) {
		t.Error("日志里有密码")
	}
	e.down = errors.New("Redis 停着")
	e.api(t, "GET", "requests/"+id, "", "", "internal", nil)
	w, r := httptest.NewRecorder(), httptest.NewRequest("POST", "/api/v1/sso/login", strings.NewReader(loginBody(id, "IT0021", password)))
	r.Header.Set("Content-Type", "text/plain")
	if e.h.ServeHTTP(w, r); w.Code != 400 || !strings.Contains(w.Body.String(), "must_be_json") {
		t.Errorf("不是 JSON = %d %s", w.Code, w.Body)
	}
}
