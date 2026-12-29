package notice

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

const maxBodyBytes = 1 << 20 // 请求体上限

// Handler 是 /api/v1/notices 的 HTTP 层（docs/api/http/notices.md）：只做参数绑定和响应，业务在 Service。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
	actor        func(*gin.Context) Actor
	rl           *ratelimit.Limiter
}

// Actor 是发起操作的人、他用的终端、来源 IP 和他连的服务器地址（写进卡片的“查看全文”）。
type Actor struct {
	UserID   int64
	DeviceID string
	IP       string
	Server   string
}

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，principal 从请求上下文取当前用户和终端（都由 auth 提供），
// server 返回服务器地址，如 https://im.example.local（由 ca 提供）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc, principal func(*gin.Context) (int64, string), server func(*http.Request) string) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin, actor: func(c *gin.Context) Actor {
		id, device := principal(c)
		return Actor{UserID: id, DeviceID: device, IP: c.ClientIP(), Server: server(c.Request)}
	}}
}

// SetLimiter 接上按 Redis 计数的并发限制；不设时不限制。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

const writeConcurrency = 6 // 每人同时进行的写请求：每个占一条数据库连接，同一条公告、同一人的草稿还要排队

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	g := r.Group("/api/v1/notices", h.requireLogin)
	w := g.Group("", h.rl.ConcurrentBy("notice.write", writeConcurrency, time.Minute, func(c *gin.Context) string { return strconv.FormatInt(h.actor(c).UserID, 10) }))
	g.GET("/compose-options", h.do(h.composeOptions))
	g.POST("/scope-count", h.do(h.scopeCount))
	g.GET("", h.do(h.list))
	w.POST("", h.do(h.publish))
	g.GET("/published", h.do(h.published))
	g.GET("/:notice_id", h.do(h.notice))
	g.GET("/:notice_id/stats", h.do(h.stats))
	g.GET("/:notice_id/recipients", h.do(h.recipients))
	w.POST("/:notice_id/remind", h.do(h.remind))
	w.POST("/:notice_id/recall", h.do(h.recall))
	w.POST("/:notice_id/read", h.do(func(c *gin.Context, a Actor) (int, any, error) { return h.read(c, a, false) }))
	w.POST("/:notice_id/ack", h.do(func(c *gin.Context, a Actor) (int, any, error) { return h.read(c, a, true) }))
	g.GET("/drafts", h.do(h.drafts))
	w.POST("/drafts", h.do(h.createDraft))
	g.GET("/drafts/:draft_id", h.do(h.draft))
	w.PUT("/drafts/:draft_id", h.do(h.updateDraft))
	w.DELETE("/drafts/:draft_id", h.do(h.deleteDraft))
}

// do 把返回状态、响应体和错误的处理函数包成 gin 的处理函数。业务错误按它的状态和错误码，其他错误记服务日志后回 500。
func (h *Handler) do(fn func(c *gin.Context, a Actor) (int, any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		status, body, err := fn(c, h.actor(c))
		var e *file.Error
		switch {
		case errors.As(err, &e):
			if v, ok := e.Body.Details["retry_after"].(int); ok {
				c.Header("Retry-After", strconv.Itoa(v))
			}
			httpapi.WriteError(c, e.Status, e.Body)
		case err != nil && httpapi.ClientGone(c, err): // 已经断开，不用再写响应
		case err != nil:
			h.svc.log.ErrorContext(c.Request.Context(), "notices request failed", "path", c.FullPath(), "err", err)
			httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
		case body == nil:
			c.Status(status)
		default:
			c.JSON(status, body)
		}
	}
}

// bindBody 读 JSON 请求体；没有请求体时 v 不变。
func bindBody(c *gin.Context, v any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "内容太多，请求不能超过 1 MB", nil)
	case err != nil:
		return invalid(map[string]string{"body": "unreadable"})
	case len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, v) != nil:
		return invalid(map[string]string{"body": "invalid_json"})
	}
	return nil
}

func (h *Handler) composeOptions(c *gin.Context, a Actor) (int, any, error) {
	resp, err := h.svc.ComposeOptions(c.Request.Context(), a.UserID)
	return http.StatusOK, resp, err
}

func (h *Handler) scopeCount(c *gin.Context, a Actor) (int, any, error) {
	var req protocol.NoticeScopeCountRequest
	if err := bindBody(c, &req); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.ScopeCount(c.Request.Context(), a.UserID, req.Scope)
	return http.StatusOK, resp, err
}

func bindQuery(c *gin.Context, v any) error {
	if c.ShouldBindQuery(v) != nil {
		return invalid(map[string]string{"query": "invalid"})
	}
	return nil
}

// pathID 取路径里的 ID；不是正整数时为 0，和不存在的一样处理。
func pathID(c *gin.Context, name string) int64 {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id < 0 {
		return 0
	}
	return id
}

func (h *Handler) drafts(c *gin.Context, a Actor) (int, any, error) {
	resp, err := h.svc.Drafts(c.Request.Context(), a.UserID)
	return http.StatusOK, resp, err
}

func (h *Handler) draft(c *gin.Context, a Actor) (int, any, error) {
	d, err := h.svc.Draft(c.Request.Context(), a.UserID, pathID(c, "draft_id"))
	return http.StatusOK, d, err
}

func (h *Handler) createDraft(c *gin.Context, a Actor) (int, any, error) {
	return h.saveDraft(c, a, 0, http.StatusCreated)
}

func (h *Handler) updateDraft(c *gin.Context, a Actor) (int, any, error) {
	id := pathID(c, "draft_id")
	if id == 0 {
		return 0, nil, errNoDraft()
	}
	return h.saveDraft(c, a, id, http.StatusOK)
}

func (h *Handler) saveDraft(c *gin.Context, a Actor, id int64, status int) (int, any, error) {
	var req protocol.NoticeDraftSaveRequest
	if err := bindBody(c, &req); err != nil {
		return 0, nil, err
	}
	d, err := h.svc.SaveDraft(c.Request.Context(), a, id, req)
	return status, d, err
}

func (h *Handler) deleteDraft(c *gin.Context, a Actor) (int, any, error) {
	return http.StatusNoContent, nil, h.svc.DeleteDraft(c.Request.Context(), a, pathID(c, "draft_id"))
}

func (h *Handler) publish(c *gin.Context, a Actor) (int, any, error) {
	var req protocol.NoticeCreateRequest
	if err := bindBody(c, &req); err != nil {
		return 0, nil, err
	}
	n, err := h.svc.Publish(c.Request.Context(), a, req)
	return http.StatusCreated, n, err
}

func (h *Handler) notice(c *gin.Context, a Actor) (int, any, error) {
	n, err := h.svc.Notice(c.Request.Context(), a.UserID, pathID(c, "notice_id"))
	return http.StatusOK, n, err
}

func (h *Handler) list(c *gin.Context, a Actor) (int, any, error) {
	var q protocol.NoticeListQuery
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.List(c.Request.Context(), a.UserID, q)
	return http.StatusOK, resp, err
}

func (h *Handler) published(c *gin.Context, a Actor) (int, any, error) {
	var q protocol.NoticePublishedQuery
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Published(c.Request.Context(), a.UserID, q)
	return http.StatusOK, resp, err
}

func (h *Handler) read(c *gin.Context, a Actor, ack bool) (int, any, error) {
	resp, err := h.svc.Read(c.Request.Context(), a, pathID(c, "notice_id"), ack)
	return http.StatusOK, resp, err
}

func (h *Handler) stats(c *gin.Context, a Actor) (int, any, error) {
	resp, err := h.svc.Stats(c.Request.Context(), a.UserID, pathID(c, "notice_id"))
	return http.StatusOK, resp, err
}

func (h *Handler) recipients(c *gin.Context, a Actor) (int, any, error) {
	var q protocol.NoticeRecipientsQuery
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Recipients(c.Request.Context(), a.UserID, pathID(c, "notice_id"), q)
	return http.StatusOK, resp, err
}

func (h *Handler) remind(c *gin.Context, a Actor) (int, any, error) {
	resp, err := h.svc.Remind(c.Request.Context(), a, pathID(c, "notice_id"))
	return http.StatusOK, resp, err
}

func (h *Handler) recall(c *gin.Context, a Actor) (int, any, error) {
	n, err := h.svc.Recall(c.Request.Context(), a, pathID(c, "notice_id"))
	return http.StatusOK, n, err
}
