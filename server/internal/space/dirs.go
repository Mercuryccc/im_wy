package space

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// writableEntry 取要改的目录项；被共享的人不能改共享给他的文件夹本身，msg 说明不能做什么。
func (c *change) writableEntry(ctx context.Context, id int64, msg string) (*db.SpaceEntry, error) {
	e, g, err := entryAt(ctx, c.q, c.v, c.sp, id)
	switch {
	case err != nil:
		return nil, err
	case !g.writable():
		return nil, errReadOnly()
	case g.shared == 0:
		return e, nil
	}
	own, err := c.q.MyShares(ctx, db.MySharesParams{UserID: c.actor.UserID, EntryIds: []int64{e.ID}})
	if err == nil && len(own) > 0 {
		err = errForbidden(msg)
	}
	return e, err
}

// Rename 重命名（spaces.md「PATCH /api/v1/spaces/{space_id}/entries/{entry_id}」），文件当前版本的文件记录一起改名。
func (s *Service) Rename(ctx context.Context, a Actor, spaceID, id int64, req protocol.SpaceRenameRequest) (out *protocol.SpaceEntry, err error) {
	name, err := cleanName(req.Name)
	if err != nil {
		return nil, err
	}
	err = s.write(ctx, a, spaceID, func(c *change) error {
		e, err := c.writableEntry(ctx, id, "不能重命名共享给你的文件夹本身")
		if err != nil {
			return err
		}
		if err := c.nameFree(ctx, e.ParentID, name, e.IsDir, e.ID); err != nil {
			return err
		}
		if err := c.q.RenameSpaceEntry(ctx, db.RenameSpaceEntryParams{Name: name, NameKey: nameKey(name), UpdatedBy: a.UserID,
			UpdatedAt: c.now, ID: id}); err != nil {
			return err
		}
		if !e.IsDir { // 目录的名称不在搜索索引里
			if err := s.files.RenameSpaceFile(ctx, c.tx, e.FileID.Int64, a.UserID, name); err != nil {
				return err
			}
			if err := s.onChange(ctx, c.q, []int64{id}); err != nil {
				return err
			}
		}
		c.record("space.rename", id, "把“"+e.Name+"”改名为“"+name+"”", map[string]any{"entry_id": id, "from_name": e.Name, "name": name, "parent_id": e.ParentID})
		if err := c.touch(ctx, e.ParentID); err != nil {
			return err
		}
		out, err = c.view(ctx, id)
		return err
	})
	return out, err
}

// Move 移动到本空间的另一个目录（spaces.md「POST .../entries/{entry_id}/move」）。
func (s *Service) Move(ctx context.Context, a Actor, spaceID, id int64, req protocol.SpaceMoveRequest) (out *protocol.SpaceEntry, err error) {
	err = s.write(ctx, a, spaceID, func(c *change) error {
		e, err := c.writableEntry(ctx, id, "不能移动共享给你的文件夹本身")
		if err != nil {
			return err
		}
		dir, err := c.writableDir(ctx, req.ParentID)
		if err != nil {
			return err
		}
		to, from := childPath(dir), childPath(e)
		if e.IsDir && slices.Contains(PathIDs(to), e.ID) {
			return invalid("parent_id", "inside_self")
		}
		if req.ParentID == e.ParentID {
			out, err = c.view(ctx, id)
			return err
		}
		if e.IsDir {
			deepest, err := c.q.SpaceDeepestDir(ctx, db.SpaceDeepestDirParams{SpaceID: spaceID, Under: from + "%"})
			if err != nil {
				return err
			}
			level := len(PathIDs(from)) // e 自己的层级
			if len(PathIDs(to))+max(int(deepest), level)-level+1 > maxDepth {
				return invalid("parent_id", "too_deep")
			}
		}
		if err := c.nameFree(ctx, req.ParentID, e.Name, e.IsDir, e.ID); err != nil {
			return err
		}
		if err := s.limitDir(ctx, a.UserID, e); err != nil {
			return err
		}
		if err := c.q.MoveSpaceEntry(ctx, db.MoveSpaceEntryParams{ParentID: req.ParentID, Path: to, UpdatedBy: a.UserID,
			UpdatedAt: c.now, ID: id}); err != nil {
			return err
		}
		if e.IsDir {
			if err := c.q.MoveSpaceSubtree(ctx, db.MoveSpaceSubtreeParams{Prefix: to, Skip: len(e.Path), SpaceID: spaceID,
				Under: from + "%"}); err != nil {
				return err
			}
			err = s.onMoveDir(ctx, c.q, id)
		} else {
			err = s.onChange(ctx, c.q, []int64{id})
		}
		if err != nil {
			return err
		}
		c.record("space.move", id, "移动“"+e.Name+"”", map[string]any{"entry_id": id, "name": e.Name, "from_parent_id": e.ParentID, "parent_id": req.ParentID})
		for _, d := range []int64{e.ParentID, req.ParentID} {
			if err := c.touch(ctx, d); err != nil {
				return err
			}
		}
		out, err = c.view(ctx, id)
		return err
	})
	return out, err
}

// Delete 删除，进回收站（spaces.md「DELETE .../entries/{entry_id}」）：目录连同其中的内容是回收站里的一项，
// 其中各级文件夹的共享一并删除。
func (s *Service) Delete(ctx context.Context, a Actor, spaceID, id int64) error {
	return s.write(ctx, a, spaceID, func(c *change) error {
		e, err := c.writableEntry(ctx, id, "不能删除共享给你的文件夹本身")
		if err == nil {
			err = s.limitDir(ctx, a.UserID, e)
		}
		if err != nil {
			return err
		}
		items, err := pathItems(ctx, c.q, e.Path, 0)
		if err != nil {
			return err
		}
		names := make([]string, len(items))
		for i, p := range items {
			names[i] = p.Name
		}
		if e.IsDir {
			if err := c.dropShares(ctx, e); err != nil {
				return err
			}
			if err := c.q.TrashSpaceSubtree(ctx, db.TrashSpaceSubtreeParams{TrashID: sql.NullInt64{Int64: id, Valid: true}, SpaceID: spaceID,
				Under: childPath(e) + "%"}); err != nil {
				return err
			}
		}
		if err := c.q.TrashSpaceEntry(ctx, db.TrashSpaceEntryParams{DeletedAt: sql.NullTime{Time: c.now, Valid: true},
			DeletedBy:    sql.NullInt64{Int64: a.UserID, Valid: true},
			OriginalPath: sql.NullString{String: strings.Join(names, " / "), Valid: true}, ID: id}); err != nil {
			return err
		}
		if err := s.onChange(ctx, c.q, []int64{id}); err != nil {
			return err
		}
		c.record("space.delete", id, "把“"+e.Name+"”移到回收站", map[string]any{"entry_id": id, "name": e.Name, "parent_id": e.ParentID})
		return c.touch(ctx, e.ParentID)
	})
}

// dropShares 删除目录 e 和它各级下级目录的共享，失去共享的人收到 space_updated。
func (c *change) dropShares(ctx context.Context, e *db.SpaceEntry) error {
	if c.sp.Kind != protocol.SpaceKindPersonal {
		return nil
	}
	rows, err := c.q.SharesUnder(ctx, db.SharesUnderParams{SpaceID: c.sp.ID, EntryID: e.ID, Under: childPath(e) + "%"})
	if err != nil || len(rows) == 0 {
		return err
	}
	var ids []int64
	for _, r := range rows {
		if !slices.Contains(ids, r.EntryID) {
			ids = append(ids, r.EntryID)
		}
		if !slices.Contains(c.updated, r.UserID) {
			c.updated = append(c.updated, r.UserID)
		}
	}
	return c.q.DeleteSharesOf(ctx, ids)
}
