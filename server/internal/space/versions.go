package space

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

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
			// 以前收下的文件名里可能有改变文字方向的字符，现在不收了：用户改不了源文件名，替他去掉。
			if name, err = cleanName(strings.Map(dropBidi, src.Name)); err != nil {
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
		c.record("space.add_file", same.ID, "存入“"+name+"”", map[string]any{"entry_id": same.ID, "name": name, "parent_id": req.ParentID,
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
			return src.ID, s.files.BindSpaceFile(ctx, c.tx, src.ID, c.actor.UserID, name, c.now)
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
	if err := s.onChange(ctx, c.q, []int64{e.ID}); err != nil {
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

// Versions 是文件的历史版本，新的在前（spaces.md「GET .../entries/{entry_id}/versions」）。
func (s *Service) Versions(ctx context.Context, userID, spaceID, entryID int64) (*protocol.SpaceVersionsResponse, error) {
	v, sp, err := s.open(ctx, userID, spaceID)
	if err != nil {
		return nil, err
	}
	e, _, err := entryAt(ctx, s.q, v, sp, entryID)
	if err != nil {
		return nil, err
	}
	if e.IsDir {
		return nil, invalid("entry_id", "not_file")
	}
	rows, err := s.q.SpaceVersions(ctx, e.ID)
	resp := &protocol.SpaceVersionsResponse{Items: make([]protocol.SpaceVersion, len(rows))}
	for i, r := range rows {
		resp.Items[i] = protocol.SpaceVersion{Version: int(r.Version), File: protocol.FileRef{ID: r.FileID, Name: r.Name, Size: r.Size, Mime: r.Mime},
			CreatedBy: userRef(v.snap, r.CreatedBy), CreatedAt: r.CreatedAt.UTC(), RestoredFrom: int(r.RestoredFrom), Current: i == 0}
	}
	return resp, err
}

// RestoreVersion 把旧版本恢复为最新版本（spaces.md「POST .../versions/{version}/restore」）：同一份内容新建一个版本，名称用目录项现在的。
func (s *Service) RestoreVersion(ctx context.Context, a Actor, spaceID, entryID int64, version int32) (out *protocol.SpaceEntry, err error) {
	err = s.write(ctx, a, spaceID, func(c *change) error {
		e, g, err := entryAt(ctx, c.q, c.v, c.sp, entryID)
		switch {
		case err != nil:
			return err
		case e.IsDir:
			return fail(http.StatusNotFound, protocol.CodeNotFound, "文件不存在", nil)
		case !g.writable():
			return errReadOnly()
		}
		old, err := c.q.GetSpaceVersion(ctx, db.GetSpaceVersionParams{EntryID: entryID, Version: version})
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return fail(http.StatusNotFound, protocol.CodeNotFound, "这个版本不存在或已被自动删除", nil)
		case err != nil:
			return err
		case version == e.Version:
			return fail(http.StatusConflict, protocol.CodeConflict, "这已经是当前版本", nil)
		}
		if err := c.sp.quotaFor(old.Size); err != nil {
			return err
		}
		fileID, err := s.files.CopySpaceFile(ctx, c.tx, old.FileID, spaceID, a.UserID, e.Name, c.now)
		if err != nil {
			return err
		}
		if err := s.addVersion(ctx, c, e, fileID, old.Size, version); err != nil {
			return err
		}
		c.record("space.restore_version", entryID, fmt.Sprintf("把“%s”恢复到第 %d 版", e.Name, version), map[string]any{"entry_id": entryID, "name": e.Name, "from_version": version, "version": e.Version + 1})
		out, err = c.view(ctx, entryID)
		return err
	})
	return out, err
}
