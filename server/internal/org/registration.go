package org

import (
	"context"

	"im/server/internal/protocol"
)

// Departments 给 auth 用（实现 auth.Departments）：自助注册页的部门列表，以及按 ID 查部门名称。
type Departments struct{ cache *Cache }

// Departments 返回给 auth 用的部门数据，和通讯录共用同一份缓存。
func (s *Service) Departments() Departments { return Departments{cache: s.cache} }

// ForRegistration 是注册页可选的部门（docs/api/http/auth.md「GET /api/v1/auth/register/departments」）：
// 启用中的部门隔离规则里的部门和它们的全部下级都不列出；顺序同通讯录的部门树，上级总在下级前面。
func (d Departments) ForRegistration(ctx context.Context) ([]protocol.AuthRegisterDept, error) {
	snap, err := d.cache.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	excluded := map[int64]bool{}
	for _, r := range snap.rules {
		if r.Kind != RuleDeptIsolation {
			continue
		}
		for _, id := range r.DeptIDs {
			if snap.live(id) {
				for _, sub := range snap.subtree(id) {
					excluded[sub] = true
				}
			}
		}
	}
	out := []protocol.AuthRegisterDept{}
	for _, dp := range snap.order {
		if excluded[dp.ID] {
			continue
		}
		item := protocol.AuthRegisterDept{ID: dp.ID, Name: dp.Name}
		if dp.ParentID != 0 {
			parent := dp.ParentID
			item.ParentID = &parent
		}
		out = append(out, item)
	}
	return out, nil
}

// Names 返回部门名称；已删除或不存在的部门不在结果里。
func (d Departments) Names(ctx context.Context, ids []int64) (map[int64]string, error) {
	snap, err := d.cache.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(ids))
	for _, id := range ids {
		if dp, ok := snap.depts[id]; ok && !dp.Deleted {
			out[id] = dp.Name
		}
	}
	return out, nil
}
