package space

import (
	"context"
	"slices"
	"sync"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 目录变化的推送（spaces.md「space_entries_changed」）：同一空间 2 秒内的变化合并成一条，接收人在推送时才算，
// 期间失去权限的人收不到。多个 im-server 时各自合并自己处理的变化。
const pushWindow = 2 * time.Second

// changeBatch 按空间收集有变化的目录：第一个变化开始计时，窗口结束时交给 flush。
type changeBatch struct {
	mu      sync.Mutex
	window  time.Duration
	pending map[int64][]int64
	flush   func(spaceID int64, dirs []int64)
}

func (b *changeBatch) add(spaceID int64, dirs []int64) {
	if len(dirs) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	have, waiting := b.pending[spaceID]
	for _, d := range dirs {
		if !slices.Contains(have, d) {
			have = append(have, d)
		}
	}
	b.pending[spaceID] = have
	if !waiting {
		time.AfterFunc(b.window, func() {
			b.mu.Lock()
			dirs := b.pending[spaceID]
			delete(b.pending, spaceID)
			b.mu.Unlock()
			b.flush(spaceID, dirs)
		})
	}
}

// pushEntries 把目录变化推给能访问的人：能访问整个空间的收到全部目录，被共享的只收到他看得到的。
func (s *Service) pushEntries(spaceID int64, dirs []int64) {
	if s.pusher == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	push := func(users, dirs []int64) {
		if len(users) > 0 && len(dirs) > 0 {
			s.pusher.Push(users, protocol.FrameEventPush, protocol.SpaceEntriesChangedEvent{Kind: protocol.EventSpaceEntriesChanged,
				SpaceID: spaceID, DirIDs: dirs}, nil)
		}
	}
	sp, users, shared, err := s.audience(ctx, spaceID, dirs)
	if err != nil {
		s.log.WarnContext(ctx, "取能访问目录的人失败，没有推送 space_entries_changed", "space_id", spaceID, "err", err)
		return
	}
	push(users, dirs)
	for id, seen := range shared {
		if id != sp.OwnerRef {
			push([]int64{id}, seen)
		}
	}
}

// audience 返回能访问整个空间的人，以及被共享的人各自看得到 dirs 里的哪些目录。
func (s *Service) audience(ctx context.Context, spaceID int64, dirs []int64) (*space, []int64, map[int64][]int64, error) {
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	sp, err := load(ctx, s.q, spaceID, 0)
	if err != nil {
		return nil, nil, nil, err
	}
	users, err := accessors(ctx, s.q, snap, sp)
	if err != nil || sp.Kind != protocol.SpaceKindPersonal || sp.state(snap) != protocol.SpaceStateActive {
		return sp, users, nil, err
	}
	shares, err := s.q.SharesInSpace(ctx, spaceID)
	if err != nil || len(shares) == 0 {
		return sp, users, nil, err
	}
	paths, err := s.q.SpaceEntryPaths(ctx, dirs)
	shared := map[int64][]int64{}
	for _, p := range paths {
		line := PathIDs(childPath(&db.SpaceEntry{ID: p.ID, Path: p.Path}))
		for _, sh := range shares {
			if slices.Contains(line, sh.EntryID) && snap.Active(sh.UserID) && !slices.Contains(shared[sh.UserID], p.ID) {
				shared[sh.UserID] = append(shared[sh.UserID], p.ID)
			}
		}
	}
	return sp, users, shared, err
}

// DeptsChanged 在部门的成员或部门管理员变化后，把这些部门空间的 space_updated 推给 users（spaces.md「成员与状态变化」）。
func (s *Service) DeptsChanged(ctx context.Context, deptIDs, users []int64) {
	if len(deptIDs) == 0 {
		return
	}
	rows, err := s.q.SpacesByOwner(ctx, db.SpacesByOwnerParams{Kind: protocol.SpaceKindDept, Refs: deptIDs})
	if err != nil { // 没推到的在客户端下次打开文件库时更新
		s.log.WarnContext(ctx, "取部门空间失败，没有推送 space_updated", "dept_ids", deptIDs, "err", err)
	}
	for _, sp := range rows {
		s.pushUpdated(sp.ID, users)
	}
}

// GroupChanged 实现 im.Spaces：群改名、解散或成员的身份变化后，群开过群空间时推 space_updated 给 users。
func (s *Service) GroupChanged(ctx context.Context, convID int64, users []int64) {
	rows, err := s.q.SpacesByOwner(ctx, db.SpacesByOwnerParams{Kind: protocol.SpaceKindGroup, Refs: []int64{convID}})
	if err != nil { // 没推到的在客户端下次打开文件库时更新
		s.log.WarnContext(ctx, "取群空间失败，没有推送 space_updated", "conv_id", convID, "err", err)
	}
	for _, sp := range rows {
		s.pushUpdated(sp.ID, users)
	}
}
