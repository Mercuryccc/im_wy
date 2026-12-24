package sso

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/open"
	"im/server/internal/protocol"
)

// 从工作台免密打开接入系统（docs/api/sso.md「工作台免密打开」，docs/api/http/workbench.md「一次性登录码」）。

const (
	// WorkbenchCodeTTL 是登录码的有效期。
	WorkbenchCodeTTL    = 60 * time.Second
	workbenchCodeKind   = "workbench"
	workbenchCodePrefix = "wl_"
)

// WorkbenchCode 是登录码对应的内容，存在 Redis 里。
type WorkbenchCode struct {
	UserID   int64  `json:"user_id"`
	AppID    int64  `json:"app_id"`
	DeviceID string `json:"device_id"`
	IP       string `json:"ip"`
}

// IssueWorkbenchCode 签发登录码，返回它和要打开的地址，r 是换码的请求。能不能签发（开关、范围）由调用方检查。
// 地址用签发方的主机名：单点登录的 Cookie 要落在接入系统跳来的那个主机名下。
func (s *Service) IssueWorkbenchCode(r *http.Request, v WorkbenchCode) (code, openURL string, err error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", "", err
	}
	code = workbenchCodePrefix + random()
	if err := s.KV.PutOnce(r.Context(), workbenchCodeKind, code, string(raw), WorkbenchCodeTTL); err != nil {
		return "", "", err
	}
	return code, addQuery(s.issuer(r)+"/sso/workbench", "code", code, "app_id", strconv.FormatInt(v.AppID, 10)), nil
}

func (h *Handler) workbench(c *gin.Context) {
	ctx, s := c.Request.Context(), h.svc
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Cache-Control", "no-store")
	id, _ := strconv.ParseInt(c.Query("app_id"), 10, 64)
	app, err := s.Apps.RegisteredApp(ctx, id)
	switch {
	case err != nil:
		h.pageError(c, err)
		return
	case app == nil || !open.HasSSO(app, app.SSOProtocol) || app.HomeURL == "":
		loginPage(c, "sso_error", protocol.SSOPageErrAppUnavailable)
		return
	}
	ck, err := s.openWorkbench(ctx, app, c.Query("code"), cookie(c), c.ClientIP())
	if err != nil { // 照样跳过去，只是要输密码
		s.Log.ErrorContext(ctx, "从工作台免密打开出错", "app_id", app.ID, "err", err)
	} else if ck.Value != "" {
		auth.SetSSOCookie(c, ck.Value, ck.MaxAge)
	}
	c.Redirect(http.StatusFound, app.HomeURL)
}

// openWorkbench 用登录码在这个浏览器里建立会话，返回要下发的 Cookie；登录码不对、人已不能登录时为空。
func (s *Service) openWorkbench(ctx context.Context, app *protocol.OpenApp, code, cookie, ip string) (auth.SSOCookie, error) {
	none := auth.SSOCookie{}
	raw, ok, err := s.KV.TakeOnce(ctx, workbenchCodeKind, code) // 后面不管通不通过都作废
	if err != nil || !ok {
		return none, err
	}
	var v WorkbenchCode
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return none, err
	}
	st, err := s.Sessions.settings.SSOSettings(ctx, s.q)
	if err != nil || !st.WorkbenchLoginEnabled || v.AppID != app.ID || v.IP != ip {
		return none, err
	}
	u, err := s.q.SSOUser(ctx, v.UserID)
	if err != nil {
		return none, err
	}
	in, err := s.Apps.SignInScope(ctx, app)
	if err != nil {
		return none, err
	}
	now := s.now()
	a := attempt{app: app, userID: v.UserID, username: u.Username, name: u.DisplayName, method: protocol.SSOMethodWorkbench, result: protocol.SSOResultSuccess, ip: ip, at: now}
	var ck auth.SSOCookie
	var ended []*session
	switch {
	case u.Status != "active":
		a.result = protocol.SSOResultAccountDisabled
	case !in(v.UserID):
		a.result = protocol.SSOResultOutOfScope
	default:
		err = s.inTx(ctx, func(q *db.Queries) error {
			if _, err := q.LockDeviceSignedIn(ctx, db.LockDeviceSignedInParams{DeviceID: v.DeviceID, UserID: v.UserID, ExpiresAt: now}); err != nil {
				return err
			}
			value, sess, old, err := s.Sessions.open(ctx, q, login{userID: v.UserID, cookie: cookie, via: protocol.SSOMethodWorkbench, deviceID: v.DeviceID, at: now})
			if err != nil {
				return err
			}
			ck, ended = auth.SSOCookie{Value: value, MaxAge: int(sess.expiresAt.Sub(now) / time.Second)}, old
			return nil
		})
		if errors.Is(err, sql.ErrNoRows) { // 签发以后那个终端已经下线，和登录码失效一样
			return none, nil
		}
		if err != nil {
			return none, err
		}
	}
	s.Sessions.ended(ctx, ended, auth.SSOEnd{Reason: auth.SSOEndSwitched, IP: ip})
	s.recordLogin(ctx, a)
	return ck, nil
}
