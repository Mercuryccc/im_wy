package admin

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"im/server/internal/protocol"
)

func TestUpdateDept(t *testing.T) {
	e := newEnv(t)
	type req = protocol.AdminDeptUpdateRequest
	patch := func(by, dept int64, r req, out any) string {
		t.Helper()
		return e.call(t, by, "PATCH", fmt.Sprint("/depts/", dept), r, out)
	}
	for _, c := range []struct {
		name string
		by   int64
		dept int64
		req  req
		want string
	}{
		{"不存在", root, 99, req{}, "404 not_found"},
		{"名称为空", root, 3, req{Name: ptr(" "), Code: ptr(fmt.Sprintf("%033d", 0))}, `400 invalid_request {"fields":{"code":"too_long","name":"required"}}`},
		{"移动根部门", root, 1, req{ParentID: ptr(int64(3))}, `400 invalid_request {"fields":{"parent_id":"root_cannot_move"}}`},
		{"移到自己的下级", root, 3, req{ParentID: ptr(int64(32))}, `400 invalid_request {"fields":{"parent_id":"cycle"}}`},
		{"移成根部门", root, 3, req{ParentID: ptr(int64(0))}, `400 invalid_request {"fields":{"parent_id":"required"}}`},
		{"上级不存在", root, 3, req{ParentID: ptr(int64(99))}, "404 not_found"},
		{"领导不是直属成员", root, 3, req{LeaderIDs: &[]int64{li, wang}}, `400 invalid_request {"fields":{"leader_ids":"not_direct_member"}}`},
		{"领导重复", root, 3, req{LeaderIDs: &[]int64{li, li}}, `400 invalid_request {"fields":{"leader_ids":"duplicate"}}`},
		{"同级重名", root, 3, req{Name: ptr("财务部")}, `409 conflict {"field":"name"}`},
		{"部门管理员改自己的部门", li, 3, req{Name: ptr("新名称")}, "403 forbidden"},
	} {
		want(t, c.name, patch(c.by, c.dept, c.req, nil), c.want)
	}
	e.logs()

	var d protocol.AdminDept
	want(t, "改资料", patch(root, 3, req{Name: ptr("信息中心"), Code: ptr("D-01"), LeaderIDs: &[]int64{zhang, li}}, &d), "200")
	if deptLine(d) != "1/3 信息中心 D-01 张伟李娜 李娜 3/5" || d.Sort != 1 || !slices.Equal(e.spaces, []string{"[3] [9 17 21 30 60]"}) {
		t.Errorf("改后 = %+v，文件库通知 %v", d, e.spaces)
	}
	raw, _ := json.Marshal(e.audits[0].Detail)
	if s := `{"changes":{"code":["","D-01"],"leader_ids":[[],[17,21]],"name":["信息技术部","信息中心"]},"name":"信息中心","parent_id":1}`; string(raw) != s {
		t.Errorf("日志 = %s", raw)
	}
	if s := e.row(t, "SELECT CONCAT(seq, full_seq) FROM org_state"); s != "21" { // 不要求全量同步
		t.Errorf("变更序号 = %s", s)
	}
	d = protocol.AdminDept{}
	want(t, "清空领导和编号", patch(root, 3, req{Code: ptr(""), LeaderIDs: &[]int64{}}, &d), "200")
	if deptLine(d) != "1/3 信息中心   李娜 3/5" {
		t.Errorf("清空后 = %+v", d)
	}
	e.logs()
	want(t, "没有变化", patch(root, 3, req{Name: ptr("信息中心")}, nil), "200")
	e.wantLogs(t, "没有变化", "admin.dept.update dept:3")

	// 移动：连同下级换路径，排到新的同级最后，要求全量同步；管理范围按新位置算。
	e.spaces = nil
	want(t, "移动", patch(root, 3, req{ParentID: ptr(int64(4))}, &d), "200")
	if deptLine(d) != "4/3 信息中心   李娜 3/5" || !slices.Equal(e.spaces, []string{"[1 4] [9 17 21 30 60]"}) {
		t.Errorf("移动后 = %+v，文件库通知 %v", d, e.spaces)
	}
	if s := e.row(t, "SELECT GROUP_CONCAT(path ORDER BY id) FROM departments WHERE id IN (3, 32)"); s != "/1/4/3/,/1/4/3/32/" {
		t.Errorf("路径 = %s", s)
	}
	if s := e.row(t, "SELECT CONCAT(seq, full_seq) FROM org_state"); s != "44" {
		t.Errorf("变更序号 = %s", s)
	}
	want(t, "任命财务部的部门管理员", e.call(t, root, "PUT", fmt.Sprint("/users/", liu, "/roles"),
		protocol.AdminSetRolesRequest{Roles: []protocol.AdminRoleGrant{{Role: "dept_admin", DeptID: 4}}}, nil), "200")
	want(t, "移进来的部门在管理范围内", e.call(t, liu, "GET", fmt.Sprint("/users/", wang), nil, nil), "200")
}
