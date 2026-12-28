package sso

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"im/server/internal/httpapi"
	"im/server/internal/kv"
	"im/server/internal/ratelimit"
)

const (
	callback  = "https://test.example.local/cb?tenant=a%20b"
	challenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" // RFC 7636 附录 B 的例子
)

// app 登记一个 OIDC 应用，只有信息技术部（3）的人能登录。
func (e *sessionEnv) app(t *testing.T, appID string, public bool) int64 {
	t.Helper()
	r, err := e.conn.Exec(`INSERT INTO apps (app_id, name, description, scopes, visible_scope, group_ids, ip_allowlist, redirect_uris, sso_protocol, oidc_public_client, status,
		secret_enc, secret_last4, created_by, created_at, updated_at) VALUES (?, ?, '', '["sso:login"]', '{"all":false,"dept_ids":[3],"user_ids":[]}', '[]', '["10.10.2.0/24"]',
		JSON_ARRAY(?, 'https://test.example.local/other'), 'oidc', ?, 'active', ?, '1a2b', 1, ?, ?)`, appID, "测试系统 "+appID, callback, public,
		kek(t, 7).Seal("app_secret:"+appID, []byte("secret-"+appID)), t0, t0)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	return id
}

func newOIDCEnv(t *testing.T) *sessionEnv {
	e := newSessionEnv(t)
	e.exec(t, `INSERT INTO departments (id, parent_id, name, path, source, created_at, updated_at) VALUES (1, NULL, '本单位', '/', 'manual', ?, ?), (3, 1, '信息技术部', '/', 'manual', ?, ?)`, t0, t0, t0, t0)
	e.exec(t, "INSERT INTO user_departments (user_id, dept_id, is_primary) VALUES (?, 3, TRUE), (?, 1, TRUE)", li, wang)
	return e
}

// browse 带着会话的 Cookie 打开一个地址，返回跳去的地址。
func (e *sessionEnv) browse(t *testing.T, method, path, body, cookie string) *url.URL {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.AddCookie(&http.Cookie{Name: "im_sso", Value: cookie}) //nolint:gosec // 请求里带的 Cookie，没有这些属性
	r.RemoteAddr = "10.10.3.21:40000"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	to, err := url.Parse(w.Header().Get("Location"))
	if w.Code != 302 || err != nil || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s = %d %s %v", path, w.Code, w.Body, w.Header())
	}
	return to
}

// stored 把 Redis 里的一条解析到 out，检查有效时间。
func (e *env) stored(t *testing.T, key string, ttl time.Duration, out any) {
	t.Helper()
	if err := json.Unmarshal([]byte(e.kv[key]), out); err != nil || e.ttl[key] != ttl {
		t.Fatalf("Redis 里的 %s = %q %s", key, e.kv[key], e.ttl[key])
	}
}

func TestAuthorize(t *testing.T) {
	e := newOIDCEnv(t)
	id := e.app(t, "test", false)
	mine, sess, _ := e.open(t, login{userID: li, via: viaChat})
	others, _, _ := e.open(t, login{userID: wang, via: viaChat})
	base := "/oauth2/authorize?response_type=code&client_id=test&scope=openid+email+profile&state=" + url.QueryEscape("s&=#中") + "&nonce=n1&redirect_uri=" + url.QueryEscape(callback)
	e.now = t0.Add(time.Minute)

	to := e.browse(t, "GET", base+"&code_challenge="+challenge+"&code_challenge_method=S256", "", mine)
	code := to.Query().Get("code")
	if !strings.HasPrefix(to.String(), callback+"&code=") || len(code) != 43 || to.Query().Get("state") != "s&=#中" {
		t.Fatalf("跳回 = %s", to)
	}
	var g grant
	e.stored(t, "oidc_code:"+code, 5*time.Minute, &g)
	if g.AppID != id || g.RedirectURI != callback || g.UserID != li || string(g.SessionID) != string(sess.id) || !g.AuthAt.Equal(t0) || g.Nonce != "n1" || g.Scope != "openid profile" || g.Challenge != challenge {
		t.Errorf("授权码 = %+v", g)
	}
	if got := e.find(t, mine); fmt.Sprint(got.apps) != fmt.Sprintf("[{%d []}]", id) {
		t.Errorf("登录过的系统 = %+v", got.apps)
	}
	l := e.audits[0]
	if len(e.audits) != 1 || l.Action != "sso.login" || l.ActorID != li || l.Role != "" || l.IP != "10.10.3.21" || l.Target != fmt.Sprintf("app:%d", id) || l.Summary != "单点登录 · 李想（OIDC）" ||
		l.Detail["result"] != "success" || l.Detail["method"] != "session" || l.Detail["username"] != "IT0021" {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	if a, err := e.svc.Apps.ClientApp(t.Context(), "test"); err != nil || a.LastCalledAt == nil || !a.LastCalledAt.Equal(e.now) {
		t.Errorf("最近调用时间 = %+v %v", a, err)
	}
	if raw, _ := json.Marshal(e.audits); strings.Contains(string(raw), code) || strings.Contains(string(raw), mine) || strings.Contains(e.logs.String(), code) {
		t.Error("日志里有授权码或 Cookie")
	}

	// 参数放在请求体里也一样；没有会话、要求重新登录、不在范围内时去统一登录页。
	n := len(e.audits)
	path, body, _ := strings.Cut(base, "?")
	for _, x := range []struct{ body, cookie string }{{body, ""}, {body, "x"}, {body + "&prompt=login", mine}, {body + "&max_age=59", mine}, {body + "&login_hint=IT0021", others}} {
		clear(e.kv)
		to := e.browse(t, "POST", path, x.body, x.cookie)
		if req := to.Query().Get("sso_req"); to.Path != "/login" || to.Host != "" || len(req) != 46 || !strings.HasPrefix(req, "sr_") {
			t.Fatalf("%s = %s", x.body, to)
		}
		var r request
		e.stored(t, "sso:req:"+to.Query().Get("sso_req"), 10*time.Minute, &r)
		if r.AppID != id || r.State != "s&=#中" || r.Nonce != "n1" || r.RedirectURI != callback || (r.LoginHint != "") != (x.cookie == others) {
			t.Errorf("登录请求 = %+v", r)
		}
	}
	if len(e.audits) != n+1 || e.audits[n].ActorID != wang || e.audits[n].Detail["result"] != "out_of_scope" || !strings.HasSuffix(e.audits[n].Summary, "不在可登录范围") {
		t.Errorf("被拒绝的日志 = %+v", e.audits[n:])
	}
	if to := e.browse(t, "GET", base+"&max_age=60&prompt=consent", "", mine); to.Query().Get("code") == "" {
		t.Errorf("max_age 以内 = %s", to)
	}
}

// 不登录就能存登录请求，所以一条能占多少有上限：各参数限长，< 这样的字符不放大，不像工号的 login_hint 不存。
func TestParkedSize(t *testing.T) {
	e := newOIDCEnv(t)
	e.app(t, "test", false)
	open := func(fill string) *url.URL {
		v := strings.Repeat(fill, stateMax)
		return e.browse(t, "GET", "/oauth2/authorize?"+url.Values{"response_type": {"code"}, "client_id": {"test"}, "scope": {"openid"}, "redirect_uri": {callback},
			"state": {v}, "nonce": {v}, "login_hint": {v}}.Encode(), "", "")
	}
	id := open("<").Query().Get("sso_req")
	var r request
	if e.stored(t, "sso:req:"+id, requestTTL, &r); len(r.State) != stateMax || len(r.Nonce) != stateMax || r.LoginHint != "" || len(e.kv["sso:req:"+id]) > 5000 {
		t.Errorf("存了 %d 字节：%+v", len(e.kv["sso:req:"+id]), r)
	}
	if to := open("\x01"); to.Query().Get("error") != "invalid_request" || len(e.kv) != 1 { // 控制字符写成 JSON 放大 6 倍
		t.Errorf("太大时 = %.200s，存了 %d 条", to, len(e.kv))
	}
}

// 各参数都到上限、全部写成 %XX 的授权地址照样收得到，HTTP/1.1 和 HTTP/2 都是；大得多的在读请求头时就拒绝。
func TestLongestAuthorize(t *testing.T) {
	var got int
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = httpapi.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = len(r.URL.Query()) }))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	params := []string{}
	for _, k := range authorizeParams {
		n := 100
		switch k {
		case "state", "nonce", "redirect_uri": // 登记的回调地址最长 2048 字节
			n = stateMax
		case "scope", "prompt", "login_hint", "id_token_hint":
			n = paramMax
		}
		params = append(params, k+"="+strings.Repeat("%3C", n))
	}
	longest := strings.Join(params, "&")
	h1 := srv.Client().Transport.(*http.Transport).Clone()
	h1.ForceAttemptHTTP2, h1.TLSNextProto = false, map[string]func(string, *tls.Conn) http.RoundTripper{}
	h1.TLSClientConfig.NextProtos = nil
	for proto, client := range map[string]*http.Client{"HTTP/2.0": srv.Client(), "HTTP/1.1": {Transport: h1}} {
		for query, want := range map[string]int{longest: http.StatusOK, longest + strings.Repeat("&x=1", 30<<10): http.StatusRequestHeaderFieldsTooLarge} {
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/oauth2/authorize?"+query, nil)
			req.Header.Set("User-Agent", strings.Repeat("a", 300))
			req.Header.Add("Cookie", "im_sso="+strings.Repeat("a", 43))
			got = 0
			resp, err := client.Do(req)
			if err != nil {
				if want == http.StatusOK {
					t.Errorf("%s，%d 字节 = %.200s", proto, len(query), err)
				}
				continue // 对方不等读完就断开，或者客户端先按对方给的上限不发
			}
			_ = resp.Body.Close()
			if resp.Proto != proto || resp.StatusCode != want || want == http.StatusOK && got != len(authorizeParams) {
				t.Errorf("%s，%d 字节 = %s %d，收到 %d 个参数", proto, len(query), resp.Proto, resp.StatusCode, got)
			}
		}
	}
}

// hint 是用户 id 的 id_token。
func hint(id int64) string {
	return "e30." + base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"sub":"%d"}`, id)) + ".x"
}

func TestAuthorizeErrors(t *testing.T) {
	e := newOIDCEnv(t)
	id := e.app(t, "test", false)
	e.app(t, "spa", true)
	others, _, _ := e.open(t, login{userID: wang, via: viaChat})
	mine, _, _ := e.open(t, login{userID: li, via: viaChat})
	with := func(kv ...string) string {
		q := url.Values{"response_type": {"code"}, "client_id": {"test"}, "scope": {"openid"}, "state": {"s1"}, "redirect_uri": {callback}}
		for i := 0; i < len(kv); i += 2 {
			q[kv[i]] = strings.Split(kv[i+1], "|") //nolint:gosec // 参数成对给出
		}
		return "/oauth2/authorize?" + q.Encode()
	}
	for _, x := range []struct{ path, want string }{
		{with("client_id", "nobody"), "invalid_client"}, {with("client_id", "测试"), "invalid_client"}, {"/oauth2/authorize", "invalid_client"},
		{with("redirect_uri", "https://test.example.local/cb"), "invalid_redirect_uri"}, {with("redirect_uri", callback+"&x=1"), "invalid_redirect_uri"},
		{with("redirect_uri", "https://evil.example/"), "invalid_redirect_uri"},
	} {
		if to := e.browse(t, "GET", x.path, "", mine); to.String() != "/login?sso_error="+x.want {
			t.Errorf("%s = %s", x.path, to)
		}
	}
	for _, x := range []struct{ path, cookie, want string }{
		{with("response_type", "token"), mine, "unsupported_response_type"}, {with("scope", "profile"), mine, "invalid_scope"},
		{with("nonce", "a|b"), mine, "invalid_request"}, {with("client_id", "test|spa"), mine, "invalid_request"}, {with("max_age", "-1"), mine, "invalid_request"},
		{with("nonce", strings.Repeat("n", stateMax+1)), mine, "invalid_request"}, {with("scope", "openid "+strings.Repeat("s", paramMax)), mine, "invalid_request"}, {with() + "&x=%zz", mine, "invalid_request"},
		{with("client_id", "spa"), mine, "invalid_request"}, {with("code_challenge_method", "S256"), mine, "invalid_request"},
		{with("code_challenge", challenge), mine, "invalid_request"}, {with("code_challenge", challenge, "code_challenge_method", "plain"), mine, "invalid_request"},
		{with("code_challenge", "short", "code_challenge_method", "S256"), mine, "invalid_request"},
		{with("request", "a.b.c", "scope", ""), mine, "request_not_supported"}, {with("request_uri", "https://test.example.local/r"), mine, "request_uri_not_supported"},
		{with("prompt", "none", "id_token_hint", hint(wang)), mine, "login_required"}, {with("prompt", "none", "id_token_hint", "看不懂"), mine, "login_required"},
		{with("prompt", "none", "id_token_hint", hint(li)+"|"+hint(li)), mine, "invalid_request"},
		{with("prompt", "none"), "", "login_required"}, {with("prompt", "none login"), mine, "login_required"}, {with("prompt", "none"), others, "access_denied"},
	} {
		to := e.browse(t, "GET", x.path, "", x.cookie)
		if q := to.Query(); !strings.HasPrefix(to.String(), callback+"&error=") || q.Get("error") != x.want || q.Get("state") != "s1" || q.Get("code") != "" {
			t.Errorf("%s = %s，应为 %s", x.path, to, x.want)
		}
	}
	for k := range e.kv {
		if !strings.HasPrefix(k, "sso:log:") {
			t.Errorf("不应存登录请求和授权码：%s", k)
		}
	}
	if to := e.browse(t, "GET", with("prompt", "none", "id_token_hint", hint(wang)), "", others); to.Query().Get("error") != "access_denied" {
		t.Errorf("指定的就是这个人 = %s", to)
	}
	for size, back := range map[int]bool{stateMax + 1: true, paramMax: true, paramMax + 1: false} {
		state := strings.Repeat("s", size)
		if q := e.browse(t, "GET", with("state", state), "", mine).Query(); q.Get("error") != "invalid_request" || (q.Get("state") == state) != back {
			t.Errorf("state %d 字节 = %.100s", size, q.Encode())
		}
	}
	n := len(e.audits)
	e.down = errors.New("Redis 停着")
	for _, cookie := range []string{mine, ""} {
		if to := e.browse(t, "GET", with(), "", cookie); to.Query().Get("error") != "server_error" {
			t.Errorf("Redis 停着时 = %s", to)
		}
	}
	if len(e.find(t, mine).apps) != 0 || len(e.audits) != n {
		t.Error("没签发授权码，不应记进会话和操作日志")
	}
	e.down = nil
	for _, set := range []string{"status = 'disabled'", "status = 'active', sso_protocol = 'cas'", "sso_protocol = 'oidc', scopes = '[]'"} {
		e.exec(t, "UPDATE apps SET "+set+" WHERE id = ?", id)
		if to := e.browse(t, "GET", with(), "", mine); to.String() != "/login?sso_error=app_unavailable" {
			t.Errorf("%s = %s", set, to)
		}
	}
}

// 同一个会话反复打开授权入口：每分钟最多 30 次；被拒绝的一分钟只写一条日志。
func TestSessionLimit(t *testing.T) {
	e := newOIDCEnv(t)
	e.app(t, "test", false)
	mine, _, _ := e.open(t, login{userID: li, via: viaChat})
	others, _, _ := e.open(t, login{userID: wang, via: viaChat})
	path := "/oauth2/authorize?response_type=code&client_id=test&scope=openid&prompt=none&redirect_uri=" + url.QueryEscape(callback)
	for range 5 {
		if to := e.browse(t, "GET", path, "", others); to.Query().Get("error") != "access_denied" {
			t.Fatalf("不在范围 = %s", to)
		}
	}
	if len(e.audits) != 1 {
		t.Errorf("同样被拒绝的写了 %d 条", len(e.audits))
	}
	delete(e.kv, fmt.Sprintf("sso:log:%d:out_of_scope:%d", e.appID(t, "test"), wang)) // 过了一分钟
	if e.browse(t, "GET", path, "", others); len(e.audits) != 2 {
		t.Errorf("一分钟后写了 %d 条", len(e.audits))
	}

	h, hits := NewHandler(e.svc), counter{}
	h.SetLimiter(ratelimit.New(hits, nil, nil))
	e.h = httpapi.NewRouter(h.Register)
	open := func(cookie string) int {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Add("Cookie", "im_sso="+cookie)
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		return w.Code
	}
	for i := range 31 {
		if got := open(mine); (got == 302) != (i < 30) || got != 302 && got != 429 {
			t.Fatalf("第 %d 次 = %d", i+1, got)
		}
	}
	if open(others) != 302 || open("") != 302 {
		t.Error("别的会话不受影响")
	}
	if raw := fmt.Sprint(hits); strings.Contains(raw, mine) {
		t.Error("计数的名称里不应有 Cookie 原文")
	}
}

type counter map[string]int

func (c counter) Allow(_ context.Context, name, subject string, l kv.Limit, _ time.Time) (bool, time.Duration, error) {
	c[name+" "+subject]++
	return c[name+" "+subject] <= l.Count, time.Second, nil
}

func (e *env) appID(t *testing.T, name string) (id int64) {
	t.Helper()
	if err := e.conn.QueryRow("SELECT id FROM apps WHERE app_id = ?", name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAddQuery(t *testing.T) {
	for _, x := range [][2]string{
		{"https://a.example/cb", "https://a.example/cb?ticket=T+1"}, {"https://a.example/cb?x=1%2B2&y", "https://a.example/cb?x=1%2B2&y&ticket=T+1"},
		{"https://a.example/#/home?x=1", "https://a.example/?ticket=T+1#/home?x=1"},
	} {
		if got := addQuery(x[0], "ticket", "T 1", "state", ""); got != x[1] {
			t.Errorf("%s = %s", x[0], got)
		}
	}
}
