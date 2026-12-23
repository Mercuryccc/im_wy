package space

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// trashKeep 是回收站保留多久；后台的系统设置（trash_keep_days）接上前用这里的值。
const trashKeep = 30 * 24 * time.Hour

// trashPerm 检查 perm（对整个空间的权限）能不能看回收站和从回收站恢复。
func trashPerm(perm string) error {
	switch perm {
	case "": // 含只通过共享访问的人
		return errNotFound()
	case protocol.SpacePermReadOnly:
		return errReadOnly()
	}
	return nil
}

type trashCursor struct {
	At time.Time `json:"t"`
	ID int64     `json:"i"`
}

// Trash 是回收站列表（spaces.md「GET /api/v1/spaces/{space_id}/trash」）：只列直接删除的项，按删除时间倒序。
func (s *Service) Trash(ctx context.Context, userID, spaceID int64, req protocol.SpaceTrashQuery) (*protocol.SpaceTrashResponse, error) {
	v, sp, err := s.open(ctx, userID, spaceID)
	if err != nil {
		return nil, err
	}
	if err := trashPerm(v.perm(sp)); err != nil {
		return nil, err
	}
	n, err := pageSize(req.Limit, pageDefault, pageMax)
	if err != nil {
		return nil, err
	}
	cur := trashCursor{At: s.now().AddDate(1, 0, 0), ID: math.MaxInt64}
	if req.Cursor != "" {
		if err := decodeCursor(req.Cursor, &cur); err != nil {
			return nil, err
		}
	}
	rows, err := s.q.SpaceTrash(ctx, db.SpaceTrashParams{SpaceID: sp.ID, Cutoff: sql.NullTime{Time: cur.At, Valid: true}, BeforeID: cur.ID,
		Limit: int32(n + 1)}) //nolint:gosec // 不超过 201
	if err != nil {
		return nil, err
	}
	resp := &protocol.SpaceTrashResponse{Items: []protocol.SpaceTrashItem{}}
	if len(rows) > n {
		rows = rows[:n]
		resp.NextCursor = encodeCursor(trashCursor{At: rows[n-1].DeletedAt.Time, ID: rows[n-1].ID})
	}
	entries, err := views(ctx, s.q, v.snap, sp, userID, rows)
	for i, e := range entries {
		at := rows[i].DeletedAt.Time.UTC()
		resp.Items = append(resp.Items, protocol.SpaceTrashItem{Entry: e, OriginalPath: rows[i].OriginalPath.String,
			DeletedBy: userRef(v.snap, rows[i].DeletedBy.Int64), DeletedAt: at, PurgeAt: at.Add(trashKeep)})
	}
	return resp, err
}

// trashed 取回收站里直接删除的一项。
func (c *change) trashed(ctx context.Context, id int64) (*db.SpaceEntry, error) {
	e, err := c.q.GetSpaceEntry(ctx, db.GetSpaceEntryParams{ID: id, SpaceID: c.sp.ID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && !e.DeletedAt.Valid {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "回收站里没有这一项", nil)
	}
	return &e, err
}

// Restore 从回收站恢复（spaces.md「POST .../trash/{entry_id}/restore」）：恢复到原来的目录；原目录已删除、不存在，
// 或移动后太深放不下时恢复到根目录。
func (s *Service) Restore(ctx context.Context, a Actor, spaceID, id int64, req protocol.SpaceRestoreRequest) (out *protocol.SpaceEntry, err error) {
	err = s.write(ctx, a, spaceID, func(c *change) error {
		if err := trashPerm(c.v.perm(c.sp)); err != nil {
			return err
		}
		e, err := c.trashed(ctx, id)
		if err != nil {
			return err
		}
		name := e.Name
		if req.Name != "" {
			if name, err = cleanName(req.Name); err != nil {
				return err
			}
		}
		parent, to, err := c.restoreTo(ctx, e)
		if err != nil {
			return err
		}
		if err := c.nameFree(ctx, parent, name, e.IsDir, 0); err != nil {
			return err
		}
		if err := c.q.RestoreSpaceEntry(ctx, db.RestoreSpaceEntryParams{ParentID: parent, Path: to, Name: name, NameKey: nameKey(name),
			UpdatedBy: a.UserID, UpdatedAt: c.now, ID: id}); err != nil {
			return err
		}
		if e.IsDir {
			err = c.q.RestoreSpaceSubtree(ctx, db.RestoreSpaceSubtreeParams{Prefix: to, Skip: len(e.Path), TrashID: e.TrashID})
		} else if name != e.Name {
			err = s.files.RenameSpaceFile(ctx, c.tx, e.FileID.Int64, name)
		}
		if err != nil {
			return err
		}
		c.record("space.restore", id, map[string]any{"entry_id": id, "from_name": e.Name, "name": name, "parent_id": parent})
		if err := c.touch(ctx, parent); err != nil {
			return err
		}
		out, err = c.view(ctx, id)
		return err
	})
	return out, err
}

// restoreTo 返回恢复到哪个目录和那里的 path。
func (c *change) restoreTo(ctx context.Context, e *db.SpaceEntry) (int64, string, error) {
	if e.ParentID == 0 {
		return 0, "/", nil
	}
	dir, err := c.q.GetSpaceEntry(ctx, db.GetSpaceEntryParams{ID: e.ParentID, SpaceID: c.sp.ID})
	if errors.Is(err, sql.ErrNoRows) || err == nil && dir.TrashID.Valid {
		return 0, "/", nil
	} else if err != nil {
		return 0, "", err
	}
	to := childPath(&dir)
	if e.IsDir {
		deepest, err := c.q.SpaceTrashDeepest(ctx, e.TrashID)
		if err != nil {
			return 0, "", err
		}
		if moved := len(pathIDs(to)) - len(pathIDs(e.Path)); int(deepest)+moved > maxDepth {
			return 0, "/", nil
		}
	}
	return e.ParentID, to, nil
}
