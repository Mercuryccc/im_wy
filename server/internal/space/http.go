package space

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

const (
	maxBodyBytes     = 64 << 10 // JSON 请求体上限
	writeConcurrency = 6        // 每人同时进行的写请求：每个占一条数据库连接，同一空间的还要排队
	writeHold        = time.Minute
)

// limitWrites 是每人的写请求。一次传很多小文件时每个文件都要登记一次，所以放得宽。
var limitWrites = ratelimit.PerMinute("space.writes", 600)

// Handler 是 /api/v1/spaces 的 HTTP 层（docs/api/http/spaces.md）：只做参数绑定和响应，业务在 Service。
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

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	g := r.Group("/api/v1/spaces", h.requireLogin)
	user := func(c *gin.Context) string { return strconv.FormatInt(h.userID(c), 10) }
	w := g.Group("", h.rl.ConcurrentBy("space.write", writeConcurrency, writeHold, user), h.rl.By(limitWrites, user))
	g.GET("", h.do(h.list))
	w.POST("", h.do(h.open))
	g.GET("/recent", h.do(h.recent))
	g.GET("/shared-with-me", h.do(h.sharedWithMe))
	g.GET("/quotas", h.do(h.quotas))
	g.GET("/:space_id", h.do(h.get))
	w.DELETE("/:space_id", h.do(h.deleteSpace))
	w.PUT("/:space_id/quota", h.do(h.setQuota))
	g.GET("/:space_id/entries/:entry_id/shares", h.do(h.shares))
	w.PUT("/:space_id/entries/:entry_id/shares", h.do(h.setShares))
	g.GET("/:space_id/entries", h.do(h.entries))
	g.GET("/:space_id/entries/:entry_id", h.do(h.entry))
	w.POST("/:space_id/dirs", h.do(h.mkdir))
	w.POST("/:space_id/files", h.do(h.addFile))
	g.GET("/:space_id/members", h.do(h.members))
	w.PATCH("/:space_id/members/:user_id", h.do(h.setMember))
	g.GET("/:space_id/trash", h.do(h.trash))
	w.DELETE("/:space_id/trash", h.do(h.emptyTrash))
	w.POST("/:space_id/trash/:entry_id/restore", h.do(h.restore))
	w.DELETE("/:space_id/trash/:entry_id", h.do(h.purge))
	g.GET("/:space_id/entries/:entry_id/versions", h.do(h.versions))
	w.POST("/:space_id/entries/:entry_id/versions/:version/restore", h.do(h.restoreVersion))
	w.PATCH("/:space_id/entries/:entry_id", h.do(h.rename))
	w.DELETE("/:space_id/entries/:entry_id", h.do(h.remove))
	w.POST("/:space_id/entries/:entry_id/move", h.do(h.move))
}

// do 把返回状态、响应体和错误的处理函数包成 gin 的处理函数。业务错误按它的状态和错误码，其他错误记服务日志后回 500。
func (h *Handler) do(fn func(c *gin.Context, a Actor) (int, any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		status, body, err := fn(c, Actor{UserID: h.userID(c), IP: c.ClientIP()})
		var e *file.Error
		switch {
		case errors.As(err, &e):
			if v, ok := e.Body.Details["retry_after"].(int); ok {
				c.Header("Retry-After", strconv.Itoa(v))
			}
			httpapi.WriteError(c, e.Status, e.Body)
		case err != nil && httpapi.ClientGone(c, err): // 已经断开，不用再写响应
		case err != nil:
			h.log.ErrorContext(c.Request.Context(), "spaces request failed", "path", c.FullPath(), "err", err)
			httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
		case body == nil:
			c.Status(status)
		default:
			c.JSON(status, body)
		}
	}
}

// pathID 取路径里的 ID；不是正整数时回 not_found，和不存在的一样。
func pathID(c *gin.Context, name string) (int64, error) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, errNotFound()
	}
	return id, nil
}

func bindQuery(c *gin.Context, v any) error {
	if c.ShouldBindQuery(v) != nil {
		return invalid("query", "invalid")
	}
	return nil
}

// bindBody 读 JSON 请求体，required 里的字段都要出现且不为 null。
func bindBody(c *gin.Context, v any, required ...string) error {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求内容太大", nil)
	} else if err != nil {
		return invalid("body", "unreadable")
	}
	if len(bytes.TrimSpace(raw)) == 0 && len(required) == 0 { // 请求体可空
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, v) != nil || json.Unmarshal(raw, &m) != nil {
		return invalid("body", "invalid_json")
	}
	fields := map[string]string{}
	for _, k := range required {
		if r, ok := m[k]; !ok || string(r) == "null" {
			fields[k] = "required"
		}
	}
	if len(fields) > 0 {
		return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
	}
	return nil
}

func (h *Handler) list(c *gin.Context, a Actor) (int, any, error) {
	var q protocol.SpaceListQuery
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.List(c.Request.Context(), a.UserID, q)
	return http.StatusOK, resp, err
}

func (h *Handler) open(c *gin.Context, a Actor) (int, any, error) {
	var req protocol.SpaceOpenRequest
	if err := bindBody(c, &req, "conv_id"); err != nil {
		return 0, nil, err
	}
	sp, err := h.svc.Open(c.Request.Context(), a, req.ConvID)
	return http.StatusCreated, sp, err
}

func (h *Handler) get(c *gin.Context, a Actor) (int, any, error) {
	id, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	sp, err := h.svc.Get(c.Request.Context(), a.UserID, id)
	return http.StatusOK, sp, err
}

func (h *Handler) entries(c *gin.Context, a Actor) (int, any, error) {
	id, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	var q protocol.SpaceEntriesQuery
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Entries(c.Request.Context(), a.UserID, id, q)
	return http.StatusOK, resp, err
}

// entryPath 取路径里的空间和目录项。
func entryPath(c *gin.Context) (spaceID, entryID int64, err error) {
	if spaceID, err = pathID(c, "space_id"); err == nil {
		entryID, err = pathID(c, "entry_id")
	}
	return spaceID, entryID, err
}

func (h *Handler) entry(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	e, err := h.svc.Entry(c.Request.Context(), a.UserID, spaceID, id)
	if err != nil {
		return 0, nil, err
	}
	scheme := "http" // im-server 自己终止 TLS，看连接是否 TLS
	if c.Request.TLS != nil {
		scheme = "https"
	}
	e.Link = fmt.Sprintf("%s://%s/spaces/%d/entries/%d", scheme, c.Request.Host, spaceID, id)
	return http.StatusOK, e, nil
}

func (h *Handler) mkdir(c *gin.Context, a Actor) (int, any, error) {
	spaceID, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	var req protocol.SpaceMkdirRequest
	if err := bindBody(c, &req, "parent_id", "name"); err != nil {
		return 0, nil, err
	}
	e, err := h.svc.Mkdir(c.Request.Context(), a, spaceID, req)
	return http.StatusCreated, e, err
}

func (h *Handler) rename(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	var req protocol.SpaceRenameRequest
	if err := bindBody(c, &req, "name"); err != nil {
		return 0, nil, err
	}
	e, err := h.svc.Rename(c.Request.Context(), a, spaceID, id, req)
	return http.StatusOK, e, err
}

func (h *Handler) move(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	var req protocol.SpaceMoveRequest
	if err := bindBody(c, &req, "parent_id"); err != nil {
		return 0, nil, err
	}
	e, err := h.svc.Move(c.Request.Context(), a, spaceID, id, req)
	return http.StatusOK, e, err
}

func (h *Handler) remove(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, h.svc.Delete(c.Request.Context(), a, spaceID, id)
}

func (h *Handler) addFile(c *gin.Context, a Actor) (int, any, error) {
	spaceID, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	var req protocol.SpaceAddFileRequest
	if err := bindBody(c, &req, "parent_id", "file_id"); err != nil {
		return 0, nil, err
	}
	e, created, err := h.svc.AddFile(c.Request.Context(), a, spaceID, req)
	if created {
		return http.StatusCreated, e, err
	}
	return http.StatusOK, e, err
}

func (h *Handler) versions(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Versions(c.Request.Context(), a.UserID, spaceID, id)
	return http.StatusOK, resp, err
}

func (h *Handler) restoreVersion(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	version, _ := strconv.ParseInt(c.Param("version"), 10, 32) // 不是数字的当作没有这个版本
	e, err := h.svc.RestoreVersion(c.Request.Context(), a, spaceID, id, int32(version))
	return http.StatusOK, e, err
}

func (h *Handler) trash(c *gin.Context, a Actor) (int, any, error) {
	spaceID, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	var q protocol.SpaceTrashQuery
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Trash(c.Request.Context(), a.UserID, spaceID, q)
	return http.StatusOK, resp, err
}

func (h *Handler) restore(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	var req protocol.SpaceRestoreRequest
	if err := bindBody(c, &req); err != nil {
		return 0, nil, err
	}
	e, err := h.svc.Restore(c.Request.Context(), a, spaceID, id, req)
	return http.StatusOK, e, err
}

func (h *Handler) purge(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, h.svc.Purge(c.Request.Context(), a, spaceID, id)
}

func (h *Handler) emptyTrash(c *gin.Context, a Actor) (int, any, error) {
	spaceID, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.EmptyTrash(c.Request.Context(), a, spaceID)
	return http.StatusOK, resp, err
}

func (h *Handler) shares(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Shares(c.Request.Context(), a.UserID, spaceID, id)
	return http.StatusOK, resp, err
}

func (h *Handler) setShares(c *gin.Context, a Actor) (int, any, error) {
	spaceID, id, err := entryPath(c)
	if err != nil {
		return 0, nil, err
	}
	var req protocol.SpaceSetSharesRequest
	if err := bindBody(c, &req, "items"); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.SetShares(c.Request.Context(), a, spaceID, id, req.Items)
	return http.StatusOK, resp, err
}

func (h *Handler) sharedWithMe(c *gin.Context, a Actor) (int, any, error) {
	resp, err := h.svc.SharedWithMe(c.Request.Context(), a.UserID)
	return http.StatusOK, resp, err
}

func (h *Handler) recent(c *gin.Context, a Actor) (int, any, error) {
	var q protocol.SpaceRecentQuery
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	limit, err := pageSize(q.Limit, recentDefault, recentMax)
	if err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Recent(c.Request.Context(), a.UserID, limit)
	return http.StatusOK, resp, err
}

func (h *Handler) members(c *gin.Context, a Actor) (int, any, error) {
	spaceID, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	var q protocol.SpaceMembersQuery
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Members(c.Request.Context(), a.UserID, spaceID, q)
	return http.StatusOK, resp, err
}

func (h *Handler) setMember(c *gin.Context, a Actor) (int, any, error) {
	spaceID, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	userID, err := pathID(c, "user_id")
	if err != nil {
		return 0, nil, err
	}
	var req protocol.SpaceSetMemberRequest
	if err := bindBody(c, &req, "perm"); err != nil {
		return 0, nil, err
	}
	m, err := h.svc.SetMember(c.Request.Context(), a, spaceID, userID, req.Perm)
	return http.StatusOK, m, err
}

func (h *Handler) quotas(c *gin.Context, a Actor) (int, any, error) {
	var q protocol.SpaceQuotaListQuery
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Quotas(c.Request.Context(), a.UserID, q)
	return http.StatusOK, resp, err
}

func (h *Handler) setQuota(c *gin.Context, a Actor) (int, any, error) {
	spaceID, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	var req protocol.SpaceSetQuotaRequest
	if err := bindBody(c, &req, "quota_bytes"); err != nil {
		return 0, nil, err
	}
	sp, err := h.svc.SetQuota(c.Request.Context(), a, spaceID, req.QuotaBytes)
	return http.StatusOK, sp, err
}

func (h *Handler) deleteSpace(c *gin.Context, a Actor) (int, any, error) {
	spaceID, err := pathID(c, "space_id")
	if err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, h.svc.DeleteSpace(c.Request.Context(), a, spaceID)
}
