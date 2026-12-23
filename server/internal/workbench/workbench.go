// Package workbench 是工作台的接口（docs/api/http/workbench.md）。
// 现在只列自带功能；接入系统和免密打开要用应用表和统一认证，等「开放平台与统一认证」做好后接上。
package workbench

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

// Notices 给出公告的角标，由 notice.Service 实现。
type Notices interface {
	Unread(ctx context.Context, userID int64) (int, error)
}

// Handler 是 /api/v1/workbench 的 HTTP 层。
type Handler struct {
	notices      Notices
	requireLogin gin.HandlerFunc
	userID       func(*gin.Context) int64
}

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，userID 从请求上下文取当前用户（都由 auth 提供）。
func NewHandler(notices Notices, requireLogin gin.HandlerFunc, userID func(*gin.Context) int64) *Handler {
	return &Handler{notices: notices, requireLogin: requireLogin, userID: userID}
}

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	r.GET("/api/v1/workbench/apps", h.requireLogin, h.apps)
}

func (h *Handler) apps(c *gin.Context) {
	unread, err := h.notices.Unread(c.Request.Context(), h.userID(c))
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "取工作台应用列表失败", "err", err)
		httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
		return
	}
	builtin := func(key, name, desc string) protocol.WorkbenchApp {
		return protocol.WorkbenchApp{Kind: protocol.WorkbenchKindBuiltin, Key: key, Name: name, Desc: desc, Available: true}
	}
	notices := builtin(protocol.WorkbenchBuiltinNotices, "公告", "单位和部门公告")
	notices.Badge = unread
	ai := builtin(protocol.WorkbenchBuiltinAI, "AI 助手", "问答、写作和文件库问答")
	ai.Available, ai.UnavailableMsg = false, "AI 助手暂不可用" // ai 模块还没有实现
	c.JSON(http.StatusOK, protocol.WorkbenchAppsResponse{Items: []protocol.WorkbenchApp{
		notices, builtin(protocol.WorkbenchBuiltinSpaces, "文件库", "部门和群的文件空间"), ai}})
}
