package org

// 按部门判断范围，给其他模块用（文件库的部门空间、公告的接收范围）。不经可见性过滤，只给服务端内部用。

// Dept 返回部门，含已删除的；不存在时 ok 为 false。
func (s *Snapshot) Dept(id int64) (*Dept, bool) {
	d, ok := s.depts[id]
	return d, ok
}

// Live 报告部门现在在部门树上（没有删除，各级上级也都在）。
func (s *Snapshot) Live(id int64) bool { return s.live(id) }

// LiveDepts 返回部门树上的全部部门，先上级后下级。
func (s *Snapshot) LiveDepts() []int64 {
	out := make([]int64, len(s.order))
	for i, d := range s.order {
		out[i] = d.ID
	}
	return out
}

// Ancestors 返回部门自己和它的各级上级；部门不在部门树上时为空。
func (s *Snapshot) Ancestors(id int64) []int64 { return s.ancestors(id) }

// Subtree 返回部门自己和它的全部下级；部门不在部门树上时为空。
func (s *Snapshot) Subtree(id int64) []int64 {
	if !s.live(id) {
		return nil
	}
	return s.subtree(id)
}

// Rules 返回全部可见性规则，含没有启用的，按 ID。
func (s *Snapshot) Rules() []Rule { return s.allRules }

// DeptsOf 返回这个人所在的部门和它们的各级上级，不重复；人不存在时为空。
func (s *Snapshot) DeptsOf(userID int64) []int64 {
	u, ok := s.users[userID]
	if !ok {
		return nil
	}
	var out []int64
	for _, m := range u.Depts {
		for _, id := range s.ancestors(m.DeptID) {
			if !containsID(out, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// Sees 报告 viewer 能否在通讯录里看到 target，规则同 View.CanSee；只问几个人时用它，不用算出整个 View。
func (s *Snapshot) Sees(viewerID, targetID int64) bool {
	v, ok := s.users[viewerID]
	t, ok2 := s.users[targetID]
	return ok && ok2 && s.canSee(v, t)
}

// HiddenBy 返回让 viewer 看不到 target 的启用中的规则。
func (s *Snapshot) HiddenBy(viewerID, targetID int64) []int64 {
	v, ok := s.users[viewerID]
	t, ok2 := s.users[targetID]
	var out []int64
	for i := range s.rules {
		if ok && ok2 && v != t && s.hides(&s.rules[i], v, t) {
			out = append(out, s.rules[i].ID)
		}
	}
	return out
}

// Active 报告这个人存在、账号没有停用。
func (s *Snapshot) Active(userID int64) bool {
	u, ok := s.users[userID]
	return ok && !u.Disabled
}

// ActiveUsers 返回账号没有停用的全部人员，按 ID。
func (s *Snapshot) ActiveUsers() []int64 {
	var out []int64
	for _, u := range s.byID {
		if !u.Disabled {
			out = append(out, u.ID)
		}
	}
	return out
}

// ActiveIn 返回部门和它的下级部门里账号没有停用的人，按 ID。
func (s *Snapshot) ActiveIn(deptID int64) []int64 {
	var out []int64
	for _, u := range s.byID {
		if !u.Disabled && s.under(u, deptID) {
			out = append(out, u.ID)
		}
	}
	return out
}

// PinyinOf 返回这个人姓名的全拼和拼音首字母，都是小写；没有这个人时为空。
func (s *Snapshot) PinyinOf(userID int64) (full, initials string) {
	p := s.pinyin[userID]
	return p[0], p[1]
}

// Users 返回全部人员，含已停用的和系统内置管理员，按 ID；只能读，不要改。
func (s *Snapshot) Users() []*User { return s.byID }

// Hidden 报告有没有启用中的「人员隐藏」规则隐藏了这个人。规则的可见范围是给人用的，不是人在看时（开放接口）一律当作看不到。
func (s *Snapshot) Hidden(userID int64) bool {
	for i := range s.rules {
		if s.rules[i].Kind == RuleUserHidden && containsID(s.rules[i].HiddenUserIDs, userID) {
			return true
		}
	}
	return false
}
