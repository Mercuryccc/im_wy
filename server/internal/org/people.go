package org

// Person 是人员检索（后台按人筛选）和分词词典要用的人员资料，不经可见性过滤，只给服务端内部用。
type Person struct {
	ID       int64
	Username string // 工号
	Name     string
	Pinyin   string   // 全拼
	Initials string   // 拼音首字母
	Depts    []string // 所在部门的名称
	DeptIDs  []int64  // 所在部门和它们的各级上级，部门管理员按管理范围筛选用
}

// People 返回全部人员，含已停用的，按 ID。
func (s *Snapshot) People() []Person {
	out := make([]Person, 0, len(s.byID))
	for _, u := range s.byID {
		p := Person{ID: u.ID, Username: u.Username, Name: u.DisplayName, Pinyin: s.pinyin[u.ID][0], Initials: s.pinyin[u.ID][1]}
		seen := map[int64]bool{}
		for _, m := range u.Depts {
			if s.live(m.DeptID) {
				p.Depts = append(p.Depts, s.depts[m.DeptID].Name)
			}
			for _, id := range s.ancestors(m.DeptID) {
				if !seen[id] {
					seen[id] = true
					p.DeptIDs = append(p.DeptIDs, id)
				}
			}
		}
		out = append(out, p)
	}
	return out
}

// DeptNames 返回未删除的部门的名称。
func (s *Snapshot) DeptNames() []string {
	out := make([]string, len(s.order))
	for i, d := range s.order {
		out[i] = d.Name
	}
	return out
}
