package sso

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/iprange"
	"im/server/internal/open"
	"im/server/internal/protocol"
)

// 接入系统的后端用授权码换令牌、取用户信息（docs/api/sso.md「POST /oauth2/token」「GET、POST /oauth2/userinfo」）。

const (
	tokenTTL    = 10 * time.Minute // 访问令牌和 id_token
	tokenPrefix = "sat_"
	logMerge    = time.Minute // 反复失败的合并成一条日志的时间
)

// access 是访问令牌对应的内容。
type access struct {
	AppID  int64  `json:"app_id"`
	UserID int64  `json:"user_id"`
	Scope  string `json:"scope"`
}

// hashKey 是 Redis 的键，里面不存授权码和令牌的原文：sso:at: 是访问令牌，sso:used: 记着用过的授权码换出了哪个令牌。
func hashKey(prefix, v string) string { return prefix + hex.EncodeToString(cookieHash(v)) }

func (h *Handler) token(c *gin.Context) {
	ctx, s := c.Request.Context(), h.svc
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, formMax)
	formErr := c.Request.ParseForm()
	f := c.Request.PostForm
	clientID, secret, basic := c.Request.BasicAuth()
	if basic { // 两部分先按表单编码过（RFC 6749 2.3.1）
		clientID, secret = unescape(clientID), unescape(secret)
	} else {
		clientID, secret = f.Get("client_id"), f.Get("client_secret")
	}
	app, err := s.Apps.ClientApp(ctx, clientID)
	var resp *protocol.SSOTokenResponse
	var u *person
	if err == nil {
		err = s.admit(ctx, app, secret, c.ClientIP())
	}
	if err == nil && formErr != nil {
		err = invalid("请求体的格式不对")
	}
	if err == nil {
		resp, u, err = s.exchange(ctx, app, f, s.issuer(c.Request))
	}
	var bad *oauthFailure
	if err != nil && !errors.As(err, &bad) {
		h.oauthError(c, err)
		return
	}
	if app != nil {
		s.recordExchange(ctx, app, u, bad, c.ClientIP())
	}
	if bad == nil {
		c.JSON(http.StatusOK, resp)
		return
	}
	status := http.StatusBadRequest
	if bad.code == protocol.SSOOAuthErrInvalidClient {
		status = http.StatusUnauthorized
		if basic {
			c.Header("WWW-Authenticate", `Basic realm="oauth2"`)
		}
	}
	c.JSON(status, protocol.SSOOAuthError{Error: bad.code, ErrorDescription: bad.desc})
}

func unescape(v string) string {
	if u, err := url.QueryUnescape(v); err == nil {
		return u
	}
	return v
}

// admit 核对接入系统的身份：没有停用；有后端的核对凭证和来源 IP。
func (s *Service) admit(ctx context.Context, app *protocol.OpenApp, secret, ip string) error {
	no := func(desc string) error { return &oauthFailure{protocol.SSOOAuthErrInvalidClient, desc} }
	if app == nil || app.Status != protocol.OpenAppStatusActive {
		return no("client_id 不存在或应用已停用")
	}
	if !app.OIDCPublicClient {
		ok, err := s.Apps.SecretOK(ctx, app.AppID, secret)
		switch {
		case err != nil:
			return err
		case !ok:
			return no("client_secret 不对")
		case !iprange.Contains(app.IPAllowlist, ip):
			return no("来源 IP 不在应用的 IP 白名单里")
		}
	}
	if !open.HasSSO(app, protocol.SSOProtocolOIDC) {
		return &oauthFailure{protocol.SSOOAuthErrUnauthorizedClient, "应用没有开通 OIDC 单点登录"}
	}
	return nil
}

// exchange 用授权码换令牌。授权码取出来就删掉，后面的检查没通过也不能再用。
func (s *Service) exchange(ctx context.Context, app *protocol.OpenApp, f url.Values, issuer string) (*protocol.SSOTokenResponse, *person, error) {
	for _, k := range []string{"grant_type", "code", "redirect_uri", "code_verifier"} {
		if len(f[k]) > 1 {
			return nil, nil, invalid("参数 " + k + " 重复")
		}
	}
	if f.Get("grant_type") != "authorization_code" {
		return nil, nil, &oauthFailure{protocol.SSOOAuthErrUnsupportedGrantType, "grant_type 只能是 authorization_code"}
	}
	code := f.Get("code")
	if code == "" || f.Get("redirect_uri") == "" {
		return nil, nil, invalid("缺少 code 或 redirect_uri")
	}
	bad := &oauthFailure{protocol.SSOOAuthErrInvalidGrant, "授权码无效、已过期或已使用"}
	raw, ok, err := s.KV.TakeOnce(ctx, codeKind, code)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		if err := s.revokeUsed(ctx, code); err != nil {
			return nil, nil, err
		}
		return nil, nil, bad
	}
	var g grant
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return nil, nil, err
	}
	if g.AppID != app.ID || g.RedirectURI != f.Get("redirect_uri") {
		return nil, nil, bad
	}
	switch v := f.Get("code_verifier"); {
	case g.Challenge != "" && v == "":
		return nil, nil, invalid("缺少 code_verifier")
	case !verified(g.Challenge, v):
		return nil, nil, &oauthFailure{protocol.SSOOAuthErrInvalidGrant, "PKCE 校验失败"}
	}
	ended, err := s.q.SSOSessionEnded(ctx, g.SessionID)
	if err != nil {
		return nil, nil, err
	}
	u, err := s.person(ctx, g.UserID, g.Scope)
	if err != nil {
		return nil, nil, err
	}
	if ended || u == nil {
		return nil, u, bad
	}

	now, token, p := s.now(), tokenPrefix+random(), u.info
	half := sha256.Sum256([]byte(token))
	idToken, err := s.sign(ctx, "JWT", protocol.SSOIDTokenClaims{Iss: issuer, Sub: p.Sub, Aud: app.AppID, Exp: now.Add(tokenTTL).Unix(), Iat: now.Unix(),
		AuthTime: g.AuthAt.Unix(), Nonce: g.Nonce, Sid: hex.EncodeToString(g.SessionID), AtHash: b64(half[:16]),
		Name: p.Name, PreferredUsername: p.PreferredUsername, EmployeeNo: p.EmployeeNo, DeptID: p.DeptID, DeptName: p.DeptName, Depts: p.Depts})
	if err != nil {
		return nil, u, err
	}
	val, _ := json.Marshal(access{AppID: app.ID, UserID: g.UserID, Scope: g.Scope}) // 都是数字和字符串，不会出错
	if err := errors.Join(s.KV.Set(ctx, hashKey("sso:used:", code), hashKey("sso:at:", token), tokenTTL), s.KV.Set(ctx, hashKey("sso:at:", token), string(val), tokenTTL)); err != nil {
		return nil, u, err
	}
	return &protocol.SSOTokenResponse{AccessToken: token, TokenType: "Bearer", ExpiresIn: int(tokenTTL / time.Second), IDToken: idToken, Scope: g.Scope}, u, nil
}

// revokeUsed 在授权码第二次被使用时，吊销第一次用它换出的访问令牌：码可能被人截走了。
func (s *Service) revokeUsed(ctx context.Context, code string) error {
	key, ok, err := s.KV.Get(ctx, hashKey("sso:used:", code))
	if err != nil || !ok {
		return err
	}
	return s.KV.Del(ctx, key)
}

// verified 按 PKCE 核对：申请授权码时给了 code_challenge 的，要有对得上的原文；没给的也不能带原文，
// 免得有人把申请里的 code_challenge 去掉。
func verified(challenge, verifier string) bool {
	if challenge == "" {
		return verifier == ""
	}
	sum := sha256.Sum256([]byte(verifier))
	return len(verifier) >= 43 && len(verifier) <= 128 && subtle.ConstantTimeCompare([]byte(b64(sum[:])), []byte(challenge)) == 1
}

// person 是给接入系统的用户信息。
type person struct {
	info           protocol.SSOUserInfo
	username, name string
}

// person 按 scope 给出用户信息；没有这个人或账号已停用时为 nil。
func (s *Service) person(ctx context.Context, id int64, scope string) (*person, error) {
	r, err := s.q.SSOUser(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && r.Status != "active") {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	p := &person{info: protocol.SSOUserInfo{Sub: strconv.FormatInt(id, 10)}, username: r.Username, name: r.DisplayName}
	if !slices.Contains(strings.Fields(scope), "profile") {
		return p, nil
	}
	v := &p.info
	v.Name, v.PreferredUsername, v.EmployeeNo = r.DisplayName, r.Username, r.EmployeeNo
	snap, err := s.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if u, ok := snap.User(id); ok {
		for _, m := range u.Depts {
			d, ok := snap.Dept(m.DeptID)
			if !ok {
				continue
			}
			v.Depts = append(v.Depts, protocol.SSODeptClaim{ID: d.ID, Name: d.Name, IsPrimary: m.Primary})
			if m.Primary {
				v.DeptID, v.DeptName = d.ID, d.Name
			}
		}
	}
	return p, nil
}

func (h *Handler) userinfo(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	token, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	info, err := h.svc.userinfo(c.Request.Context(), token)
	switch {
	case err != nil:
		h.oauthError(c, err)
	case info == nil:
		c.Header("WWW-Authenticate", `Bearer error="invalid_token"`)
		c.JSON(http.StatusUnauthorized, protocol.SSOOAuthError{Error: protocol.SSOOAuthErrInvalidToken, ErrorDescription: "访问令牌无效或已过期"})
	default:
		c.JSON(http.StatusOK, info)
	}
}

// userinfo 返回访问令牌对应的用户信息；令牌无效、应用或账号已停用时为 nil。
func (s *Service) userinfo(ctx context.Context, token string) (*protocol.SSOUserInfo, error) {
	raw, ok, err := s.KV.Get(ctx, hashKey("sso:at:", token))
	if err != nil || !ok {
		return nil, err
	}
	var a access
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, err
	}
	app, err := s.Apps.RegisteredApp(ctx, a.AppID)
	if err != nil || app == nil || !open.HasSSO(app, protocol.SSOProtocolOIDC) {
		return nil, err
	}
	u, err := s.person(ctx, a.UserID, a.Scope)
	if err != nil || u == nil {
		return nil, err
	}
	return &u.info, nil
}

var exchangeLabels = map[string]string{protocol.SSOProtocolOIDC: "用授权码换取令牌", protocol.SSOProtocolCAS: "校验票据"}

// recordExchange 写 sso.code_exchange。同一来源同样的失败一分钟只写一条：不知道凭证的人也能无限地造出来。
func (s *Service) recordExchange(ctx context.Context, app *protocol.OpenApp, u *person, bad *oauthFailure, ip string) {
	ctx = context.WithoutCancel(ctx)
	e := auth.AuditEntry{Action: "sso.code_exchange", ActorID: app.ID, Role: protocol.AuditActorApp, IP: ip, Summary: exchangeLabels[app.SSOProtocol],
		Detail: map[string]any{"result": protocol.OpenCallResultSuccess, "app_name": app.Name, "protocol": app.SSOProtocol}}
	if u != nil {
		e.Target, e.TargetLabel, e.Detail["username"] = "user:"+u.info.Sub, u.name+"（"+u.username+"）", u.username
	}
	if bad != nil {
		first, err := s.KV.SetNX(ctx, "sso:log:"+strconv.FormatInt(app.ID, 10)+":"+bad.code+":"+ip, "1", logMerge)
		if err == nil && !first {
			return
		}
		e.Summary += " · " + bad.desc
		e.Detail["result"], e.Detail["error_code"] = protocol.OpenCallResultFailed, bad.code
	}
	s.Auditor.Record(ctx, e)
}
