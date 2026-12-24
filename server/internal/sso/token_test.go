package sso

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

const verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk" // 对应 challenge

// client 是测试用的接入系统，按 OIDC 的标准写法调接口。
type client struct {
	*sessionEnv
	id, secret string
	basic      bool // 用 client_secret_basic
	ip         string
}

// do 发一个请求，把响应解到 out，检查状态码。
func (c client) do(t *testing.T, r *http.Request, want int, out any) http.Header {
	t.Helper()
	r.RemoteAddr = c.ip + ":40000"
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s = %d %s，应为 %d", r.URL.Path, w.Code, w.Body, want)
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
	return w.Header()
}

// code 让浏览器去授权，返回授权码。
func (c client) code(t *testing.T, cookie, more string) string {
	t.Helper()
	to := c.browse(t, "GET", "/oauth2/authorize?response_type=code&client_id="+c.id+"&scope=openid+profile&nonce=n1&redirect_uri="+url.QueryEscape(callback)+more, "", cookie)
	code := to.Query().Get("code")
	if code == "" {
		t.Fatalf("没有签发授权码：%s", to)
	}
	return code
}

// exchange 用授权码换令牌；wantErr 是错误码，为空表示成功。kv 改请求的参数，值为空的去掉。
func (c client) exchange(t *testing.T, code, wantErr string, kv ...string) protocol.SSOTokenResponse {
	t.Helper()
	f := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {callback}}
	if !c.basic {
		f.Set("client_id", c.id)
		f.Set("client_secret", c.secret)
	}
	for i := 0; i < len(kv); i += 2 {
		f[kv[i]] = strings.Split(kv[i+1], "|") //nolint:gosec // 参数成对给出
	}
	r := httptest.NewRequest("POST", "/oauth2/token", strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.basic {
		r.SetBasicAuth(url.QueryEscape(c.id), url.QueryEscape(c.secret))
	}
	var got struct {
		protocol.SSOTokenResponse
		protocol.SSOOAuthError
	}
	want := map[string]int{"": 200, "invalid_client": 401, "server_error": 500}[wantErr]
	if want == 0 {
		want = 400
	}
	h := c.do(t, r, want, &got)
	if got.Error != wantErr || (h.Get("WWW-Authenticate") != "") != (want == 401 && c.basic) {
		t.Errorf("换令牌 = %+v %v，应为 %q", got, h, wantErr)
	}
	return got.SSOTokenResponse
}

func (c client) userinfo(t *testing.T, token string, want int) (v protocol.SSOUserInfo) {
	t.Helper()
	r := httptest.NewRequest("GET", "/oauth2/userinfo", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	if h := c.do(t, r, want, &v); want == 401 && h.Get("WWW-Authenticate") != `Bearer error="invalid_token"` {
		t.Errorf("WWW-Authenticate = %q", h.Get("WWW-Authenticate"))
	}
	return v
}

// 只开单点登录的应用可以不填 IP 白名单，不填就不限来源；填了的只能从名单里的地址来。
func TestExchangeIP(t *testing.T) {
	e := newLoginEnv(t)
	e.app(t, "test", false)
	cookie := e.login(t, "IT0021", "web", "", "").sso
	c := client{e, "test", "secret-test", false, "10.9.9.9"}
	c.exchange(t, c.code(t, cookie, ""), "invalid_client")
	e.exec(t, "UPDATE apps SET ip_allowlist = '[]'")
	c.exchange(t, c.code(t, cookie, ""), "")
}

// 完整走一遍：没有会话 → 统一登录页输密码 → 换令牌、验签 → 取用户信息；打开第二个系统不用再输密码。
func TestOIDCFlow(t *testing.T) {
	e := newLoginEnv(t)
	app := e.app(t, "test", false)
	e.app(t, "second", false)
	one, two := client{e, "test", "secret-test", true, "10.10.2.15"}, client{e, "second", "secret-second", false, "10.10.2.16"}

	var login protocol.SSOLoginResponse
	cookie := e.api(t, "POST", "login", loginBody(e.request(t, "", "&nonce=n0"), "IT0021", password), "", "", &login).Value
	to, _ := url.Parse(login.RedirectURL)
	if got := one.exchange(t, to.Query().Get("code"), ""); got.Scope != "openid" || one.userinfo(t, got.AccessToken, 200).Name != "" {
		t.Errorf("没要 profile 时不应给姓名：%+v", got)
	}

	e.now = t0.Add(time.Minute)
	e.audits = nil
	got := two.exchange(t, two.code(t, cookie, ""), "")
	var claims protocol.SSOIDTokenClaims
	half := sha256.Sum256([]byte(got.AccessToken))
	if typ := e.verify(t, got.IDToken, &claims); typ != "JWT" || got.TokenType != "Bearer" || got.ExpiresIn != 600 || got.Scope != "openid profile" {
		t.Errorf("令牌 = %+v", got)
	}
	sess := e.find(t, cookie)
	if claims.Iss != "https://im.local" || claims.Sub != "21" || claims.Aud != "second" || claims.Iat != e.now.Unix() || claims.Exp != e.now.Unix()+600 || claims.AuthTime != t0.Unix() ||
		claims.Nonce != "n1" || claims.Sid != sess.sid() || claims.AtHash != b64(half[:16]) || claims.Name != "李想" || claims.PreferredUsername != "IT0021" || claims.DeptID != 3 || claims.DeptName != "信息技术部" || len(claims.Depts) != 1 {
		t.Errorf("声明 = %+v", claims)
	}
	info := two.userinfo(t, got.AccessToken, 200)
	if info.Sub != "21" || info.Name != claims.Name || info.EmployeeNo != "" || fmt.Sprint(info.Depts) != "[{3 信息技术部 true}]" {
		t.Errorf("用户信息 = %+v", info)
	}
	if len(sess.apps) != 2 || sess.apps[0].AppID != app {
		t.Errorf("登录过的系统 = %+v", sess.apps)
	}
	if len(e.audits) != 2 || e.audits[0].Action != "sso.login" || e.audits[1].Action != "sso.code_exchange" || e.audits[1].ActorID != app+1 || e.audits[1].Role != "app" ||
		e.audits[1].Target != "user:21" || e.audits[1].IP != "10.10.2.16" || e.audits[1].Detail["result"] != "success" {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	raw, _ := json.Marshal([]any{e.audits, e.kv})
	if strings.Contains(string(raw)+e.logs.String(), got.AccessToken) || strings.Contains(string(raw), got.IDToken) {
		t.Error("日志或 Redis 里有令牌的原文")
	}

	// 应用或账号停用后，已经换出的访问令牌也不能用。
	for _, x := range []struct{ set, back string }{
		{"UPDATE apps SET status = 'disabled'", "UPDATE apps SET status = 'active'"}, {"UPDATE users SET status = 'disabled'", "UPDATE users SET status = 'active'"},
	} {
		e.exec(t, x.set)
		two.userinfo(t, got.AccessToken, 401)
		e.exec(t, x.back)
	}
	two.userinfo(t, got.AccessToken, 200)
	two.userinfo(t, "sat_x", 401)
	two.userinfo(t, "", 401)
}

func TestTokenErrors(t *testing.T) {
	e := newLoginEnv(t)
	id := e.app(t, "test", false)
	e.app(t, "other", false)
	e.app(t, "spa", true)
	cookie, _, _ := e.open(t, login{userID: li, via: viaChat})
	c := client{e, "test", "secret-test", false, "10.10.2.15"}

	// 授权码只能用一次；第二次用时吊销第一次换出的令牌。
	code := c.code(t, cookie, "")
	got := c.exchange(t, code, "")
	c.userinfo(t, got.AccessToken, 200)
	c.exchange(t, code, "invalid_grant")
	c.userinfo(t, got.AccessToken, 401)

	for _, x := range []struct {
		who  client
		want string
	}{
		{client{e, "nobody", "x", false, c.ip}, "invalid_client"}, {client{e, "测试", "x", true, c.ip}, "invalid_client"}, {client{e, "test", "x", true, c.ip}, "invalid_client"},
		{client{e, "test", "", false, c.ip}, "invalid_client"}, {client{e, "test", "secret-test", false, "10.10.3.1"}, "invalid_client"},
	} {
		x.who.exchange(t, "x", x.want)
	}
	pkce := "&code_challenge_method=S256&code_challenge=" + challenge
	other, spa := client{e, "other", "secret-other", false, c.ip}, client{e, "spa", "", false, "10.10.3.21"}
	for _, x := range []struct {
		who        client
		more, want string
		kv         []string
	}{
		{c, "", "unsupported_grant_type", []string{"grant_type", "refresh_token"}}, {c, "", "invalid_request", []string{"redirect_uri", ""}},
		{c, "", "invalid_request", []string{"redirect_uri", callback + "|" + callback}}, {c, "", "invalid_grant", []string{"redirect_uri", "https://test.example.local/other"}},
		{other, "", "invalid_grant", nil}, {c, pkce, "invalid_request", nil}, {c, pkce, "invalid_grant", []string{"code_verifier", verifier + "x"}},
		{c, "", "invalid_grant", []string{"code_verifier", verifier}}, {c, pkce, "", []string{"code_verifier", verifier}}, {spa, pkce, "", []string{"code_verifier", verifier}},
	} {
		from := x.who
		if x.who == other { // 别的应用拿到了授权码
			from = c
		}
		x.who.exchange(t, from.code(t, cookie, x.more), x.want, x.kv...)
	}

	code = c.code(t, cookie, "")
	e.exec(t, "UPDATE users SET status = 'disabled'")
	c.exchange(t, code, "invalid_grant")
	e.exec(t, "UPDATE users SET status = 'active'")
	code = c.code(t, cookie, "")
	e.exec(t, "UPDATE sso_sessions SET revoked_at = ?", t0)
	c.exchange(t, code, "invalid_grant")
	e.audits = nil
	clear(e.kv)
	for range 3 {
		c.exchange(t, "x", "invalid_grant")
	}
	if len(e.audits) != 1 || e.audits[0].Detail["error_code"] != "invalid_grant" || e.audits[0].Detail["result"] != "failed" || e.audits[0].ActorID != id {
		t.Errorf("反复失败一分钟内只记一条：%+v", e.audits)
	}
	e.exec(t, "UPDATE apps SET sso_protocol = 'cas' WHERE id = ?", id)
	c.exchange(t, "x", "unauthorized_client")
	e.exec(t, "UPDATE apps SET status = 'disabled' WHERE id = ?", id)
	c.exchange(t, "x", "invalid_client")
}
