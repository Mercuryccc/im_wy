package im

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

// Handler 是 /api/v1/convs 的 HTTP 层（docs/api/http/convs.md）：只做参数绑定和响应，业务在 Service。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
	userID       func(*gin.Context) int64
	log          *slog.Logger
}

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，userID 从请求上下文取当前用户（都由 auth 提供）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc, userID func(*gin.Context) int64) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin, userID: userID, log: svc.log}
}

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	g := r.Group("/api/v1/convs", h.requireLogin)
	g.GET("/:conv_id", h.conv)
}

// fail 写失败响应：业务错误按它的状态和错误码；其他错误记服务日志后回 500 internal。
func (h *Handler) fail(c *gin.Context, err error) {
	var e *Error
	if errors.As(err, &e) {
		httpapi.WriteError(c, e.Status, e.Body)
		return
	}
	h.log.ErrorContext(c.Request.Context(), "convs request failed", "path", c.FullPath(), "err", err)
	httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
}

func (h *Handler) reply(c *gin.Context, status int, v any, err error) {
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(status, v)
}

func (h *Handler) conv(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("conv_id"), 10, 64)
	if err != nil || id <= 0 {
		h.fail(c, errConvNotFound())
		return
	}
	resp, err := h.svc.Conv(c.Request.Context(), h.userID(c), id)
	h.reply(c, http.StatusOK, resp, err)
}
