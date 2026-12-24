package sso

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/open"
	"im/server/internal/protocol"
)

// CAS 2.0、3.0 的登录、票据校验和退出（docs/api/sso.md「CAS」）。

const (
	ticketKind   = "cas_ticket"
	ticketPrefix = "ST-"
	ticketMax    = 100 // 一个会话里每个系统最多记几张票据：接入系统出错来回跳转时不会越积越多
	casNS        = "http://www.yale.edu/tp/cas"
)

func (h *Handler) casLogin(c *gin.Context) {
	ctx, s := c.Request.Context(), h.svc
	c.Header("Cache-Control", "no-store")
	service := c.Query("service")
	if service == "" {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	app, err := s.Apps.CASApp(ctx, service)
	switch {
	case err != nil:
		h.pageError(c, err)
		return
	case app == nil || len(service) > paramMax:
		loginPage(c, "sso_error", protocol.SSOPageErrInvalidRedirectURI)
		return
	case !open.HasSSO(app, protocol.SSOProtocolCAS):
		loginPage(c, "sso_error", protocol.SSOPageErrAppUnavailable)
		return
	}
	r := &authorizeRequest{login: c.Query("renew") == "true", maxAge: -1, request: request{AppID: app.ID, Protocol: protocol.SSOProtocolCAS, RedirectURI: service}}
	r.none = c.Query("gateway") == "true" && !r.login // 两个都带时按 CAS 标准只看 renew
	to, err := s.authorize(ctx, app, r, cookie(c), c.ClientIP())
	var fail *oauthFailure
	if errors.As(err, &fail) { // gateway：没有会话时不带票据跳回；不在可登录范围的照样去登录页，说明原因
		switch fail.code {
		case protocol.SSOOAuthErrLoginRequired:
			to, err = service, nil
		case protocol.SSOOAuthErrAccessDenied:
			to, err = s.parkedPage(ctx, &r.request)
		}
	}
	if errors.As(err, &fail) { // 有很多要转义的字符，存下来太大
		loginPage(c, "sso_error", protocol.SSOPageErrInvalidRedirectURI)
		return
	}
	if err != nil {
		h.pageError(c, err)
		return
	}
	c.Redirect(http.StatusFound, to)
}

// casFailure 是票据校验的失败：code 是 protocol.SSOCASErr*。
type casFailure struct {
	Code string `xml:"code,attr" json:"code"`
	Msg  string `xml:",chardata" json:"description"`
}

type casSuccess struct {
	User       string         `xml:"cas:user" json:"user"`
	Attributes *casAttributes `xml:"cas:attributes" json:"attributes,omitempty"`
}

type casAttributes struct {
	UserID     string `xml:"cas:user_id" json:"user_id"`
	Name       string `xml:"cas:name" json:"name"`
	EmployeeNo string `xml:"cas:employee_no,omitempty" json:"employee_no,omitempty"`
	DeptID     int64  `xml:"cas:dept_id,omitempty" json:"dept_id,omitempty"`
	DeptName   string `xml:"cas:dept_name,omitempty" json:"dept_name,omitempty"`
	AuthAt     string `xml:"cas:authenticationDate" json:"authenticationDate"`
	NewLogin   bool   `xml:"cas:isFromNewLogin" json:"isFromNewLogin"`
	Remembered bool   `xml:"cas:longTermAuthenticationRequestTokenUsed" json:"longTermAuthenticationRequestTokenUsed"`
}

type casResponse struct {
	XMLName xml.Name    `xml:"cas:serviceResponse" json:"-"`
	NS      string      `xml:"xmlns:cas,attr" json:"-"`
	Success *casSuccess `xml:"cas:authenticationSuccess" json:"authenticationSuccess,omitempty"`
	Failure *casFailure `xml:"cas:authenticationFailure" json:"authenticationFailure,omitempty"`
}

// casValidate 处理两个票据校验接口；withAttrs 时（3.0）另返回属性。成功和失败都是 200。
func (h *Handler) casValidate(withAttrs bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		resp := casResponse{NS: casNS}
		c.Header("Cache-Control", "no-store")
		format := strings.ToUpper(c.Query("format"))
		if format != "" && format != "XML" && format != "JSON" { // 还没有取票据，改对了可以再校验
			resp.Failure = &casFailure{protocol.SSOCASErrInvalidRequest, "format 只能是 XML 或 JSON"}
			h.casXML(c, resp)
			return
		}
		u, g, fail, err := h.svc.validateTicket(c.Request.Context(), c.Query("service"), c.Query("ticket"), c.Query("renew") == "true", c.ClientIP())
		switch {
		case err != nil:
			h.svc.Log.ErrorContext(c.Request.Context(), "校验票据出错", "err", err)
			resp.Failure = &casFailure{protocol.SSOCASErrInternal, "服务器内部错误，请稍后再试"}
		case fail != nil:
			resp.Failure = fail
		default:
			resp.Success = &casSuccess{User: u.username}
			if v := u.info; withAttrs {
				resp.Success.Attributes = &casAttributes{UserID: v.Sub, Name: v.Name, EmployeeNo: v.EmployeeNo, DeptID: v.DeptID, DeptName: v.DeptName,
					AuthAt: g.AuthAt.UTC().Format(time.RFC3339), NewLogin: g.NewLogin}
			}
		}
		if format == "JSON" {
			c.JSON(http.StatusOK, gin.H{"serviceResponse": resp})
			return
		}
		h.casXML(c, resp)
	}
}

func (h *Handler) casXML(c *gin.Context, resp casResponse) {
	body, err := xml.MarshalIndent(resp, "", "  ")
	if err != nil {
		h.pageError(c, err)
		return
	}
	c.Data(http.StatusOK, "application/xml; charset=utf-8", body)
}

// validateTicket 校验票据；票据取出来就作废，没通过也不能再用。
func (s *Service) validateTicket(ctx context.Context, service, ticket string, renew bool, ip string) (*person, *grant, *casFailure, error) {
	if service == "" || ticket == "" {
		return nil, nil, &casFailure{protocol.SSOCASErrInvalidRequest, "缺少 service 或 ticket"}, nil
	}
	raw, ok, err := s.KV.TakeOnce(ctx, ticketKind, ticket)
	if err != nil {
		return nil, nil, nil, err
	}
	var g grant
	var app *protocol.OpenApp
	if ok {
		if err = json.Unmarshal([]byte(raw), &g); err == nil {
			app, err = s.Apps.RegisteredApp(ctx, g.AppID)
		}
	} else {
		app, err = s.Apps.CASApp(ctx, service) // 只为写日志
	}
	if err != nil {
		return nil, nil, nil, err
	}
	var u *person
	fail := &casFailure{protocol.SSOCASErrInvalidTicket, "票据无效、已过期或已使用"}
	switch {
	case !ok:
	case service != g.RedirectURI:
		fail = &casFailure{protocol.SSOCASErrInvalidService, "service 与签发票据时不同"}
	case app == nil || !open.HasSSO(app, protocol.SSOProtocolCAS) || !auth.IPAllowed(app.IPAllowlist, ip): // 没填就不限
		fail = &casFailure{protocol.SSOCASErrInvalidService, "应用已停用，或来源 IP 不在白名单"}
	case renew && !g.NewLogin:
		fail.Msg = "票据不是刚输入密码签发的"
	default:
		ended, err := s.q.SSOSessionEnded(ctx, g.SessionID)
		if err != nil {
			return nil, nil, nil, err
		}
		if u, err = s.person(ctx, g.UserID, "profile"); err != nil {
			return nil, nil, nil, err
		}
		if u != nil && !ended {
			fail = nil
		}
	}
	if app != nil {
		var bad *oauthFailure
		if fail != nil {
			bad = &oauthFailure{fail.Code, fail.Msg}
		}
		s.recordExchange(ctx, app, u, bad, ip)
	}
	return u, &g, fail, nil
}

// casLogout 结束这个浏览器的会话，再跳回登记过的 service 或登录页。
func (h *Handler) casLogout(c *gin.Context) {
	ctx, s := c.Request.Context(), h.svc
	c.Header("Cache-Control", "no-store")
	end, to := auth.SSOEnd{Cookie: cookie(c), Reason: endCAS, IP: c.ClientIP(), At: s.now()}, "/login"
	if service := c.Query("service"); service != "" {
		app, err := s.Apps.CASApp(ctx, service)
		if err != nil {
			s.Log.ErrorContext(ctx, "退出后要跳去的地址没能核对", "err", err)
		} else if app != nil {
			end.AppID, end.Protocol, to = app.ID, app.SSOProtocol, service
		}
	}
	done := func() {}
	err := s.inTx(ctx, func(q *db.Queries) (err error) {
		done, err = s.Sessions.End(ctx, q, end)
		return err
	})
	if err != nil {
		h.pageError(c, err)
		return
	}
	done()
	auth.SetSSOCookie(c, "", -1)
	c.Redirect(http.StatusFound, to)
}
