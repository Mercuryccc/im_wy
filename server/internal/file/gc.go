package file

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 回收没有引用的 blob（技术设计「回收与容量」）：每天先记下没有文件记录引用的，记下满 24 小时仍没有人引用的才删。
// 02:00 的备份先导出数据库、再复制文件，宽限期让备份里引用到的文件都还在。

const (
	gcAt    = "03:30"
	gcBatch = 1000
	// gcGrace 比 24 小时略短：每天运行一次，前后差几秒时不用多等一天。
	gcGrace = 24*time.Hour - 10*time.Minute
)

// collect 是定时任务 blob_gc。
func (s *Service) collect(ctx context.Context, r *task.JobRun) (task.Result, error) {
	var sum gcTally // im-worker 中途停了、重新执行时接着数
	if len(r.Stats) > 0 {
		if err := json.Unmarshal(r.Stats, &sum); err != nil {
			return task.Result{}, err
		}
	}
	if err := s.markOrphans(ctx); err != nil {
		return task.Result{}, fmt.Errorf("查没有引用的 blob：%w", err)
	}
	before := sql.NullTime{Time: s.now().UTC().Add(-gcGrace), Valid: true}
	var failed error
	for failed == nil {
		ids, err := s.q.OldOrphans(ctx, db.OldOrphansParams{OrphanedAt: before, Limit: gcBatch})
		if failed = err; len(ids) == 0 {
			break
		}
		for _, id := range ids {
			if failed = s.removeOrphan(ctx, id, r, &sum); failed != nil {
				break
			}
		}
	}
	res := task.Result{Summary: fmt.Sprintf("删除没有引用的文件 %d 个，腾出 %d 字节", sum.Blobs, sum.Freed), Stats: sum.stats()}
	if sum.Blobs > 0 {
		s.auditor.Record(ctx, auth.AuditEntry{Action: "admin.blob_gc.run", Role: protocol.AuditActorSystem, Summary: res.Summary, Detail: res.Stats})
	}
	return res, failed
}

// gcTally 是一次回收删掉的数量。
type gcTally struct {
	Blobs int64 `json:"blobs_deleted"`
	Freed int64 `json:"bytes_freed"`
}

func (t gcTally) stats() map[string]any {
	return map[string]any{"blobs_deleted": t.Blobs, "bytes_freed": t.Freed}
}

// markOrphans 记下现在没有人引用的 blob；记过又有人引用的清掉。
func (s *Service) markOrphans(ctx context.Context) error {
	if err := s.q.ClearOrphans(ctx); err != nil {
		return err
	}
	now := sql.NullTime{Time: s.now().UTC(), Valid: true}
	for after := []byte{}; ; {
		ids, err := s.q.NewOrphans(ctx, db.NewOrphansParams{AfterID: after, Limit: gcBatch})
		if err != nil || len(ids) == 0 {
			return err
		}
		if err := s.q.MarkOrphans(ctx, db.MarkOrphansParams{OrphanedAt: now, Ids: ids}); err != nil {
			return err
		}
		after = ids[len(ids)-1]
	}
}

// removeOrphan 删除一个 blob 和它的缩略图、预览、正文，把数量加进 sum，并在同一事务里存进运行记录；这时又有人引用的不删。
// 先提交再删磁盘上的文件：反过来的话，提交失败时会留下打不开的记录。
func (s *Service) removeOrphan(ctx context.Context, id []byte, r *task.JobRun, sum *gcTally) error {
	var ids [][]byte
	now := *sum
	err := s.inTx(ctx, func(q *db.Queries) error {
		b, err := q.LockOrphan(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if used, err := q.BlobUsed(ctx, id); err != nil {
			return err
		} else if used {
			return q.MarkOrphans(ctx, db.MarkOrphansParams{Ids: [][]byte{id}})
		}
		ids = [][]byte{id}
		for _, d := range []sql.NullString{b.ThumbBlobID, b.PreviewBlobID, b.TextBlobID} {
			if d.Valid {
				ids = append(ids, []byte(d.String))
			}
		}
		size, err := q.BlobsSize(ctx, ids)
		if err != nil {
			return err
		}
		if err := q.DeleteBlobs(ctx, ids); err != nil {
			return err
		}
		now.Blobs, now.Freed = now.Blobs+1, now.Freed+size
		return r.Save(ctx, q, now.stats())
	})
	if err != nil {
		return err
	}
	*sum = now
	for _, id := range ids {
		if err := s.disk.RemoveBlob(BlobID(id)); err != nil {
			s.log.ErrorContext(ctx, "删除磁盘上的文件失败，只能人工删除", "blob", BlobID(id).String(), "err", err)
		}
	}
	return nil
}
