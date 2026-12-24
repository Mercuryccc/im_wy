package sso

import (
	"context"
	"encoding/base64"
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
	"im/server/internal/db"
	"im/server/internal/open"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

// OIDC 授权码流程的浏览器入口（docs/api/sso.md「GET、POST /oauth2/authorize」）。

const (
	formMax  = 64 << 10 // 表单请求体的上限
	paramMax = 4096     // 一个参数的最大长度
	stateMax = 2048     // state、nonce 的最大长度：要存 Redis
)

// limitEntry 是打开授权入口的频率限制：不用登录就能存登录请求，不限的话能把 Redis 写满。
var limitEntry = ratelimit.PerMinute("sso.entry", 60)

// limitSession 是一个会话打开授权入口的频率限制：每次都签发授权码、写操作日志，接入系统反复重新登录时不能一直写下去。
var limitSession = ratelimit.PerMinute("sso.session", 30)

func (h *Handler) limitSession(c *gin.Context) {
	if v := cookie(c); v != "" {
		h.rl.Check(c, limitSession, hex.EncodeToString(cookieHash(v)))
	}
}

// authorizeParams 是认得的参数，都只能出现一次；其他的忽略。
var authorizeParams = []string{"response_type", "client_id", "redirect_uri", "scope", "state", "nonce", "code_challenge", "code_challenge_method", "prompt", "max_age", "login_hint", "id_token_hint"}

// oauthFailure 是带着跳回接入系统的错误。
type oauthFailure struct{ code, desc string }

func (e *oauthFailure) Error() string { return "sso: " + e.code + " " + e.desc }

func invalid(desc string) *oauthFailure {
	return &oauthFailure{protocol.SSOOAuthErrInvalidRequest, desc}
}

// authorizeRequest 是检查过的授权请求。
type authorizeRequest struct {
	request
	none, login bool // prompt
	maxAge      int  // 秒，没有时为 -1
	badHint     bool // 带了 id_token_hint，但看不出是谁
}

// reauth 报告能不能沿用会话 sess：接入系统要求重新输密码，或指定了另一个人时不能。
func (r *authorizeRequest) reauth(sess *session, now time.Time) bool {
	return r.login || sess != nil && (r.badHint || r.Subject != 0 && r.Subject != sess.userID || r.maxAge >= 0 && now.Sub(sess.authAt).Seconds() > float64(r.maxAge))
}

// hintSubject 取出 id_token_hint 里的用户 ID，看不出来时为 0。不验签名：它只会让要求更严，换过签名密钥的旧 id_token 也要能用。
func hintSubject(token string) int64 {
	_, rest, _ := strings.Cut(token, ".")
	body, _, _ := strings.Cut(rest, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(body)
	var v struct{ Sub string }
	_ = json.Unmarshal(raw, &v)
	id, _ := strconv.ParseInt(v.Sub, 10, 64)
	return max(id, 0)
}

func (h *Handler) authorize(c *gin.Context) {
	ctx, s := c.Request.Context(), h.svc
	c.Header("Cache-Control", "no-store") // 跳回的地址里有授权码
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, formMax)
	formErr := c.Request.ParseForm()
	form := c.Request.Form
	// 应用和回跳地址没核对过以前，出错只能跳到自己的登录页：不能被利用来跳到任意地址。
	app, err := s.Apps.ClientApp(ctx, form.Get("client_id"))
	redirect := form.Get("redirect_uri")
	switch {
	case err != nil:
		h.pageError(c, err)
		return
	case app == nil:
		loginPage(c, "sso_error", protocol.SSOPageErrInvalidClient)
		return
	case !slices.Contains(app.RedirectURIs, redirect):
		loginPage(c, "sso_error", protocol.SSOPageErrInvalidRedirectURI)
		return
	case !open.HasSSO(app, protocol.SSOProtocolOIDC):
		loginPage(c, "sso_error", protocol.SSOPageErrAppUnavailable)
		return
	}
	r, err := parseAuthorize(form, app)
	if err == nil && formErr != nil {
		err = invalid("参数格式不对")
	}
	to := ""
	if err == nil {
		to, err = s.authorize(ctx, app, r, cookie(c), c.ClientIP())
	}
	var fail *oauthFailure
	if err != nil && !errors.As(err, &fail) {
		s.Log.ErrorContext(ctx, "单点登录出错", "app_id", app.ID, "err", err)
		fail = &oauthFailure{protocol.SSOOAuthErrServerError, "服务器内部错误，请稍后再试"}
	}
	if fail != nil {
		state := form.Get("state")
		if len(state) > paramMax { // 不存，只是带回：太长的 state 也要让接入系统认得出是哪一次
			state = ""
		}
		to = addQuery(redirect, "error", fail.code, "error_description", fail.desc, "state", state)
	}
	c.Redirect(http.StatusFound, to)
}

// parseAuthorize 检查授权请求的参数。
func parseAuthorize(form url.Values, app *protocol.OpenApp) (*authorizeRequest, error) {
	for _, k := range authorizeParams {
		limit := paramMax
		if k == "state" || k == "nonce" {
			limit = stateMax
		}
		switch v := form[k]; {
		case len(v) > 1:
			return nil, invalid("参数 " + k + " 重复")
		case len(form.Get(k)) > limit:
			return nil, invalid("参数 " + k + " 太长")
		}
	}
	switch { // 里面的要求没有照做，不能当作没看见
	case form.Get("request") != "":
		return nil, &oauthFailure{protocol.SSOOAuthErrRequestNotSupported, "不支持 request 参数"}
	case form.Get("request_uri") != "":
		return nil, &oauthFailure{protocol.SSOOAuthErrRequestURINotSupported, "不支持 request_uri 参数"}
	}
	if form.Get("response_type") != "code" {
		return nil, &oauthFailure{protocol.SSOOAuthErrUnsupportedResponseType, "response_type 只能是 code"}
	}
	scopes := strings.Fields(form.Get("scope"))
	if !slices.Contains(scopes, "openid") {
		return nil, &oauthFailure{protocol.SSOOAuthErrInvalidScope, "scope 必须含 openid"}
	}
	prompt := strings.Fields(form.Get("prompt"))
	r := &authorizeRequest{none: slices.Contains(prompt, "none"), login: slices.Contains(prompt, "login"), maxAge: -1,
		request: request{AppID: app.ID, Protocol: protocol.SSOProtocolOIDC, LoginHint: form.Get("login_hint"), RedirectURI: form.Get("redirect_uri"),
			State: form.Get("state"), Nonce: form.Get("nonce"), Scope: "openid", Challenge: form.Get("code_challenge")}}
	if auth.CheckGivenUsername(r.LoginHint) != "" { // 不像工号的不预填
		r.LoginHint = ""
	}
	if v := form.Get("id_token_hint"); v != "" {
		r.Subject = hintSubject(v)
		r.badHint = r.Subject == 0
	}
	if slices.Contains(scopes, "profile") {
		r.Scope = "openid profile"
	}
	if v := form.Get("max_age"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, invalid("max_age 必须是非负整数")
		}
		r.maxAge = n
	}
	switch method := form.Get("code_challenge_method"); {
	case r.Challenge == "" && app.OIDCPublicClient:
		return nil, invalid("没有后端的系统必须使用 PKCE（code_challenge）")
	case r.Challenge == "" && method != "":
		return nil, invalid("缺少 code_challenge")
	case r.Challenge != "" && method != "S256":
		return nil, invalid("code_challenge_method 只支持 S256")
	case r.Challenge != "" && len(r.Challenge) != 43: // SHA-256 的 base64url 写法
		return nil, invalid("code_challenge 不对")
	}
	return r, nil
}

// authorize 按浏览器的会话处理授权请求，返回要跳去的地址：带授权码的回跳地址，或统一登录页。
func (s *Service) authorize(ctx context.Context, app *protocol.OpenApp, r *authorizeRequest, cookie, ip string) (string, error) {
	now := s.now()
	in, err := s.Apps.SignInScope(ctx, app)
	if err != nil {
		return "", err
	}
	to, result := "", ""
	var sess *session
	err = s.inTx(ctx, func(q *db.Queries) (err error) {
		if sess, err = s.Sessions.lock(ctx, q, cookie, now); err != nil {
			return err
		}
		r.Reauth = r.reauth(sess, now)
		if sess == nil || r.Reauth {
			return nil // 要输密码
		}
		if !in(sess.userID) {
			result = protocol.SSOResultOutOfScope
			return nil
		}
		result = protocol.SSOResultSuccess
		to, err = s.complete(ctx, q, &r.request, sess, false, now)
		return err
	})
	if err != nil {
		return "", err
	}
	if result != "" {
		s.recordLogin(ctx, attempt{app: app, userID: sess.userID, username: sess.username, name: sess.name, method: protocol.SSOMethodSession, result: result, ip: ip, at: now})
	}
	switch {
	case to != "":
		return to, nil
	case r.none && result == "":
		return "", &oauthFailure{protocol.SSOOAuthErrLoginRequired, "没有有效的单点登录会话"}
	case r.none:
		return "", &oauthFailure{protocol.SSOOAuthErrAccessDenied, "不在该系统的可登录范围"}
	}
	return s.parkedPage(ctx, &r.request)
}
