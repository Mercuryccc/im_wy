package file

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 每天的清理（files.md「保留期与清理」）：过期的上传会话和它们的临时块、上传后一直没用掉的文件记录。

const (
	jobUploads = "upload_cleanup"
	uploadsAt  = "03:20" // 在回收 blob 之前
	// tmpKeep 以前的临时文件不会再有人用：上传会话最多 7 天，其他的几分钟就写完。
	tmpKeep = UploadTTL + 24*time.Hour
)

// cleanUploads 是定时任务 upload_cleanup。
func (s *Service) cleanUploads(ctx context.Context, _ *task.JobRun) (task.Result, error) {
	now := s.now().UTC()
	var sessions, files int64
	for {
		ids, err := s.q.ExpiredUploads(ctx, now)
		if err != nil {
			return task.Result{}, err
		}
		for _, id := range ids { // 正在完成的会话锁着行，等它做完再删；拼好的文件已经移走
			if err := s.q.DeleteExpiredUpload(ctx, db.DeleteExpiredUploadParams{ID: id, ExpiresAt: now}); err != nil {
				return task.Result{}, err
			}
			if err := s.disk.RemoveUpload(id); err != nil {
				return task.Result{}, err
			}
			sessions++
		}
		if len(ids) == 0 {
			break
		}
	}
	before := now.Add(-UploadTTL)
	for {
		n, err := s.q.DeleteUnusedFiles(ctx, before)
		if err != nil {
			return task.Result{}, err
		}
		if files += n; n == 0 {
			break
		}
	}
	for {
		ids, err := s.q.RemovedStickerFiles(ctx, sql.NullTime{Time: before, Valid: true})
		if err != nil {
			return task.Result{}, err
		}
		if len(ids) == 0 {
			break
		}
		n, err := s.q.DeleteFiles(ctx, ids)
		if err != nil {
			return task.Result{}, err
		}
		files += n
	}
	res := task.Result{Summary: fmt.Sprintf("清理过期的上传 %d 个、没有用掉的文件 %d 个", sessions, files),
		Stats: map[string]any{"uploads_deleted": sessions, "files_deleted": files}}
	if files > 0 {
		s.auditor.Record(ctx, auth.AuditEntry{Action: "file.upload_cleanup", Role: protocol.AuditActorSystem, Summary: res.Summary, Detail: res.Stats})
	}
	return res, s.disk.sweepTmp(now.Add(-tmpKeep))
}

// sweepTmp 删除 before 以前留下的临时文件和目录：进程中途退出时来不及删的。
func (d *Disk) sweepTmp(before time.Time) error {
	dir := filepath.Join(d.dir, "tmp")
	list, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range list {
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(before) {
			continue // 刚被删掉的也跳过
		}
		errs = append(errs, os.RemoveAll(filepath.Join(dir, e.Name())))
	}
	return errors.Join(errs...)
}
