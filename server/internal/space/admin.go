package space

import (
	"cmp"
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

var states = []string{protocol.SpaceStateActive, protocol.SpaceStateGroupDissolved, protocol.SpaceStateOwnerDisabled, protocol.SpaceStateDeptDeleted}

// sysadminOnly 检查本人是系统管理员；先于空间存不存在的检查，不让别人试出空间 ID。
func (s *Service) sysadminOnly(ctx context.Context, userID int64, msg string) error {
	yes, err := s.q.IsSysadmin(ctx, userID)
	if err == nil && !yes {
		err = errForbidden(msg)
	}
	return err
}

// quotaKey 是容量列表的排序键，也是游标：按已用比例从高到低，再按 ID。
type quotaKey struct {
	Ratio float64 `json:"r"`
	ID    int64   `json:"i"`
}

func (k quotaKey) compare(o quotaKey) int {
	return cmp.Or(cmp.Compare(o.Ratio, k.Ratio), cmp.Compare(k.ID, o.ID))
}

func (sp *space) quotaKey() quotaKey {
	k := quotaKey{ID: sp.ID}
	switch {
	case sp.QuotaBytes > 0:
		k.Ratio = float64(sp.UsedBytes) / float64(sp.QuotaBytes)
	case sp.UsedBytes > 0: // 容量调成 0 但里面有文件，排在最前
		k.Ratio = math.MaxFloat64
	}
	return k
}

// Quotas 是全部空间的容量、已用和状态（spaces.md「GET /api/v1/spaces/quotas」）。空间总数是部门、群、人数之和，
// 名称和状态又不在库里，所以取全部空间在内存里筛选、排序。
func (s *Service) Quotas(ctx context.Context, userID int64, req protocol.SpaceQuotaListQuery) (*protocol.SpaceQuotaListResponse, error) {
	if err := s.sysadminOnly(ctx, userID, "只有系统管理员可以查看全部空间的容量"); err != nil {
		return nil, err
	}
	switch {
	case req.Kind != "" && kindRank[req.Kind] == 0:
		return nil, invalid("kind", "invalid")
	case req.State != "" && !slices.Contains(states, req.State):
		return nil, invalid("state", "invalid")
	}
	n, err := pageSize(req.Limit, pageDefault, pageMax)
	if err != nil {
		return nil, err
	}
	after := quotaKey{Ratio: math.Inf(1)} // 排在所有空间前面
	if req.Cursor != "" {
		if err := decodeCursor(req.Cursor, &after); err != nil {
			return nil, err
		}
	}
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.ensure(ctx, protocol.SpaceKindDept, snap.LiveDepts()); err != nil {
		return nil, err
	}
	rows, err := s.q.AllSpaces(ctx)
	if err != nil {
		return nil, err
	}
	all, err := withGroups(ctx, s.q, rows, userID)
	if err != nil {
		return nil, err
	}
	kw := strings.ToLower(strings.TrimSpace(req.Keyword))
	all = slices.DeleteFunc(all, func(sp space) bool {
		return req.Kind != "" && sp.Kind != req.Kind || sp.quotaKey().compare(after) <= 0 || req.State != "" && sp.state(snap) != req.State ||
			!strings.Contains(strings.ToLower(sp.name(snap)), kw)
	})
	slices.SortFunc(all, func(a, b space) int { return a.quotaKey().compare(b.quotaKey()) })
	resp := &protocol.SpaceQuotaListResponse{Items: []protocol.Space{}}
	if len(all) > n {
		all = all[:n]
		resp.NextCursor = encodeCursor(all[n-1].quotaKey())
	}
	for i := range all {
		resp.Items = append(resp.Items, all[i].view(snap, ""))
	}
	return resp, nil
}

// SetQuota 调整一个空间的容量（spaces.md「PUT /api/v1/spaces/{space_id}/quota」）；可以小于已用。
func (s *Service) SetQuota(ctx context.Context, a Actor, spaceID, quota int64) (out *protocol.Space, err error) {
	if err := s.sysadminOnly(ctx, a.UserID, "只有系统管理员可以调整空间容量"); err != nil {
		return nil, err
	}
	err = s.write(ctx, a, spaceID, func(c *change) error {
		c.role = protocol.AuditActorSysadmin
		if quota < 0 {
			return invalid("quota_bytes", "negative")
		}
		if err := c.q.SetSpaceQuota(ctx, db.SetSpaceQuotaParams{QuotaBytes: quota, ID: spaceID}); err != nil {
			return err
		}
		c.record("space.set_quota", 0, "修改容量", map[string]any{"from_bytes": c.sp.QuotaBytes, "to_bytes": quota})
		c.sp.QuotaBytes = quota
		v := c.sp.view(c.v.snap, "")
		out = &v
		return c.notifyAll(ctx)
	})
	return out, err
}

// DeleteSpace 彻底删除无人管理的空间和其中的全部内容（spaces.md「DELETE /api/v1/spaces/{space_id}」）。
func (s *Service) DeleteSpace(ctx context.Context, a Actor, spaceID int64) error {
	if err := s.sysadminOnly(ctx, a.UserID, "只有系统管理员可以删除空间"); err != nil {
		return err
	}
	return s.write(ctx, a, spaceID, func(c *change) error {
		c.role = protocol.AuditActorSysadmin
		state := c.sp.state(c.v.snap)
		if state == protocol.SpaceStateActive {
			return fail(http.StatusConflict, protocol.CodeConflict, "空间还在正常使用，不能删除", map[string]any{"state": state})
		}
		files, err := c.q.SpaceFileCount(ctx, spaceID)
		if err != nil {
			return err
		}
		entries, err := c.q.SpaceFileEntries(ctx, spaceID)
		if err != nil {
			return err
		}
		// 文件记录和版本要靠目录项找，先删；目录项最后删
		_, shareErr := c.q.DeleteSharesInSpace(ctx, spaceID)
		if err := errors.Join(c.q.DeleteFilesOfSpace(ctx, spaceID), c.q.DeleteVersionsOfSpace(ctx, spaceID), c.q.DeleteEntriesOfSpace(ctx, spaceID),
			shareErr, c.q.DeleteACLOfSpace(ctx, spaceID), c.q.DeleteSpace(ctx, spaceID), s.onChange(ctx, c.q, entries)); err != nil {
			return err
		}
		c.record("space.delete_space", 0, "删除整个空间", map[string]any{"kind": c.sp.Kind, "name": c.sp.name(c.v.snap), "state": state, "files": files,
			"freed_bytes": c.sp.UsedBytes})
		return c.notifyAll(ctx) // 群解散后的原群主
	})
}

// RemoveDept 在删除部门的事务 q 里删掉空的部门空间；空间里还有目录项（含回收站）时什么都不做，返回个数。没有建过空间时为 0。
func (s *Service) RemoveDept(ctx context.Context, q *db.Queries, deptID int64) (int, error) {
	rows, err := q.SpacesByOwner(ctx, db.SpacesByOwnerParams{Kind: protocol.SpaceKindDept, Refs: []int64{deptID}})
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	id := rows[0].ID
	if _, err := q.LockSpace(ctx, id); err != nil {
		return 0, err
	}
	n, err := q.SpaceEntryCount(ctx, id)
	if err != nil || n > 0 {
		return int(n), err
	}
	return 0, errors.Join(q.DeleteACLOfSpace(ctx, id), q.DeleteSpace(ctx, id))
}
