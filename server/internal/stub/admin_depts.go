package stub

// 管理后台 · 部门：docs/api/http/admin.md「部门」的接口桩。

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"im/server/internal/protocol"
)

// adminUserRef 是带主部门和职务的人员引用。
func (s *Server) adminUserRef(id int64) protocol.AdminUserRef {
	ref := protocol.AdminUserRef{ID: id}
	if u := s.users[id]; u != nil {
		ref.DisplayName = u.name
		for _, m := range u.depts {
			if m.Primary {
				ref.DeptName, ref.Title = s.deptRef(m.DeptID).Name, m.Title
			}
		}
	}
	return ref
}

// adminDeptView 是后台看到的部门对象。
func (s *Server) adminDeptView(d *dept) protocol.AdminDept {
	v := protocol.AdminDept{ID: d.id, Name: d.name, Code: s.adminDB().codes[d.id], Sort: d.sort,
		Leaders: []protocol.UserRef{}, Admins: []protocol.AdminUserRef{}}
	if d.parentID != 0 {
		p := d.parentID
		v.ParentID = &p
	}
	for _, id := range d.leaderIDs {
		v.Leaders = append(v.Leaders, s.userRef(id))
	}
	sub := s.subDepts(d.id)
	for _, u := range s.sortedUsers() {
		if slices.ContainsFunc(u.roles, func(r protocol.AuthRole) bool {
			return r.Role == protocol.AuthRoleDeptAdmin && r.Dept != nil && r.Dept.ID == d.id
		}) {
			v.Admins = append(v.Admins, s.adminUserRef(u.id))
		}
		if u.disabled {
			continue
		}
		if inDepts(u, []int64{d.id}) {
			v.MemberCount++
		}
		if inDepts(u, sub) {
			v.TotalCount++
		}
	}
	return v
}

// adminSortedDepts 返回全部部门，按 parent_id、sort、id 排列（根部门在最前）。
func (s *Server) adminSortedDepts() []*dept {
	ds := make([]*dept, 0, len(s.depts))
	for _, d := range s.depts {
		ds = append(ds, d)
	}
	sort.Slice(ds, func(i, j int) bool {
		a, b := ds[i], ds[j]
		switch {
		case a.parentID != b.parentID:
			return a.parentID < b.parentID
		case a.sort != b.sort:
			return a.sort < b.sort
		}
		return a.id < b.id
	})
	return ds
}

// adminChildren 返回直属下级部门，按 sort、id 排列。
func (s *Server) adminChildren(parentID int64) []*dept {
	var out []*dept
	for _, d := range s.adminSortedDepts() {
		if d.parentID == parentID {
			out = append(out, d)
		}
	}
	return out
}

// adminFindDept 按路径参数 dept_id 找部门。
func (s *Server) adminFindDept(r *adminReq) (*dept, *apiError) {
	id, e := pathID(r.c, "dept_id")
	if e != nil {
		return nil, e
	}
	d := s.depts[id]
	if d == nil {
		return nil, notFoundMsg("部门不存在")
	}
	return d, nil
}

// adminSiblingNamed 返回同一上级下名为 name 的部门（except 除外）。
func (s *Server) adminSiblingNamed(parentID int64, name string, except int64) *dept {
	for _, d := range s.depts {
		if d.parentID == parentID && d.id != except && d.name == name {
			return d
		}
	}
	return nil
}

// adminCodeTaken 判断部门编号是否已被别的部门使用。
func (s *Server) adminCodeTaken(code string, except int64) bool {
	for id, c := range s.adminDB().codes {
		if id != except && c == code && s.depts[id] != nil {
			return true
		}
	}
	return false
}

func adminDeptConflict(field string) *apiError {
	msg := "同一上级部门下已有同名部门"
	if field == "code" {
		msg = "部门编号已被其他部门使用"
	}
	return fail(http.StatusConflict, protocol.CodeConflict, msg, map[string]any{"field": field})
}

func (s *Server) adminListDepts(r *adminReq) (int, any, *apiError) {
	items := []protocol.AdminDept{}
	ancestors := map[int64]bool{}
	for _, role := range r.u.roles {
		if role.Role != protocol.AuthRoleDeptAdmin || role.Dept == nil || s.depts[role.Dept.ID] == nil {
			continue
		}
		for id := s.depts[role.Dept.ID].parentID; id != 0 && s.depts[id] != nil; id = s.depts[id].parentID {
			ancestors[id] = true
		}
	}
	for _, d := range s.adminSortedDepts() {
		switch {
		case r.inScope(d.id):
			items = append(items, s.adminDeptView(d))
		case ancestors[d.id]: // 所管部门的上级只给 id、parent_id、name、sort
			v := protocol.AdminDept{ID: d.id, Name: d.name, Sort: d.sort, Leaders: []protocol.UserRef{}, Admins: []protocol.AdminUserRef{}}
			if d.parentID != 0 {
				p := d.parentID
				v.ParentID = &p
			}
			items = append(items, v)
		}
	}
	return http.StatusOK, protocol.AdminDeptListResponse{Items: items}, nil
}

func (s *Server) adminCreateDept(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminDeptCreateRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	name, code := strings.TrimSpace(req.Name), strings.TrimSpace(req.Code)
	fields := map[string]any{}
	adminCheckName(fields, "name", name)
	if req.ParentID <= 0 {
		fields["parent_id"] = "required"
	}
	if len(req.LeaderIDs) > 0 {
		fields["leader_ids"] = "not_direct_member" // 新部门还没有成员
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	if s.depts[req.ParentID] == nil {
		return 0, nil, notFoundMsg("上级部门不存在")
	}
	if s.adminSiblingNamed(req.ParentID, name, 0) != nil {
		return 0, nil, adminDeptConflict("name")
	}
	if code != "" && s.adminCodeTaken(code, 0) {
		return 0, nil, adminDeptConflict("code")
	}
	last := 0
	for _, c := range s.adminChildren(req.ParentID) {
		last = max(last, c.sort)
	}
	d := &dept{id: s.newID(), parentID: req.ParentID, name: name, sort: last + 1}
	// 新部门随之有一个部门群（还没有成员）。部门空间不模拟。
	g := s.addConv(&conv{id: s.newID(), typ: protocol.ConvTypeGroup, name: name, deptID: d.id,
		createdAt: s.now().UTC().Truncate(time.Millisecond)}, []int64{}, map[int64]*member{})
	d.groupConvID = g.id
	s.depts[d.id] = d
	if code != "" {
		s.adminDB().codes[d.id] = code
	}
	s.orgPushChanged()
	s.adminLog(r, "admin.dept.create", fmt.Sprintf("dept:%d", d.id), name, "新建部门 "+name,
		map[string]any{"name": name, "parent_id": d.parentID, "code": code})
	return http.StatusCreated, s.adminDeptView(d), nil
}

func (s *Server) adminUpdateDept(r *adminReq) (int, any, *apiError) {
	d, e := s.adminFindDept(r)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.AdminDeptUpdateRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	fields := map[string]any{}
	name, parent := d.name, d.parentID
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		adminCheckName(fields, "name", name)
	}
	if req.ParentID != nil {
		parent = *req.ParentID
		switch {
		case d.parentID == 0:
			fields["parent_id"] = "root_cannot_move"
		case parent <= 0:
			fields["parent_id"] = "required"
		case slices.Contains(s.subDepts(d.id), parent):
			fields["parent_id"] = "cycle" // 不能移到自己或自己的下级下面
		}
	}
	var leaders []int64
	if req.LeaderIDs != nil {
		leaders = []int64{}
		for _, id := range *req.LeaderIDs {
			u := s.users[id]
			switch {
			case slices.Contains(leaders, id):
				fields["leader_ids"] = "duplicate"
			case u == nil || !inDepts(u, []int64{d.id}):
				fields["leader_ids"] = "not_direct_member"
			default:
				leaders = append(leaders, id)
			}
		}
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	if s.depts[parent] == nil && parent != 0 {
		return 0, nil, notFoundMsg("上级部门不存在")
	}
	if (name != d.name || parent != d.parentID) && s.adminSiblingNamed(parent, name, d.id) != nil {
		return 0, nil, adminDeptConflict("name")
	}
	st := s.adminDB()
	code := st.codes[d.id]
	if req.Code != nil {
		code = strings.TrimSpace(*req.Code)
		if code != "" && s.adminCodeTaken(code, d.id) {
			return 0, nil, adminDeptConflict("code")
		}
	}

	changes := map[string]any{}
	if name != d.name {
		changes["name"] = []any{d.name, name}
		d.name = name
		if g := s.convs[d.groupConvID]; g != nil {
			g.name = name // 部门群随部门改名
		}
	}
	if code != st.codes[d.id] {
		changes["code"] = []any{st.codes[d.id], code}
		st.codes[d.id] = code
	}
	if leaders != nil && !slices.Equal(leaders, d.leaderIDs) {
		changes["leader_ids"] = []any{d.leaderIDs, leaders}
		d.leaderIDs = leaders
	}
	if parent != d.parentID {
		changes["parent_id"] = []any{d.parentID, parent}
		last := 0
		for _, c := range s.adminChildren(parent) {
			last = max(last, c.sort)
		}
		d.parentID, d.sort = parent, last+1
		// 上级部门的部门群成员按新位置重新计算。
		sub := s.subDepts(d.id)
		for _, u := range s.sortedUsers() {
			if inDepts(u, sub) {
				s.adminSyncGroups(u)
			}
		}
	}
	if len(changes) > 0 {
		s.orgPushChanged()
	}
	s.adminLog(r, "admin.dept.update", fmt.Sprintf("dept:%d", d.id), d.name, "修改部门 "+d.name,
		map[string]any{"name": d.name, "parent_id": d.parentID, "changes": changes})
	return http.StatusOK, s.adminDeptView(d), nil
}

func (s *Server) adminSortDepts(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminDeptSortRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	p := s.depts[req.ParentID]
	if p == nil {
		return 0, nil, badField("parent_id", "not_found")
	}
	children := s.adminChildren(p.id)
	expected := make([]int64, 0, len(children))
	for _, c := range children {
		expected = append(expected, c.id)
	}
	given := slices.Clone(req.DeptIDs)
	slices.Sort(given)
	want := slices.Clone(expected)
	slices.Sort(want)
	if !slices.Equal(given, want) {
		return 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "排序列表必须正好是该部门的全部直属部门",
			map[string]any{"fields": map[string]any{"dept_ids": "mismatch"}, "expected": expected})
	}
	for i, id := range req.DeptIDs {
		s.depts[id].sort = i + 1
	}
	s.orgPushChanged()
	s.adminLog(r, "admin.dept.sort", fmt.Sprintf("dept:%d", p.id), p.name, "调整"+p.name+"下级部门的顺序",
		map[string]any{"dept_ids": req.DeptIDs})
	return http.StatusNoContent, nil, nil
}

func (s *Server) adminDeleteDept(r *adminReq) (int, any, *apiError) {
	d, e := s.adminFindDept(r)
	if e != nil {
		return 0, nil, e
	}
	if d.parentID == 0 {
		return 0, nil, badField("dept_id", "root")
	}
	s.adminSyncRegs()
	var n protocol.AdminDeptNotEmptyDetails
	for _, u := range s.users {
		if inDepts(u, []int64{d.id}) {
			n.Members++
		}
	}
	n.Children = len(s.adminChildren(d.id))
	st := s.adminDB()
	for _, reg := range st.regs {
		if reg.status == protocol.AuthRegStatusPending && reg.deptID == d.id {
			n.PendingRegistrations++
		}
	}
	for _, rl := range st.rules {
		if slices.Contains(rl.deptIDs, d.id) || slices.Contains(rl.visibleDeptIDs, d.id) {
			n.VisibilityRules++
		}
	}
	if n != (protocol.AdminDeptNotEmptyDetails{}) {
		return 0, nil, fail(http.StatusConflict, protocol.CodeAdminDeptNotEmpty, "部门里还有人员、下级部门或被引用，不能删除", details(n))
	}
	delete(s.depts, d.id)
	delete(st.codes, d.id)
	// 部门管理员角色随之撤销（部门已没有成员，正常情况下不会还有）。部门群此时也没有成员，不另标记为已解散。
	for _, u := range s.users {
		u.roles = slices.DeleteFunc(slices.Clone(u.roles), func(r protocol.AuthRole) bool {
			return r.Role == protocol.AuthRoleDeptAdmin && r.Dept != nil && r.Dept.ID == d.id
		})
	}
	s.orgPushChanged()
	s.adminLog(r, "admin.dept.delete", fmt.Sprintf("dept:%d", d.id), d.name, "删除部门 "+d.name,
		map[string]any{"name": d.name, "parent_id": d.parentID})
	return http.StatusNoContent, nil, nil
}

func (s *Server) adminSetDeptAdmins(r *adminReq) (int, any, *apiError) {
	d, e := s.adminFindDept(r)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.AdminDeptAdminsRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	if req.UserIDs == nil {
		return 0, nil, badField("user_ids", "required")
	}
	ids := []int64{}
	for _, id := range req.UserIDs {
		u := s.users[id]
		switch {
		case u == nil:
			return 0, nil, badField("user_ids", "not_found")
		case u.disabled:
			return 0, nil, badField("user_ids", "account_disabled")
		case !inDepts(u, []int64{d.id}):
			return 0, nil, badField("user_ids", "not_direct_member")
		case !slices.Contains(ids, id):
			ids = append(ids, id)
		}
	}
	isAdminOf := func(r protocol.AuthRole) bool {
		return r.Role == protocol.AuthRoleDeptAdmin && r.Dept != nil && r.Dept.ID == d.id
	}
	before := []int64{}
	for _, u := range s.sortedUsers() {
		had := slices.ContainsFunc(u.roles, isAdminOf)
		if had {
			before = append(before, u.id)
		}
		want := slices.Contains(ids, u.id)
		switch {
		case had && !want:
			u.roles = slices.DeleteFunc(slices.Clone(u.roles), isAdminOf)
		case !had && want:
			ref := s.deptRef(d.id)
			u.roles = append(slices.Clone(u.roles), protocol.AuthRole{Role: protocol.AuthRoleDeptAdmin, Dept: &ref})
		default:
			continue
		}
		s.adminSyncGroups(u)
	}
	s.adminLog(r, "admin.dept.set_admins", fmt.Sprintf("dept:%d", d.id), d.name, "设置"+d.name+"的部门管理员",
		map[string]any{"before": before, "after": ids})
	return http.StatusOK, s.adminDeptView(d), nil
}
