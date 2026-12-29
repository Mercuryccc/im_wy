package space

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

const (
	purgeBatch = 100     // 一个事务里最多彻底删除几项
	purgeAt    = "03:00" // 每天清理的时间，在回收 blob（03:30）之前
)

// KindTrashPurge 是每天彻底删除到期回收站内容的定时任务（spaces.md「回收站与容量」）。
const KindTrashPurge = "space_trash_purge"

// trashKeep 是回收站保留多久：后台的消息与文件设置 trash_keep_days。
func (s *Service) trashKeep(ctx context.Context) (time.Duration, error) {
	st, err := s.settings.MessageSettings(ctx)
	return time.Duration(st.TrashKeepDays) * 24 * time.Hour, err
}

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
	keep, err := s.trashKeep(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := views(ctx, s.q, v.snap, sp, userID, rows)
	for i, e := range entries {
		at := rows[i].DeletedAt.Time.UTC()
		resp.Items = append(resp.Items, protocol.SpaceTrashItem{Entry: e, OriginalPath: rows[i].OriginalPath.String,
			DeletedBy: userRef(v.snap, rows[i].DeletedBy.Int64), DeletedAt: at, PurgeAt: at.Add(keep)})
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
		if err == nil {
			err = s.limitDir(ctx, a.UserID, e)
		}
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
			err = s.files.RenameSpaceFile(ctx, c.tx, e.FileID.Int64, a.UserID, name)
		}
		if err == nil {
			err = s.onChange(ctx, c.q, []int64{id})
		}
		if err != nil {
			return err
		}
		c.record("space.restore", id, "从回收站恢复“"+name+"”", map[string]any{"entry_id": id, "from_name": e.Name, "name": name, "parent_id": parent})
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
		if moved := len(PathIDs(to)) - len(PathIDs(e.Path)); int(deepest)+moved > maxDepth {
			return 0, "/", nil
		}
	}
	return e.ParentID, to, nil
}

// purge 彻底删除回收站里的这些项：目录项、全部版本和文件记录，返回腾出的字节数。没有别的记录引用的内容由每日任务回收。
func (s *Service) purge(ctx context.Context, q *db.Queries, spaceID int64, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	in := make([]sql.NullInt64, len(ids))
	for i, id := range ids {
		in[i] = sql.NullInt64{Int64: id, Valid: true}
	}
	sum, err := q.SpaceTrashSize(ctx, in)
	if err != nil {
		return 0, err
	}
	files, err := q.SpaceTrashFileEntries(ctx, in)
	if err != nil {
		return 0, err
	}
	if err := errors.Join(q.PurgeTrashFiles(ctx, in), q.PurgeTrashVersions(ctx, in), q.PurgeTrashEntries(ctx, in), s.onChange(ctx, q, files)); err != nil {
		return 0, err
	}
	return sum.Size, q.AddSpaceUsed(ctx, db.AddSpaceUsedParams{UsedBytes: -sum.Size, ID: spaceID})
}

// notifyAll 在提交后推 space_updated 给能访问整个空间的人。
func (c *change) notifyAll(ctx context.Context) error {
	users, err := accessors(ctx, c.q, c.v.snap, c.sp)
	c.updated = users
	return err
}

// adminOnly 检查本人是空间管理员：能访问但不是的回 forbidden。
func (c *change) adminOnly(msg string) error {
	switch c.v.perm(c.sp) {
	case "":
		return errNotFound()
	case protocol.SpacePermAdmin:
		return nil
	}
	return errForbidden(msg)
}

// Purge 彻底删除回收站里的一项（spaces.md「DELETE .../trash/{entry_id}」）。
func (s *Service) Purge(ctx context.Context, a Actor, spaceID, id int64) error {
	return s.write(ctx, a, spaceID, func(c *change) error {
		if err := c.adminOnly("只有空间管理员可以彻底删除"); err != nil {
			return err
		}
		e, err := c.trashed(ctx, id)
		if err != nil {
			return err
		}
		freed, err := s.purge(ctx, c.q, spaceID, []int64{id})
		if err != nil {
			return err
		}
		c.record("space.purge", id, "彻底删除“"+e.Name+"”", map[string]any{"entry_id": id, "name": e.Name, "freed_bytes": freed})
		return c.notifyAll(ctx)
	})
}

// EmptyTrash 清空回收站（spaces.md「DELETE /api/v1/spaces/{space_id}/trash」）。
func (s *Service) EmptyTrash(ctx context.Context, a Actor, spaceID int64) (*protocol.SpaceEmptyTrashResponse, error) {
	resp := &protocol.SpaceEmptyTrashResponse{}
	err := s.write(ctx, a, spaceID, func(c *change) error {
		if err := c.adminOnly("只有空间管理员可以清空回收站"); err != nil {
			return err
		}
		for {
			ids, freed, err := s.purgeUntil(ctx, c.q, spaceID, c.now)
			if err != nil {
				return err
			}
			resp.PurgedCount += ids
			resp.FreedBytes += freed
			if ids < purgeBatch {
				break
			}
		}
		c.record("space.empty_trash", 0, "清空回收站", map[string]any{"purged_count": resp.PurgedCount, "freed_bytes": resp.FreedBytes})
		return c.notifyAll(ctx)
	})
	return resp, err
}

// purgeUntil 彻底删除 until 或之前进回收站的项，一次最多 purgeBatch 个，返回项数和腾出的字节数。
func (s *Service) purgeUntil(ctx context.Context, q *db.Queries, spaceID int64, until time.Time) (int, int64, error) {
	ids, err := q.SpaceTrashIDs(ctx, db.SpaceTrashIDsParams{SpaceID: spaceID, Cutoff: sql.NullTime{Time: until, Valid: true}, Limit: purgeBatch})
	if err != nil {
		return 0, 0, err
	}
	freed, err := s.purge(ctx, q, spaceID, ids)
	return len(ids), freed, err
}

// RegisterTasks 登记文件库的定时任务，im-worker 启动时调用。
func (s *Service) RegisterTasks(reg *task.Registry) {
	reg.AddJob(task.Job{Kind: KindTrashPurge, Label: "文件库回收站到期清理", At: purgeAt, Run: s.purgeExpired})
}

// purgeExpired 彻底删除到期的回收站内容。一个空间失败不影响其他空间，下次继续。
func (s *Service) purgeExpired(ctx context.Context, _ *task.JobRun) (task.Result, error) {
	keep, err := s.trashKeep(ctx)
	if err != nil {
		return task.Result{}, err
	}
	until := s.now().Add(-keep)
	spaces, err := s.q.SpacesWithTrash(ctx, sql.NullTime{Time: until, Valid: true})
	if err != nil {
		return task.Result{}, err
	}
	var items int
	var freed int64
	failed := 0
	for _, id := range spaces {
		for n := purgeBatch; n == purgeBatch; {
			var size int64
			err := s.inTx(ctx, func(_ *sql.Tx, q *db.Queries) error {
				if _, err := q.LockSpace(ctx, id); err != nil {
					return err
				}
				var err error
				n, size, err = s.purgeUntil(ctx, q, id, until)
				return err
			})
			if err != nil {
				s.log.ErrorContext(ctx, "清理文件库回收站失败", "space_id", id, "err", err)
				failed++
				break
			}
			items, freed = items+n, freed+size
		}
	}
	res := task.Result{Summary: fmt.Sprintf("清理 %d 个空间，彻底删除 %d 项，腾出 %d 字节", len(spaces)-failed, items, freed), Partial: failed > 0,
		Stats: map[string]any{"spaces": len(spaces) - failed, "items_purged": items, "bytes_freed": freed, "spaces_failed": failed}}
	if items > 0 {
		s.auditor.Record(ctx, auth.AuditEntry{Action: "space.trash_purge", Role: protocol.AuditActorSystem, Summary: res.Summary, Detail: res.Stats})
	}
	return res, ctx.Err()
}
