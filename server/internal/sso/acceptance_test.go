package sso

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// 验收：两个测试系统经 HTTPS 接入，一个用 OIDC，一个用 CAS。它们只知道签发方地址、自己的凭证和标准里写的内容，不用本系统的代码和结构；
// 浏览器是带 Cookie 的 http.Client，统一登录页由测试代替前端调接口。这不能代替用真实系统验收。

// party 是一个测试系统：没有登录的人去统一认证登录，登录后记住是谁；收到退出通知时忘掉。
type party struct {
	*httptest.Server
	idp    *http.Client
	issuer string
	now    func() time.Time

	id, secret string
	pending    map[string]string // OIDC：state → code_verifier
	users      map[string]string // 本地登录：OIDC 按 sid，CAS 按票据 → 姓名或工号
	errs       []string
}

func newParty(t *testing.T, issuer string, now func() time.Time, serve func(p *party, w http.ResponseWriter, r *http.Request) error) *party {
	p := &party{issuer: issuer, now: now, pending: map[string]string{}, users: map[string]string{}}
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("local"); err == nil && r.URL.Path == "/" && p.users[c.Value] != "" {
			_, _ = io.WriteString(w, "你好，"+p.users[c.Value]) //nolint:gosec // 测试系统，姓名是测试数据
			return
		}
		if err := serve(p, w, r); err != nil {
			p.errs = append(p.errs, r.URL.Path+"："+err.Error())
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
	}))
	p.idp = p.Client() // httptest 的服务器用的是同一张证书
	t.Cleanup(p.Close)
	return p
}

// enter 记下本地登录，回到首页。
func (p *party) enter(w http.ResponseWriter, r *http.Request, key, user string) {
	p.users[key] = user
	http.SetCookie(w, &http.Cookie{Name: "local", Value: key, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusFound)
}

func (p *party) json(r *http.Request, out any) error {
	resp, err := p.idp.Do(r) //nolint:gosec // 测试系统，地址都是本机的测试服务器
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s 返回 %d", r.URL.Path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (p *party) discover(r *http.Request) (meta map[string]any, err error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, p.issuer+"/.well-known/openid-configuration", nil) //nolint:gosec // 测试系统，地址都是本机的测试服务器
	if err != nil {
		return nil, err
	}
	if err := p.json(req, &meta); err != nil || meta["issuer"] != p.issuer {
		return nil, fmt.Errorf("发现文档的 issuer 是 %v：%w", meta["issuer"], err)
	}
	return meta, nil
}

// jwt 按标准验一个令牌：RS256，公钥取自 jwks_uri，签发方是 issuer，发给自己，没有过期。
func (p *party) jwt(r *http.Request, meta map[string]any, token string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("不是 JWT")
	}
	var raw [3][]byte
	for i, s := range parts {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			return nil, err
		}
		raw[i] = b
	}
	var head struct{ Alg, Kid string }
	var claims map[string]any
	if err := json.Unmarshal(raw[0], &head); err != nil || head.Alg != "RS256" {
		return nil, fmt.Errorf("算法 %q：%w", head.Alg, err)
	}
	if err := json.Unmarshal(raw[1], &claims); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, meta["jwks_uri"].(string), nil) //nolint:gosec // 测试系统，地址都是本机的测试服务器
	if err != nil {
		return nil, err
	}
	var set struct{ Keys []struct{ Kid, N, E string } }
	if err := p.json(req, &set); err != nil {
		return nil, err
	}
	for _, k := range set.Keys {
		if k.Kid != head.Kid {
			continue
		}
		n, _ := base64.RawURLEncoding.DecodeString(k.N)
		e, _ := base64.RawURLEncoding.DecodeString(k.E)
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(&rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, crypto.SHA256, sum[:], raw[2]); err != nil {
			return nil, err
		}
		if exp, _ := claims["exp"].(float64); claims["iss"] != p.issuer || claims["aud"] != p.id || int64(exp) <= p.now().Unix() {
			return nil, fmt.Errorf("声明不对：%v", claims)
		}
		return claims, nil
	}
	return nil, fmt.Errorf("没有公钥 %s", head.Kid)
}

// serveOIDC 是用授权码加 PKCE 接入的系统。
func serveOIDC(p *party, w http.ResponseWriter, r *http.Request) error {
	meta, err := p.discover(r)
	if err != nil {
		return err
	}
	callback := p.URL + "/callback"
	switch r.URL.Path {
	case "/":
		state, verifier := rand.Text(), rand.Text()+rand.Text()
		p.pending[state] = verifier
		sum := sha256.Sum256([]byte(verifier))
		http.Redirect(w, r, meta["authorization_endpoint"].(string)+"?"+url.Values{"response_type": {"code"}, "client_id": {p.id}, "redirect_uri": {callback}, "scope": {"openid profile"}, //nolint:gosec // 测试系统，地址都是本机的测试服务器
			"state": {state}, "nonce": {"n-" + state}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}.Encode(), http.StatusFound)
	case "/callback":
		state := r.URL.Query().Get("state")
		verifier, ok := p.pending[state]
		if delete(p.pending, state); !ok {
			return fmt.Errorf("没有发起过的 state")
		}
		form := url.Values{"grant_type": {"authorization_code"}, "code": {r.URL.Query().Get("code")}, "redirect_uri": {callback}, "code_verifier": {verifier}}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, meta["token_endpoint"].(string), strings.NewReader(form.Encode())) //nolint:gosec // 测试系统，地址都是本机的测试服务器
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(url.QueryEscape(p.id), url.QueryEscape(p.secret))
		var tokens struct {
			IDToken     string `json:"id_token"`
			AccessToken string `json:"access_token"`
		}
		if err := p.json(req, &tokens); err != nil {
			return err
		}
		claims, err := p.jwt(r, meta, tokens.IDToken)
		if err != nil || claims["nonce"] != "n-"+state {
			return fmt.Errorf("id_token %v：%w", claims, err)
		}
		if req, err = http.NewRequestWithContext(r.Context(), http.MethodGet, meta["userinfo_endpoint"].(string), nil); err != nil { //nolint:gosec // 测试系统，地址都是本机的测试服务器
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
		var info map[string]any
		if err := p.json(req, &info); err != nil || info["sub"] != claims["sub"] {
			return fmt.Errorf("用户信息 %v：%w", info, err)
		}
		p.enter(w, r, claims["sid"].(string), info["name"].(string))
	case "/logout":
		claims, err := p.jwt(r, meta, r.PostFormValue("logout_token"))
		if err != nil {
			return err
		}
		events, _ := claims["events"].(map[string]any)
		if _, ok := events["http://schemas.openid.net/event/backchannel-logout"]; !ok || claims["nonce"] != nil {
			return fmt.Errorf("退出令牌 %v", claims)
		}
		delete(p.users, claims["sid"].(string))
	}
	return nil
}

// serveCAS 是用 CAS 3.0 接入的系统。
func serveCAS(p *party, w http.ResponseWriter, r *http.Request) error {
	switch ticket := r.URL.Query().Get("ticket"); {
	case r.URL.Path == "/logout":
		var v struct {
			Session string `xml:"SessionIndex"`
		}
		if err := xml.Unmarshal([]byte(r.PostFormValue("logoutRequest")), &v); err != nil { //nolint:gosec // 测试系统，内容来自被测的服务端
			return err
		}
		delete(p.users, v.Session)
	case ticket == "":
		http.Redirect(w, r, p.issuer+"/cas/login?service="+url.QueryEscape(p.URL+"/"), http.StatusFound) //nolint:gosec // 测试系统，地址都是本机的测试服务器
	default:
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, p.issuer+"/cas/p3/serviceValidate?service="+url.QueryEscape(p.URL+"/")+"&ticket="+url.QueryEscape(ticket), nil) //nolint:gosec // 测试系统，地址都是本机的测试服务器
		if err != nil {
			return err
		}
		resp, err := p.idp.Do(req) //nolint:gosec // 测试系统，地址都是本机的测试服务器
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		var v struct {
			User string `xml:"authenticationSuccess>user"`
		}
		if err := xml.NewDecoder(resp.Body).Decode(&v); err != nil || v.User == "" {
			return fmt.Errorf("票据没有通过：%w", err)
		}
		p.enter(w, r, ticket, v.User)
	}
	return nil
}

func TestSignOnAndOff(t *testing.T) {
	e := newLoginEnv(t)
	srv := httptest.NewTLSServer(e.h)
	defer srv.Close()
	e.svc.Issuer, e.svc.Notices, e.st.v.SLOEnabled = srv.URL, NoticeClient(srv.Certificate()), true
	now := func() time.Time { return e.now }
	oidc, cas := newParty(t, srv.URL, now, serveOIDC), newParty(t, srv.URL, now, serveCAS)
	oidc.id, oidc.secret = "oidc", "secret-oidc"
	e.app(t, "oidc", false)
	e.casApp(t, "cas", cas.URL+"/")
	e.exec(t, "UPDATE apps SET ip_allowlist = '[]', logout_url = IF(app_id = 'cas', ?, ?)", cas.URL+"/logout", oidc.URL+"/logout")
	e.exec(t, "UPDATE apps SET redirect_uris = JSON_ARRAY(?) WHERE app_id = 'oidc'", oidc.URL+"/callback")

	typed := 0 // 输过几次密码
	// visit 打开一个地址，到了统一登录页就输密码，返回最后看到的内容。
	visit := func(browser *http.Client, to string) string {
		t.Helper()
		for range 3 {
			resp, err := browser.Get(to)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			at := resp.Request.URL
			if at.Host != strings.TrimPrefix(srv.URL, "https://") || at.Path != "/login" {
				return string(body)
			}
			id := at.Query().Get("sso_req")
			if id == "" {
				return "统一登录页"
			}
			typed++
			if resp, err = browser.Post(srv.URL+"/api/v1/sso/login", "application/json", bytes.NewBufferString(loginBody(id, "IT0021", password))); err != nil {
				t.Fatal(err)
			}
			var v struct {
				RedirectURL string `json:"redirect_url"`
			}
			err = json.NewDecoder(resp.Body).Decode(&v)
			_ = resp.Body.Close()
			if err != nil || v.RedirectURL == "" {
				t.Fatalf("登录 = %d %v", resp.StatusCode, err)
			}
			to = v.RedirectURL
		}
		t.Fatal("反复回到登录页")
		return ""
	}
	browser := func() *http.Client {
		jar, _ := cookiejar.New(nil)
		return &http.Client{Transport: srv.Client().Transport, Jar: jar}
	}

	one, two := browser(), browser()
	if got := visit(one, oidc.URL+"/"); got != "你好，李想" || typed != 1 {
		t.Fatalf("OIDC 系统 = %q，输了 %d 次密码 %q", got, typed, oidc.errs)
	}
	if got := visit(one, cas.URL+"/"); got != "你好，IT0021" || typed != 1 {
		t.Fatalf("CAS 系统 = %q，应不用再输密码，输了 %d 次 %q", got, typed, cas.errs)
	}
	if visit(two, cas.URL+"/"); typed != 2 || len(cas.users) != 2 {
		t.Fatalf("另一个浏览器要自己登录：输了 %d 次，%v", typed, cas.users)
	}

	if got := visit(one, srv.URL+"/cas/logout"); got != "统一登录页" {
		t.Errorf("退出后 = %q", got)
	}
	list := e.notices(t)
	for _, v := range list {
		if err := e.svc.notify(t.Context(), v); err != nil {
			t.Error(err)
		}
	}
	if len(list) != 2 || len(oidc.users) != 0 || len(cas.users) != 1 || len(oidc.errs)+len(cas.errs) != 0 {
		t.Fatalf("%d 个通知；还登录着 %v %v；出错 %q", len(list), oidc.users, cas.users, slices.Concat(oidc.errs, cas.errs))
	}
	if visit(two, cas.URL+"/"); typed != 2 {
		t.Error("别的浏览器不受影响")
	}
	if got := visit(one, oidc.URL+"/"); got != "你好，李想" || typed != 3 {
		t.Errorf("退出后再打开要重新输密码：%q，输了 %d 次", got, typed)
	}
}
