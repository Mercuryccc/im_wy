package admin

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"testing"
	"time"

	"im/server/internal/im"
	"im/server/internal/protocol"
)

// deptGroups 返回各部门群：部门 ID → “群名：在会话中的成员”，群管理员的 ID 后面带 *。
func (e *env) deptGroups(t *testing.T) map[int64]string {
	t.Helper()
	rows, err := e.conn.QueryContext(t.Context(), `SELECT c.dept_id, CONCAT(c.name, '：',
			COALESCE(GROUP_CONCAT(CONCAT(m.user_id, IF(m.role = 'admin', '*', '')) ORDER BY m.user_id SEPARATOR ' '), ''))
		FROM conversations c LEFT JOIN conversation_members m ON m.conv_id = c.id AND m.status = 'active'
		WHERE c.dept_id IS NOT NULL GROUP BY c.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var g string
		if err := rows.Scan(&id, &g); err != nil {
			t.Fatal(err)
		}
		out[id] = g
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// holdGroups 数批量操作有没有让部门群等它做完：没在等的时候收到几次通知。
type holdGroups struct {
	Groups
	held, loose int
}

func (g *holdGroups) DeptsChanged() {
	if g.held == 0 {
		g.loose++
	}
	g.Groups.DeptsChanged()
}

func (g *holdGroups) HoldDepts() func() {
	g.held++
	release := g.Groups.HoldDepts()
	return func() { g.held--; release() }
}

// 后台的每种操作做完以后，部门群自己跟着变；批量操作和导入在每个群里只写一条事件。
func TestDeptGroupsFollowAdmin(t *testing.T) {
	e := newEnv(t)
	g := &holdGroups{Groups: e.im}
	e.svc.groups = g
	ctx, cancel := context.WithCancel(t.Context())
	var run sync.WaitGroup
	run.Go(func() { e.im.RunDeptGroups(ctx) })
	defer func() { cancel(); run.Wait() }()

	now := map[int64]string{}
	events := 0
	check := func(what string, change map[int64]string, newEvents int) {
		t.Helper()
		maps.Copy(now, change)
		var got map[int64]string
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if got = e.deptGroups(t); maps.Equal(got, now) {
				break
			}
		}
		if !maps.Equal(got, now) {
			t.Fatalf("%s：部门群是 %v，应为 %v", what, got, now)
		}
		events += newEvents
		if n := e.row(t, "SELECT COUNT(*) FROM messages"); n != fmt.Sprint(events) {
			t.Fatalf("%s：一共写了 %s 条事件，应为 %d", what, n, events)
		}
	}
	ok := func(what, method, path string, body, out any, status string) {
		t.Helper()
		want(t, what, e.call(t, root, method, path, body, out), status)
	}
	type update = protocol.AdminUserUpdateRequest
	depts := func(ids ...int64) *[]protocol.OrgMembership {
		var out []protocol.OrgMembership
		for i, id := range ids {
			out = append(out, mem(id, "职员", i == 0, 0))
		}
		return &out
	}

	check("已有的部门补建", map[int64]string{1: "本单位：9 17 21 30 41 60 61", 3: "信息技术部：9 17 21* 30 60", 4: "财务部：17 30 41", 32: "运维组：9 30"}, 4)
	var made protocol.AdminUserCreateResponse
	ok("新建人员", "POST", "/users", protocol.AdminUserCreateRequest{DisplayName: "新人", EmployeeNo: "N1", Phone: "15100009024", Depts: *depts(4, 32)}, &made, "201")
	n := made.User.ID
	check("新建人员", map[int64]string{1: fmt.Sprint("本单位：9 17 21 30 41 60 61 ", n), 3: fmt.Sprint("信息技术部：9 17 21* 30 60 ", n),
		4: fmt.Sprint("财务部：17 30 41 ", n), 32: fmt.Sprint("运维组：9 30 ", n)}, 4)
	ok("禁用", "POST", fmt.Sprint("/users/", n, "/disable"), nil, nil, "200")
	check("禁用", map[int64]string{1: "本单位：9 17 21 30 41 60 61", 3: "信息技术部：9 17 21* 30 60", 4: "财务部：17 30 41", 32: "运维组：9 30"}, 4)
	ok("恢复", "POST", fmt.Sprint("/users/", chen, "/enable"), nil, nil, "200")
	check("恢复", map[int64]string{1: "本单位：9 17 21 30 35 41 60 61", 4: "财务部：17 30 35 41"}, 2)
	ok("改一个人的部门", "PATCH", fmt.Sprint("/users/", zhang), update{Depts: depts(3)}, nil, "200")
	check("改一个人的部门", map[int64]string{4: "财务部：30 35 41"}, 1)
	g.loose = 0
	ok("批量调部门", "POST", "/users/batch", protocol.AdminUserBatchRequest{Action: "move_dept", UserIDs: []int64{chen, liu}, FromDeptID: 4, ToDeptID: 32}, nil, "200")
	check("批量调部门", map[int64]string{3: "信息技术部：9 17 21* 30 35 41 60", 4: "财务部：30", 32: "运维组：9 30 35 41"}, 3)
	ok("批量禁用", "POST", "/users/batch", protocol.AdminUserBatchRequest{Action: "disable", UserIDs: []int64{chen, liu}}, nil, "200")
	check("批量禁用", map[int64]string{1: "本单位：9 17 21 30 60 61", 3: "信息技术部：9 17 21* 30 60", 32: "运维组：9 30"}, 3)
	if g.loose != 0 || g.held != 0 {
		t.Errorf("批量操作没做完就让部门群调整 %d 次，还有 %d 个没放开", g.loose, g.held)
	}

	ok("换部门管理员", "PUT", "/depts/3/admins", protocol.AdminDeptAdminsRequest{UserIDs: []int64{zhang}}, nil, "200")
	check("换部门管理员", map[int64]string{3: "信息技术部：9 17* 21 30 60"}, 2)
	ok("在人员页面授予角色", "PUT", fmt.Sprint("/users/", wang, "/roles"),
		protocol.AdminSetRolesRequest{Roles: []protocol.AdminRoleGrant{{Role: "dept_admin", DeptID: 32}}}, nil, "200")
	check("在人员页面授予角色", map[int64]string{32: "运维组：9* 30"}, 1)

	var d protocol.AdminDept
	ok("新建部门", "POST", "/depts", protocol.AdminDeptCreateRequest{ParentID: 4, Name: "出纳"}, &d, "201")
	check("新建部门", map[int64]string{d.ID: "出纳："}, 1)
	in := e.reg(t, "R01", "pending", d.ID, t0)
	var r protocol.AdminRegistration
	ok("审核通过", "POST", fmt.Sprint("/registrations/", in, "/approve"), protocol.AdminRegistrationApproveRequest{Version: 1}, &r, "200")
	check("审核通过", map[int64]string{1: fmt.Sprint("本单位：9 17 21 30 60 61 ", r.UserID), 4: fmt.Sprint("财务部：30 ", r.UserID),
		d.ID: fmt.Sprint("出纳：", r.UserID)}, 3)
	ok("部门改名并移动", "PATCH", fmt.Sprint("/depts/", d.ID), protocol.AdminDeptUpdateRequest{Name: ptr("机房"), ParentID: ptr(int64(32))}, nil, "200")
	check("部门改名并移动", map[int64]string{3: fmt.Sprint("信息技术部：9 17* 21 30 60 ", r.UserID), 4: "财务部：30",
		32: fmt.Sprint("运维组：9* 30 ", r.UserID), d.ID: fmt.Sprint("机房：", r.UserID)}, 4)
	ok("并入上级部门", "POST", "/users/batch", protocol.AdminUserBatchRequest{Action: "move_dept", UserIDs: []int64{r.UserID}, FromDeptID: d.ID, ToDeptID: 32}, nil, "200")
	check("并入上级部门", map[int64]string{d.ID: "机房："}, 1)
	ok("删除部门", "DELETE", fmt.Sprint("/depts/", d.ID), nil, nil, "204")

	id := e.confirmed(t, []string{"甲|M0001|13900000001|后勤处、财务部|司机||", "乙|M0002|13900000002|财务部|会计||"}, []string{"后勤处|"})
	e.work(t, id)
	e.finish(t, false)
	var a, b, dept int64
	if err := e.conn.QueryRow(`SELECT MIN(id), MAX(id), (SELECT id FROM departments WHERE name = '后勤处')
		FROM users WHERE username LIKE 'M%'`).Scan(&a, &b, &dept); err != nil {
		t.Fatal(err)
	}
	check("导入", map[int64]string{1: fmt.Sprint("本单位：9 17 21 30 60 61 ", r.UserID, " ", a, " ", b), 4: fmt.Sprint("财务部：30 ", a, " ", b),
		dept: fmt.Sprint("后勤处：", a)}, 3)

	// 部门管理员也不能把部门群当普通群管理。
	c, err := e.im.Conv(t.Context(), wang, e.convOf(t, 32))
	if err != nil || c.DeptID != 32 || c.Role != protocol.ConvRoleAdmin || c.OwnerID != 0 {
		t.Fatalf("部门群 = %+v %v", c, err)
	}
	_, addErr := e.im.AddMembers(t.Context(), wang, c.ID, protocol.ConvAddMembersRequest{UserIDs: []int64{boss}})
	for what, err := range map[string]error{"退群": e.im.Leave(t.Context(), qian, c.ID), "拉人": addErr, "移人": e.im.RemoveMember(t.Context(), wang, c.ID, qian),
		"转让": e.im.TransferOwner(t.Context(), wang, c.ID, protocol.ConvTransferOwnerRequest{UserID: qian}), "解散": e.im.Dissolve(t.Context(), wang, c.ID)} {
		var f *im.Error
		if !errors.As(err, &f) || f.Body.Code != protocol.CodeForbidden {
			t.Errorf("%s = %v", what, err)
		}
	}
}

func (e *env) convOf(t *testing.T, dept int64) int64 {
	t.Helper()
	var id int64
	if err := e.conn.QueryRow("SELECT id FROM conversations WHERE dept_id = ?", dept).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
