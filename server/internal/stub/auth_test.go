package stub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

// newTestServer 起一个只挂接口桩的服务；opts 在服务启动前调整计时等参数。
func newTestServer(t *testing.T, opts ...func(*Server)) (*Server, *httptest.Server) {
	t.Helper()
	s := New()
	s.replyDelay = 0
	for _, o := range opts {
		o(s)
	}
	srv := httptest.NewServer(httpapi.NewRouter(s.Register))
	t.Cleanup(srv.Close)
	return s, srv
}

type result struct {
	status  int
	body    []byte
	cookies []*http.Cookie
}

// call 发一个 REST 请求；cookie 不为空时带上 Cookie 头。
func call(t *testing.T, srv *httptest.Server, method, path, token, cookie string, body any) result {
	t.Helper()
	var rd io.Reader = http.NoBody
	if body != nil {
		rd = bytes.NewReader(mustJSON(body))
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return result{status: resp.StatusCode, body: b, cookies: resp.Cookies()}
}

func (r result) cookie(name string) *http.Cookie {
	for _, c := range r.cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func decode[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return v
}

// apiErr 检查 HTTP 状态和错误码，返回 err 对象。
func apiErr(t *testing.T, r result, status int, code string) protocol.Error {
	t.Helper()
	e := decode[protocol.ErrorBody](t, r.body).Err
	if r.status != status || e.Code != code || e.Msg == "" {
		t.Fatalf("got %d %s, want %d %s", r.status, r.body, status, code)
	}
	return e
}

func loginReq(username, password, platform string) protocol.AuthLoginRequest {
	return protocol.AuthLoginRequest{Username: username, Password: password,
		Device: protocol.AuthLoginDevice{Platform: platform, Name: "TEST-PC"}}
}

func postLogin(t *testing.T, srv *httptest.Server, username, password, platform string) result {
	t.Helper()
	return call(t, srv, http.MethodPost, "/api/v1/auth/login", "", "", loginReq(username, password, platform))
}

func login(t *testing.T, srv *httptest.Server, username, platform string) protocol.AuthLoginResponse {
	t.Helper()
	r := postLogin(t, srv, username, samplePassword, platform)
	if r.status != http.StatusOK {
		t.Fatalf("login %s: %d %s", username, r.status, r.body)
	}
	return decode[protocol.AuthLoginResponse](t, r.body)
}

func TestLoginAndMe(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	if !strings.HasPrefix(l.AccessToken, "at_") || !strings.HasPrefix(l.RefreshToken, "rt_") ||
		!strings.HasPrefix(l.DeviceID, "dv_") || l.User.ID != 9 || l.AccessExpiresIn != 7200 || l.MustChangePassword {
		t.Fatalf("login = %+v", l)
	}

	r := call(t, srv, http.MethodGet, "/api/v1/auth/me", l.AccessToken, "", nil)
	me := decode[protocol.AuthMeResponse](t, r.body)
	if r.status != http.StatusOK || me.DisplayName != "王强" || len(me.Roles) != 1 || me.Roles[0].Role != protocol.AuthRoleSysadmin {
		t.Fatalf("me = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/auth/me", "", "", nil), http.StatusUnauthorized, protocol.CodeUnauthorized)
	apiErr(t, postLogin(t, srv, "IT0021", samplePassword, "mac"), http.StatusBadRequest, protocol.CodeInvalidRequest)
}

func TestWebLoginUsesCookie(t *testing.T) {
	_, srv := newTestServer(t)
	r := postLogin(t, srv, "IT0002", samplePassword, protocol.PlatformWeb)
	ck := r.cookie(refreshCookie)
	if decode[protocol.AuthLoginResponse](t, r.body).RefreshToken != "" || ck == nil || !ck.HttpOnly || !ck.Secure || ck.Path != refreshCookiePath {
		t.Fatalf("web login: body %s, cookie %+v", r.body, ck)
	}

	r = call(t, srv, http.MethodPost, "/api/v1/auth/refresh", "", refreshCookie+"="+ck.Value, nil)
	next := r.cookie(refreshCookie)
	if r.status != http.StatusOK || decode[protocol.AuthRefreshResponse](t, r.body).RefreshToken != "" || next == nil || next.Value == ck.Value {
		t.Fatalf("web refresh: %d %s, cookie %+v", r.status, r.body, next)
	}
}

func TestWrongPasswordLocks(t *testing.T) {
	_, srv := newTestServer(t)
	long := strings.Repeat("a", 33) // 过长的工号直接拒绝，不算一次失败的登录
	for range 6 {
		if f := authFields(t, postLogin(t, srv, long, "Wrong123", protocol.PlatformWindows)); f["username"] != "too_long" {
			t.Fatalf("登录 fields = %v", f)
		}
		if f := authFields(t, authRegStatus(t, srv, long, "Wrong123")); f["username"] != "too_long" {
			t.Fatalf("查申请 fields = %v", f)
		}
	}
	for _, name := range []string{"IT0021", "IT9999"} { // 工号不存在时结果完全相同
		for want := 4; want >= 1; want-- {
			e := apiErr(t, postLogin(t, srv, name, "Wrong123", protocol.PlatformWindows), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
			if e.Details["remaining_attempts"] != float64(want) {
				t.Fatalf("%s: details = %v, want remaining %d", name, e.Details, want)
			}
		}
		e := apiErr(t, postLogin(t, srv, name, "Wrong123", protocol.PlatformWindows), http.StatusForbidden, protocol.CodeAuthAccountLocked)
		if e.Details["retry_after"] != float64(900) {
			t.Fatalf("%s: details = %v", name, e.Details)
		}
	}
	// 锁定期间密码正确也不行。
	apiErr(t, postLogin(t, srv, "IT0021", samplePassword, protocol.PlatformWindows), http.StatusForbidden, protocol.CodeAuthAccountLocked)
}

func TestRegistrationNotApproved(t *testing.T) {
	_, srv := newTestServer(t)
	apiErr(t, postLogin(t, srv, "IT0041", samplePassword, protocol.PlatformWeb), http.StatusForbidden, protocol.CodeAuthRegistrationPending)
	e := apiErr(t, postLogin(t, srv, "IT0040", samplePassword, protocol.PlatformWeb), http.StatusForbidden, protocol.CodeAuthRegistrationRejected)
	if reason, _ := e.Details["reason"].(string); reason == "" {
		t.Fatalf("details = %v", e.Details)
	}
}

func TestAuthLoginDisabledAccount(t *testing.T) {
	_, srv := newTestServer(t)
	// 先校验密码：密码不对时与普通账号相同，不透露账号已停用。
	apiErr(t, postLogin(t, srv, "IT0035", "Wrong123", protocol.PlatformWindows), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	apiErr(t, postLogin(t, srv, "IT0035", samplePassword, protocol.PlatformWindows), http.StatusForbidden, protocol.CodeAuthAccountDisabled)
}

func TestRefreshRotatesAndDetectsReuse(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0012", protocol.PlatformAndroid)
	refresh := func(rt, device string) result {
		return call(t, srv, http.MethodPost, "/api/v1/auth/refresh", "", "", protocol.AuthRefreshRequest{RefreshToken: rt, DeviceID: device})
	}
	me := func(token string) int { return call(t, srv, http.MethodGet, "/api/v1/auth/me", token, "", nil).status }

	apiErr(t, refresh(l.RefreshToken, "dv_other"), http.StatusUnauthorized, protocol.CodeUnauthorized)

	r := refresh(l.RefreshToken, l.DeviceID)
	n := decode[protocol.AuthRefreshResponse](t, r.body)
	if r.status != http.StatusOK || n.RefreshToken == "" || n.RefreshToken == l.RefreshToken || n.RefreshExpiresIn != 2592000 {
		t.Fatalf("refresh = %d %s", r.status, r.body)
	}
	if me(l.AccessToken) != http.StatusUnauthorized || me(n.AccessToken) != http.StatusOK {
		t.Fatal("after refresh the old access token must fail and the new one work")
	}

	// 旧刷新令牌再次出现：整个会话被吊销，新令牌也失效。
	apiErr(t, refresh(l.RefreshToken, l.DeviceID), http.StatusUnauthorized, protocol.CodeUnauthorized)
	if me(n.AccessToken) != http.StatusUnauthorized {
		t.Fatal("session survived refresh token reuse")
	}
}

func TestChangePassword(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0031", protocol.PlatformWindows)
	if !l.MustChangePassword {
		t.Fatal("IT0031 should have to change password")
	}
	change := func(oldPw, newPw string) result {
		return call(t, srv, http.MethodPost, "/api/v1/auth/password", l.AccessToken, "",
			protocol.AuthChangePasswordRequest{OldPassword: oldPw, NewPassword: newPw})
	}

	e := apiErr(t, change("Wrong123", "Better2027"), http.StatusBadRequest, protocol.CodeAuthWrongOldPassword)
	if e.Details["remaining_attempts"] != float64(4) {
		t.Fatalf("details = %v", e.Details)
	}
	e = apiErr(t, change(samplePassword, "it0031"), http.StatusBadRequest, protocol.CodeAuthWeakPassword)
	got := decode[protocol.AuthWeakPasswordDetails](t, mustJSON(e.Details)).FailedRules
	if !slices.Equal(got, []string{"min_length", "upper_lower", "not_username"}) {
		t.Fatalf("failed_rules = %v", got)
	}
	if r := change(samplePassword, "Better2027"); r.status != http.StatusNoContent {
		t.Fatalf("change = %d %s", r.status, r.body)
	}
	r := call(t, srv, http.MethodGet, "/api/v1/auth/me", l.AccessToken, "", nil)
	if decode[protocol.AuthMeResponse](t, r.body).MustChangePassword {
		t.Fatal("must_change_password not cleared")
	}
}

func TestPasswordPolicy(t *testing.T) {
	_, srv := newTestServer(t)
	r := call(t, srv, http.MethodGet, "/api/v1/auth/password-policy", "", "", nil)
	p := decode[protocol.AuthPasswordPolicy](t, r.body)
	if p.MinLength != 8 || !slices.Equal(p.Rules, []string{"upper_lower", "digit", "not_username"}) {
		t.Fatalf("policy = %s", r.body)
	}
}
