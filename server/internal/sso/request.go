package sso

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 登录请求：浏览器从接入系统跳来、还没登录时先存着（Redis，10 分钟），统一登录页凭编号取它，登录后接着做完。

const (
	requestTTL = 10 * time.Minute
	requestMax = 8 << 10         // 一条登录请求存下来的大小
	codeTTL    = 5 * time.Minute // 授权码和 CAS 票据
	codeKind   = "oidc_code"     // 授权码在一次性码里的用途
)

// request 是一次登录请求。
type request struct {
	AppID       int64  `json:"app_id"`
	Protocol    string `json:"protocol"`
	LoginHint   string `json:"login_hint,omitempty"`
	RedirectURI string `json:"redirect_uri"` // CAS 是 service 原文
	State       string `json:"state,omitempty"`
	Nonce       string `json:"nonce,omitempty"`
	Scope       string `json:"scope,omitempty"`
	Challenge   string `json:"challenge,omitempty"` // PKCE 的 code_challenge
	Reauth      bool   `json:"reauth,omitempty"`    // 接入系统要求重新输密码
	Subject     int64  `json:"subject,omitempty"`   // 接入系统用 id_token_hint 指定的人
}

// grant 是授权码或 CAS 票据对应的内容。
type grant struct {
	AppID       int64     `json:"app_id"`
	RedirectURI string    `json:"redirect_uri"`
	UserID      int64     `json:"user_id"`
	SessionID   []byte    `json:"session_id"`
	AuthAt      time.Time `json:"auth_at"`
	Nonce       string    `json:"nonce,omitempty"`
	Scope       string    `json:"scope"`
	Challenge   string    `json:"challenge,omitempty"`
	NewLogin    bool      `json:"new_login,omitempty"` // 刚输入过密码
}

func requestKey(id string) string { return "sso:req:" + id }

// encode 返回存进 Redis 的 JSON。不把 <、>、& 写成 \u003c 这样，免得内容放大 6 倍。
func encode(v any) (string, error) {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(v)
	return b.String(), err
}

// parkedPage 存下登录请求，返回带着它的编号的统一登录页地址。编号有 46 个字符，访问日志会打码。
func (s *Service) parkedPage(ctx context.Context, r *request) (string, error) {
	raw, err := encode(r)
	if err != nil {
		return "", err
	}
	if len(raw) > requestMax {
		return "", invalid("参数太长")
	}
	id := "sr_" + random()
	return addQuery("/login", "sso_req", id), s.KV.Set(ctx, requestKey(id), raw, requestTTL)
}

// complete 用会话做完登录请求：把接入系统记进会话，签发授权码或 CAS 票据；返回跳回接入系统的地址。
// sess 要是在 q 里锁着的，newLogin 是刚输入过密码。
func (s *Service) complete(ctx context.Context, q *db.Queries, r *request, sess *session, newLogin bool, at time.Time) (string, error) {
	kind, name, code, ticket := codeKind, "code", random(), ""
	if r.Protocol == protocol.SSOProtocolCAS {
		code = ticketPrefix + strings.ReplaceAll(code, "_", "-") // 按 CAS 标准，票据只能有字母、数字和 -
		kind, name, ticket = ticketKind, "ticket", code
	}
	if err := s.Sessions.use(ctx, q, sess, r.AppID, ticket, at); err != nil {
		return "", err
	}
	raw, err := encode(grant{AppID: r.AppID, RedirectURI: r.RedirectURI, UserID: sess.userID, SessionID: sess.id, AuthAt: sess.authAt,
		Nonce: r.Nonce, Scope: r.Scope, Challenge: r.Challenge, NewLogin: newLogin})
	if err != nil {
		return "", err
	}
	return addQuery(r.RedirectURI, name, code, "state", r.State), s.KV.PutOnce(ctx, kind, code, raw, codeTTL)
}

// addQuery 在地址后面加查询参数，原有的部分原样保留，值为空的不加。
func addQuery(raw string, kv ...string) string {
	base, frag, hasFrag := strings.Cut(raw, "#")
	var b strings.Builder
	b.WriteString(base)
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			b.WriteString(sep + kv[i] + "=" + url.QueryEscape(kv[i+1]))
			sep = "&"
		}
	}
	if hasFrag {
		b.WriteString("#" + frag)
	}
	return b.String()
}

// loginPage 跳到统一登录页，参数是 sso_req（登录请求）或 sso_error（不能跳回接入系统的错误）。
func loginPage(c *gin.Context, key, value string) {
	c.Redirect(http.StatusFound, addQuery("/login", key, value))
}

func cookie(c *gin.Context) string {
	v, _ := c.Cookie(protocol.SSOCookieName)
	return v
}

// attempt 是一次单点登录和它的结果。
type attempt struct {
	app      *protocol.OpenApp
	userID   int64  // 工号不存在时为 0
	username string // 工号，或输入的工号
	name     string
	method   string // protocol.SSOMethod*
	result   string // protocol.SSOResult*，没有对应的写错误码
	ip       string
	at       time.Time
}

var protocolLabels = map[string]string{protocol.SSOProtocolOIDC: "OIDC", protocol.SSOProtocolCAS: "CAS"}

// resultLabels 是没有成功的结果写在日志摘要里的说法。
var resultLabels = map[string]string{
	protocol.SSOResultWrongPassword: "密码错误", protocol.SSOResultAccountLocked: "账号已锁定", protocol.SSOResultAccountDisabled: "账号已停用",
	protocol.SSOResultOutOfScope: "不在可登录范围", protocol.SSOResultAppUnavailable: "应用已停用", protocol.SSOResultWrongAccount: "不是接入系统指定的账号", protocol.CodeIPNotAllowed: "IP 不在允许的网段",
	protocol.CodeAuthRegistrationPending: "注册申请审核中", protocol.CodeAuthRegistrationRejected: "注册申请被退回", protocol.CodePasswordChangeRequired: "须先修改密码",
}

// appTarget 是 sso.login 的 target。
func appTarget(id int64) string { return "app:" + strconv.FormatInt(id, 10) }

// recordLogin 写 sso.login（docs/api/sso.md「操作日志」），更新应用的最近调用时间。
// 带着会话来、不在可登录范围的，同一人同一应用一分钟只写一条：接入系统会自己反复跳过来。
func (s *Service) recordLogin(ctx context.Context, a attempt) {
	ctx = context.WithoutCancel(ctx)
	if a.method == protocol.SSOMethodSession && a.result != protocol.SSOResultSuccess {
		first, err := s.KV.SetNX(ctx, fmt.Sprintf("sso:log:%d:%s:%d", a.app.ID, a.result, a.userID), "1", logMerge)
		if err == nil && !first {
			return
		}
	}
	summary := "单点登录 · " + cmp.Or(a.name, a.username) + "（" + protocolLabels[a.app.SSOProtocol] + "）"
	if a.result != protocol.SSOResultSuccess {
		summary += " · " + cmp.Or(resultLabels[a.result], a.result)
	}
	s.Apps.Touch(ctx, a.app, a.at)
	s.Auditor.Record(ctx, auth.AuditEntry{Action: "sso.login", ActorID: a.userID, IP: a.ip, Target: appTarget(a.app.ID), TargetLabel: a.app.Name,
		Summary: summary, Detail: map[string]any{"result": a.result, "method": a.method, "protocol": a.app.SSOProtocol, "username": a.username, "app_name": a.app.Name}})
}
