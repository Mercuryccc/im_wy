// Package workbench 是工作台的接口（docs/api/http/workbench.md）：列出自带功能和能打开的接入系统，签发免密打开用的一次性登录码。
package workbench

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
	"im/server/internal/sso"
)

// Config 是要用到的其他模块。
type Config struct {
	Notices  Notices
	Systems  Systems
	Settings Settings
	Codes    Codes
	AI       AI
	Auditor  auth.Auditor
	Login    gin.HandlerFunc                   // 登录校验
	User     func(*gin.Context) auth.Principal // 从请求上下文取当前用户和终端
}

// Notices 给出公告的角标，由 notice.Service 实现。
type Notices interface {
	Unread(ctx context.Context, userID int64) (int, error)
}

// Systems 给出接入系统，由 open.Service 实现。
type Systems interface {
	// OnWorkbench 返回这个人工作台上的接入系统，按登记先后；appID 不为 0 时只看这一个。
	OnWorkbench(ctx context.Context, userID, appID int64) ([]protocol.OpenApp, error)
}

// Settings 给出“从工作台免密打开”的开关，由 settings.Service 实现。
type Settings interface {
	WorkbenchLogin(ctx context.Context) (bool, error)
}

// Codes 签发一次性登录码，由 sso.Service 实现。
type Codes interface {
	IssueWorkbenchCode(r *http.Request, v sso.WorkbenchCode) (code, openURL string, err error)
}

// AI 给出 AI 助手对这个人能不能用，由 ai.Service 实现。
type AI interface {
	Status(ctx context.Context, userID int64) (*protocol.AIStatusResponse, error)
}

// limitCode 是每人每分钟最多换 10 次登录码。
var limitCode = ratelimit.PerMinute("workbench.login_code", 10)

// Handler 是 /api/v1/workbench 的 HTTP 层。
type Handler struct {
	Config
	rl *ratelimit.Limiter
}

// NewHandler 返回 Handler。
func NewHandler(c Config) *Handler { return &Handler{Config: c} }

// SetLimiter 接上频率限制；不接时不限频。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	r.GET("/api/v1/workbench/apps", h.Login, h.apps)
	r.POST("/api/v1/workbench/apps/:app_id/login-code", h.Login, h.loginCode)
}

func (h *Handler) apps(c *gin.Context) {
	ctx, user := c.Request.Context(), h.User(c).UserID
	unread, err := h.Notices.Unread(ctx, user)
	if err != nil {
		internal(c, "取公告的未读数失败", err)
		return
	}
	on, err := h.Settings.WorkbenchLogin(ctx)
	if err != nil {
		internal(c, "取统一认证的设置失败", err)
		return
	}
	systems, err := h.Systems.OnWorkbench(ctx, user, 0)
	if err != nil {
		internal(c, "取工作台上的接入系统失败", err)
		return
	}
	builtin := func(key, name, desc string) protocol.WorkbenchApp {
		return protocol.WorkbenchApp{Kind: protocol.WorkbenchKindBuiltin, Key: key, Name: name, Desc: desc, Available: true}
	}
	notices := builtin(protocol.WorkbenchBuiltinNotices, "公告", "单位和部门公告")
	notices.Badge = unread
	ai := builtin(protocol.WorkbenchBuiltinAI, "AI 助手", "问答、写作和文件库问答")
	if st, err := h.AI.Status(ctx, user); err != nil { // AI 出错不影响别的功能
		slog.ErrorContext(ctx, "取 AI 助手的状态失败", "err", err)
		ai.Available, ai.UnavailableMsg = false, "AI 助手暂不可用，请稍后再试"
	} else {
		ai.Available, ai.UnavailableMsg = st.Available, st.Msg
	}
	items := []protocol.WorkbenchApp{notices, builtin(protocol.WorkbenchBuiltinSpaces, "文件库", "部门和群的文件空间"), ai}
	for _, a := range systems {
		items = append(items, protocol.WorkbenchApp{Kind: protocol.WorkbenchKindSSO, AppID: a.ID, Name: a.Name, Desc: a.Desc, IconURL: a.IconURL, HomeURL: a.HomeURL, Available: true})
	}
	c.JSON(http.StatusOK, protocol.WorkbenchAppsResponse{Items: items, PasswordlessEnabled: on})
}

// loginCode 换取一次性登录码。每次都重新检查开关、应用和可登录范围。
func (h *Handler) loginCode(c *gin.Context) {
	ctx, who := c.Request.Context(), h.User(c)
	on, err := h.Settings.WorkbenchLogin(ctx)
	if err != nil {
		internal(c, "取统一认证的设置失败", err)
		return
	}
	if !on {
		httpapi.WriteError(c, http.StatusForbidden, protocol.Error{Code: protocol.CodeFeatureDisabled, Msg: "系统管理员已关闭“从工作台免密打开”"})
		return
	}
	if h.rl != nil && !h.rl.Check(c, limitCode, strconv.FormatInt(who.UserID, 10)) {
		return
	}
	var systems []protocol.OpenApp
	if id, err := strconv.ParseInt(c.Param("app_id"), 10, 64); err == nil && id > 0 {
		if systems, err = h.Systems.OnWorkbench(ctx, who.UserID, id); err != nil {
			internal(c, "取工作台上的接入系统失败", err)
			return
		}
	}
	if len(systems) == 0 { // 不说明是没有这个系统、停用了还是没有权限
		httpapi.WriteError(c, http.StatusNotFound, protocol.Error{Code: protocol.CodeNotFound, Msg: "无法打开这个系统"})
		return
	}
	app := systems[0]
	code, openURL, err := h.Codes.IssueWorkbenchCode(c.Request, sso.WorkbenchCode{UserID: who.UserID, AppID: app.ID, DeviceID: who.DeviceID, IP: c.ClientIP()})
	if err != nil {
		internal(c, "签发登录码失败", err)
		return
	}
	h.Auditor.Record(ctx, auth.AuditEntry{Action: "workbench.login_code", ActorID: who.UserID, IP: c.ClientIP(), Target: fmt.Sprintf("app:%d", app.ID), TargetLabel: app.Name,
		Summary: fmt.Sprintf("从工作台打开“%s”，签发一次性登录码", app.Name), Detail: map[string]any{"app_id": app.ID, "device_id": who.DeviceID}})
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, protocol.WorkbenchLoginCodeResponse{Code: code, OpenURL: openURL, ExpiresIn: int(sso.WorkbenchCodeTTL / time.Second)})
}

func internal(c *gin.Context, what string, err error) {
	if httpapi.ClientGone(c, err) {
		return
	}
	slog.ErrorContext(c.Request.Context(), what, "err", err)
	httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
}
