package file

import (
	"context"
	"database/sql"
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
func (s *Service) collect(ctx context.Context, _ *task.JobRun) (task.Result, error) {
	if err := s.markOrphans(ctx); err != nil {
		return task.Result{}, fmt.Errorf("查没有引用的 blob：%w", err)
	}
	var blobs, freed int64
	before := sql.NullTime{Time: s.now().UTC().Add(-gcGrace), Valid: true}
	var failed error
	for failed == nil {
		ids, err := s.q.OldOrphans(ctx, db.OldOrphansParams{OrphanedAt: before, Limit: gcBatch})
		if failed = err; len(ids) == 0 {
			break
		}
		for _, id := range ids {
			size, err := s.removeOrphan(ctx, id)
			if err != nil {
				failed = err
				break
			}
			if size > 0 {
				blobs, freed = blobs+1, freed+size
			}
		}
	}
	res := task.Result{Summary: fmt.Sprintf("删除没有引用的文件 %d 个，腾出 %d 字节", blobs, freed), Stats: map[string]any{"blobs_deleted": blobs, "bytes_freed": freed}}
	if blobs > 0 {
		s.auditor.Record(ctx, auth.AuditEntry{Action: "admin.blob_gc.run", Role: protocol.AuditActorSystem, Summary: res.Summary, Detail: res.Stats})
	}
	return res, failed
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

// removeOrphan 删除一个 blob 和它的缩略图、预览、正文，返回腾出的字节数；这时又有人引用的不删，返回 0。
// 先提交再删磁盘上的文件：反过来的话，提交失败时会留下打不开的记录。
func (s *Service) removeOrphan(ctx context.Context, id []byte) (size int64, err error) {
	var ids [][]byte
	err = s.inTx(ctx, func(q *db.Queries) error {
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
		if size, err = q.BlobsSize(ctx, ids); err != nil {
			return err
		}
		return q.DeleteBlobs(ctx, ids)
	})
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := s.disk.RemoveBlob(BlobID(id)); err != nil {
			s.log.ErrorContext(ctx, "删除磁盘上的文件失败，只能人工删除", "blob", BlobID(id).String(), "err", err)
		}
	}
	return size, nil
}
