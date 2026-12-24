package stub

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

const (
	ssoTestClient   = "sso-test"
	ssoTestSecret   = "sk_stub-sso-test-secret" //nolint:gosec // 接口桩的示例凭证
	ssoTestRedirect = "https://sso-test.unit.local/oidc/callback"
	ssoTestService  = "https://cas-test.unit.local/login/cas"
)

// ssoAuthorizeURL 拼 /oauth2/authorize 的地址，extra 覆盖或追加参数。
func ssoAuthorizeURL(state string, extra ...string) string {
	q := url.Values{"response_type": {"code"}, "client_id": {ssoTestClient}, "redirect_uri": {ssoTestRedirect},
		"scope": {"openid profile"}, "state": {state}, "nonce": {"n-" + state}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	return "/oauth2/authorize?" + q.Encode()
}

// ssoLocation 要求 302，返回解析好的 Location。
func ssoLocation(t *testing.T, r appResult) *url.URL {
	t.Helper()
	if r.status != http.StatusFound {
		t.Fatalf("status = %d %s, want 302", r.status, r.body)
	}
	u, err := url.Parse(r.header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// ssoReqID 要求跳到统一登录页，返回 sso_req。
func ssoReqID(t *testing.T, r appResult) string {
	t.Helper()
	u := ssoLocation(t, r)
	id := u.Query().Get("sso_req")
	if u.Path != "/login" || !strings.HasPrefix(id, "sr_") {
		t.Fatalf("location = %s", u)
	}
	return id
}

func ssoPageErr(t *testing.T, r appResult, code string) {
	t.Helper()
	u := ssoLocation(t, r)
	if u.Path != "/login" || u.Query().Get("sso_error") != code {
		t.Fatalf("location = %s, want sso_error=%s", u, code)
	}
}

func ssoPostLogin(t *testing.T, srv *httptest.Server, reqID, username, password, cookie string) appResult {
	t.Helper()
	return appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/sso/login", cookie: cookie,
		body: protocol.SSOLoginRequest{ReqID: reqID, Username: username, Password: password}})
}

// ssoLoginOK 在统一登录页登录成功，返回跳回地址和 im_sso Cookie 头。
func ssoLoginOK(t *testing.T, srv *httptest.Server, reqID, username string) (*url.URL, string) {
	t.Helper()
	return ssoLoginAs(t, srv, reqID, username, "", 28800)
}

// ssoLoginAs 带着 cookie 在统一登录页登录，要求成功且 Cookie 的有效期为 maxAge 秒。
func ssoLoginAs(t *testing.T, srv *httptest.Server, reqID, username, cookie string, maxAge int) (*url.URL, string) {
	t.Helper()
	r := ssoPostLogin(t, srv, reqID, username, samplePassword, cookie)
	resp := appWant[protocol.SSOLoginResponse](t, r, http.StatusOK)
	c := r.cookie(protocol.SSOCookieName)
	if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != maxAge {
		t.Fatalf("cookie = %+v", c)
	}
	u, err := url.Parse(resp.RedirectURL)
	if err != nil {
		t.Fatal(err)
	}
	return u, c.Name + "=" + c.Value
}

func ssoExchange(t *testing.T, srv *httptest.Server, form url.Values, basic bool) appResult {
	t.Helper()
	h := map[string]string{}
	if basic {
		h["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(ssoTestClient+":"+ssoTestSecret))
	} else {
		form.Set("client_id", ssoTestClient)
		form.Set("client_secret", ssoTestSecret)
	}
	return appDo(t, srv, appReq{method: http.MethodPost, path: "/oauth2/token", ctype: "application/x-www-form-urlencoded",
		body: []byte(form.Encode()), header: h})
}

func ssoCodeForm(code string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {ssoTestRedirect}}
}

func ssoOAuthErr(t *testing.T, r appResult, status int, code string) {
	t.Helper()
	e := decode[protocol.SSOOAuthError](t, r.body)
	if r.status != status || e.Error != code {
		t.Fatalf("got %d %s, want %d %s", r.status, r.body, status, code)
	}
}

// ssoVerify 用 JWKS 里的公钥验 RS256 签名，返回声明。
func ssoVerify(t *testing.T, srv *httptest.Server, token string) protocol.SSOIDTokenClaims {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("id_token = %q", token)
	}
	enc := base64.RawURLEncoding
	hb, _ := enc.DecodeString(parts[0])
	var h struct{ Alg, Kid, Typ string }
	_ = json.Unmarshal(hb, &h)
	jwks := appWant[protocol.SSOJWKS](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/oauth2/jwks"}), http.StatusOK)
	var key *rsa.PublicKey
	for _, k := range jwks.Keys {
		if k.Kid == h.Kid {
			n, _ := enc.DecodeString(k.N)
			e, _ := enc.DecodeString(k.E)
			key = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		}
	}
	if h.Alg != "RS256" || key == nil {
		t.Fatalf("header = %+v, jwks = %+v", h, jwks)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig, _ := enc.DecodeString(parts[2])
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		t.Fatalf("verify: %v", err)
	}
	pb, _ := enc.DecodeString(parts[1])
	return decode[protocol.SSOIDTokenClaims](t, pb)
}

func TestSSODiscoveryAndOIDC(t *testing.T) {
	_, srv, _ := appTestServer(t)
	get := func(path, cookie string) appResult {
		return appDo(t, srv, appReq{method: http.MethodGet, path: path, cookie: cookie})
	}

	d := appWant[protocol.SSODiscovery](t, get("/.well-known/openid-configuration", ""), http.StatusOK)
	if d.Issuer != srv.URL || d.TokenEndpoint != srv.URL+"/oauth2/token" || d.CodeChallengeMethodsSupported[0] != "S256" {
		t.Fatalf("discovery = %+v", d)
	}

	// 没有会话：跳统一登录页，登录后跳回带授权码。
	reqID := ssoReqID(t, get(ssoAuthorizeURL("st1"), ""))
	info := appWant[protocol.SSORequestInfo](t, get("/api/v1/sso/requests/"+reqID, ""), http.StatusOK)
	if info.Status != protocol.SSORequestLoginRequired || info.App.Name != "单点登录测试系统" || info.Protocol != protocol.SSOProtocolOIDC ||
		info.App.IconURL == "" {
		t.Fatalf("info = %+v", info)
	}
	appErr(t, ssoPostLogin(t, srv, reqID, "IT0002", "wrong", ""), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	back, cookie := ssoLoginOK(t, srv, reqID, "IT0002")
	code := back.Query().Get("code")
	if back.Scheme+"://"+back.Host+back.Path != ssoTestRedirect || back.Query().Get("state") != "st1" || code == "" {
		t.Fatalf("redirect = %s", back)
	}
	appErr(t, get("/api/v1/sso/requests/"+reqID, ""), http.StatusNotFound, protocol.CodeSSORequestNotFound)

	// 换令牌：id_token 真签名，声明齐全。
	r := ssoExchange(t, srv, ssoCodeForm(code), true)
	tok := appWant[protocol.SSOTokenResponse](t, r, http.StatusOK)
	if r.header.Get("Cache-Control") != "no-store" || tok.TokenType != "Bearer" || tok.Scope != "openid profile" {
		t.Fatalf("token = %+v %s", tok, r.header)
	}
	cl := ssoVerify(t, srv, tok.IDToken)
	atSum := sha256.Sum256([]byte(tok.AccessToken))
	if cl.Iss != srv.URL || cl.Aud != ssoTestClient || cl.Sub != "21" || cl.Nonce != "n-st1" || cl.EmployeeNo != "IT0002" ||
		cl.Name != "李娜" || cl.DeptID != 3 || len(cl.Depts) != 2 || cl.Sid == "" || cl.Exp-cl.Iat != 600 ||
		cl.AtHash != base64.RawURLEncoding.EncodeToString(atSum[:16]) {
		t.Fatalf("claims = %+v", cl)
	}
	ui := appDo(t, srv, appReq{method: http.MethodGet, path: "/oauth2/userinfo", token: tok.AccessToken})
	if v := appWant[protocol.SSOUserInfo](t, ui, http.StatusOK); v.Sub != "21" || v.Name != "李娜" || v.DeptName != "信息技术部" {
		t.Fatalf("userinfo = %+v", v)
	}
	// 授权码第二次使用：拒绝，并吊销第一次换出的令牌。
	ssoOAuthErr(t, ssoExchange(t, srv, ssoCodeForm(code), false), http.StatusBadRequest, protocol.SSOOAuthErrInvalidGrant)
	ui = appDo(t, srv, appReq{method: http.MethodGet, path: "/oauth2/userinfo", token: tok.AccessToken})
	ssoOAuthErr(t, ui, http.StatusUnauthorized, protocol.SSOOAuthErrInvalidToken)
	if !strings.Contains(ui.header.Get("WWW-Authenticate"), "invalid_token") {
		t.Fatalf("WWW-Authenticate = %q", ui.header.Get("WWW-Authenticate"))
	}

	// 有会话：直接跳回；scope 只有 openid 时 userinfo 只有 sub。
	back = ssoLocation(t, get(ssoAuthorizeURL("st2", "scope", "openid"), cookie))
	if back.Host != "sso-test.unit.local" || back.Query().Get("state") != "st2" {
		t.Fatalf("redirect = %s", back)
	}
	tok = appWant[protocol.SSOTokenResponse](t, ssoExchange(t, srv, ssoCodeForm(back.Query().Get("code")), false), http.StatusOK)
	if v := appWant[protocol.SSOUserInfo](t, appDo(t, srv, appReq{method: http.MethodPost, path: "/oauth2/userinfo",
		token: tok.AccessToken}), http.StatusOK); v.Sub != "21" || v.Name != "" {
		t.Fatalf("userinfo = %+v", v)
	}
	// prompt=login 即使有会话也要输密码。
	ssoReqID(t, get(ssoAuthorizeURL("st3", "prompt", "login"), cookie))

	// 跳回接入系统的错误。
	back = ssoLocation(t, get(ssoAuthorizeURL("st4", "prompt", "none"), ""))
	if back.Query().Get("error") != protocol.SSOOAuthErrLoginRequired || back.Query().Get("state") != "st4" {
		t.Fatalf("prompt none = %s", back)
	}
	back = ssoLocation(t, get(ssoAuthorizeURL("st5", "response_type", "token"), ""))
	if back.Query().Get("error") != protocol.SSOOAuthErrUnsupportedResponseType {
		t.Fatalf("response_type = %s", back)
	}
	back = ssoLocation(t, get(ssoAuthorizeURL("st6", "scope", "profile"), ""))
	if back.Query().Get("error") != protocol.SSOOAuthErrInvalidScope {
		t.Fatalf("scope = %s", back)
	}
	// 不能跳回接入系统的错误显示在统一登录页。
	ssoPageErr(t, get(ssoAuthorizeURL("st7", "client_id", "nobody"), ""), protocol.SSOPageErrInvalidClient)
	ssoPageErr(t, get(ssoAuthorizeURL("st8", "redirect_uri", "https://evil.example/cb"), ""), protocol.SSOPageErrInvalidRedirectURI)

	// 令牌接口的错误。
	bad := appDo(t, srv, appReq{method: http.MethodPost, path: "/oauth2/token", ctype: "application/x-www-form-urlencoded",
		body: []byte("grant_type=authorization_code&code=x&redirect_uri=x&client_id=sso-test&client_secret=wrong")})
	ssoOAuthErr(t, bad, http.StatusUnauthorized, protocol.SSOOAuthErrInvalidClient)
	ssoOAuthErr(t, ssoExchange(t, srv, url.Values{"grant_type": {"password"}}, true), http.StatusBadRequest, protocol.SSOOAuthErrUnsupportedGrantType)
	ssoOAuthErr(t, ssoExchange(t, srv, url.Values{"grant_type": {"authorization_code"}}, true), http.StatusBadRequest, protocol.SSOOAuthErrInvalidRequest)
}

func TestSSOPKCEAndLoginErrors(t *testing.T) {
	_, srv, _ := appTestServer(t)
	get := func(path, cookie string) appResult {
		return appDo(t, srv, appReq{method: http.MethodGet, path: path, cookie: cookie})
	}
	_, cookie := ssoLoginOK(t, srv, ssoReqID(t, get(ssoAuthorizeURL("p0"), "")), "IT0002")

	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	codeOf := func(state string) string {
		return ssoLocation(t, get(ssoAuthorizeURL(state, "code_challenge", challenge, "code_challenge_method", "S256"), cookie)).Query().Get("code")
	}
	ssoOAuthErr(t, ssoExchange(t, srv, ssoCodeForm(codeOf("p1")), true), http.StatusBadRequest, protocol.SSOOAuthErrInvalidRequest)
	form := ssoCodeForm(codeOf("p2"))
	form.Set("code_verifier", strings.Repeat("w", 50))
	ssoOAuthErr(t, ssoExchange(t, srv, form, true), http.StatusBadRequest, protocol.SSOOAuthErrInvalidGrant)
	form = ssoCodeForm(codeOf("p3"))
	form.Set("code_verifier", verifier)
	appWant[protocol.SSOTokenResponse](t, ssoExchange(t, srv, form, true), http.StatusOK)
	back := ssoLocation(t, get(ssoAuthorizeURL("p4", "code_challenge", challenge, "code_challenge_method", "plain"), cookie))
	if back.Query().Get("error") != protocol.SSOOAuthErrInvalidRequest {
		t.Fatalf("plain = %s", back)
	}

	// 统一登录页的各种拒绝。
	reqID := ssoReqID(t, get(ssoAuthorizeURL("e1"), ""))
	e := appErr(t, ssoPostLogin(t, srv, reqID, "BW0051", samplePassword, ""), http.StatusForbidden, protocol.CodeSSOAccessDenied)
	if e.Details["app_name"] != "单点登录测试系统" {
		t.Fatalf("details = %+v", e.Details)
	}
	appErr(t, ssoPostLogin(t, srv, reqID, "IT0031", samplePassword, ""), http.StatusForbidden, protocol.CodePasswordChangeRequired)
	appErr(t, ssoPostLogin(t, srv, reqID, "IT0035", samplePassword, ""), http.StatusForbidden, protocol.CodeAuthAccountDisabled)
	appErr(t, ssoPostLogin(t, srv, reqID, "IT0041", samplePassword, ""), http.StatusForbidden, protocol.CodeAuthRegistrationPending)
	appErr(t, ssoPostLogin(t, srv, reqID, "", "", ""), http.StatusBadRequest, protocol.CodeInvalidRequest)
	appErr(t, ssoPostLogin(t, srv, "sr_nope", "IT0002", samplePassword, ""), http.StatusNotFound, protocol.CodeSSORequestNotFound)
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/sso/login", ctype: "text/plain",
		body: mustJSON(protocol.SSOLoginRequest{ReqID: reqID, Username: "IT0002", Password: samplePassword})}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)

	// 会话的账号不在可登录范围：统一登录页显示无权访问；prompt=none 返回 access_denied。
	admin := appLogin(t, srv, "IT0021")
	scope := protocol.OpenVisibleScope{DeptIDs: []int64{32}}
	appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodPatch, path: "/api/v1/admin/apps/5", token: admin,
		body: protocol.OpenAppUpdateRequest{VisibleScope: &scope}}), http.StatusOK)
	reqID = ssoReqID(t, get(ssoAuthorizeURL("d1"), cookie))
	info := appWant[protocol.SSORequestInfo](t, get("/api/v1/sso/requests/"+reqID, cookie), http.StatusOK)
	if info.Status != protocol.SSORequestAccessDenied || info.User == nil || info.User.ID != 21 {
		t.Fatalf("info = %+v", info)
	}
	again := ssoReqID(t, get(ssoAuthorizeURL("d3", "prompt", "login"), cookie)) // 要求重新登录的可以换账号
	if info := appWant[protocol.SSORequestInfo](t, get("/api/v1/sso/requests/"+again, cookie), http.StatusOK); info.Status != protocol.SSORequestLoginRequired || info.User != nil {
		t.Fatalf("prompt login = %+v", info)
	}
	back = ssoLocation(t, get(ssoAuthorizeURL("d2", "prompt", "none"), cookie))
	if back.Query().Get("error") != protocol.SSOOAuthErrAccessDenied {
		t.Fatalf("prompt none = %s", back)
	}
	// 换成范围内的账号登录：原会话按单点退出结束，新会话可用。
	_, cookie2 := ssoLoginAs(t, srv, reqID, "IT0012", cookie, 28800)
	if cookie2 == cookie {
		t.Fatal("cookie not replaced")
	}
	cas := "/cas/login?service=" + url.QueryEscape(ssoTestService)
	ssoReqID(t, get(cas, cookie))
	if ssoLocation(t, get(cas, cookie2)).Query().Get("ticket") == "" {
		t.Fatal("no ticket")
	}
	back = ssoLocation(t, get(ssoAuthorizeURL("d4"), cookie2))
	if back.Query().Get("code") == "" {
		t.Fatalf("redirect = %s", back)
	}
	logins := appWant[protocol.SSOLoginsResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/sso/logins",
		token: admin}), http.StatusOK)
	events := map[string]int{}
	for _, l := range logins.Items {
		events[l.Event]++
	}
	if events[protocol.SSOEventLogout] != 1 || events[protocol.SSOEventLogoutNotify] != 2 { // 李娜的退出通知发给单点登录测试系统，加示例里的 1 条
		t.Fatalf("events = %+v", events)
	}
	// 应用停用后不能再单点登录。
	appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps/5/disable", token: admin}), http.StatusOK)
	ssoPageErr(t, get(ssoAuthorizeURL("d5"), cookie2), protocol.SSOPageErrAppUnavailable)
}

// 接口桩和 sso.md 一致的细节：跨源、参数检查、原样保留回跳地址，会话、应用、登记变了以后不再放行。
func TestSSODetails(t *testing.T) {
	_, srv, _ := appTestServer(t)
	admin := appLogin(t, srv, "IT0021")
	get := func(path, cookie string) appResult {
		return appDo(t, srv, appReq{method: http.MethodGet, path: path, cookie: cookie})
	}
	patch := func(id string, body protocol.OpenAppUpdateRequest) {
		t.Helper()
		appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodPatch, path: "/api/v1/admin/apps/" + id, token: admin, body: body}), http.StatusOK)
	}
	_, cookie := ssoLoginOK(t, srv, ssoReqID(t, get(ssoAuthorizeURL("s0"), "")), "IT0002")

	for _, tc := range []struct{ key, value, code string }{
		{"code_challenge", "abc", protocol.SSOOAuthErrInvalidRequest},
		{"state", strings.Repeat("s", 2049), protocol.SSOOAuthErrInvalidRequest},
		{"scope", "openid " + strings.Repeat("s", 4096), protocol.SSOOAuthErrInvalidRequest},
		{"request", "eyJ", protocol.SSOOAuthErrRequestNotSupported},
		{"request_uri", "https://x.unit.local/r", protocol.SSOOAuthErrRequestURINotSupported},
	} {
		q := ssoLocation(t, get(ssoAuthorizeURL("s1", "code_challenge_method", "S256", "code_challenge", strings.Repeat("c", 43), tc.key, tc.value), cookie)).Query()
		if q.Get("error") != tc.code || q.Get("state") == "" {
			t.Errorf("%s 不对时 = %v", tc.key, q)
		}
	}

	form := ssoCodeForm(ssoLocation(t, get(ssoAuthorizeURL("s2"), cookie)).Query().Get("code"))
	form.Set("code_verifier", strings.Repeat("v", 50))
	ssoOAuthErr(t, ssoExchange(t, srv, form, true), http.StatusBadRequest, protocol.SSOOAuthErrInvalidGrant)
	bad := appDo(t, srv, appReq{method: http.MethodPost, path: "/oauth2/token", ctype: "application/x-www-form-urlencoded",
		header: map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(ssoTestClient+":no"))}})
	if ssoOAuthErr(t, bad, http.StatusUnauthorized, protocol.SSOOAuthErrInvalidClient); bad.header.Get("WWW-Authenticate") != `Basic realm="oauth2"` {
		t.Errorf("凭证不对 = %v", bad.header)
	}

	// 会话结束以后，之前签发的授权码不能再换令牌
	tok := appWant[protocol.SSOTokenResponse](t, ssoExchange(t, srv, ssoCodeForm(ssoLocation(t, get(ssoAuthorizeURL("s3"), cookie)).Query().Get("code")), true), http.StatusOK)
	form = ssoCodeForm(ssoLocation(t, get(ssoAuthorizeURL("s4"), cookie)).Query().Get("code"))
	get("/cas/logout", cookie)
	ssoOAuthErr(t, ssoExchange(t, srv, form, true), http.StatusBadRequest, protocol.SSOOAuthErrInvalidGrant)

	// 暂存以后回跳地址被去掉：登录请求作废；新地址原有的查询参数原样保留
	reqID, casID := ssoReqID(t, get(ssoAuthorizeURL("s5"), "")), ssoReqID(t, get("/cas/login?service="+url.QueryEscape(ssoTestService+"?a=1"), ""))
	appWant[protocol.SSORequestInfo](t, get("/api/v1/sso/requests/"+casID, ""), http.StatusOK)
	const to = "https://spa.unit.local/cb?a=1&A=%2f"
	public := true
	patch("5", protocol.OpenAppUpdateRequest{RedirectURIs: &[]string{to}, OIDCPublicClient: &public})
	patch("6", protocol.OpenAppUpdateRequest{RedirectURIs: &[]string{"https://cas-test.unit.local/new"}})
	for _, id := range []string{reqID, casID} {
		appErr(t, get("/api/v1/sso/requests/"+id, ""), http.StatusNotFound, protocol.CodeSSORequestNotFound)
		appErr(t, ssoPostLogin(t, srv, id, "IT0002", samplePassword, ""), http.StatusNotFound, protocol.CodeSSORequestNotFound)
	}
	reqID = ssoReqID(t, get(ssoAuthorizeURL("s6", "redirect_uri", to, "code_challenge_method", "S256", "code_challenge", strings.Repeat("c", 43), "login_hint", strings.Repeat("9", 33)), ""))
	if info := appWant[protocol.SSORequestInfo](t, get("/api/v1/sso/requests/"+reqID, ""), http.StatusOK); info.LoginHint != "" {
		t.Errorf("预填的工号 = %q", info.LoginHint)
	}
	if back, _ := ssoLoginOK(t, srv, reqID, "IT0002"); !strings.HasPrefix(back.String(), to+"&code=") {
		t.Errorf("跳回 %s", back)
	}

	// 跨源：只给登记的来源
	for origin, want := range map[string]string{"https://spa.unit.local": "https://spa.unit.local", "https://sso-test.unit.local": ""} {
		for _, method := range []string{http.MethodOptions, http.MethodGet} {
			r := appDo(t, srv, appReq{method: method, path: "/oauth2/userinfo", header: map[string]string{"Origin": origin, "Authorization": "Bearer " + tok.AccessToken}})
			if r.header.Get("Access-Control-Allow-Origin") != want || (r.header.Get("Access-Control-Allow-Headers") != "") != (want != "" && method == http.MethodOptions) {
				t.Errorf("%s 来源 %s = %d %v", method, origin, r.status, r.header)
			}
		}
	}

	// 应用停用以后，之前的访问令牌取不到用户信息
	info := appReq{method: http.MethodGet, path: "/oauth2/userinfo", token: tok.AccessToken}
	appWant[protocol.SSOUserInfo](t, appDo(t, srv, info), http.StatusOK)
	appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps/5/disable", token: admin}), http.StatusOK)
	ssoOAuthErr(t, appDo(t, srv, info), http.StatusUnauthorized, protocol.SSOOAuthErrInvalidToken)
}

func TestSSOCAS(t *testing.T) {
	srvStub, srv, _ := appTestServer(t)
	get := func(path, cookie string) appResult {
		return appDo(t, srv, appReq{method: http.MethodGet, path: path, cookie: cookie})
	}
	service := ssoTestService + "?next=%2Fhome"
	login := "/cas/login?service=" + url.QueryEscape(service)
	validate := func(p, svc, ticket string, extra string) string {
		r := get(p+"?service="+url.QueryEscape(svc)+"&ticket="+url.QueryEscape(ticket)+extra, "")
		if r.status != http.StatusOK || !strings.HasPrefix(r.header.Get("Content-Type"), "application/xml") {
			t.Fatalf("validate = %d %s", r.status, r.header)
		}
		return string(r.body)
	}

	reqID := ssoReqID(t, get(login, ""))
	back, cookie := ssoLoginOK(t, srv, reqID, "IT0012")
	ticket := back.Query().Get("ticket")
	if !strings.HasPrefix(ticket, "ST-") || back.Query().Get("next") != "/home" {
		t.Fatalf("redirect = %s", back)
	}
	body := validate("/cas/serviceValidate", service, ticket, "")
	if !strings.Contains(body, "<cas:user>IT0012</cas:user>") || strings.Contains(body, "cas:attributes") {
		t.Fatalf("validate = %s", body)
	}
	if body = validate("/cas/serviceValidate", service, ticket, ""); !strings.Contains(body, `code="INVALID_TICKET"`) {
		t.Fatalf("reuse = %s", body)
	}

	// 有会话：直接签发票据；p3 带属性。
	ticket = ssoLocation(t, get(login, cookie)).Query().Get("ticket")
	body = validate("/cas/p3/serviceValidate", service, ticket, "")
	if !strings.Contains(body, "<cas:employee_no>IT0012</cas:employee_no>") || !strings.Contains(body, "<cas:isFromNewLogin>false</cas:isFromNewLogin>") ||
		!strings.Contains(body, "<cas:dept_name>运维组</cas:dept_name>") {
		t.Fatalf("p3 = %s", body)
	}
	ticket = ssoLocation(t, get(login, cookie)).Query().Get("ticket")
	if body = validate("/cas/serviceValidate", service, ticket, "&renew=true"); !strings.Contains(body, `code="INVALID_TICKET"`) {
		t.Fatalf("renew = %s", body)
	}
	ticket = ssoLocation(t, get(login, cookie)).Query().Get("ticket")
	if body = validate("/cas/serviceValidate", ssoTestService, ticket, ""); !strings.Contains(body, `code="INVALID_SERVICE"`) {
		t.Fatalf("service mismatch = %s", body)
	}
	if body = validate("/cas/serviceValidate", "", "", ""); !strings.Contains(body, `code="INVALID_REQUEST"`) {
		t.Fatalf("missing = %s", body)
	}

	// gateway、未登记的地址。
	if u := ssoLocation(t, get(login+"&gateway=true", "")); u.String() != service {
		t.Fatalf("gateway = %s", u)
	}
	ssoPageErr(t, get("/cas/login?service="+url.QueryEscape("https://evil.example/cas"), ""), protocol.SSOPageErrInvalidRedirectURI)
	ssoPageErr(t, get("/cas/login?service="+url.QueryEscape(ssoTestRedirect), ""), protocol.SSOPageErrAppUnavailable)
	ssoPageErr(t, get("/cas/login?service="+url.QueryEscape(ssoTestService+"?"+strings.Repeat("a", 4096)), cookie), protocol.SSOPageErrInvalidRedirectURI)
	srvStub.mu.Lock()
	first := appSt(srvStub).apps[5] // OIDC 应用也登记了同一个地址，仍用能用 CAS 登录的
	first.info.RedirectURIs = append(first.info.RedirectURIs, ssoTestService)
	srvStub.mu.Unlock()
	ticket = ssoLocation(t, get(login, cookie)).Query().Get("ticket")
	if !regexp.MustCompile("^ST-[A-Za-z0-9-]{43}$").MatchString(ticket) {
		t.Fatalf("ticket = %s", ticket)
	}
	if body = validate("/cas/p3/serviceValidate", service, ticket, "&format=yaml"); !strings.Contains(body, `code="INVALID_REQUEST"`) {
		t.Fatalf("format = %s", body)
	}
	if r := get("/cas/p3/serviceValidate?format=JSON&service="+url.QueryEscape(service)+"&ticket="+ticket, ""); !strings.HasPrefix(string(r.body), `{"serviceResponse":{"authenticationSuccess":{"attributes":{"authenticationDate":`) {
		t.Fatalf("json = %s", r.body)
	}
	ticket = ssoLocation(t, get(login, cookie)).Query().Get("ticket")

	// 退出：结束会话，跳到登记过的地址；会话失效后要重新登录。
	r := get("/cas/logout?service="+url.QueryEscape(ssoTestService), cookie)
	if u := ssoLocation(t, r); u.String() != ssoTestService {
		t.Fatalf("logout = %s", u)
	}
	if c := r.cookie(protocol.SSOCookieName); c == nil || c.MaxAge >= 0 {
		t.Fatalf("logout cookie = %+v", c)
	}
	if body = validate("/cas/serviceValidate", service, ticket, ""); !strings.Contains(body, `code="INVALID_TICKET"`) {
		t.Fatalf("会话结束后的票据 = %s", body)
	}
	srvStub.mu.Lock()
	logs := appSt(srvStub).sso.logins
	i := slices.IndexFunc(logs, func(r protocol.SSOLoginRecord) bool { return r.Event == protocol.SSOEventLogout })
	if i < 0 || logs[i].App == nil || logs[i].App.ID != 6 || logs[i].Protocol != protocol.SSOProtocolCAS {
		t.Errorf("退出记录 = %+v", logs)
	}
	srvStub.mu.Unlock()
	ssoReqID(t, get(login, cookie))
	if u := ssoLocation(t, get("/cas/logout?service="+url.QueryEscape("https://evil.example/"), "")); u.Path != "/login" {
		t.Fatalf("logout = %s", u)
	}
}

func TestSSOAdmin(t *testing.T) {
	_, srv, clk := appTestServer(t)
	admin, lina := appLogin(t, srv, "IT0021"), appLogin(t, srv, "IT0002")
	get := func(path, token string) appResult {
		return appDo(t, srv, appReq{method: http.MethodGet, path: path, token: token})
	}

	appErr(t, get("/api/v1/admin/sso", lina), http.StatusForbidden, protocol.CodeForbidden)
	ov := appWant[protocol.SSOOverview](t, get("/api/v1/admin/sso", admin), http.StatusOK)
	if ov.Issuer != srv.URL || len(ov.Apps) != 2 || ov.Apps[1].ClientID != ssoTestClient || ov.Apps[0].ServiceURL != ssoTestService ||
		ov.Settings.SessionTTL != 28800 || !strings.HasPrefix(ov.Keys.Current.Kid, "k-") || ov.Keys.Previous != nil {
		t.Fatalf("overview = %+v", ov)
	}

	put := func(set protocol.SSOSettings) appResult {
		return appDo(t, srv, appReq{method: http.MethodPut, path: "/api/v1/admin/sso/settings", token: admin, body: set})
	}
	appErr(t, put(protocol.SSOSettings{SessionTTL: 3600, IdleTimeout: 1800}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	appErr(t, put(protocol.SSOSettings{SessionTTL: 14400, IdleTimeout: 600}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	for _, body := range []any{map[string]any{"session_ttl": 14400, "idle_timeout": 1800}, map[string]any{"session_ttl": 14400, "idle_timeout": 1800, "slo_enabled": nil, "workbench_login_enabled": true}} {
		appErr(t, appDo(t, srv, appReq{method: http.MethodPut, path: "/api/v1/admin/sso/settings", token: admin, body: body}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	set := appWant[protocol.SSOSettings](t, put(protocol.SSOSettings{SessionTTL: 14400, IdleTimeout: 1800, SLOEnabled: true}), http.StatusOK)
	if set.SessionTTL != 14400 || set.WorkbenchLoginEnabled {
		t.Fatalf("settings = %+v", set)
	}

	// 空闲超时：30 分钟没用过的会话失效。
	reqID := ssoReqID(t, appDo(t, srv, appReq{method: http.MethodGet, path: ssoAuthorizeURL("i1")}))
	_, cookie := ssoLoginAs(t, srv, reqID, "IT0002", "", 14400)
	clk.add(31 * time.Minute)
	ssoReqID(t, appDo(t, srv, appReq{method: http.MethodGet, path: ssoAuthorizeURL("i2"), cookie: cookie}))

	// 轮换密钥：旧密钥保留 24 小时，同一天再轮换编号加一。
	old := ov.Keys.Current.Kid
	keys := appWant[protocol.SSOKeys](t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/sso/keys/rotate", token: admin}), http.StatusOK)
	if keys.Current.Kid == old || !strings.HasSuffix(keys.Current.Kid, "-01") || keys.Previous == nil || keys.Previous.Kid != old ||
		keys.Previous.ExpiresAt == nil {
		t.Fatalf("keys = %+v", keys)
	}
	jwks := appWant[protocol.SSOJWKS](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/oauth2/jwks"}), http.StatusOK)
	if len(jwks.Keys) != 2 || jwks.Keys[0].Kid != keys.Current.Kid {
		t.Fatalf("jwks = %+v", jwks)
	}
	clk.add(25 * time.Hour)
	admin = appLogin(t, srv, "IT0021") // 访问令牌已过期
	jwks = appWant[protocol.SSOJWKS](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/oauth2/jwks"}), http.StatusOK)
	if len(jwks.Keys) != 1 {
		t.Fatalf("jwks after 25h = %+v", jwks)
	}

	// 最近登录。
	logins := appWant[protocol.SSOLoginsResponse](t, get("/api/v1/admin/sso/logins?from="+url.QueryEscape(clk.now().Add(-48*time.Hour).Format(time.RFC3339)),
		admin), http.StatusOK)
	if logins.Total != 6 || logins.Rejected != 3 || logins.Items[0].Event != protocol.SSOEventLogin || logins.Items[0].Method != protocol.SSOMethodPassword {
		t.Fatalf("logins = %+v", logins)
	}
	failed := appWant[protocol.SSOLoginsResponse](t, get("/api/v1/admin/sso/logins?result=failed&app_id=5&from="+
		url.QueryEscape(clk.now().Add(-48*time.Hour).Format(time.RFC3339)), admin), http.StatusOK)
	if failed.Total != 2 {
		t.Fatalf("failed = %+v", failed)
	}
	appErr(t, get("/api/v1/admin/sso/logins?result=x", admin), http.StatusBadRequest, protocol.CodeInvalidRequest)
	appErr(t, get("/api/v1/admin/sso/logins?from=yesterday", admin), http.StatusBadRequest, protocol.CodeInvalidRequest)
}
