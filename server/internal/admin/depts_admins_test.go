package admin

import (
	"fmt"
	"slices"
	"testing"

	"im/server/internal/protocol"
)

func TestSortDepts(t *testing.T) {
	e := newEnv(t)
	type req = protocol.AdminDeptSortRequest
	for _, c := range []struct {
		name string
		by   int64
		req  req
		want string
	}{
		{"上级不存在", root, req{ParentID: 99}, `400 invalid_request {"fields":{"parent_id":"not_found"}}`},
		{"少一个", root, req{ParentID: 1, DeptIDs: []int64{4}}, `400 invalid_request {"expected":[3,4],"fields":{"dept_ids":"mismatch"}}`},
		{"多一个", root, req{ParentID: 1, DeptIDs: []int64{4, 3, 32}}, `400 invalid_request {"expected":[3,4],"fields":{"dept_ids":"mismatch"}}`},
		{"重复", root, req{ParentID: 1, DeptIDs: []int64{4, 4}}, `400 invalid_request {"expected":[3,4],"fields":{"dept_ids":"mismatch"}}`},
		{"部门管理员", li, req{ParentID: 3, DeptIDs: []int64{32}}, "403 forbidden"},
		{"没有下级", root, req{ParentID: 4}, "204"},
	} {
		want(t, c.name, e.call(t, c.by, "POST", "/depts/sort", c.req, nil), c.want)
	}
	if e.orgN != 0 {
		t.Errorf("没有变化时推送 %d 次", e.orgN)
	}
	e.logs()
	want(t, "排序", e.call(t, root, "POST", "/depts/sort", req{ParentID: 1, DeptIDs: []int64{4, 3}}, nil), "204")
	if got := e.depts(t, root); got[1][:3] != "1/4" || got[2][:3] != "1/3" || e.orgN != 1 {
		t.Errorf("排序后 = %q，推送 %d 次", got, e.orgN)
	}
	e.wantLogs(t, "排序", "admin.dept.sort dept:1")
}

func TestSetDeptAdmins(t *testing.T) {
	e := newEnv(t)
	set := func(by, dept int64, body any, out any) string {
		t.Helper()
		return e.call(t, by, "PUT", fmt.Sprint("/depts/", dept, "/admins"), body, out)
	}
	ids := func(ids ...int64) any { return protocol.AdminDeptAdminsRequest{UserIDs: append([]int64{}, ids...)} }
	bad := func(why string) string { return `400 invalid_request {"fields":{"user_ids":"` + why + `"}}` }
	want(t, "没带名单", set(root, 3, nil, nil), bad("required"))
	want(t, "人不存在", set(root, 3, ids(li, 99), nil), bad("not_found"))
	want(t, "已禁用", set(root, 4, ids(chen), nil), bad("account_disabled"))
	want(t, "不是直属成员", set(root, 3, ids(wang), nil), bad("not_direct_member"))
	want(t, "部门不存在", set(root, 99, ids(), nil), "404 not_found")
	want(t, "部门管理员换自己部门的管理员", set(li, 3, ids(li, zhang), nil), "403 forbidden")
	e.logs()
	var d protocol.AdminDept
	want(t, "更换", set(root, 3, ids(zhang, zhang, root), &d), "200")
	if deptLine(d) != "1/3 信息技术部   张伟周管理 3/5" || !slices.Equal(e.spaces, []string{"[3 32] [17]", "[3 32] [21]", "[3 32] [60]"}) {
		t.Errorf("更换后 = %+v，文件库通知 %v", d, e.spaces)
	}
	if a := e.audits; len(a) != 1 || a[0].Action != "admin.dept.set_admins" || fmt.Sprint(a[0].Detail) != "map[after:[17 60] before:[21]]" {
		t.Errorf("日志 = %+v", a)
	}
	want(t, "撤下的人", e.call(t, li, "GET", "/depts", nil, nil), "403 forbidden")
	want(t, "任命的人", e.call(t, zhang, "GET", "/depts", nil, nil), "200")
	want(t, "系统管理员的角色不受影响", e.call(t, root, "GET", "/roles", nil, nil), "200")
	d = protocol.AdminDept{}
	want(t, "清空", set(root, 3, ids(), &d), "200")
	if len(d.Admins) != 0 {
		t.Errorf("清空后 = %+v", d.Admins)
	}
}

func TestDeleteDept(t *testing.T) {
	e := newEnv(t)
	for _, q := range []string{
		`INSERT INTO visibility_rules (kind, subject, enabled, created_at, updated_at) VALUES ('dept_isolation', '[4, 3]', FALSE, ?, ?)`,
		`INSERT INTO visibility_rules (kind, subject, scope, created_at, updated_at) VALUES ('user_hidden', '[9]', '{"dept_ids": [4], "user_ids": []}', ?, ?)`,
	} {
		e.exec(t, q, t0, t0)
	}
	e.exec(t, `INSERT INTO registrations (username, display_name, phone, dept_id, password_hash, status, submitted_at)
		VALUES ('T1', '甲', '13700000071', 4, 'x', 'pending', ?), ('T2', '乙', '13700000072', 4, 'x', 'rejected', ?)`, t0, t0)
	e.exec(t, `INSERT INTO departments (id, parent_id, name, code, path, sort, source, created_at, updated_at) VALUES (40, 4, '出纳组', 'D-40', '/', 1, 'manual', ?, ?)`, t0, t0)
	e.exec(t, "INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, 'dept_admin', 40, ?)", liu, t0)
	e.entries = 5
	del := func(by, dept int64) string {
		t.Helper()
		return e.call(t, by, "DELETE", fmt.Sprint("/depts/", dept), nil, nil)
	}
	want(t, "根部门", del(root, 1), `400 invalid_request {"fields":{"dept_id":"root"}}`)
	want(t, "不存在", del(root, 99), "404 not_found")
	want(t, "部门管理员", del(li, 32), "403 forbidden")
	// 停用的陈静也算人数。
	want(t, "不是空部门", del(root, 4),
		`409 dept_not_empty {"children":1,"members":4,"pending_registrations":1,"space_entries":5,"visibility_rules":2}`)
	want(t, "只有文件", del(root, 40), `409 dept_not_empty {"space_entries":5}`)
	e.entries = 0
	e.logs()
	want(t, "删除", del(root, 40), "204")
	e.wantLogs(t, "删除", "admin.dept.delete dept:40")
	if s := e.row(t, "SELECT CONCAT(d.org_seq, s.full_seq, d.deleted_at IS NOT NULL) FROM departments d, org_state s WHERE d.id = 40"); s != "221" || e.orgN != 1 {
		t.Errorf("库里 = %s，推送 %d 次", s, e.orgN)
	}
	want(t, "角色随之撤销", e.call(t, liu, "GET", "/depts", nil, nil), "403 forbidden")
	want(t, "再删一次", del(root, 40), "404 not_found")
	want(t, "名称和编号可以再用", e.call(t, root, "POST", "/depts", protocol.AdminDeptCreateRequest{ParentID: 4, Name: "出纳组", Code: "D-40"}, nil), "201")
}
