package org

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

const maxBodyBytes = 16 << 10 // PATCH /org/me 的请求体上限

// Handler 是 /api/v1/org 的 HTTP 层：只做参数绑定和响应，业务在 Service。
// 头像（等「文件与截图 · 文件上传、加密存储与下载」）和在线状态（「即时通讯 · 网关、会话与消息写入」）还没有。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
	userID       func(*gin.Context) int64
	log          *slog.Logger
	rl           *ratelimit.Limiter
}

// SetLimiter 接上频率限制；不接时不限频。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// 频率限制（docs/api/http/org.md「频率限制」），都按用户计数；同一行的接口共用一个计数。
// 在线状态和头像的几行由提供那些接口的交付项接上。
var (
	limitSync   = ratelimit.PerMinute("org.sync", 30)
	limitRead   = ratelimit.PerMinute("org.read", 120)
	limitUpdate = ratelimit.PerMinute("org.update_me", 10)
)

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，userID 从请求上下文取当前用户（都由 auth 提供）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc, userID func(*gin.Context) int64) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin, userID: userID, log: svc.log}
}

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	byUser := func(c *gin.Context) string { return strconv.FormatInt(h.userID(c), 10) }
	read := h.rl.By(limitRead, byUser)
	g := r.Group("/api/v1/org", h.requireLogin)
	g.GET("/contacts/sync", h.rl.By(limitSync, byUser), h.sync)
	g.GET("/depts", read, h.depts)
	g.GET("/depts/:dept_id/members", read, h.deptMembers)
	g.GET("/users/:user_id", read, h.user)
	g.GET("/me", read, h.me)
	g.PATCH("/me", h.rl.By(limitUpdate, byUser), h.updateMe)
}

// fail 写失败响应：业务错误按它的状态和错误码；其他错误记服务日志后回 500 internal，不把细节给客户端。
func (h *Handler) fail(c *gin.Context, err error) {
	var e *Error
	if errors.As(err, &e) {
		httpapi.WriteError(c, e.Status, e.Body)
		return
	}
	h.log.ErrorContext(c.Request.Context(), "org request failed", "path", c.FullPath(), "err", err)
	httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
}

func (h *Handler) reply(c *gin.Context, v any, err error) {
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, v)
}

// pathID 读路径里的 ID；不是正整数时按对象不存在处理。
func pathID(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	return id, err == nil && id > 0
}

func (h *Handler) sync(c *gin.Context) {
	resp, err := h.svc.Sync(c.Request.Context(), h.userID(c), c.Query("since"))
	if err != nil {
		h.fail(c, err)
		return
	}
	writeJSONGzip(c, resp)
}

// writeJSONGzip 写 200 JSON；客户端带 Accept-Encoding: gzip 时压缩（通讯录全量约 150 KB，压缩后约 40 KB）。
func writeJSONGzip(c *gin.Context, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	c.Header("Vary", "Accept-Encoding")
	c.Header("Content-Type", "application/json; charset=utf-8")
	if !acceptsGzip(c.GetHeader("Accept-Encoding")) {
		c.Status(http.StatusOK)
		_, _ = c.Writer.Write(body)
		return
	}
	c.Header("Content-Encoding", "gzip")
	c.Status(http.StatusOK)
	zw := gzip.NewWriter(c.Writer)
	_, _ = zw.Write(body)
	_ = zw.Close()
}

func acceptsGzip(h string) bool {
	for _, part := range strings.Split(h, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") && strings.ReplaceAll(strings.TrimSpace(params), " ", "") != "q=0" {
			return true
		}
	}
	return false
}

func (h *Handler) depts(c *gin.Context) {
	resp, err := h.svc.Depts(c.Request.Context(), h.userID(c))
	h.reply(c, resp, err)
}

func (h *Handler) deptMembers(c *gin.Context) {
	id, ok := pathID(c, "dept_id")
	if !ok {
		h.fail(c, notFound("部门不存在"))
		return
	}
	var q protocol.OrgDeptMembersQuery
	if err := c.ShouldBindQuery(&q); err != nil {
		h.fail(c, invalidRequest(map[string]string{"query": "invalid"}))
		return
	}
	resp, err := h.svc.DeptMembers(c.Request.Context(), h.userID(c), id, q)
	h.reply(c, resp, err)
}

func (h *Handler) user(c *gin.Context) {
	id, ok := pathID(c, "user_id")
	if !ok {
		h.fail(c, notFound("人员不存在"))
		return
	}
	resp, err := h.svc.User(c.Request.Context(), h.userID(c), id)
	h.reply(c, resp, err)
}

func (h *Handler) me(c *gin.Context) {
	resp, err := h.svc.Me(c.Request.Context(), h.userID(c))
	h.reply(c, resp, err)
}

func (h *Handler) updateMe(c *gin.Context) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		httpapi.WriteError(c, http.StatusRequestEntityTooLarge, protocol.Error{Code: protocol.CodePayloadTooLarge, Msg: "请求内容太大"})
		return
	case err != nil:
		h.fail(c, invalidRequest(map[string]string{"body": "unreadable"}))
		return
	}
	var req protocol.OrgUpdateMeRequest
	if err := json.Unmarshal(body, &req); err != nil {
		h.fail(c, invalidRequest(map[string]string{"body": "invalid_json"}))
		return
	}
	resp, err := h.svc.UpdateMe(c.Request.Context(), h.userID(c), req)
	h.reply(c, resp, err)
}
