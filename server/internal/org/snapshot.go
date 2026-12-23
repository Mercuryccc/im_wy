package org

import (
	"sort"
	"sync"
)

// Snapshot 是某个变更序号时的组织数据和按它算出的可见性，只读、可并发使用。
// 规则见 docs/api/http/org.md「可见性规则」「部门本身的可见」。
type Snapshot struct {
	State State

	depts    map[int64]*Dept // 含已删除的部门
	order    []*Dept         // 未删除、挂在树上的部门：先上级后下级，同级按 sort、再按 ID
	rank     map[int64]int   // 部门在 order 里的位置
	children map[int64][]int64
	users    map[int64]*User
	byID     []*User // 全部人员，按 ID
	pinyin   map[int64][2]string
	rules    []Rule // 启用中的规则
	allRules []Rule // 全部规则，含没有启用的

	mu    sync.Mutex
	views map[int64]*View
}

func newSnapshot(d *Data) *Snapshot {
	s := &Snapshot{
		State:    d.State,
		depts:    make(map[int64]*Dept, len(d.Depts)),
		rank:     map[int64]int{},
		children: map[int64][]int64{},
		users:    make(map[int64]*User, len(d.Users)),
		pinyin:   make(map[int64][2]string, len(d.Users)),
		views:    map[int64]*View{},
		allRules: d.Rules,
	}
	for i := range d.Depts {
		dp := &d.Depts[i]
		s.depts[dp.ID] = dp
	}
	var roots []*Dept
	kids := map[int64][]*Dept{}
	for i := range d.Depts {
		dp := &d.Depts[i]
		switch {
		case dp.Deleted:
		case dp.ParentID == 0:
			roots = append(roots, dp)
		default:
			kids[dp.ParentID] = append(kids[dp.ParentID], dp)
		}
	}
	bySort := func(ds []*Dept) {
		sort.Slice(ds, func(i, j int) bool {
			if ds[i].Sort != ds[j].Sort {
				return ds[i].Sort < ds[j].Sort
			}
			return ds[i].ID < ds[j].ID
		})
	}
	// 从根往下走，上级已删除或不存在的部门挂不到树上，不出现在通讯录里。
	var walk func(ds []*Dept)
	walk = func(ds []*Dept) {
		bySort(ds)
		for _, dp := range ds {
			if _, seen := s.rank[dp.ID]; seen {
				continue // 防环
			}
			s.rank[dp.ID] = len(s.order)
			s.order = append(s.order, dp)
			if dp.ParentID != 0 {
				s.children[dp.ParentID] = append(s.children[dp.ParentID], dp.ID)
			}
			walk(kids[dp.ID])
		}
	}
	walk(roots)

	for i := range d.Users {
		u := &d.Users[i]
		s.users[u.ID] = u
		s.byID = append(s.byID, u)
		full, ini := Pinyin(u.DisplayName)
		s.pinyin[u.ID] = [2]string{full, ini}
	}
	sort.Slice(s.byID, func(i, j int) bool { return s.byID[i].ID < s.byID[j].ID })
	for _, r := range d.Rules {
		if r.Enabled {
			s.rules = append(s.rules, r)
		}
	}
	return s
}

// live 报告部门在树上（未删除、上级都在）。
func (s *Snapshot) live(id int64) bool {
	_, ok := s.rank[id]
	return ok
}

// ancestors 返回部门自己和它的各级上级（只算在树上的）。
func (s *Snapshot) ancestors(id int64) []int64 {
	var out []int64
	for id != 0 && s.live(id) && len(out) <= len(s.order) {
		out = append(out, id)
		id = s.depts[id].ParentID
	}
	return out
}

// under 报告 u 的某个所属部门是 root 或 root 的下级。
func (s *Snapshot) under(u *User, root int64) bool {
	for _, m := range u.Depts {
		for _, a := range s.ancestors(m.DeptID) {
			if a == root {
				return true
			}
		}
	}
	return false
}

// subtree 返回部门自己和它的全部下级，顺序同 order。
func (s *Snapshot) subtree(id int64) []int64 {
	out := []int64{id}
	for i := 0; i < len(out); i++ {
		out = append(out, s.children[out[i]]...)
	}
	sort.Slice(out, func(i, j int) bool { return s.rank[out[i]] < s.rank[out[j]] })
	return out
}

// canSee 是 viewer 能否在通讯录里看到 target（不论 target 是否已停用）。
func (s *Snapshot) canSee(viewer, target *User) bool {
	if viewer.ID == target.ID {
		return true
	}
	if target.Builtin {
		return false // 系统内置管理员不进通讯录（docs/api/http/org.md 待确认）
	}
	for i := range s.rules {
		if s.hides(&s.rules[i], viewer, target) { // 同一人被几条规则隐藏时，要在每条规则的范围内才看得到（最保守）
			return false
		}
	}
	return true
}

// hides 报告规则 r 让 viewer 看不到 target。
func (s *Snapshot) hides(r *Rule, viewer, target *User) bool {
	switch r.Kind {
	case RuleDeptIsolation:
		a, b := r.DeptIDs[0], r.DeptIDs[1]
		return s.under(viewer, a) && s.under(target, b) || s.under(viewer, b) && s.under(target, a)
	case RuleUserHidden:
		return containsID(r.HiddenUserIDs, target.ID) && !containsID(r.VisibleUserIDs, viewer.ID) && !s.underAny(viewer, r.VisibleDeptIDs)
	}
	return false
}

func (s *Snapshot) underAny(u *User, roots []int64) bool {
	for _, r := range roots {
		if s.under(u, r) {
			return true
		}
	}
	return false
}

func containsID(ids []int64, id int64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// User 返回人员；不存在时 ok 为 false。
func (s *Snapshot) User(id int64) (*User, bool) {
	u, ok := s.users[id]
	return u, ok
}

// View 返回 viewer 看到的通讯录；viewer 不存在时 ok 为 false。结果按 viewer 缓存在快照里。
func (s *Snapshot) View(viewerID int64) (*View, bool) {
	viewer, ok := s.users[viewerID]
	if !ok {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if v := s.views[viewerID]; v != nil {
		return v, true
	}
	v := s.newView(viewer)
	s.views[viewerID] = v
	return v, true
}

// View 是一个人看到的通讯录。
type View struct {
	s        *Snapshot
	Viewer   *User
	users    map[int64]bool // 看得到的人（含本人和已停用的人）
	depts    map[int64]bool // 看得到的部门
	deptList []*Dept        // 看得到的部门，顺序同 Snapshot.order
}

func (s *Snapshot) newView(viewer *User) *View {
	v := &View{s: s, Viewer: viewer, users: map[int64]bool{}, depts: map[int64]bool{}}
	// 部门下有没有看得到的人（含已停用的人，他们也在同步结果里），连同各级上级一起标记。
	hasPeople := map[int64]bool{}
	for _, u := range s.byID {
		if !s.canSee(viewer, u) {
			continue
		}
		v.users[u.ID] = true
		for _, m := range u.Depts {
			for _, a := range s.ancestors(m.DeptID) {
				hasPeople[a] = true
			}
		}
	}
	own := map[int64]bool{}
	for _, m := range viewer.Depts {
		for _, a := range s.ancestors(m.DeptID) {
			own[a] = true
		}
	}
	// 与 viewer 隔离的部门：规则的一方是 viewer 的某个所属部门或其上级时，另一方及其下级。
	isolated := map[int64]bool{}
	for _, r := range s.rules {
		if r.Kind != RuleDeptIsolation {
			continue
		}
		a, b := r.DeptIDs[0], r.DeptIDs[1]
		if own[a] {
			isolated[b] = true
		}
		if own[b] {
			isolated[a] = true
		}
	}
	for _, d := range s.order {
		ok := own[d.ID]
		if !ok {
			parentOK := d.ParentID == 0 || v.depts[d.ParentID]
			ok = parentOK && !isolated[d.ID] && hasPeople[d.ID]
		}
		if ok {
			v.depts[d.ID] = true
			v.deptList = append(v.deptList, d)
		}
	}
	return v
}

// CanSee 报告 viewer 能否看到 id 这个人（含已停用的人）。
func (v *View) CanSee(id int64) bool { return v.users[id] }

// CanSeeDept 报告 viewer 能否看到这个部门。
func (v *View) CanSeeDept(id int64) bool { return v.depts[id] }

// Depts 返回看得到的部门，先上级后下级，同级按排序。
func (v *View) Depts() []*Dept { return v.deptList }

// Users 返回看得到的人（含本人和已停用的人），按 ID。
func (v *View) Users() []*User {
	out := make([]*User, 0, len(v.users))
	for _, u := range v.s.byID {
		if v.users[u.ID] {
			out = append(out, u)
		}
	}
	return out
}

// MemberCount 是部门及下级部门里看得到、账号正常的人数（一人多部门只算一次）。
func (v *View) MemberCount(deptID int64) int {
	return len(v.members(deptID, false))
}

// Members 返回部门成员（看得到、账号正常的人）：directOnly 为 false 时连同下级部门，每人只出现一次。
// 每人放在主部门（主部门在范围内时）或范围内排在最前的部门；按部门的先后、部门内排序、拼音、ID 排列。
func (v *View) Members(deptID int64, directOnly bool) []*User {
	return v.members(deptID, directOnly)
}

func (v *View) members(deptID int64, directOnly bool) []*User {
	s := v.s
	scope := map[int64]bool{deptID: true}
	if !directOnly {
		for _, id := range s.subtree(deptID) {
			scope[id] = true
		}
	}
	type entry struct {
		u    *User
		m    Membership
		rank int
	}
	var es []entry
	for _, u := range s.byID {
		if u.Disabled || !v.users[u.ID] {
			continue
		}
		var best *Membership
		for i := range u.Depts {
			m := &u.Depts[i]
			if !scope[m.DeptID] {
				continue
			}
			if best == nil || m.Primary || (!best.Primary && s.rank[m.DeptID] < s.rank[best.DeptID]) {
				best = m
			}
		}
		if best != nil {
			es = append(es, entry{u: u, m: *best, rank: s.rank[best.DeptID]})
		}
	}
	sort.SliceStable(es, func(i, j int) bool {
		a, b := es[i], es[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.m.Sort != b.m.Sort {
			return a.m.Sort < b.m.Sort
		}
		if pa, pb := s.pinyin[a.u.ID][0], s.pinyin[b.u.ID][0]; pa != pb {
			return pa < pb
		}
		return a.u.ID < b.u.ID
	})
	out := make([]*User, len(es))
	for i, e := range es {
		out[i] = e.u
	}
	return out
}

// SharesDept 报告两人至少同属一个部门（不含上下级，用于“仅本部门”）。
func SharesDept(a, b *User) bool {
	for _, x := range a.Depts {
		for _, y := range b.Depts {
			if x.DeptID == y.DeptID {
				return true
			}
		}
	}
	return false
}
