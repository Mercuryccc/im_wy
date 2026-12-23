package space

import (
	"context"
	"slices"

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
		if !e.IsDir {
			if err := s.files.RenameSpaceFile(ctx, c.tx, e.FileID.Int64, name); err != nil {
				return err
			}
		}
		c.record("space.rename", id, map[string]any{"entry_id": id, "from_name": e.Name, "name": name, "parent_id": e.ParentID})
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
		if e.IsDir && slices.Contains(pathIDs(to), e.ID) {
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
			level := len(pathIDs(from)) // e 自己的层级
			if len(pathIDs(to))+max(int(deepest), level)-level+1 > maxDepth {
				return invalid("parent_id", "too_deep")
			}
		}
		if err := c.nameFree(ctx, req.ParentID, e.Name, e.IsDir, e.ID); err != nil {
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
		}
		c.record("space.move", id, map[string]any{"entry_id": id, "name": e.Name, "from_parent_id": e.ParentID, "parent_id": req.ParentID})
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
