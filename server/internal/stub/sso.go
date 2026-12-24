package stub

// 统一认证：docs/api/sso.md（OIDC、CAS、单点退出、统一登录页接口、工作台免密打开）和 docs/api/http/apps.md
// 「统一认证设置」（/api/v1/admin/sso）的接口桩。id_token 用 RSA 2048 真签名（RS256），JWKS 公布公钥；
// 单点退出通知不真的发出，按发送成功记录。

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/open"
	"im/server/internal/protocol"
)

const (
	ssoCodeTTL    = 5 * time.Minute  // 授权码、CAS 票据
	ssoRequestTTL = 10 * time.Minute // 登录请求
	ssoTokenTTL   = 10 * time.Minute // /oauth2/token 的访问令牌和 id_token
	ssoKeyKeep    = 24 * time.Hour   // 轮换后旧密钥在 JWKS 里保留多久
	ssoAlg        = "RS256"
	ssoCASNS      = "http://www.yale.edu/tp/cas"
	ssoParamMax   = 4096 // 授权请求一个参数的最大长度
	ssoStateMax   = 2048 // state、nonce 的最大长度
)

var (
	ssoTTLOptions  = []int{14400, 28800, 43200}
	ssoIdleOptions = []int{1800, 3600, 7200, 14400}
)

// ssoState 是统一认证的状态。
type ssoState struct {
	settings protocol.SSOSettings
	cur      *ssoKey
	prev     *ssoKey                // 轮换后还在保留期的旧密钥
	sessions map[string]*ssoSession // Cookie 值的 SHA-256 → 单点登录会话
	requests map[string]*ssoRequest // 登录请求 ID → 请求
	codes    map[string]*ssoCode    // OIDC 授权码
	tokens   map[string]*ssoAccess  // /oauth2/token 发的访问令牌（sat_）
	tickets  map[string]*ssoTicket  // CAS 票据（ST-）
	logins   []protocol.SSOLoginRecord
}

type ssoKey struct {
	kid       string
	key       *rsa.PrivateKey // 首个密钥在第一次用到时才生成，见 ssoSigner
	createdAt time.Time
	expiresAt time.Time // 只有旧密钥有：从 JWKS 删除的时间
}

type ssoSession struct {
	sid       string // 会话编号，id_token 的 sid
	hash      string // Cookie 值的 SHA-256
	userID    int64
	deviceID  string // 记在哪个聊天终端下；统一登录页建立的为空
	authTime  time.Time
	expiresAt time.Time
	lastUsed  time.Time
	apps      map[int64]bool // 已登录的接入系统
}

// ssoRequest 是从接入系统跳来、还没完成登录的请求。
type ssoRequest struct {
	id        string
	appID     int64
	protocol  string
	createdAt time.Time
	loginHint string
	reauth    bool // 接入系统要求重新输密码
	// OIDC
	redirectURI, state, nonce, scope, challenge string
	// CAS
	service string
}

type ssoCode struct {
	appID       int64
	redirectURI string
	userID      int64
	sid         string
	nonce       string
	scope       string
	challenge   string
	authTime    time.Time
	createdAt   time.Time
	used        bool
	tokens      []string // 用它换出的访问令牌；授权码被重复使用时吊销
}

type ssoAccess struct {
	appID  int64
	userID int64
	scope  string
	exp    time.Time
}

type ssoTicket struct {
	appID     int64
	service   string
	userID    int64
	sid       string // 签发它的会话
	newLogin  bool   // 刚输入过密码签发的
	authTime  time.Time
	createdAt time.Time
	used      bool
}

// ssoKeyCache 是首个签名密钥：整个进程只生成一次，各个接口桩实例共用，免得每次 New 都花时间生成 RSA 密钥。
var ssoKeyCache struct {
	once sync.Once
	key  *rsa.PrivateKey
}

func ssoNewKey() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

// ssoSigner 返回密钥的私钥，首个密钥在这里才生成。
func ssoSigner(k *ssoKey) *rsa.PrivateKey {
	if k.key == nil {
		ssoKeyCache.once.Do(func() { ssoKeyCache.key = ssoNewKey() })
		k.key = ssoKeyCache.key
	}
	return k.key
}

func ssoSeed(s *Server, st *appState, now time.Time) {
	created := now.Add(-30 * 24 * time.Hour)
	st.sso = ssoState{
		settings: protocol.SSOSettings{SessionTTL: 28800, IdleTimeout: 7200, SLOEnabled: true, WorkbenchLoginEnabled: true},
		cur:      &ssoKey{kid: "k-" + created.Format("20060102") + "-01", createdAt: created},
		sessions: map[string]*ssoSession{}, requests: map[string]*ssoRequest{}, codes: map[string]*ssoCode{},
		tokens: map[string]*ssoAccess{}, tickets: map[string]*ssoTicket{},
	}
	// 最近登录：今天的 4 次登录（2 次被拒绝）和 1 条失败的退出通知（与调用记录 7006 对应）。
	user := func(id int64) *protocol.UserRef { r := s.userRef(id); return &r }
	app := func(id int64) *protocol.OpenAppRef { return &protocol.OpenAppRef{ID: id, Name: st.apps[id].info.Name} }
	for _, r := range []protocol.SSOLoginRecord{
		{ID: 7101, User: user(21), Username: "IT0002", App: app(5), Protocol: protocol.SSOProtocolOIDC, Event: protocol.SSOEventLogin,
			Method: protocol.SSOMethodPassword, Result: protocol.SSOResultSuccess, IP: "10.10.3.21"},
		{ID: 7102, User: user(17), Username: "IT0012", App: app(6), Protocol: protocol.SSOProtocolCAS, Event: protocol.SSOEventLogin,
			Method: protocol.SSOMethodSession, Result: protocol.SSOResultSuccess, IP: "10.10.3.40"},
		{ID: 7103, User: user(51), Username: "BW0051", App: app(5), Protocol: protocol.SSOProtocolOIDC, Event: protocol.SSOEventLogin,
			Method: protocol.SSOMethodPassword, Result: protocol.SSOResultOutOfScope, IP: "10.10.7.12"},
		{ID: 7104, Username: "IT9999", App: app(5), Protocol: protocol.SSOProtocolOIDC, Event: protocol.SSOEventLogin,
			Method: protocol.SSOMethodPassword, Result: protocol.SSOResultWrongPassword, IP: "10.10.3.66"},
		{ID: 7105, User: user(17), Username: "IT0012", App: app(6), Protocol: protocol.SSOProtocolCAS, Event: protocol.SSOEventLogoutNotify,
			Result: protocol.SSOResultNotifyFailed},
	} {
		r.At = now.Add(-time.Duration(7106-r.ID) * 25 * time.Minute)
		st.sso.logins = append(st.sso.logins, r)
	}
}

func ssoRoutes(s *Server, pub, authed *gin.RouterGroup) {
	x := pub.Group("", s.ssoCORS)
	x.GET("/.well-known/openid-configuration", s.ssoDiscovery)
	x.GET("/oauth2/jwks", s.ssoJWKS)
	pub.GET("/oauth2/authorize", s.ssoAuthorize)
	pub.POST("/oauth2/authorize", s.ssoAuthorize)
	x.POST("/oauth2/token", s.ssoToken)
	x.GET("/oauth2/userinfo", s.ssoUserinfo)
	x.POST("/oauth2/userinfo", s.ssoUserinfo)
	for _, p := range []string{"/.well-known/openid-configuration", "/oauth2/jwks", "/oauth2/token", "/oauth2/userinfo"} {
		x.OPTIONS(p, func(*gin.Context) {}) // 预检由 ssoCORS 回
	}
	pub.GET("/cas/login", s.ssoCASLogin)
	pub.GET("/cas/serviceValidate", s.ssoCASValidate)
	pub.GET("/cas/p3/serviceValidate", s.ssoCASValidate)
	pub.GET("/cas/logout", s.ssoCASLogout)
	pub.GET("/api/v1/sso/requests/:req_id", s.ssoRequestInfo)
	pub.POST("/api/v1/sso/login", s.ssoLogin)
	pub.GET("/sso/workbench", s.ssoWorkbench)

	authed.GET("/api/v1/admin/sso", s.ssoOverview)
	authed.PUT("/api/v1/admin/sso/settings", s.ssoPutSettings)
	authed.POST("/api/v1/admin/sso/keys/rotate", s.ssoRotateKey)
	authed.GET("/api/v1/admin/sso/logins", s.ssoLogins)
}

// ---- 公共 ----

// ssoUsable 判断应用能不能按这种协议单点登录：启用、有 sso:login、协议相同。
func ssoUsable(a *appRec, proto string) bool {
	return a != nil && !a.builtin && a.info.Status == protocol.OpenAppStatusActive &&
		appHas(a, protocol.OpenScopeSSOLogin) && a.info.SSOProtocol == proto
}

// ssoCORS 只给启用中的“没有后端”的应用登记的来源返回跨源响应头。
func (s *Server) ssoCORS(c *gin.Context) {
	c.Header("Vary", "Origin")
	origin := c.GetHeader("Origin")
	if origin != "" && slices.ContainsFunc(s.appSortedApps(), func(a *appRec) bool { return open.OwnsOrigin(&a.info, origin) }) {
		c.Header("Access-Control-Allow-Origin", origin)
		if c.Request.Method == http.MethodOptions {
			c.Header("Access-Control-Allow-Methods", "GET, POST")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type")
			c.Header("Access-Control-Max-Age", "600")
		}
	}
	if c.Request.Method == http.MethodOptions {
		c.AbortWithStatus(http.StatusNoContent)
	}
}

// ssoLoginPage 跳到统一登录页，q 是查询参数（sso_req 或 sso_error）。
func ssoLoginPage(c *gin.Context, key, value string) {
	c.Redirect(http.StatusFound, "/login?"+url.Values{key: {value}}.Encode())
}

// ssoAddQuery 在登记的回跳地址（不会有片段）后面加查询参数，原有的部分原样保留，值为空的不加。
func ssoAddQuery(raw string, kv ...string) string {
	sep := "?"
	if strings.Contains(raw, "?") {
		sep = "&"
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			raw += sep + kv[i] + "=" + url.QueryEscape(kv[i+1])
			sep = "&"
		}
	}
	return raw
}

// ssoStripQuery 去掉地址的查询参数和片段（CAS 的 service 比较方法）。
func ssoStripQuery(raw string) string {
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		return raw[:i]
	}
	return raw
}

// ssoCASApp 找回跳地址白名单里有这个 service 的应用（去掉查询参数后比较）：有几个时用其中能用 CAS 登录的，都不能时返回第一个。
func (s *Server) ssoCASApp(service string) *appRec {
	base := ssoStripQuery(service)
	var first *appRec
	for _, a := range s.appSortedApps() {
		if !slices.ContainsFunc(a.info.RedirectURIs, func(u string) bool { return ssoStripQuery(u) == base }) {
			continue
		}
		if ssoUsable(a, protocol.SSOProtocolCAS) {
			return a
		}
		if first == nil {
			first = a
		}
	}
	return first
}

func ssoSetCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: protocol.SSOCookieName, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// ssoAlive 判断会话有效：没到期、没超过空闲超时、用户是启用状态。
func (s *Server) ssoAlive(sess *ssoSession, now time.Time) bool {
	u := s.users[sess.userID]
	idle := time.Duration(appSt(s).sso.settings.IdleTimeout) * time.Second
	return u != nil && !u.disabled && now.Before(sess.expiresAt) && now.Sub(sess.lastUsed) < idle
}

// ssoCurrent 返回浏览器带着的有效会话和 Cookie 值；失效的会话顺手删掉。
func (s *Server) ssoCurrent(c *gin.Context, now time.Time) (*ssoSession, string) {
	v, err := c.Cookie(protocol.SSOCookieName)
	if err != nil || v == "" {
		return nil, ""
	}
	st := appSt(s)
	sess := st.sso.sessions[appHash(v)]
	if sess == nil {
		return nil, ""
	}
	if !s.ssoAlive(sess, now) {
		delete(st.sso.sessions, sess.hash) // 自然到期不发退出通知
		return nil, ""
	}
	return sess, v
}

// ssoEstablish 为 u 建立单点登录会话并下发 Cookie：同一账号沿用（输入了密码的重新计算登录和到期时间），
// 另一个账号的先按单点退出结束。method 是 password 或 workbench。
func (s *Server) ssoEstablish(c *gin.Context, u *user, method, deviceID string, now time.Time) *ssoSession {
	st := appSt(s)
	ttl := time.Duration(st.sso.settings.SessionTTL) * time.Second
	if old, v := s.ssoCurrent(c, now); old != nil {
		if old.userID == u.id {
			if method != protocol.SSOMethodWorkbench {
				old.authTime, old.expiresAt = now, now.Add(ttl)
			}
			old.lastUsed = now
			if deviceID != "" {
				old.deviceID = deviceID
			}
			ssoSetCookie(c, v, int(old.expiresAt.Sub(now)/time.Second))
			return old
		}
		s.ssoEnd(old, nil, appRemoteIP(c), now)
	}
	v := appRandom(32)
	sess := &ssoSession{sid: "sid_" + appRandom(16), hash: appHash(v), userID: u.id, deviceID: deviceID,
		authTime: now, expiresAt: now.Add(ttl), lastUsed: now, apps: map[int64]bool{}}
	st.sso.sessions[sess.hash] = sess
	ssoSetCookie(c, v, int(ttl/time.Second))
	return sess
}

// ssoEnd 结束会话，它签发的票据一起作废：写一条 logout 记录，from 是从哪个接入系统退出的（可空）；开着单点退出时，给登记了退出地址的已登录系统各“发”一次退出通知（接口桩按成功记录）。
func (s *Server) ssoEnd(sess *ssoSession, from *appRec, ip string, now time.Time) {
	st := appSt(s)
	delete(st.sso.sessions, sess.hash)
	maps.DeleteFunc(st.sso.tickets, func(_ string, t *ssoTicket) bool { return t.sid == sess.sid })
	u := s.users[sess.userID]
	if u == nil {
		return
	}
	s.ssoRecord(u, u.username, from, protocol.SSOEventLogout, "", protocol.SSOResultSuccess, ip, now)
	if !st.sso.settings.SLOEnabled {
		return
	}
	var ids []int64
	for id := range sess.apps {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if a := st.apps[id]; a != nil && a.info.LogoutURL != "" {
			s.ssoRecord(u, u.username, a, protocol.SSOEventLogoutNotify, "", protocol.SSOResultSuccess, "", now)
		}
	}
}

// ssoRecord 写一条最近登录记录；登录和退出通知同时写调用记录（后台“调用记录”）。
func (s *Server) ssoRecord(u *user, username string, a *appRec, event, method, result, ip string, now time.Time) {
	st := appSt(s)
	r := protocol.SSOLoginRecord{ID: s.newID(), At: now, Username: username, Event: event, Method: method, Result: result, IP: ip}
	name := username
	if u != nil {
		ref := s.userRef(u.id)
		r.User, name = &ref, u.name
	}
	if a != nil {
		r.App, r.Protocol = &protocol.OpenAppRef{ID: a.info.ID, Name: a.info.Name}, a.info.SSOProtocol
	}
	st.sso.logins = append(st.sso.logins, r)
	if a == nil || (event != protocol.SSOEventLogin && event != protocol.SSOEventLogoutNotify) {
		return
	}
	call := protocol.OpenCallRecord{At: now, App: *r.App, Event: protocol.OpenCallEventSSOLogin,
		Summary: fmt.Sprintf("单点登录 · %s（%s）", name, strings.ToUpper(a.info.SSOProtocol)), Result: protocol.OpenCallResultSuccess, IP: ip}
	if event == protocol.SSOEventLogoutNotify {
		call.Event, call.Summary = protocol.OpenCallEventSLONotify, "单点退出通知 · "+name
	}
	switch result {
	case protocol.SSOResultSuccess:
	case protocol.SSOResultWrongPassword, protocol.SSOResultAccountLocked:
		call.Result, call.ErrorCode = protocol.OpenCallResultFailed, result
	default:
		call.Result, call.ErrorCode = protocol.OpenCallResultRejected, result
	}
	s.appRecordCall(call)
	at := now
	a.info.LastCalledAt = &at
}

// ssoLoginRecord 写一条 login 记录：有这个人时记 user 和他的工号，否则只记输入的工号。
func (s *Server) ssoLoginRecord(u *user, username string, a *appRec, method, result, ip string, now time.Time) {
	if u != nil {
		username = u.username
	}
	s.ssoRecord(u, username, a, protocol.SSOEventLogin, method, result, ip, now)
}

// ssoPark 暂存登录请求，返回请求 ID。
func (s *Server) ssoPark(r *ssoRequest, now time.Time) string {
	st := appSt(s)
	for id, old := range st.sso.requests {
		if now.Sub(old.createdAt) > ssoRequestTTL {
			delete(st.sso.requests, id)
		}
	}
	r.id = "sr_" + appRandom(16)
	st.sso.requests[r.id] = r
	return r.id
}

// ssoRequestByID 找没过期的登录请求；暂存以后回跳地址从应用的登记里去掉了的，也当作找不到。
func (s *Server) ssoRequestByID(id string, now time.Time) *ssoRequest {
	r := appSt(s).sso.requests[id]
	if r == nil || now.Sub(r.createdAt) > ssoRequestTTL {
		return nil
	}
	to := r.redirectURI
	if r.protocol == protocol.SSOProtocolCAS {
		to = r.service
	}
	if !open.Registered(&appSt(s).apps[r.appID].info, to) {
		return nil
	}
	return r
}

// ssoComplete 用会话完成登录请求：OIDC 签发授权码，CAS 签发票据；返回跳回接入系统的地址。
func (s *Server) ssoComplete(r *ssoRequest, sess *ssoSession, newLogin bool, now time.Time) string {
	st := appSt(s)
	sess.apps[r.appID] = true
	sess.lastUsed = now
	if r.protocol == protocol.SSOProtocolCAS {
		t := "ST-" + strings.ReplaceAll(appRandom(32), "_", "-") // 只含字母、数字和 -
		st.sso.tickets[t] = &ssoTicket{appID: r.appID, service: r.service, userID: sess.userID, sid: sess.sid, newLogin: newLogin,
			authTime: sess.authTime, createdAt: now}
		sep := "?"
		if strings.Contains(r.service, "?") {
			sep = "&"
		}
		return r.service + sep + "ticket=" + url.QueryEscape(t)
	}
	code := appRandom(32)
	st.sso.codes[code] = &ssoCode{appID: r.appID, redirectURI: r.redirectURI, userID: sess.userID, sid: sess.sid,
		nonce: r.nonce, scope: r.scope, challenge: r.challenge, authTime: sess.authTime, createdAt: now}
	return ssoAddQuery(r.redirectURI, "code", code, "state", r.state)
}

// ---- OIDC ----

func (s *Server) ssoDiscovery(c *gin.Context) {
	base := appBaseURL(c)
	reply(c, http.StatusOK, protocol.SSODiscovery{
		Issuer:                            base,
		AuthorizationEndpoint:             base + "/oauth2/authorize",
		TokenEndpoint:                     base + "/oauth2/token",
		UserinfoEndpoint:                  base + "/oauth2/userinfo",
		JWKSURI:                           base + "/oauth2/jwks",
		ResponseTypesSupported:            []string{"code"},
		ResponseModesSupported:            []string{"query"},
		GrantTypesSupported:               []string{"authorization_code"},
		SubjectTypesSupported:             []string{"public"},
		IDTokenSigningAlgValuesSupported:  []string{ssoAlg},
		ScopesSupported:                   []string{"openid", "profile"},
		ClaimsSupported:                   []string{"sub", "name", "preferred_username", "employee_no", "dept_id", "dept_name", "depts", "auth_time", "nonce", "sid"},
		TokenEndpointAuthMethodsSupported: []string{"client_secret_basic", "client_secret_post", "none"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		BackchannelLogoutSupported:        true,
		BackchannelLogoutSessionSupported: true,
	}, nil)
}

// ssoPrev 返回还在保留期的旧密钥。
func ssoPrev(st *ssoState, now time.Time) *ssoKey {
	if st.prev != nil && now.Before(st.prev.expiresAt) {
		return st.prev
	}
	return nil
}

func ssoJWK(k *ssoKey) protocol.SSOJWK {
	pub := ssoSigner(k).PublicKey
	enc := base64.RawURLEncoding
	return protocol.SSOJWK{Kty: "RSA", Use: "sig", Alg: ssoAlg, Kid: k.kid,
		N: enc.EncodeToString(pub.N.Bytes()), E: enc.EncodeToString(big.NewInt(int64(pub.E)).Bytes())}
}

func (s *Server) ssoJWKS(c *gin.Context) {
	st := &appSt(s).sso
	keys := []protocol.SSOJWK{ssoJWK(st.cur)}
	if p := ssoPrev(st, s.appNow()); p != nil {
		keys = append(keys, ssoJWK(p))
	}
	c.Header("Cache-Control", "max-age=300")
	reply(c, http.StatusOK, protocol.SSOJWKS{Keys: keys}, nil)
}

type ssoJWTHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

// ssoSignJWT 用 RS256 签 JWT。
func ssoSignJWT(k *ssoKey, claims any) string {
	enc := base64.RawURLEncoding
	input := enc.EncodeToString(mustJSON(ssoJWTHeader{Alg: ssoAlg, Kid: k.kid, Typ: "JWT"})) + "." + enc.EncodeToString(mustJSON(claims))
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, ssoSigner(k), crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return input + "." + enc.EncodeToString(sig)
}

// ssoProfile 是 userinfo 的声明；scope 不含 profile 时只有 sub。
func (s *Server) ssoProfile(u *user, scope string) protocol.SSOUserInfo {
	v := protocol.SSOUserInfo{Sub: strconv.FormatInt(u.id, 10)}
	if !slices.Contains(strings.Fields(scope), "profile") {
		return v
	}
	v.Name, v.PreferredUsername, v.EmployeeNo = u.name, u.username, u.username
	for _, m := range u.depts {
		d := protocol.SSODeptClaim{ID: m.DeptID, Name: s.deptRef(m.DeptID).Name, IsPrimary: m.Primary}
		v.Depts = append(v.Depts, d)
		if m.Primary {
			v.DeptID, v.DeptName = d.ID, d.Name
		}
	}
	return v
}

func (s *Server) ssoAuthorize(c *gin.Context) {
	_ = c.Request.ParseForm()
	form := c.Request.Form
	now := s.appNow()
	a := s.appByAppID(form.Get("client_id"))
	if a == nil {
		ssoLoginPage(c, "sso_error", protocol.SSOPageErrInvalidClient)
		return
	}
	redirect := form.Get("redirect_uri")
	if !slices.Contains(a.info.RedirectURIs, redirect) {
		ssoLoginPage(c, "sso_error", protocol.SSOPageErrInvalidRedirectURI)
		return
	}
	if !ssoUsable(a, protocol.SSOProtocolOIDC) {
		ssoLoginPage(c, "sso_error", protocol.SSOPageErrAppUnavailable)
		return
	}
	state := form.Get("state")
	back := func(code, desc string) {
		if len(state) > ssoParamMax {
			state = ""
		}
		c.Redirect(http.StatusFound, ssoAddQuery(redirect, "error", code, "error_description", desc, "state", state))
	}
	for _, k := range []string{"response_type", "client_id", "redirect_uri", "scope", "state", "nonce", "code_challenge",
		"code_challenge_method", "prompt", "max_age", "login_hint"} {
		limit := ssoParamMax
		if k == "state" || k == "nonce" {
			limit = ssoStateMax
		}
		switch {
		case len(form[k]) > 1:
			back(protocol.SSOOAuthErrInvalidRequest, "参数 "+k+" 重复")
			return
		case len(form.Get(k)) > limit:
			back(protocol.SSOOAuthErrInvalidRequest, "参数 "+k+" 太长")
			return
		}
	}
	switch {
	case form.Get("request") != "":
		back(protocol.SSOOAuthErrRequestNotSupported, "不支持 request 参数")
		return
	case form.Get("request_uri") != "":
		back(protocol.SSOOAuthErrRequestURINotSupported, "不支持 request_uri 参数")
		return
	}
	if form.Get("response_type") != "code" {
		back(protocol.SSOOAuthErrUnsupportedResponseType, "response_type 只能是 code")
		return
	}
	scopes := strings.Fields(form.Get("scope"))
	if !slices.Contains(scopes, "openid") {
		back(protocol.SSOOAuthErrInvalidScope, "scope 必须含 openid")
		return
	}
	granted := "openid"
	if slices.Contains(scopes, "profile") {
		granted += " profile"
	}
	challenge, method := form.Get("code_challenge"), form.Get("code_challenge_method")
	maxAge := -1
	if v := form.Get("max_age"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			back(protocol.SSOOAuthErrInvalidRequest, "max_age 必须是非负整数")
			return
		}
		maxAge = n
	}
	switch {
	case challenge == "" && a.info.OIDCPublicClient:
		back(protocol.SSOOAuthErrInvalidRequest, "没有后端的系统必须使用 PKCE（code_challenge）")
		return
	case challenge == "" && method != "":
		back(protocol.SSOOAuthErrInvalidRequest, "缺少 code_challenge")
		return
	case challenge != "" && method != "S256":
		back(protocol.SSOOAuthErrInvalidRequest, "code_challenge_method 只支持 S256")
		return
	case challenge != "" && len(challenge) != 43: // SHA-256 的 base64url 写法
		back(protocol.SSOOAuthErrInvalidRequest, "code_challenge 不对")
		return
	}

	req := &ssoRequest{appID: a.info.ID, protocol: protocol.SSOProtocolOIDC, createdAt: now, loginHint: form.Get("login_hint"),
		redirectURI: redirect, state: state, nonce: form.Get("nonce"), scope: granted, challenge: challenge}
	if auth.CheckGivenUsername(req.loginHint) != "" { // 太长的不预填
		req.loginHint = ""
	}
	prompt := form.Get("prompt")
	sess, _ := s.ssoCurrent(c, now)
	var u *user
	if sess != nil {
		u = s.users[sess.userID]
	}
	req.reauth = prompt == "login" || (sess != nil && maxAge >= 0 && now.Sub(sess.authTime) > time.Duration(maxAge)*time.Second)
	in := u != nil && s.appInScope(a.info.VisibleScope, u)
	ip := appRemoteIP(c)
	switch {
	case prompt == "none" && (sess == nil || req.reauth):
		back(protocol.SSOOAuthErrLoginRequired, "没有有效的单点登录会话")
	case prompt == "none" && !in:
		s.ssoLoginRecord(u, "", a, protocol.SSOMethodSession, protocol.SSOResultOutOfScope, ip, now)
		back(protocol.SSOOAuthErrAccessDenied, "不在该系统的可登录范围")
	case sess != nil && !req.reauth && in:
		s.ssoLoginRecord(u, "", a, protocol.SSOMethodSession, protocol.SSOResultSuccess, ip, now)
		c.Redirect(http.StatusFound, s.ssoComplete(req, sess, false, now))
	default:
		if sess != nil && !req.reauth {
			s.ssoLoginRecord(u, "", a, protocol.SSOMethodSession, protocol.SSOResultOutOfScope, ip, now)
		}
		ssoLoginPage(c, "sso_req", s.ssoPark(req, now))
	}
}

func ssoOAuthFail(c *gin.Context, status int, code, desc string) {
	c.JSON(status, protocol.SSOOAuthError{Error: code, ErrorDescription: desc})
}

func (s *Server) ssoToken(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	_ = c.Request.ParseForm()
	f := c.Request.PostForm
	clientID, secret, basic := c.Request.BasicAuth()
	if basic {
		// client_secret_basic 的两部分先按表单编码过（RFC 6749 2.3.1）。
		if v, err := url.QueryUnescape(clientID); err == nil {
			clientID = v
		}
		if v, err := url.QueryUnescape(secret); err == nil {
			secret = v
		}
	} else {
		clientID, secret = f.Get("client_id"), f.Get("client_secret")
	}
	st := appSt(s)
	now := s.appNow()
	a := s.appByAppID(clientID)
	badClient := func(desc string) {
		if basic {
			c.Header("WWW-Authenticate", `Basic realm="oauth2"`)
		}
		ssoOAuthFail(c, http.StatusUnauthorized, protocol.SSOOAuthErrInvalidClient, desc)
	}
	switch {
	case a == nil || a.info.Status != protocol.OpenAppStatusActive:
		badClient("client_id 不存在或应用已停用")
		return
	case !a.info.OIDCPublicClient && !appSecretOK(a, secret, now):
		badClient("client_secret 不对")
		return
	case !a.info.OIDCPublicClient && !appIPAllowed(a.info.IPAllowlist, appRemoteIP(c)):
		badClient("来源 IP 不在应用的 IP 白名单里")
		return
	case !appHas(a, protocol.OpenScopeSSOLogin) || a.info.SSOProtocol != protocol.SSOProtocolOIDC:
		ssoOAuthFail(c, http.StatusBadRequest, protocol.SSOOAuthErrUnauthorizedClient, "应用没有开通 OIDC 单点登录")
		return
	case f.Get("grant_type") != "authorization_code":
		ssoOAuthFail(c, http.StatusBadRequest, protocol.SSOOAuthErrUnsupportedGrantType, "grant_type 只能是 authorization_code")
		return
	case f.Get("code") == "" || f.Get("redirect_uri") == "":
		ssoOAuthFail(c, http.StatusBadRequest, protocol.SSOOAuthErrInvalidRequest, "缺少 code 或 redirect_uri")
		return
	}
	badGrant := func() {
		ssoOAuthFail(c, http.StatusBadRequest, protocol.SSOOAuthErrInvalidGrant, "授权码无效、已过期或已使用")
	}
	rec := st.sso.codes[f.Get("code")]
	if rec == nil {
		badGrant()
		return
	}
	if rec.used {
		// 授权码被第二次使用：吊销第一次用它换出的访问令牌。
		for _, t := range rec.tokens {
			delete(st.sso.tokens, t)
		}
		badGrant()
		return
	}
	rec.used = true
	u := s.users[rec.userID]
	alive := false // 签发授权码的会话还在
	for _, sess := range st.sso.sessions {
		alive = alive || sess.sid == rec.sid
	}
	if now.Sub(rec.createdAt) > ssoCodeTTL || rec.appID != a.info.ID || rec.redirectURI != f.Get("redirect_uri") ||
		u == nil || u.disabled || !alive {
		badGrant()
		return
	}
	verifier := f.Get("code_verifier")
	if rec.challenge == "" && verifier != "" { // 申请里的 code_challenge 可能是被人去掉的
		ssoOAuthFail(c, http.StatusBadRequest, protocol.SSOOAuthErrInvalidGrant, "PKCE 校验失败")
		return
	}
	if rec.challenge != "" {
		if verifier == "" {
			ssoOAuthFail(c, http.StatusBadRequest, protocol.SSOOAuthErrInvalidRequest, "缺少 code_verifier")
			return
		}
		sum := sha256.Sum256([]byte(verifier))
		if len(verifier) < 43 || len(verifier) > 128 || base64.RawURLEncoding.EncodeToString(sum[:]) != rec.challenge {
			ssoOAuthFail(c, http.StatusBadRequest, protocol.SSOOAuthErrInvalidGrant, "PKCE 校验失败")
			return
		}
	}

	access := "sat_" + appRandom(32)
	st.sso.tokens[access] = &ssoAccess{appID: a.info.ID, userID: u.id, scope: rec.scope, exp: now.Add(ssoTokenTTL)}
	rec.tokens = append(rec.tokens, access)
	atSum := sha256.Sum256([]byte(access))
	p := s.ssoProfile(u, rec.scope)
	claims := protocol.SSOIDTokenClaims{Iss: appBaseURL(c), Sub: p.Sub, Aud: a.info.AppID, Exp: now.Add(ssoTokenTTL).Unix(),
		Iat: now.Unix(), AuthTime: rec.authTime.Unix(), Nonce: rec.nonce, Sid: rec.sid,
		AtHash: base64.RawURLEncoding.EncodeToString(atSum[:16]), Name: p.Name, PreferredUsername: p.PreferredUsername,
		EmployeeNo: p.EmployeeNo, DeptID: p.DeptID, DeptName: p.DeptName, Depts: p.Depts}
	reply(c, http.StatusOK, protocol.SSOTokenResponse{AccessToken: access, TokenType: "Bearer",
		ExpiresIn: int(ssoTokenTTL / time.Second), IDToken: ssoSignJWT(st.sso.cur, claims), Scope: rec.scope}, nil)
}

func (s *Server) ssoUserinfo(c *gin.Context) {
	st := appSt(s)
	t := st.sso.tokens[bearer(c)]
	var u *user
	if t != nil && s.appNow().Before(t.exp) && ssoUsable(st.apps[t.appID], protocol.SSOProtocolOIDC) {
		u = s.users[t.userID]
	}
	if u == nil || u.disabled {
		c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
		ssoOAuthFail(c, http.StatusUnauthorized, protocol.SSOOAuthErrInvalidToken, "访问令牌无效或已过期")
		return
	}
	reply(c, http.StatusOK, s.ssoProfile(u, t.scope), nil)
}

// ---- CAS ----

func (s *Server) ssoCASLogin(c *gin.Context) {
	service := c.Query("service")
	if service == "" {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	a := s.ssoCASApp(service)
	if a == nil || len(service) > 4096 {
		ssoLoginPage(c, "sso_error", protocol.SSOPageErrInvalidRedirectURI)
		return
	}
	if !ssoUsable(a, protocol.SSOProtocolCAS) {
		ssoLoginPage(c, "sso_error", protocol.SSOPageErrAppUnavailable)
		return
	}
	now := s.appNow()
	renew, gateway := c.Query("renew") == "true", c.Query("gateway") == "true"
	req := &ssoRequest{appID: a.info.ID, protocol: protocol.SSOProtocolCAS, createdAt: now, service: service, reauth: renew}
	sess, _ := s.ssoCurrent(c, now)
	ip := appRemoteIP(c)
	switch {
	case sess != nil && !renew && s.appInScope(a.info.VisibleScope, s.users[sess.userID]):
		s.ssoLoginRecord(s.users[sess.userID], "", a, protocol.SSOMethodSession, protocol.SSOResultSuccess, ip, now)
		c.Redirect(http.StatusFound, s.ssoComplete(req, sess, false, now))
	case sess == nil && gateway && !renew:
		c.Redirect(http.StatusFound, service)
	default:
		if sess != nil && !renew {
			s.ssoLoginRecord(s.users[sess.userID], "", a, protocol.SSOMethodSession, protocol.SSOResultOutOfScope, ip, now)
		}
		ssoLoginPage(c, "sso_req", s.ssoPark(req, now))
	}
}

func ssoXMLText(v string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(v))
	return b.String()
}

// ssoCASJSON 判断校验接口要不要返回 JSON。
func ssoCASJSON(c *gin.Context) bool { return strings.EqualFold(c.Query("format"), "JSON") }

func ssoCASReply(c *gin.Context, body string) {
	c.Data(http.StatusOK, "application/xml; charset=utf-8",
		[]byte("<cas:serviceResponse xmlns:cas=\""+ssoCASNS+"\">\n"+body+"</cas:serviceResponse>\n"))
}

func ssoCASFail(c *gin.Context, code, msg string) {
	if ssoCASJSON(c) {
		reply(c, http.StatusOK, gin.H{"serviceResponse": gin.H{"authenticationFailure": gin.H{"code": code, "description": msg}}}, nil)
		return
	}
	ssoCASReply(c, fmt.Sprintf("  <cas:authenticationFailure code=\"%s\">%s</cas:authenticationFailure>\n", code, ssoXMLText(msg)))
}

func (s *Server) ssoCASValidate(c *gin.Context) {
	service, ticket := c.Query("service"), c.Query("ticket")
	if service == "" || ticket == "" {
		ssoCASFail(c, protocol.SSOCASErrInvalidRequest, "缺少 service 或 ticket")
		return
	}
	if v := c.Query("format"); v != "" && !strings.EqualFold(v, "XML") && !ssoCASJSON(c) {
		ssoCASFail(c, protocol.SSOCASErrInvalidRequest, "format 只能是 XML 或 JSON")
		return
	}
	st := appSt(s)
	now := s.appNow()
	t := st.sso.tickets[ticket]
	if t == nil || t.used || now.Sub(t.createdAt) > ssoCodeTTL {
		ssoCASFail(c, protocol.SSOCASErrInvalidTicket, "票据无效、已过期或已使用")
		return
	}
	t.used = true // 不论成败，票据只能校验一次
	a := st.apps[t.appID]
	u := s.users[t.userID]
	switch {
	case t.service != service:
		ssoCASFail(c, protocol.SSOCASErrInvalidService, "service 与签发票据时不同")
	case !ssoUsable(a, protocol.SSOProtocolCAS) || !appIPAllowed(a.info.IPAllowlist, appRemoteIP(c)):
		ssoCASFail(c, protocol.SSOCASErrInvalidService, "应用已停用，或来源 IP 不在白名单")
	case (c.Query("renew") == "true" && !t.newLogin) || u == nil || u.disabled:
		ssoCASFail(c, protocol.SSOCASErrInvalidTicket, "票据无效、已过期或已使用")
	default:
		var b strings.Builder
		attrs, ok := gin.H{}, gin.H{"user": u.username}
		b.WriteString("  <cas:authenticationSuccess>\n    <cas:user>" + ssoXMLText(u.username) + "</cas:user>\n")
		if strings.HasPrefix(c.FullPath(), "/cas/p3/") {
			attr := func(name string, v any) {
				attrs[name] = v
				fmt.Fprintf(&b, "      <cas:%s>%s</cas:%s>\n", name, ssoXMLText(fmt.Sprint(v)), name)
			}
			ok["attributes"] = attrs
			b.WriteString("    <cas:attributes>\n")
			attr("user_id", strconv.FormatInt(u.id, 10))
			attr("name", u.name)
			attr("employee_no", u.username)
			if d := primaryDept(u); d != 0 {
				attr("dept_id", d)
				attr("dept_name", s.deptRef(d).Name)
			}
			attr("authenticationDate", t.authTime.UTC().Format(time.RFC3339))
			attr("isFromNewLogin", t.newLogin)
			attr("longTermAuthenticationRequestTokenUsed", false)
			b.WriteString("    </cas:attributes>\n")
		}
		if ssoCASJSON(c) {
			reply(c, http.StatusOK, gin.H{"serviceResponse": gin.H{"authenticationSuccess": ok}}, nil)
			return
		}
		b.WriteString("  </cas:authenticationSuccess>\n")
		ssoCASReply(c, b.String())
	}
}

func (s *Server) ssoCASLogout(c *gin.Context) {
	st := appSt(s)
	now := s.appNow()
	service := c.Query("service")
	from := s.ssoCASApp(service)
	if v, err := c.Cookie(protocol.SSOCookieName); err == nil && v != "" {
		if sess := st.sso.sessions[appHash(v)]; sess != nil {
			if s.ssoAlive(sess, now) {
				s.ssoEnd(sess, from, appRemoteIP(c), now)
			} else {
				delete(st.sso.sessions, sess.hash)
			}
		}
	}
	ssoSetCookie(c, "", -1)
	if from != nil {
		c.Redirect(http.StatusFound, service)
		return
	}
	c.Redirect(http.StatusFound, "/login")
}

// ---- 统一登录页 ----

func ssoNotFound() *apiError {
	return fail(http.StatusNotFound, protocol.CodeSSORequestNotFound, "登录请求已过期，请回到原系统重新登录。", nil)
}

func (s *Server) ssoRequestInfo(c *gin.Context) {
	now := s.appNow()
	r := s.ssoRequestByID(c.Param("req_id"), now)
	if r == nil {
		reply(c, 0, nil, ssoNotFound())
		return
	}
	a := appSt(s).apps[r.appID]
	info := protocol.SSORequestInfo{Status: protocol.SSORequestLoginRequired, Protocol: r.protocol, LoginHint: r.loginHint,
		App: protocol.SSOAppBrief{ID: a.info.ID, Name: a.info.Name, IconURL: appIconURL(a)}}
	if sess, _ := s.ssoCurrent(c, now); sess != nil && !r.reauth && !s.appInScope(a.info.VisibleScope, s.users[sess.userID]) {
		ref := s.userRef(sess.userID)
		info.Status, info.User = protocol.SSORequestAccessDenied, &ref
	}
	reply(c, http.StatusOK, info, nil)
}

func (s *Server) ssoLogin(c *gin.Context) {
	// 只接受 JSON：跨站页面无法不经预检发出，防止跨站伪造登录。
	if c.ContentType() != "application/json" {
		reply(c, 0, nil, badField("content_type", "must_be_json"))
		return
	}
	var req protocol.SSOLoginRequest
	if !bindJSON(c, &req) {
		return
	}
	fields := map[string]any{}
	for name, v := range map[string]string{"req_id": req.ReqID, "username": req.Username, "password": req.Password} {
		if v == "" {
			fields[name] = "required"
		}
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	now := s.appNow()
	r := s.ssoRequestByID(req.ReqID, now)
	if r == nil {
		reply(c, 0, nil, ssoNotFound())
		return
	}
	a := appSt(s).apps[r.appID]
	u := s.byName[req.Username]
	ip := appRemoteIP(c)
	if !ssoUsable(a, r.protocol) {
		s.ssoLoginRecord(u, req.Username, a, protocol.SSOMethodPassword, protocol.SSOResultAppUnavailable, ip, now)
		reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeSSOAppUnavailable, "该系统已停用单点登录，请联系信息技术部门。", nil))
		return
	}
	// 密码校验、失败计数和锁定与聊天登录共用。
	if e := s.checkPassword(req.Username, req.Password, s.now(), http.StatusUnauthorized, protocol.CodeAuthWrongPassword, "密码错误"); e != nil {
		result := protocol.SSOResultWrongPassword
		if e.Code == protocol.CodeAuthAccountLocked {
			result = protocol.SSOResultAccountLocked
		}
		s.ssoLoginRecord(u, req.Username, a, protocol.SSOMethodPassword, result, ip, now)
		reply(c, 0, nil, e)
		return
	}
	if reg, ok := s.regs[req.Username]; ok {
		if reg.status == protocol.AuthRegStatusPending {
			reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeAuthRegistrationPending,
				fmt.Sprintf("工号 %s 的注册申请还在审核中，审核通过后才能登录。", req.Username), nil))
			return
		}
		reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeAuthRegistrationRejected,
			fmt.Sprintf("工号 %s 的注册申请被退回：%s", req.Username, reg.reason), details(protocol.AuthRejectedDetails{Reason: reg.reason})))
		return
	}
	switch {
	case u.disabled:
		s.ssoLoginRecord(u, "", a, protocol.SSOMethodPassword, protocol.SSOResultAccountDisabled, ip, now)
		reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeAuthAccountDisabled, "账号已停用，如有疑问请联系管理员", nil))
	case u.mustChange:
		reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodePasswordChangeRequired, "请先登录聊天工作台修改密码", nil))
	case !s.appInScope(a.info.VisibleScope, u):
		s.ssoLoginRecord(u, "", a, protocol.SSOMethodPassword, protocol.SSOResultOutOfScope, ip, now)
		reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeSSOAccessDenied,
			fmt.Sprintf("你（%s）不在%s的可登录范围内，请联系信息技术部门开通。", u.name, a.info.Name),
			details(protocol.SSOAccessDeniedDetails{AppName: a.info.Name})))
	default:
		sess := s.ssoEstablish(c, u, protocol.SSOMethodPassword, "", now)
		to := s.ssoComplete(r, sess, true, now)
		delete(appSt(s).sso.requests, r.id)
		s.ssoLoginRecord(u, "", a, protocol.SSOMethodPassword, protocol.SSOResultSuccess, ip, now)
		reply(c, http.StatusOK, protocol.SSOLoginResponse{RedirectURL: to}, nil)
	}
}

// ---- 工作台免密打开 ----

func (s *Server) ssoWorkbench(c *gin.Context) {
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Cache-Control", "no-store")
	st := appSt(s)
	now := s.appNow()
	appID, _ := strconv.ParseInt(c.Query("app_id"), 10, 64)
	a := st.apps[appID]
	if a == nil || a.builtin || a.info.Status != protocol.OpenAppStatusActive || !appHas(a, protocol.OpenScopeSSOLogin) ||
		a.info.HomeURL == "" {
		ssoLoginPage(c, "sso_error", protocol.SSOPageErrAppUnavailable)
		return
	}
	home := a.info.HomeURL
	h := appHash(c.Query("code"))
	wc := st.wb.codes[h]
	delete(st.wb.codes, h) // 取用即删除，不符时也作废
	if !st.sso.settings.WorkbenchLoginEnabled || wc == nil || now.Sub(wc.issuedAt) > workbenchCodeTTL ||
		wc.appID != appID || wc.ip != appRemoteIP(c) {
		c.Redirect(http.StatusFound, home)
		return
	}
	ip := appRemoteIP(c)
	u := s.users[wc.userID]
	switch {
	case u == nil || u.disabled:
		s.ssoLoginRecord(u, "", a, protocol.SSOMethodWorkbench, protocol.SSOResultAccountDisabled, ip, now)
	case !s.appInScope(a.info.VisibleScope, u):
		s.ssoLoginRecord(u, "", a, protocol.SSOMethodWorkbench, protocol.SSOResultOutOfScope, ip, now)
	default:
		s.ssoEstablish(c, u, protocol.SSOMethodWorkbench, wc.deviceID, now)
		s.ssoLoginRecord(u, "", a, protocol.SSOMethodWorkbench, protocol.SSOResultSuccess, ip, now)
	}
	c.Redirect(http.StatusFound, home)
}

// ---- 系统管理员：统一认证设置 ----

func ssoKeyInfo(k *ssoKey) protocol.SSOKeyInfo {
	v := protocol.SSOKeyInfo{Kid: k.kid, Alg: ssoAlg, CreatedAt: k.createdAt}
	if !k.expiresAt.IsZero() {
		exp := k.expiresAt
		v.ExpiresAt = &exp
	}
	return v
}

func (s *Server) ssoKeysView(now time.Time) protocol.SSOKeys {
	st := &appSt(s).sso
	v := protocol.SSOKeys{Current: ssoKeyInfo(st.cur)}
	if p := ssoPrev(st, now); p != nil {
		info := ssoKeyInfo(p)
		v.Previous = &info
	}
	return v
}

// ssoSameDay 判断 t 与 now 是否同一天（服务器所在时区）。
func ssoSameDay(t, now time.Time) bool {
	y1, m1, d1 := t.In(time.Local).Date()
	y2, m2, d2 := now.In(time.Local).Date()
	return y1 == y2 && m1 == m2 && d1 == d2
}

func (s *Server) ssoOverview(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	st := appSt(s)
	now := s.appNow()
	base := appBaseURL(c)
	v := protocol.SSOOverview{Issuer: base, DiscoveryURL: base + "/.well-known/openid-configuration", CASURL: base + "/cas",
		Settings: st.sso.settings, Keys: s.ssoKeysView(now), Apps: []protocol.SSOConnectedApp{}}
	today := map[int64]int{}
	for _, r := range st.sso.logins {
		if r.Event != protocol.SSOEventLogin || !ssoSameDay(r.At, now) {
			continue
		}
		v.Today.Logins++
		if r.Result != protocol.SSOResultSuccess {
			v.Today.Rejected++
		}
		if r.App != nil {
			today[r.App.ID]++
		}
	}
	for _, a := range slices.Backward(s.appSortedApps()) {
		if !appHas(a, protocol.OpenScopeSSOLogin) {
			continue
		}
		ca := protocol.SSOConnectedApp{App: protocol.OpenAppRef{ID: a.info.ID, Name: a.info.Name}, IconURL: appIconURL(a),
			Protocol: a.info.SSOProtocol, VisibleScope: s.appScopeView(a.info.VisibleScope), TodayLogins: today[a.info.ID],
			Status: a.info.Status}
		if a.info.SSOProtocol == protocol.SSOProtocolCAS {
			if len(a.info.RedirectURIs) > 0 {
				ca.ServiceURL = a.info.RedirectURIs[0]
			}
		} else {
			ca.ClientID = a.info.AppID
		}
		v.Apps = append(v.Apps, ca)
	}
	reply(c, http.StatusOK, v, nil)
}

func (s *Server) ssoPutSettings(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	var got struct {
		protocol.SSOSettings
		SLO       *bool `json:"slo_enabled"` // 外层的同名字段优先
		Workbench *bool `json:"workbench_login_enabled"`
	}
	if !bindJSON(c, &got) {
		return
	}
	req, fields := got.SSOSettings, map[string]any{}
	for name, v := range map[string]*bool{"slo_enabled": got.SLO, "workbench_login_enabled": got.Workbench} {
		if v == nil {
			fields[name] = "required"
		}
	}
	if !slices.Contains(ssoTTLOptions, req.SessionTTL) {
		fields["session_ttl"] = "invalid"
	}
	switch {
	case !slices.Contains(ssoIdleOptions, req.IdleTimeout):
		fields["idle_timeout"] = "invalid"
	case req.IdleTimeout > req.SessionTTL:
		fields["idle_timeout"] = "greater_than_session_ttl"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	req.SLOEnabled, req.WorkbenchLoginEnabled = *got.SLO, *got.Workbench
	st := appSt(s)
	st.sso.settings = req
	if !req.WorkbenchLoginEnabled {
		// 已签发未使用的登录码也不能再用。
		st.wb.codes = map[string]*workbenchCode{}
	}
	reply(c, http.StatusOK, req, nil)
}

// ssoNextKid 是新密钥的编号：k-<创建日期>-<当天的序号>。
func ssoNextKid(st *ssoState, now time.Time) string {
	prefix := "k-" + now.Format("20060102") + "-"
	n := 1
	for _, k := range []*ssoKey{st.cur, st.prev} {
		if k != nil && strings.HasPrefix(k.kid, prefix) {
			if seq, err := strconv.Atoi(strings.TrimPrefix(k.kid, prefix)); err == nil && seq >= n {
				n = seq + 1
			}
		}
	}
	return fmt.Sprintf("%s%02d", prefix, n)
}

func (s *Server) ssoRotateKey(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	st := &appSt(s).sso
	now := s.appNow()
	ssoSigner(st.cur) // 旧密钥要留在 JWKS 里供验签
	// 24 小时内再次轮换，更早的旧密钥立即删除（只保留一个旧密钥）。
	st.cur.expiresAt = now.Add(ssoKeyKeep)
	st.prev = st.cur
	st.cur = &ssoKey{kid: ssoNextKid(st, now), key: ssoNewKey(), createdAt: now}
	reply(c, http.StatusOK, s.ssoKeysView(now), nil)
}

func (s *Server) ssoLogins(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	from, to, e := appTimeRange(c, s.appNow())
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	appID, e := appQueryID(c, "app_id")
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	result := c.Query("result")
	if result != "" && result != protocol.SSOResultSuccess && result != protocol.SSOResultFailed {
		reply(c, 0, nil, badField("result", "invalid"))
		return
	}
	var items []protocol.SSOLoginRecord
	rejected := 0
	for _, r := range appSt(s).sso.logins {
		ok := r.Result == protocol.SSOResultSuccess
		if !appInRange(r.At, from, to) || (appID != 0 && (r.App == nil || r.App.ID != appID)) ||
			(result == protocol.SSOResultSuccess && !ok) || (result == protocol.SSOResultFailed && ok) {
			continue
		}
		if !ok {
			rejected++
		}
		items = append(items, r)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].At.Equal(items[j].At) {
			return items[i].At.After(items[j].At)
		}
		return items[i].ID > items[j].ID
	})
	pg, next, e := page(c, items)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.SSOLoginsResponse{Items: pg, NextCursor: next, Total: len(items), Rejected: rejected}, nil)
}
