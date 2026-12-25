package search

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

const (
	kbPageDefault = 50
	kbPageMax     = 200
	kbRetryBatch  = 500
	kbBodyMax     = 256 << 10
)

// KBAdmin 是后台的知识库索引状态、重试和重建（docs/api/http/ai.md「知识库索引」），只有系统管理员能用。
type KBAdmin struct {
	DB       *sql.DB
	Registry *task.Registry
	// Names 给出空间名称，由 space.Service.Names 实现。
	Names    func(ctx context.Context, ids []int64) (map[int64]string, error)
	Auditor  auth.Auditor
	Sysadmin []gin.HandlerFunc
	User     func(*gin.Context) auth.Principal

	mu         sync.Mutex // 两个人同时点重建时只建一次
	retryBatch int        // 重试时一个事务里几个文件，0 是 kbRetryBatch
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
	g.POST("/jobs/retry", handle(k.retry))
	g.POST("/rebuild", handle(k.rebuild))
}

func (k *KBAdmin) stats(ctx context.Context) (*protocol.AIKBStats, error) {
	q := db.New(k.DB)
	rows, err := q.IndexJobCounts(ctx)
	if err != nil {
		return nil, err
	}
	out := &protocol.AIKBStats{Available: k.ready() == nil}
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
	out.Rebuilding, out.RebuildStartedAt, out.RebuildStatus = last.Status == protocol.MonitorRunRunning, &last.StartedAt, last.Status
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
		if r.Kind != protocol.SpaceKindDept { // 系统管理员也看不到个人空间、群空间里有哪些文件（spaces.md）
			r.Name = ""
		}
		out.Items = append(out.Items, protocol.AIKBJob{FileID: r.FileID, FileName: r.Name, Space: protocol.AISpaceRef{ID: r.SpaceID, Name: names[r.SpaceID]},
			Status: r.Status, SkipReason: r.SkipReason, Chunks: int(r.Chunks), Error: r.Error, UpdatedAt: r.UpdatedAt.UTC()})
	}
	return out, err
}

// retry 把失败的文件重新排队：没转成、没抽出文字的从那一步重来。请求体可以不带，表示全部。
func (k *KBAdmin) retry(c *gin.Context) (any, error) {
	if err := k.ready(); err != nil {
		return nil, err
	}
	ctx := c.Request.Context()
	var req protocol.AIKBRetryRequest
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, kbBodyMax))
	if err != nil || len(body) > 0 && json.Unmarshal(body, &req) != nil {
		return nil, invalidFields(map[string]string{"body": "invalid_json"})
	}
	failed, err := db.New(k.DB).FailedIndexJobs(ctx)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, r := range failed {
		if len(req.FileIDs) == 0 || slices.Contains(req.FileIDs, r.FileID) {
			ids = append(ids, r.EntryID)
		}
	}
	var queued int64
	for part := range slices.Chunk(ids, cmp.Or(k.retryBatch, kbRetryBatch)) {
		var n int64
		if n, err = k.requeue(ctx, part); err != nil {
			break
		}
		queued += n
	}
	if queued > 0 { // 中途出错时，前面几批已经生效，照样记日志
		k.record(c, "ai.kb.retry", fmt.Sprintf("重试知识库里失败的 %d 个文件", queued), queued)
	}
	return protocol.AIKBQueuedResponse{Queued: queued}, err
}

func (k *KBAdmin) requeue(ctx context.Context, entries []int64) (int64, error) {
	tx, err := k.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	q, now := db.New(tx), time.Now().UTC()
	if err := q.RetryBlobTexts(ctx, entries); err != nil {
		return 0, err
	}
	n, err := q.RetryIndexJobs(ctx, db.RetryIndexJobsParams{Now: now, Ids: entries})
	if err != nil {
		return 0, err
	}
	for part := range slices.Chunk(entries, kbBatch) {
		if _, err := task.Enqueue(ctx, tx, KindKB, kbJob{Entries: part}, now); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

// rebuild 发起一次重建，由 im-worker 执行；返回要处理的文件数。
func (k *KBAdmin) rebuild(c *gin.Context) (any, error) {
	if err := k.ready(); err != nil {
		return nil, err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	ctx, q := c.Request.Context(), db.New(k.DB)
	last, err := q.LastKBRebuild(ctx)
	if err == nil && last.Status == protocol.MonitorRunRunning {
		return nil, fail(http.StatusConflict, protocol.CodeConflict, "正在全量重建，请等它完成", nil)
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	n, err := q.KBFileCount(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := task.TriggerJob(ctx, k.DB, k.Registry, protocol.MonitorJobAIKBRebuild, protocol.MonitorTriggerManual, k.User(c).UserID, time.Now()); err != nil {
		return nil, err
	}
	k.record(c, "ai.kb.rebuild", fmt.Sprintf("发起知识库全量重建，共 %d 个文件", n), n)
	return protocol.AIKBQueuedResponse{Queued: n}, nil
}

// ready 检查服务端有没有接上 Elasticsearch：没接时没有知识库。
func (k *KBAdmin) ready() error {
	if !slices.ContainsFunc(k.Registry.Jobs(), func(j task.Job) bool { return j.Kind == protocol.MonitorJobAIKBRebuild }) {
		return fail(http.StatusServiceUnavailable, protocol.CodeUnavailable, "没有接上搜索服务，知识库不可用", nil)
	}
	return nil
}

func (k *KBAdmin) record(c *gin.Context, action, summary string, files int64) {
	who := k.User(c)
	k.Auditor.Record(c.Request.Context(), auth.AuditEntry{Action: action, ActorID: who.UserID, Role: protocol.AuditActorSysadmin, IP: c.ClientIP(),
		Summary: summary, Detail: map[string]any{"files": files}})
}
