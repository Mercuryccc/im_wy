package space

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

const maxShares = 100 // 每个文件夹最多共享给多少人

// shareTarget 取本人个人空间里的文件夹；不是个人空间时回 notPersonal。
func shareTarget(ctx context.Context, q *db.Queries, v *viewer, sp *space, id int64, notPersonal error) (*db.SpaceEntry, error) {
	switch {
	case v.perm(sp) == "": // 含被共享的人：不能看名单，也不能再共享
		return nil, errNotFound()
	case sp.Kind != protocol.SpaceKindPersonal:
		return nil, notPersonal
	}
	e, _, err := entryAt(ctx, q, v, sp, id)
	if err == nil && !e.IsDir {
		err = invalid("entry_id", "not_dir")
	}
	return e, err
}

func shareList(ctx context.Context, q *db.Queries, v *viewer, entryID int64) (*protocol.SpaceSharesResponse, error) {
	rows, err := q.SharesOf(ctx, entryID)
	resp := &protocol.SpaceSharesResponse{Items: make([]protocol.SpaceShare, len(rows))}
	for i, r := range rows {
		resp.Items[i] = protocol.SpaceShare{User: userRef(v.snap, r.UserID), Perm: r.Perm, SharedAt: r.CreatedAt.UTC()}
	}
	return resp, err
}

// Shares 是文件夹的共享名单（spaces.md「GET .../entries/{entry_id}/shares」）。
func (s *Service) Shares(ctx context.Context, userID, spaceID, entryID int64) (*protocol.SpaceSharesResponse, error) {
	v, sp, err := s.open(ctx, userID, spaceID)
	if err != nil {
		return nil, err
	}
	if _, err := shareTarget(ctx, s.q, v, sp, entryID, errNotFound()); err != nil {
		return nil, err
	}
	return shareList(ctx, s.q, v, entryID)
}

// checkShares 检查新的共享名单：只能是本人在通讯录里看得到的在职人员，不能有自己和重复的人。
func (v *viewer) checkShares(items []protocol.SpaceShareInput) error {
	fields := map[string]string{}
	bad := []int64{}
	seen := map[int64]bool{}
	contacts, ok := v.snap.View(v.id)
	for i, it := range items {
		if it.Perm != protocol.SpaceSharePermView && it.Perm != protocol.SpaceSharePermEdit {
			fields[fmt.Sprintf("items[%d].perm", i)] = "invalid"
		}
		if it.UserID == v.id || !v.snap.Active(it.UserID) || !ok || !contacts.CanSee(it.UserID) {
			bad = append(bad, it.UserID)
			fields["items"] = "user_not_allowed"
		} else if seen[it.UserID] {
			fields["items"] = "duplicate"
		}
		seen[it.UserID] = true
	}
	if len(items) > maxShares {
		fields["items"] = "too_many"
	}
	if len(fields) == 0 {
		return nil
	}
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "共享名单有误", map[string]any{"fields": fields, "user_ids": bad})
}

// SetShares 整体替换文件夹的共享名单（spaces.md「PUT .../entries/{entry_id}/shares」），推给新增、取消和改了权限的人。
func (s *Service) SetShares(ctx context.Context, a Actor, spaceID, entryID int64, items []protocol.SpaceShareInput) (
	out *protocol.SpaceSharesResponse, err error) {
	err = s.write(ctx, a, spaceID, func(c *change) error {
		e, err := shareTarget(ctx, c.q, c.v, c.sp, entryID, invalid("space_id", "not_personal"))
		if err != nil {
			return err
		}
		if err := c.v.checkShares(items); err != nil {
			return err
		}
		old, err := c.q.SharesOf(ctx, entryID)
		if err != nil {
			return err
		}
		had := map[int64]string{}
		for _, r := range old {
			had[r.UserID] = r.Perm
		}
		added, changed, removed := []protocol.SpaceShareInput{}, []protocol.SpaceShareInput{}, []int64{}
		for _, it := range items {
			perm, ok := had[it.UserID]
			delete(had, it.UserID)
			switch {
			case !ok:
				added = append(added, it)
			case perm != it.Perm:
				changed = append(changed, it)
			}
		}
		for id := range had {
			removed = append(removed, id)
		}
		slices.Sort(removed)
		if len(removed) > 0 {
			if err := c.q.DeleteSpaceShares(ctx, db.DeleteSpaceSharesParams{EntryID: entryID, UserIds: removed}); err != nil {
				return err
			}
		}
		c.updated = append(c.updated, removed...)
		for _, it := range slices.Concat(added, changed) {
			c.updated = append(c.updated, it.UserID)
			if err := c.q.PutSpaceShare(ctx, db.PutSpaceShareParams{EntryID: entryID, UserID: it.UserID, SpaceID: spaceID, Perm: it.Perm,
				CreatedAt: c.now}); err != nil {
				return err
			}
		}
		if len(c.updated) > 0 {
			c.record("space.share", entryID, "修改“"+e.Name+"”的共享", map[string]any{"entry_id": entryID, "added": added, "changed": changed, "removed": removed})
		}
		out, err = shareList(ctx, c.q, c.v, entryID)
		return err
	})
	return out, err
}

// SharedWithMe 是别人共享给我的文件夹（spaces.md「GET /api/v1/spaces/shared-with-me」），按共享时间倒序。
func (s *Service) SharedWithMe(ctx context.Context, userID int64) (*protocol.SpaceSharedWithMeResponse, error) {
	v, err := s.viewer(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.SharedWithMe(ctx, userID)
	if err != nil {
		return nil, err
	}
	resp := &protocol.SpaceSharedWithMeResponse{Items: []protocol.SpaceSharedItem{}}
	bySpace := map[int64][]int{} // 空间 → 它在 Items 里的位置
	entries := map[int64][]db.SpaceEntry{}
	spaces := map[int64]*space{}
	for _, r := range rows {
		sp := &space{Space: r.Space}
		if sp.state(v.snap) != protocol.SpaceStateActive || !v.snap.Active(userID) {
			continue
		}
		spaces[sp.ID] = sp
		bySpace[sp.ID] = append(bySpace[sp.ID], len(resp.Items))
		entries[sp.ID] = append(entries[sp.ID], r.SpaceEntry)
		resp.Items = append(resp.Items, protocol.SpaceSharedItem{SpaceID: sp.ID, Owner: userRef(v.snap, sp.OwnerRef), Perm: r.Perm,
			SharedAt: r.SharedAt.UTC()})
	}
	for id, at := range bySpace {
		got, err := views(ctx, s.q, v.snap, spaces[id], userID, entries[id])
		if err != nil {
			return nil, err
		}
		for i, e := range got {
			resp.Items[at[i]].Entry = e
		}
	}
	return resp, nil
}

// UserDisabled 在账号停用后调用（「管理后台与审计 · 管理后台接口」的停用操作）：他发出的共享和别人共享给他的共享全部删除，
// 重新启用后不恢复，返回删除的个数。停用期间不调用它也不会多给权限（权限按账号状态实时判断），只是重新启用后共享会还在。
func (s *Service) UserDisabled(ctx context.Context, userID int64) (deleted int64, err error) {
	own, err := s.q.SpacesByOwner(ctx, db.SpacesByOwnerParams{Kind: protocol.SpaceKindPersonal, Refs: []int64{userID}})
	if err != nil {
		return 0, err
	}
	lost := map[int64][]int64{}
	err = s.inTx(ctx, func(_ *sql.Tx, q *db.Queries) error {
		for _, sp := range own {
			if _, err := q.LockSpace(ctx, sp.ID); err != nil {
				return err
			}
			rows, err := q.SharesInSpace(ctx, sp.ID)
			if err != nil {
				return err
			}
			for _, r := range rows {
				if !slices.Contains(lost[sp.ID], r.UserID) {
					lost[sp.ID] = append(lost[sp.ID], r.UserID)
				}
			}
			n, err := q.DeleteSharesInSpace(ctx, sp.ID)
			if err != nil {
				return err
			}
			deleted += n
		}
		n, err := q.DeleteSharesToUser(ctx, userID)
		deleted += n
		return err
	})
	if err != nil {
		return 0, err
	}
	for id, users := range lost {
		s.pushUpdated(id, users)
	}
	return deleted, nil
}
