package sso

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/httpapi"
	"im/server/internal/open"
	"im/server/internal/protocol"
)

// 统一登录页的接口（docs/api/sso.md「统一登录页接口」）。这两个接口用本系统的错误格式。

func fail(status int, code, msg string, details map[string]any) *auth.Error {
	return &auth.Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalidFields(fields map[string]string) *auth.Error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

func (h *Handler) fail(c *gin.Context, err error) {
	var e *auth.Error
	if !errors.As(err, &e) {
		h.svc.Log.ErrorContext(c.Request.Context(), "统一登录出错", "path", c.FullPath(), "err", err)
		e = fail(http.StatusInternalServerError, protocol.CodeInternal, "服务器出错了，请稍后再试", nil)
	}
	httpapi.WriteError(c, e.Status, e.Body)
}

func (h *Handler) requestInfo(c *gin.Context) {
	ctx, s := c.Request.Context(), h.svc
	r, app, err := s.parked(ctx, c.Param("req_id"))
	if err != nil {
		h.fail(c, err)
		return
	}
	info := protocol.SSORequestInfo{Status: protocol.SSORequestLoginRequired, Protocol: r.Protocol, LoginHint: r.LoginHint,
		App: protocol.SSOAppBrief{ID: app.ID, Name: app.Name, IconURL: app.IconURL}}
	sess, err := s.Sessions.find(ctx, s.q, cookieHash(cookie(c)), s.now())
	if err == nil && sess != nil {
		var in bool
		if in, err = s.Apps.CanSignIn(ctx, app, sess.userID); err == nil && !in {
			info.Status, info.User = protocol.SSORequestAccessDenied, &protocol.UserRef{ID: sess.userID, DisplayName: sess.name}
		}
	}
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, info)
}

func (h *Handler) login(c *gin.Context) {
	if c.ContentType() != "application/json" { // 别的网站的页面发不出 JSON，防止跨站伪造登录
		h.fail(c, invalidFields(map[string]string{"content_type": "must_be_json"}))
		return
	}
	var req protocol.SSOLoginRequest
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, formMax))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		h.fail(c, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求内容太大", nil))
		return
	case err != nil || json.Unmarshal(body, &req) != nil:
		h.fail(c, invalidFields(map[string]string{"body": "invalid_json"}))
		return
	}
	fields := map[string]string{}
	for name, v := range map[string]string{"req_id": req.ReqID, "username": req.Username, "password": req.Password} {
		if v == "" {
			fields[name] = "required"
		}
	}
	if len(fields) > 0 {
		h.fail(c, invalidFields(fields))
		return
	}
	res, err := h.svc.login(c.Request.Context(), req, cookie(c), c.ClientIP())
	if err != nil {
		h.fail(c, err)
		return
	}
	setCookie(c, res.cookie, int(res.ttl/time.Second))
	c.JSON(http.StatusOK, protocol.SSOLoginResponse{RedirectURL: res.to})
}

// parked 取登录请求和它的应用；过期了、回跳地址已从登记里去掉时返回 sso_request_not_found。
func (s *Service) parked(ctx context.Context, id string) (*request, *protocol.OpenApp, error) {
	gone := fail(http.StatusNotFound, protocol.CodeSSORequestNotFound, "登录请求已过期，请回到原系统重新登录。", nil)
	raw, ok, err := s.KV.Get(ctx, requestKey(id))
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, gone
	}
	var r request
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return nil, nil, err
	}
	app, err := s.Apps.RegisteredApp(ctx, r.AppID)
	if err != nil {
		return nil, nil, err
	}
	if app == nil || !slices.Contains(app.RedirectURIs, r.RedirectURI) {
		return nil, nil, gone
	}
	return &r, app, nil
}

// signedIn 是登录成功的结果。
type signedIn struct {
	to     string // 跳回接入系统的地址
	cookie string
	ttl    time.Duration
}

// login 是 POST /api/v1/sso/login：密码的检查和聊天登录是同一套，通过后建立会话，做完登录请求。
func (s *Service) login(ctx context.Context, req protocol.SSOLoginRequest, cookie, ip string) (*signedIn, error) {
	r, app, err := s.parked(ctx, req.ReqID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	a := attempt{app: app, username: req.Username, method: protocol.SSOMethodPassword, ip: ip, at: now}
	if !open.HasSSO(app, r.Protocol) {
		a.result = protocol.SSOResultAppUnavailable
		s.recordLogin(ctx, a)
		return nil, fail(http.StatusForbidden, protocol.CodeSSOAppUnavailable, "该系统已停用单点登录，请联系信息技术部门。", nil)
	}
	var res *signedIn
	var ended []*session
	var denied *auth.Error // 密码对了但不能登录：照样提交，失败次数要清零
	u, err := s.Accounts.VerifyLogin(ctx, req.Username, req.Password, ip, func(q *db.Queries, u auth.User) error {
		in, err := s.Apps.CanSignIn(ctx, app, u.ID)
		switch {
		case err != nil:
			return err
		case u.MustChangePassword:
			denied = fail(http.StatusForbidden, protocol.CodePasswordChangeRequired, "请先登录聊天工作台修改密码", nil)
			return nil
		case !in:
			denied = fail(http.StatusForbidden, protocol.CodeSSOAccessDenied, fmt.Sprintf("你（%s）不在%s的可登录范围内，请联系信息技术部门开通。", u.DisplayName, app.Name),
				map[string]any{"app_name": app.Name})
			return nil
		}
		ck, sess, old, err := s.Sessions.open(ctx, q, login{userID: u.ID, cookie: cookie, via: protocol.SSOMethodPassword, at: now})
		if err != nil {
			return err
		}
		to, err := s.complete(ctx, q, r, sess, now)
		res, ended = &signedIn{to: to, cookie: ck, ttl: sess.expiresAt.Sub(now)}, old
		return err
	})
	if err != nil && !errors.As(err, &denied) {
		return nil, err
	}
	if u.ID != 0 {
		a.userID, a.username, a.name = u.ID, u.Username, u.DisplayName
	}
	if denied != nil {
		if denied.Status != http.StatusBadRequest { // 工号的写法不对，不算一次登录
			a.result = denied.Body.Code
			if a.result == protocol.CodeSSOAccessDenied {
				a.result = protocol.SSOResultOutOfScope
			}
			s.recordLogin(ctx, a)
		}
		return nil, denied
	}
	if err := s.KV.Del(context.WithoutCancel(ctx), requestKey(req.ReqID)); err != nil {
		s.Log.WarnContext(ctx, "没能删除用过的登录请求，10 分钟后自动过期", "err", err)
	}
	s.ended(ctx, ended, endSwitched, "", ip)
	a.result = protocol.SSOResultSuccess
	s.recordLogin(ctx, a)
	return res, nil
}

// 会话结束的原因（sso.logout 日志的 reason）。
const endSwitched = "switched" // 这个浏览器换了别人登录

var endLabels = map[string]string{endSwitched: "这个浏览器换了账号登录"}

// ended 在事务提交后为结束了的会话写 sso.logout。role 为空时是本人触发的。
func (s *Service) ended(ctx context.Context, list []*session, reason, role, ip string) {
	ctx = context.WithoutCancel(ctx)
	for _, sess := range list {
		s.Auditor.Record(ctx, auth.AuditEntry{Action: "sso.logout", ActorID: sess.userID, Role: role, IP: ip, Target: "user:" + strconv.FormatInt(sess.userID, 10),
			TargetLabel: sess.name + "（" + sess.username + "）", Summary: "结束 " + sess.name + " 的单点登录会话：" + endLabels[reason],
			Detail: map[string]any{"reason": reason, "result": protocol.SSOResultSuccess, "username": sess.username, "apps": len(sess.apps)}})
	}
}
