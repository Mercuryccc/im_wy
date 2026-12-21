package org

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/kv"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

// 在线状态的三个接口（docs/api/http/org.md「GET /api/v1/org/presence」及后两节）。状态存在 Redis，
// 由网关在终端连上、心跳、断开时写入；这里只按可见性过滤后读出，以及写本人状态和本终端的空闲标记。

const (
	presenceMaxIDs  = 500 // 一次最多查 500 人（一个 500 人群）
	presenceNoteMax = 20  // 状态说明最多 20 字
)

var (
	limitPresence = ratelimit.PerMinute("org.presence", 60)
	limitIdle     = ratelimit.PerMinute("org.presence_idle", 10)
)

// Presences 是 Redis 里的在线状态（kv.Presences 实现）。
type Presences interface {
	Get(ctx context.Context, userIDs []int64, now time.Time) (map[int64]kv.Presence, error)
	SetManual(ctx context.Context, userID int64, status, note string) error
	SetIdle(ctx context.Context, userID int64, deviceID string, idle bool, now time.Time) error
}

// Presence 返回 ids 里对 viewer 可见的人和 viewer 本人的在线状态，按 ids 的顺序、去掉重复；
// 看不到的人（包括同在会话里但对你隐藏的人）、不存在的 ID 不在结果里。
func (s *Service) Presence(ctx context.Context, viewerID int64, ids []int64) (*protocol.OrgPresenceListResponse, error) {
	v, err := s.view(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	var want []int64
	for _, id := range ids {
		if !seen[id] && (id == viewerID || v.CanSee(id)) {
			seen[id] = true
			want = append(want, id)
		}
	}
	got, err := s.presences.Get(ctx, want, s.now())
	if err != nil {
		return nil, err
	}
	out := &protocol.OrgPresenceListResponse{Items: make([]protocol.OrgPresence, 0, len(want))}
	for _, id := range want {
		out.Items = append(out.Items, presenceView(id, got[id], id == viewerID))
	}
	return out, nil
}

func presenceView(id int64, p kv.Presence, self bool) protocol.OrgPresence {
	out := protocol.OrgPresence{UserID: id, Status: p.Status, Note: p.Note}
	if self { // manual 只在查询本人时返回
		out.Manual = &p.Manual
	}
	return out
}

// SetPresence 设置本人状态：busy、away 带说明保留 7 天，online 清除手动状态；返回设置后的本人状态。
func (s *Service) SetPresence(ctx context.Context, userID int64, req protocol.OrgSetPresenceRequest) (*protocol.OrgPresence, error) {
	switch req.Status {
	case protocol.OrgPresenceBusy, protocol.OrgPresenceAway:
		if utf8.RuneCountInString(req.Note) > presenceNoteMax {
			return nil, invalidRequest(map[string]string{"note": "too_long"})
		}
	case protocol.OrgPresenceOnline:
		req.Note = "" // 说明只在 busy、away 时有效
	case "":
		return nil, invalidRequest(map[string]string{"status": "required"})
	default:
		return nil, invalidRequest(map[string]string{"status": "invalid"})
	}
	if err := s.presences.SetManual(ctx, userID, req.Status, req.Note); err != nil {
		return nil, err
	}
	got, err := s.presences.Get(ctx, []int64{userID}, s.now())
	if err != nil {
		return nil, err
	}
	p := presenceView(userID, got[userID], true)
	return &p, nil
}

// SetIdle 记本终端是否空闲。终端没连着 WebSocket 时什么也不做：空闲标记随连接清除，
// 也免得只调这个接口就让本人显示在线。
func (s *Service) SetIdle(ctx context.Context, userID int64, deviceID string, req protocol.OrgIdleRequest) error {
	if req.Idle == nil {
		return invalidRequest(map[string]string{"idle": "required"})
	}
	if s.online == nil || !s.online(deviceID) {
		return nil
	}
	return s.presences.SetIdle(ctx, userID, deviceID, *req.Idle, s.now())
}

// ---- HTTP ----

func (h *Handler) registerPresence(g *gin.RouterGroup, byUser func(*gin.Context) string) {
	byDevice := func(c *gin.Context) string { return h.deviceID(c) }
	g.GET("/presence", h.rl.By(limitPresence, byUser), h.presence)
	g.PUT("/presence/me", h.rl.By(limitUpdate, byUser), h.setPresence) // 与 PATCH /org/me 共用计数
	g.PUT("/presence/idle", h.rl.By(limitIdle, byDevice), h.setIdle)
}

func (h *Handler) presence(c *gin.Context) {
	raw := c.Query("user_ids")
	if raw == "" {
		h.fail(c, invalidRequest(map[string]string{"user_ids": "required"}))
		return
	}
	parts := strings.Split(raw, ",")
	if len(parts) > presenceMaxIDs {
		h.fail(c, invalidRequest(map[string]string{"user_ids": "too_many"}))
		return
	}
	ids := make([]int64, 0, len(parts))
	for _, p := range parts {
		id, err := strconv.ParseInt(p, 10, 64)
		if err != nil || id <= 0 {
			h.fail(c, invalidRequest(map[string]string{"user_ids": "invalid"}))
			return
		}
		ids = append(ids, id)
	}
	resp, err := h.svc.Presence(c.Request.Context(), h.userID(c), ids)
	h.reply(c, resp, err)
}

// bindJSON 读不超过 maxBodyBytes 的 JSON 请求体；失败时已写好错误响应，返回 false。
func (h *Handler) bindJSON(c *gin.Context, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		h.fail(c, &Error{Status: http.StatusRequestEntityTooLarge, Body: protocol.Error{Code: protocol.CodePayloadTooLarge, Msg: "请求内容太大"}})
	case err != nil:
		h.fail(c, invalidRequest(map[string]string{"body": "unreadable"}))
	case json.Unmarshal(body, v) != nil:
		h.fail(c, invalidRequest(map[string]string{"body": "invalid_json"}))
	default:
		return true
	}
	return false
}

func (h *Handler) setPresence(c *gin.Context) {
	var req protocol.OrgSetPresenceRequest
	if !h.bindJSON(c, &req) {
		return
	}
	resp, err := h.svc.SetPresence(c.Request.Context(), h.userID(c), req)
	h.reply(c, resp, err)
}

func (h *Handler) setIdle(c *gin.Context) {
	var req protocol.OrgIdleRequest
	if !h.bindJSON(c, &req) {
		return
	}
	if err := h.svc.SetIdle(c.Request.Context(), h.userID(c), h.deviceID(c), req); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
