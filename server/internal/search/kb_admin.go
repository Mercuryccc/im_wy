package search

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	kbPageDefault = 50
	kbPageMax     = 200
)

// KBAdmin 是后台的知识库索引状态（docs/api/http/ai.md「知识库索引」），只有系统管理员能用。
type KBAdmin struct {
	DB *sql.DB
	// Names 给出空间名称，由 space.Service.Names 实现。
	Names    func(ctx context.Context, ids []int64) (map[int64]string, error)
	Sysadmin []gin.HandlerFunc
}

// Register 挂上路由，传给 httpapi.NewRouter。
func (k *KBAdmin) Register(r *gin.Engine) {
	h := &Handler{log: slog.Default()}
	handle := func(fn func(c *gin.Context) (any, error)) gin.HandlerFunc {
		return func(c *gin.Context) {
			v, err := fn(c)
			if err != nil {
				h.fail(c, err)
				return
			}
			c.JSON(http.StatusOK, v)
		}
	}
	g := r.Group("/api/v1/admin/ai/kb", k.Sysadmin...)
	g.GET("/stats", handle(func(c *gin.Context) (any, error) { return k.stats(c.Request.Context()) }))
	g.GET("/jobs", handle(k.jobs))
}

func (k *KBAdmin) stats(ctx context.Context) (*protocol.AIKBStats, error) {
	q := db.New(k.DB)
	rows, err := q.IndexJobCounts(ctx)
	if err != nil {
		return nil, err
	}
	out := &protocol.AIKBStats{}
	for _, r := range rows {
		switch r.Status {
		case protocol.AIKBDone:
			out.Done, out.Chunks = r.N, r.Chunks
		case protocol.AIKBPending:
			out.Pending, out.OldestPendingAt = r.N, &r.Oldest
		case protocol.AIKBFailed:
			out.Failed = r.N
		case protocol.AIKBSkipped:
			out.Skipped = r.N
		}
	}
	last, err := q.LastKBRebuild(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	out.Rebuilding, out.RebuildStartedAt = last.Status == protocol.MonitorRunRunning, &last.StartedAt
	return out, err
}

// kbCursor 是上一页最后一项。
type kbCursor struct {
	At int64 `json:"t"` // 毫秒
	ID int64 `json:"i"`
}

func (k *KBAdmin) jobs(c *gin.Context) (any, error) {
	ctx, bad := c.Request.Context(), map[string]string{}
	number := func(name string, limit int64) int64 {
		s := c.Query(name)
		n, err := strconv.ParseInt(s, 10, 64)
		if s != "" && (err != nil || n < 0 || n > limit) {
			bad[name] = "invalid"
		}
		return n
	}
	req := db.PageIndexJobsParams{Status: c.Query("status"), SpaceID: number("space_id", math.MaxInt64), CursorAt: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}
	limit := int(number("limit", kbPageMax))
	if limit == 0 {
		limit = kbPageDefault
	}
	if req.Status != "" && !slices.Contains([]string{protocol.AIKBPending, protocol.AIKBDone, protocol.AIKBFailed, protocol.AIKBSkipped}, req.Status) {
		bad["status"] = "invalid"
	}
	if s := c.Query("cursor"); s != "" {
		var cur kbCursor
		if b, err := base64.RawURLEncoding.DecodeString(s); err != nil || json.Unmarshal(b, &cur) != nil || cur.ID <= 0 {
			bad["cursor"] = "invalid"
		}
		req.CursorAt, req.CursorID = time.UnixMilli(cur.At).UTC(), cur.ID
	}
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	}
	req.Limit = int32(limit + 1) //nolint:gosec // 不超过 kbPageMax
	rows, err := db.New(k.DB).PageIndexJobs(ctx, req)
	if err != nil {
		return nil, err
	}
	out := &protocol.AIKBJobListResponse{Items: []protocol.AIKBJob{}}
	if len(rows) > limit {
		rows = rows[:limit]
		b, err := json.Marshal(kbCursor{rows[limit-1].UpdatedAt.UnixMilli(), rows[limit-1].EntryID})
		if err != nil {
			return nil, err
		}
		out.NextCursor = base64.RawURLEncoding.EncodeToString(b)
	}
	var ids []int64
	for _, r := range rows {
		if !slices.Contains(ids, r.SpaceID) {
			ids = append(ids, r.SpaceID)
		}
	}
	names, err := k.Names(ctx, ids)
	for _, r := range rows {
		out.Items = append(out.Items, protocol.AIKBJob{FileID: r.FileID, FileName: r.Name, Space: protocol.AISpaceRef{ID: r.SpaceID, Name: names[r.SpaceID]},
			Status: r.Status, SkipReason: r.SkipReason, Chunks: int(r.Chunks), Error: r.Error, UpdatedAt: r.UpdatedAt.UTC()})
	}
	return out, err
}
