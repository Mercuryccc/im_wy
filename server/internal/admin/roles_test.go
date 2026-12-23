package admin

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"im/server/internal/protocol"
)

func TestRoles(t *testing.T) {
	e := newEnv(t)
	type req = protocol.AdminSetRolesRequest
	type grants = []protocol.AdminRoleGrant
	sys, admin := protocol.AdminRoleGrant{Role: "sysadmin"}, func(dept int64) protocol.AdminRoleGrant {
		return protocol.AdminRoleGrant{Role: "dept_admin", DeptID: dept}
	}
	set := func(by, user int64, r any, out any) string {
		t.Helper()
		return e.call(t, by, "PUT", fmt.Sprint("/users/", user, "/roles"), r, out)
	}
	bad := func(why string) string { return `400 invalid_request {"fields":{"roles":"` + why + `"}}` }
	for _, c := range []struct {
		name string
		by   int64
		user int64
		req  any
		want string
	}{
		{"没带 roles", root, wang, nil, bad("required")},
		{"不认识的角色", root, wang, req{Roles: grants{{Role: "auditor"}}}, bad("invalid_role")},
		{"没给部门", root, wang, req{Roles: grants{admin(0)}}, bad("dept_required")},
		{"部门不存在", root, wang, req{Roles: grants{admin(99)}}, bad("dept_not_found")},
		{"不是直属成员", root, wang, req{Roles: grants{admin(3)}}, bad("not_direct_member")},
		{"账号已禁用", root, chen, req{Roles: grants{admin(4)}}, bad("account_disabled")},
		{"账号已禁用，撤销可以", root, chen, req{Roles: grants{}}, "200"},
		{"不存在", root, 99, req{Roles: grants{}}, "404 not_found"},
		{"撤销自己", root, root, req{Roles: grants{admin(3)}}, "409 self_operation"},
		// 部门管理员不能授予任何角色，自己管的部门也不行。
		{"部门管理员授予部门管理员", li, wang, req{Roles: grants{admin(32)}}, "403 forbidden"},
		{"部门管理员授予系统管理员", li, li, req{Roles: grants{sys, admin(3)}}, "403 forbidden"},
		{"部门管理员撤销系统管理员", li, root, req{Roles: grants{}}, "403 forbidden"},
	} {
		want(t, c.name, set(c.by, c.user, c.req, nil), c.want)
	}
	e.logs()
	e.spaces = nil

	var u protocol.AdminUser
	want(t, "设两个部门", set(root, zhang, req{Roles: grants{admin(3), admin(4), admin(3)}}, &u), "200")
	if len(u.Roles) != 2 || u.Roles[1].Dept.Name != "财务部" || !slices.Equal(e.spaces, []string{"[3 32] [17]", "[4] [17]"}) || e.orgN != 0 {
		t.Errorf("角色 %+v，文件库通知 %v，推送 %d 次", u.Roles, e.spaces, e.orgN)
	}
	raw, _ := json.Marshal(e.audits[0].Detail)
	if s := `{"after":[{"role":"dept_admin","dept":{"id":3,"name":"信息技术部"}},{"role":"dept_admin","dept":{"id":4,"name":"财务部"}}],"before":[]}`; string(raw) != s {
		t.Errorf("日志 = %s", raw)
	}
	e.wantLogs(t, "设两个部门", fmt.Sprint("admin.role.update user:", zhang))
	// 立即生效：能看到财务部的人了；只留一个部门时，另一个不动。
	want(t, "新的部门管理员", e.call(t, zhang, "GET", fmt.Sprint("/users/", liu), nil, nil), "200")
	e.spaces = nil
	want(t, "只留一个", set(root, zhang, req{Roles: grants{admin(3)}}, nil), "200")
	if !slices.Equal(e.spaces, []string{"[4] [17]"}) {
		t.Errorf("文件库通知 = %v", e.spaces)
	}
	want(t, "撤销后", e.call(t, zhang, "GET", fmt.Sprint("/users/", liu), nil, nil), "404 not_found")

	var list protocol.AdminRoleListResponse
	want(t, "列表", e.call(t, root, "GET", "/roles", nil, &list), "200")
	var got []string
	for _, r := range list.Items {
		dept := ""
		if r.Dept != nil {
			dept = r.Dept.Name
		}
		got = append(got, r.User.DisplayName+r.Username+r.Role+dept)
	}
	if !slices.Equal(got, []string{"周管理T0060sysadmin", "吴总T0061sysadmin", "张伟T0017dept_admin信息技术部", "李娜T0021dept_admin信息技术部"}) {
		t.Errorf("角色列表 = %q", got)
	}

	// 内置管理员的系统管理员不能撤销；至少留一名账号正常的系统管理员。
	e.exec(t, "UPDATE users SET source = 'builtin' WHERE id = ?", boss)
	want(t, "内置管理员", set(root, boss, req{Roles: grants{}}, nil), "403 builtin_account")
	e.exec(t, "UPDATE users SET source = 'manual' WHERE id = ?", boss)
	want(t, "撤销另一个", set(root, boss, req{Roles: grants{}}, nil), "200")
	want(t, "最后一名", set(root, root, req{Roles: grants{}}, nil), "409 last_sysadmin")
}
