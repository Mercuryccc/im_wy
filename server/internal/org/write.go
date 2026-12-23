package org

import (
	"context"
	"fmt"
	"slices"

	"im/server/internal/db"
)

// LockSnapshot 给写组织数据的事务（管理后台）在开头调用：锁住组织变更序号，再读出当前的组织数据。
// 写组织数据的事务因此依次进行，按这份快照做的校验到提交时仍然成立。不取变更序号。
func LockSnapshot(ctx context.Context, q *db.Queries) (*Snapshot, error) {
	if err := q.LockOrgState(ctx); err != nil {
		return nil, fmt.Errorf("锁组织变更序号：%w", err)
	}
	d, err := load(ctx, q)
	if err != nil {
		return nil, err
	}
	return newSnapshot(d), nil
}

// TouchDepts 给 depts 和它们的各级上级（按 s 里的部门树）记变更序号 seq：人员的所属关系变化后，
// 改前改后涉及的部门都要记，部门对谁可见取决于其下有没有看得到的人。
func (s *Snapshot) TouchDepts(ctx context.Context, q *db.Queries, seq int64, depts []int64) error {
	var ids []int64
	for _, id := range depts {
		for _, a := range s.ancestors(id) {
			if !slices.Contains(ids, a) {
				ids = append(ids, a)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return q.TouchDepartments(ctx, db.TouchDepartmentsParams{OrgSeq: seq, Ids: ids})
}

// SortMax 是人员在部门里的排序号上限，防止超出列的范围；同号的按工号排。
const SortMax = 1_000_000

// LastSort 是排在部门最后要用的排序号，不超过 SortMax；except 这个人自己不算。
func (s *Snapshot) LastSort(deptID, except int64) int {
	last := 0
	for _, u := range s.byID {
		for _, m := range u.Depts {
			if m.DeptID == deptID && u.ID != except {
				last = max(last, m.Sort)
			}
		}
	}
	return min(last+1, SortMax)
}
