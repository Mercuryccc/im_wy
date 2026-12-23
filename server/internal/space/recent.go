package space

import (
	"cmp"
	"context"
	"slices"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	recentDefault = 10
	recentMax     = 50
)

// Recent 是我能访问的文件里最近修改的（spaces.md「GET /api/v1/spaces/recent」），含共享给我的文件夹里的。
// 每个空间按索引取前几个再合并。
func (s *Service) Recent(ctx context.Context, userID int64, limit int) (*protocol.SpaceRecentResponse, error) {
	v, err := s.viewer(ctx, userID)
	if err != nil {
		return nil, err
	}
	spaces, err := s.mine(ctx, v)
	if err != nil {
		return nil, err
	}
	byID := map[int64]*space{}
	var rows []db.SpaceEntry
	for i := range spaces {
		sp := &spaces[i]
		if sp.UsedBytes == 0 { // 没有文件
			continue
		}
		byID[sp.ID] = sp
		got, err := s.q.RecentInSpace(ctx, db.RecentInSpaceParams{SpaceID: sp.ID, Limit: int32(limit)}) //nolint:gosec // 不超过 50
		if err != nil {
			return nil, err
		}
		rows = append(rows, got...)
	}
	shared, err := s.q.SharedWithMe(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, r := range shared {
		sp := &space{Space: r.Space}
		if sp.state(v.snap) != protocol.SpaceStateActive {
			continue
		}
		byID[sp.ID] = sp
		got, err := s.q.RecentUnder(ctx, db.RecentUnderParams{SpaceID: sp.ID, Under: childPath(&r.SpaceEntry) + "%", Limit: int32(limit)}) //nolint:gosec // 不超过 50
		if err != nil {
			return nil, err
		}
		rows = append(rows, got...)
	}
	slices.SortFunc(rows, func(a, b db.SpaceEntry) int { return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(b.ID, a.ID)) })
	rows = slices.CompactFunc(rows, func(a, b db.SpaceEntry) bool { return a.ID == b.ID }) // 嵌套共享会取到两次
	rows = rows[:min(limit, len(rows))]
	resp := &protocol.SpaceRecentResponse{Items: make([]protocol.SpaceRecentItem, len(rows))}
	for i, r := range rows { // 只有文件，不用查下级数
		sp := byID[r.SpaceID]
		got, err := views(ctx, s.q, v.snap, sp, userID, []db.SpaceEntry{r})
		if err != nil {
			return nil, err
		}
		resp.Items[i] = protocol.SpaceRecentItem{SpaceName: sp.name(v.snap), Entry: got[0]}
	}
	return resp, nil
}
