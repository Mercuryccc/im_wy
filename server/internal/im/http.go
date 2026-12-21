package im

import (
	"encoding/json"
	"errors"
	"io"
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
	g.POST("/direct", h.direct)
	g.POST("/groups", h.createGroup)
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

// maxBodyBytes 是请求体上限：建群时 500 个成员 ID 也远小于它。
const maxBodyBytes = 64 << 10

// bindJSON 读请求体，和 org 模块一样：太大回 413 payload_too_large，不是合法 JSON 回 400 invalid_request。
func (h *Handler) bindJSON(c *gin.Context, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		h.fail(c, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求内容太大", nil))
	case err != nil:
		h.fail(c, invalid("body", "unreadable"))
	case json.Unmarshal(body, v) != nil:
		h.fail(c, invalid("body", "invalid_json"))
	default:
		return true
	}
	return false
}

func (h *Handler) direct(c *gin.Context) {
	var req protocol.ConvDirectRequest
	if !h.bindJSON(c, &req) {
		return
	}
	conv, created, err := h.svc.Direct(c.Request.Context(), h.userID(c), req.UserID)
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	h.reply(c, status, conv, err)
}

func (h *Handler) createGroup(c *gin.Context) {
	var req protocol.ConvCreateGroupRequest
	if !h.bindJSON(c, &req) {
		return
	}
	conv, err := h.svc.CreateGroup(c.Request.Context(), h.userID(c), req)
	h.reply(c, http.StatusCreated, conv, err)
}
