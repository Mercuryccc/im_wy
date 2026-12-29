package im

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

// Handler 是 /api/v1/convs（docs/api/http/convs.md）和 /api/v1/ai/chats（docs/api/http/ai.md「AI 对话」）的 HTTP 层：
// 只做参数绑定和响应，业务在 Service。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
	userID       func(*gin.Context) int64
	rl           *ratelimit.Limiter
	log          *slog.Logger
}

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，userID 从请求上下文取当前用户（都由 auth 提供）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc, userID func(*gin.Context) int64) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin, userID: userID, log: svc.log}
}

// SetLimiter 接上按 Redis 计数的并发限制；不设时不限制。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

const writeConcurrency = 6 // 每人同时进行的改会话、转发请求：每个占一条数据库连接，同一个会话的还要排队

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	g := r.Group("/api/v1/convs", h.requireLogin)
	writes := h.rl.ConcurrentBy("conv.write", writeConcurrency, time.Minute, func(c *gin.Context) string { return strconv.FormatInt(h.userID(c), 10) })
	w := g.Group("", writes)
	g.POST("/direct", h.direct) // 客户端转发给几个人时同时打开最多 9 个单聊，而且不用等别的写入，不限
	w.POST("/groups", h.createGroup)
	g.POST("/self", h.self)
	g.GET("/common-groups", h.commonGroups)
	g.GET("/:conv_id", h.conv)
	w.PATCH("/:conv_id", h.updateGroup)
	g.GET("/:conv_id/members", h.members)
	w.POST("/:conv_id/members", h.addMembers)
	w.DELETE("/:conv_id/members/:user_id", h.removeMember)
	w.PUT("/:conv_id/admins/:user_id", h.setAdmin(true))
	w.DELETE("/:conv_id/admins/:user_id", h.setAdmin(false))
	w.POST("/:conv_id/transfer-owner", h.transferOwner)
	w.POST("/:conv_id/leave", h.noContent((*Service).Leave))
	w.POST("/:conv_id/dissolve", h.noContent((*Service).Dissolve))
	g.GET("/:conv_id/messages", h.history)
	g.GET("/:conv_id/reads", h.reads)
	g.GET("/:conv_id/files", h.files)
	w.POST("/:conv_id/forward", h.forward)
	w.POST("/:conv_id/messages/:msg_id/remind", h.remind)
	w.PATCH("/:conv_id/settings", h.settings)

	r.POST("/api/v1/ai/forward", h.requireLogin, writes, h.forwardAI)
	r.GET("/api/v1/ai/chats", h.requireLogin, h.aiChats)
	a := r.Group("/api/v1/ai/chats", h.requireLogin, writes)
	a.POST("", h.newAIChat)
	a.PATCH("/:conv_id", h.renameAIChat)
	a.DELETE("/:conv_id", h.noContent((*Service).DeleteAIChat))
}

// fail 写失败响应：业务错误按它的状态和错误码；其他错误记服务日志后回 500 internal。
func (h *Handler) fail(c *gin.Context, err error) {
	var e *Error
	if errors.As(err, &e) {
		if v, ok := e.Body.Details["retry_after"].(int); ok && e.Status == http.StatusTooManyRequests {
			c.Header("Retry-After", strconv.Itoa(v))
		}
		httpapi.WriteError(c, e.Status, e.Body)
		return
	}
	if httpapi.ClientGone(c, err) {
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

// convID 取路径里的会话 ID；不是正整数时回 not_found（和不存在的会话一样）。
func (h *Handler) convID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("conv_id"), 10, 64)
	if err != nil || id <= 0 {
		h.fail(c, errConvNotFound())
		return 0, false
	}
	return id, true
}

func (h *Handler) conv(c *gin.Context) {
	id, ok := h.convID(c)
	if !ok {
		return
	}
	resp, err := h.svc.Conv(c.Request.Context(), h.userID(c), id)
	h.reply(c, http.StatusOK, resp, err)
}

// history 是 GET /api/v1/convs/{conv_id}/messages：按 before_seq、limit 向上翻页，或用 msg_ids 按 ID 取。
func (h *Handler) history(c *gin.Context) {
	id, ok := h.convID(c)
	if !ok {
		return
	}
	if err := h.svc.rateLimit(c.Request.Context(), "conv.history", strconv.FormatInt(h.userID(c), 10), limitHistory, "请求得太快了，请稍后再试"); err != nil {
		h.fail(c, err)
		return
	}
	q := c.Request.URL.Query()
	if raw, has := q["msg_ids"]; has {
		if q.Has("before_seq") || q.Has("limit") {
			h.fail(c, invalid("msg_ids", "conflict"))
			return
		}
		ids, err := parseMsgIDs(strings.Join(raw, ","))
		if err != nil {
			h.fail(c, err)
			return
		}
		resp, err := h.svc.MessagesByID(c.Request.Context(), h.userID(c), id, ids)
		h.reply(c, http.StatusOK, resp, err)
		return
	}
	before, ok1 := positiveParam(q.Get("before_seq"), math.MaxInt64)
	limit, ok2 := positiveParam(q.Get("limit"), historyMax)
	switch {
	case !ok1:
		h.fail(c, invalid("before_seq", "invalid"))
	case !ok2:
		h.fail(c, invalid("limit", "invalid"))
	default:
		resp, err := h.svc.History(c.Request.Context(), h.userID(c), id, before, int(limit))
		h.reply(c, http.StatusOK, resp, err)
	}
}

// positiveParam 解析可不填的正整数参数：空字符串为 0；不是 1 到 upper 的整数时 ok 为 false。
func positiveParam(v string, upper int64) (int64, bool) {
	if v == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil && n > 0 && n <= upper
}

// parseMsgIDs 解析逗号分隔的消息 ID：1 到 50 个，都是 UUID。
func parseMsgIDs(v string) ([]MsgID, error) {
	parts := strings.Split(v, ",")
	if v == "" || len(parts) > historyIDsMax {
		return nil, invalid("msg_ids", "invalid")
	}
	ids := make([]MsgID, 0, len(parts))
	for _, p := range parts {
		id, ok := ParseMsgID(strings.TrimSpace(p))
		if !ok {
			return nil, invalid("msg_ids", "invalid")
		}
		ids = append(ids, id)
	}
	return ids, nil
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
	h.replyConv(c, conv, created, err)
}

// replyConv 回一个会话：新建的 201，原来就有的 200。
func (h *Handler) replyConv(c *gin.Context, conv *protocol.Conv, created bool, err error) {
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

func (h *Handler) reads(c *gin.Context) {
	id, ok := h.convID(c)
	if !ok {
		return
	}
	resp, err := h.svc.Reads(c.Request.Context(), h.userID(c), id)
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) settings(c *gin.Context) {
	id, ok := h.convID(c)
	var req protocol.ConvSettingsRequest
	if !ok || !h.bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.SetSettings(c.Request.Context(), h.userID(c), id, req)
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) self(c *gin.Context) {
	conv, created, err := h.svc.SelfConv(c.Request.Context(), h.userID(c))
	h.replyConv(c, conv, created, err)
}

func (h *Handler) aiChats(c *gin.Context) {
	limit, ok := positiveParam(c.Query("limit"), chatsPageMax)
	if !ok {
		h.fail(c, invalid("limit", "invalid"))
		return
	}
	resp, err := h.svc.AIChats(c.Request.Context(), h.userID(c), protocol.AIChatListQuery{Cursor: c.Query("cursor"), Limit: int(limit)})
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) forwardAI(c *gin.Context) {
	var req protocol.AIForwardRequest
	if !h.bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.ForwardAI(c.Request.Context(), h.userID(c), req)
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) newAIChat(c *gin.Context) {
	conv, created, err := h.svc.NewAIChat(c.Request.Context(), h.userID(c))
	h.replyConv(c, conv, created, err)
}

func (h *Handler) renameAIChat(c *gin.Context) {
	id, ok := h.convID(c)
	var req protocol.AIChatUpdateRequest
	if !ok || !h.bindJSON(c, &req) {
		return
	}
	conv, err := h.svc.RenameAIChat(c.Request.Context(), h.userID(c), id, req.Title)
	h.reply(c, http.StatusOK, conv, err)
}

func (h *Handler) commonGroups(c *gin.Context) {
	other, ok := positiveParam(c.Query("user_id"), math.MaxInt64)
	if !ok {
		other = 0
	}
	resp, err := h.svc.CommonGroups(c.Request.Context(), h.userID(c), other)
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) updateGroup(c *gin.Context) {
	id, ok := h.convID(c)
	var req protocol.ConvUpdateRequest
	if !ok || !h.bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.UpdateGroup(c.Request.Context(), h.userID(c), id, req)
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) members(c *gin.Context) {
	id, ok := h.convID(c)
	if !ok {
		return
	}
	resp, err := h.svc.Members(c.Request.Context(), h.userID(c), id)
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) addMembers(c *gin.Context) {
	id, ok := h.convID(c)
	var req protocol.ConvAddMembersRequest
	if !ok || !h.bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.AddMembers(c.Request.Context(), h.userID(c), id, req)
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) removeMember(c *gin.Context) {
	id, ok := h.convID(c)
	if !ok {
		return
	}
	target, _ := strconv.ParseInt(c.Param("user_id"), 10, 64) // 不是数字时为 0，由 Service 回 invalid_request
	if err := h.svc.RemoveMember(c.Request.Context(), h.userID(c), id, target); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// done 写 204 或失败响应。
func (h *Handler) done(c *gin.Context, err error) {
	if err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) setAdmin(on bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := h.convID(c)
		if !ok {
			return
		}
		target, _ := strconv.ParseInt(c.Param("user_id"), 10, 64)
		h.done(c, h.svc.SetAdmin(c.Request.Context(), h.userID(c), id, target, on))
	}
}

func (h *Handler) transferOwner(c *gin.Context) {
	id, ok := h.convID(c)
	var req protocol.ConvTransferOwnerRequest
	if !ok || !h.bindJSON(c, &req) {
		return
	}
	h.done(c, h.svc.TransferOwner(c.Request.Context(), h.userID(c), id, req))
}

// noContent 包装只需要会话 ID、成功回 204 的操作（退群、解散）。
func (h *Handler) noContent(op func(*Service, context.Context, int64, int64) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		if id, ok := h.convID(c); ok {
			h.done(c, op(h.svc, c.Request.Context(), h.userID(c), id))
		}
	}
}

func (h *Handler) remind(c *gin.Context) {
	id, ok := h.convID(c)
	if !ok {
		return
	}
	var req protocol.MsgRemindRequest
	if c.Request.ContentLength != 0 && !h.bindJSON(c, &req) { // 请求体可以不带
		return
	}
	resp, err := h.svc.Remind(c.Request.Context(), h.userID(c), id, c.Param("msg_id"), req)
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) files(c *gin.Context) {
	id, ok := h.convID(c)
	if !ok {
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "0"))
	if err != nil {
		h.fail(c, invalid("limit", "invalid"))
		return
	}
	resp, err := h.svc.Files(c.Request.Context(), h.userID(c), id, protocol.ConvFilesQuery{Limit: limit, Cursor: c.Query("cursor")})
	h.reply(c, http.StatusOK, resp, err)
}

func (h *Handler) forward(c *gin.Context) {
	id, ok := h.convID(c)
	if !ok {
		return
	}
	var req protocol.ConvForwardRequest
	if !h.bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.Forward(c.Request.Context(), h.userID(c), id, req)
	h.reply(c, http.StatusOK, resp, err)
}
