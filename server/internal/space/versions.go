package space

import (
	"context"
	"database/sql"
	"errors"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/protocol"
)

const maxVersions = 20 // 每个文件保留的版本数，含当前版本

// AddFile 把文件登记到目录（spaces.md「POST /api/v1/spaces/{space_id}/files」）：上传到空间、存入文件库、从别的空间复制。
// 目录里已有同名文件时成为它的新版本，created 为 false。
func (s *Service) AddFile(ctx context.Context, a Actor, spaceID int64, req protocol.SpaceAddFileRequest) (
	out *protocol.SpaceEntry, created bool, err error) {
	if req.FileID <= 0 {
		return nil, false, invalid("file_id", "invalid")
	}
	name := ""
	if req.Name != "" {
		if name, err = cleanName(req.Name); err != nil {
			return nil, false, err
		}
	}
	src, srcErr := s.files.SpaceSource(ctx, a.UserID, req.FileID) // 先查好，目标目录没有权限时先回目录的错误
	err = s.write(ctx, a, spaceID, func(c *change) error {
		dir, err := c.writableDir(ctx, req.ParentID)
		if err == nil {
			err = srcErr
		}
		if err != nil {
			return err
		}
		if name == "" {
			if name, err = cleanName(src.Name); err != nil {
				return err
			}
		}
		if err := c.sp.quotaFor(src.Size); err != nil {
			return err
		}
		same, err := c.sameName(ctx, req.ParentID, name)
		switch {
		case err != nil:
			return err
		case same != nil && same.IsDir:
			return c.nameTaken(ctx, req.ParentID, name, false)
		case same != nil: // 成为已有文件的新版本，名称沿用目录项的
			name = same.Name
		}
		fileID, err := s.takeFile(ctx, c, src, name)
		if err != nil {
			return err
		}
		created = same == nil
		if created {
			id, err := c.q.InsertSpaceEntry(ctx, db.InsertSpaceEntryParams{SpaceID: spaceID, ParentID: req.ParentID, Path: childPath(dir),
				Name: name, NameKey: nameKey(name), UpdatedBy: a.UserID, UpdatedAt: c.now})
			if err != nil {
				return err
			}
			same = &db.SpaceEntry{ID: id, ParentID: req.ParentID}
		}
		if err := s.addVersion(ctx, c, same, fileID, src.Size, 0); err != nil {
			return err
		}
		c.record("space.add_file", same.ID, map[string]any{"entry_id": same.ID, "name": name, "parent_id": req.ParentID,
			"file_id": fileID, "source_file_id": src.ID, "version": same.Version + 1})
		out, err = c.view(ctx, same.ID)
		return err
	})
	return out, created, err
}

// takeFile 取得属于本空间的文件记录：本人上传到本空间、还没登记的直接用，其他的复制一条。
func (s *Service) takeFile(ctx context.Context, c *change, src *file.SpaceSource, name string) (int64, error) {
	if src.Own && src.SpaceID == c.sp.ID {
		_, err := c.q.EntryOfFile(ctx, src.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return src.ID, s.files.BindSpaceFile(ctx, c.tx, src.ID, name, c.now)
		} else if err != nil {
			return 0, err
		}
	}
	return s.files.CopySpaceFile(ctx, c.tx, src.ID, c.sp.ID, c.actor.UserID, name, c.now)
}

// addVersion 给文件 e 加一个版本并设为当前版本，from 是恢复自哪个版本；超过保留个数时删除最早的，腾出容量。
func (s *Service) addVersion(ctx context.Context, c *change, e *db.SpaceEntry, fileID, size int64, from int32) error {
	next := e.Version + 1
	if err := c.q.InsertSpaceVersion(ctx, db.InsertSpaceVersionParams{EntryID: e.ID, Version: next, FileID: fileID, Size: size,
		CreatedBy: c.actor.UserID, CreatedAt: c.now, RestoredFrom: from}); err != nil {
		return err
	}
	if err := c.q.SetSpaceEntryFile(ctx, db.SetSpaceEntryFileParams{FileID: sql.NullInt64{Int64: fileID, Valid: true}, Version: next,
		Size: size, UpdatedBy: c.actor.UserID, UpdatedAt: c.now, ID: e.ID}); err != nil {
		return err
	}
	if next > maxVersions {
		old, err := c.q.OldSpaceVersions(ctx, db.OldSpaceVersionsParams{EntryID: e.ID, Version: next - maxVersions})
		if err != nil {
			return err
		}
		ids := make([]int64, len(old))
		for i, v := range old {
			ids[i], size = v.FileID, size-v.Size
		}
		if len(ids) > 0 {
			if err := c.q.DeleteSpaceFiles(ctx, ids); err != nil {
				return err
			}
		}
		if err := c.q.DeleteOldSpaceVersions(ctx, db.DeleteOldSpaceVersionsParams{EntryID: e.ID, Version: next - maxVersions}); err != nil {
			return err
		}
	}
	if err := c.q.AddSpaceUsed(ctx, db.AddSpaceUsedParams{UsedBytes: size, ID: c.sp.ID}); err != nil {
		return err
	}
	return c.touch(ctx, e.ParentID)
}
