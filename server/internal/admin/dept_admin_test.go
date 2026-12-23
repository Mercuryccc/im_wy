package admin

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

// 验收：部门管理员（李娜，管信息技术部和运维组）在每个能调的接口上，管理范围内的能做，
// 范围外的人、把人调出范围、授予角色和动系统管理员都被拒绝。各接口的细节在各自的测试里。
func TestDeptAdminEveryRoute(t *testing.T) {
	e := newEnv(t)
	for _, u := range []int64{wang, liu, root} {
		e.setPassword(t, u, "Passw0rd")
	}
	in, out := e.reg(t, "R01", "pending", 32, t0), e.reg(t, "R02", "pending", 4, t0)
	in2 := e.reg(t, "R03", "pending", 3, t0)
	m := func(dept int64, primary bool) protocol.OrgMembership {
		return protocol.OrgMembership{DeptID: dept, Title: "职员", Primary: primary, Sort: 1}
	}
	type M = protocol.OrgMembership
	type patch = protocol.AdminUserUpdateRequest
	type batch = protocol.AdminUserBatchRequest
	v1 := protocol.AdminRegistrationApproveRequest{Version: 1} // 退回的请求也用它，字段相同
	create := func(no string, depts ...M) protocol.AdminUserCreateRequest {
		return protocol.AdminUserCreateRequest{DisplayName: "新人", EmployeeNo: no, Phone: "13900000001", Depts: depts}
	}
	const denied, missing = "403 forbidden", "404 not_found"
	allowed, refused := map[string]bool{}, map[string]bool{}
	for _, c := range []struct {
		name, route string
		id          int64
		body        any
		want        string
	}{
		{"范围内新建", "POST /users", 0, create("N01", m(32, true)), "201"},
		{"范围外新建", "POST /users", 0, create("N02", m(4, true)), denied},
		{"新建时兼职在范围外", "POST /users", 0, create("N02", m(3, true), m(4, false)), denied},
		{"看范围内的人", "GET /users/:user_id", wang, nil, "200"},
		{"看范围外的人", "GET /users/:user_id", liu, nil, missing},
		{"改范围内的人", "PATCH /users/:user_id", wang, patch{DisplayName: ptr("王强")}, "200"},
		{"在范围内调部门", "PATCH /users/:user_id", wang, patch{Depts: &[]M{m(3, true)}}, "200"},
		{"改范围外的人", "PATCH /users/:user_id", liu, patch{DisplayName: ptr("刘")}, missing},
		{"调出范围", "PATCH /users/:user_id", wang, patch{Depts: &[]M{m(4, true)}}, denied},
		{"加一个范围外的部门", "PATCH /users/:user_id", wang, patch{Depts: &[]M{m(3, true), m(4, false)}}, denied},
		{"去掉范围外的部门", "PATCH /users/:user_id", zhang, patch{Depts: &[]M{m(3, true)}}, denied},
		{"只兼职在范围内的人改姓名", "PATCH /users/:user_id", qian, patch{DisplayName: ptr("钱")}, denied},
		{"改工号", "PATCH /users/:user_id", wang, patch{EmployeeNo: ptr("N09")}, denied},
		{"改系统管理员", "PATCH /users/:user_id", root, patch{DisplayName: ptr("周")}, denied},
		{"禁用范围内的人", "POST /users/:user_id/disable", wang, nil, "200"},
		{"禁用范围外的人", "POST /users/:user_id/disable", liu, nil, missing},
		{"禁用只兼职在范围内的人", "POST /users/:user_id/disable", qian, nil, denied},
		{"禁用系统管理员", "POST /users/:user_id/disable", root, nil, denied},
		{"恢复范围内的人", "POST /users/:user_id/enable", wang, nil, "200"},
		{"恢复范围外的人", "POST /users/:user_id/enable", chen, nil, missing},
		{"恢复系统管理员", "POST /users/:user_id/enable", root, nil, denied},
		{"重置范围内的人的密码", "POST /users/:user_id/reset-password", wang, nil, "200"},
		{"重置范围外的人的密码", "POST /users/:user_id/reset-password", liu, nil, missing},
		{"重置系统管理员的密码", "POST /users/:user_id/reset-password", root, nil, denied},
		{"通过范围内的申请", "POST /registrations/:reg_id/approve", in, v1, "200"},
		{"通过范围外的申请", "POST /registrations/:reg_id/approve", out, v1, missing},
		{"退回范围内的申请", "POST /registrations/:reg_id/reject", in2, v1, "200"},
		{"退回范围外的申请", "POST /registrations/:reg_id/reject", out, v1, missing},
		{"授予系统管理员", "PUT /users/:user_id/roles", wang, map[string]any{"sysadmin": true}, denied},
		{"设置部门管理员", "PUT /depts/:dept_id/admins", 32, map[string]any{"user_ids": []int64{wang}}, denied},
	} {
		method, path, _ := strings.Cut(c.route, " ")
		id := fmt.Sprint(c.id)
		got := e.call(t, li, method, strings.NewReplacer(":user_id", id, ":reg_id", id, ":dept_id", id).Replace(path), c.body, nil)
		if got, _, _ = strings.Cut(got, " {"); got != c.want {
			t.Errorf("%s：%s，应为 %s", c.name, got, c.want)
		}
		if strings.HasPrefix(c.want, "2") {
			allowed[c.route] = true
		} else {
			refused[c.route] = true
		}
	}
	for _, c := range []struct {
		name string
		body batch
		want string
	}{
		{"批量禁用", batch{Action: "disable", UserIDs: []int64{wang, liu, root}}, "9 ok，41 not_found，60 forbidden"},
		{"批量重置密码", batch{Action: "reset_password", UserIDs: []int64{zhang, liu, root}}, "17 ok，41 not_found，60 forbidden"},
	} {
		var resp protocol.AdminUserBatchResponse
		want(t, c.name, e.call(t, li, "POST", "/users/batch", c.body, &resp), "200")
		var got []string
		for _, r := range resp.Items {
			s := "ok"
			if !r.OK {
				s = r.Err.Code
			}
			got = append(got, fmt.Sprint(r.UserID, " ", s))
		}
		want(t, c.name, strings.Join(got, "，"), c.want)
	}
	want(t, "批量调到范围外", e.call(t, li, "POST", "/users/batch", batch{Action: "move_dept", UserIDs: []int64{wang}, FromDeptID: 3, ToDeptID: 4}, nil), denied+` {"fields":["to_dept_id"]}`)
	allowed["POST /users/batch"], refused["POST /users/batch"] = true, true

	// 列表只有范围内的；人员索引里有范围外的人也不返回
	e.svc.people = &fakePeople{}
	for route, c := range map[string]struct{ path, has string }{
		"GET /users": {"/users?page_size=100", "王强"}, "GET /user-search": {"/user-search?q=w", "王强"},
		"GET /registrations": {"/registrations", "R01"}, "GET /depts": {"/depts", "运维组"},
	} {
		_, w := e.send(t, li, httptest.NewRequest("GET", prefix+c.path, nil))
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, c.has) || strings.Contains(body, "刘洋") || strings.Contains(body, "陈静") || strings.Contains(body, "R02") {
			t.Errorf("%s = %d %s", route, w.Code, body)
		}
		allowed[route], refused[route] = true, true
	}
	raw, _ := json.Marshal(protocol.AdminUserExportRequest{})
	_, w := e.send(t, li, httptest.NewRequest("POST", prefix+"/users/export", strings.NewReader(string(raw))))
	b, err := xlsx.Open(w.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := b.Rows("人员", 100)
	if s := fmt.Sprint(rows); err != nil || !strings.Contains(s, "王强") || strings.Contains(s, "刘洋") {
		t.Errorf("导出 = %s %v", s, err)
	}
	allowed["POST /users/export"], refused["POST /users/export"] = true, true

	for _, rt := range e.h.routes() {
		if key := rt.method + " " + rt.path; rt.need != sysOnly && (!allowed[key] || !refused[key]) {
			t.Errorf("%s 没有测到：能做 %v，被拒绝 %v", key, allowed[key], refused[key])
		}
	}
}
