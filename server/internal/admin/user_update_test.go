package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"im/server/internal/org"
	"im/server/internal/protocol"
)

func ptr[T any](v T) *T { return &v }

func TestUpdateUser(t *testing.T) {
	e := newEnv(t)
	type req = protocol.AdminUserUpdateRequest
	depts := func(ms ...protocol.OrgMembership) *[]protocol.OrgMembership {
		ms = append([]protocol.OrgMembership{}, ms...)
		return &ms
	}
	e.exec(t, "INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, 'dept_admin', 4, ?)", zhang, t0)
	e.exec(t, `INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at)
		VALUES (1, 'admin', '系统管理员', 'x', 'active', 'builtin', ?, ?)`, t0, t0)
	for _, c := range []struct {
		name string
		user int64
		to   int64
		req  req
		want string
	}{
		{"改资料", root, wang, req{DisplayName: ptr("王强强"), Phone: ptr("13900000001"), Email: ptr("W@example.com"), JoinedOn: ptr("2020-01-02"), Office: ptr("三楼 301")}, "200"},
		{"清空邮箱和入职日期", root, wang, req{Email: ptr(""), JoinedOn: ptr("")}, "200"},
		{"格式不对", root, wang, req{DisplayName: ptr(""), Phone: ptr("1"), Office: ptr(strings.Repeat("楼", 65)), Depts: depts()},
			`400 invalid_request {"fields":{"depts":"required","display_name":"required","office":"too_long","phone":"invalid"}}`},
		{"手机号重复", root, wang, req{Phone: ptr("13700000017")}, `409 conflict {"field":"phone","user_id":17}`},
		{"工号重复", root, wang, req{EmployeeNo: ptr("t0017")}, "409 username_taken"},
		{"改工号", root, wang, req{EmployeeNo: ptr("t0009")}, "200"},
		{"内置管理员的工号", root, 1, req{EmployeeNo: ptr("A1")}, "403 builtin_account"},
		{"内置管理员的部门", root, 1, req{Depts: depts(mem(3, "a", true, 1))}, "403 builtin_account"},
		{"内置管理员的姓名", root, 1, req{DisplayName: ptr("超级管理员")}, "200"},

		// 部门管理员 li 管信息技术部（3）和运维组（32）。
		{"范围内改资料", li, wang, req{DisplayName: ptr("王强"), Email: ptr("wang@example.com")}, "200"},
		{"范围内改办公室", li, wang, req{Office: ptr(" " + strings.Repeat("楼", 64))}, "200"},
		{"兼职人员的办公室", li, qian, req{Office: ptr("x")}, `403 forbidden {"fields":["office"]}`},
		{"范围内调部门", li, wang, req{Depts: depts(mem(3, "工程师", true, 1))}, "200"},
		{"改工号", li, wang, req{EmployeeNo: ptr("X1"), Phone: ptr("13900000002")}, `403 forbidden {"fields":["employee_no"]}`},
		{"把人调出范围", li, wang, req{Depts: depts(mem(4, "会计", true, 1))}, `403 forbidden {"fields":["depts"]}`},
		{"加上范围外的部门", li, wang, req{Depts: depts(mem(3, "工程师", true, 1), mem(4, "", false, 1))}, `403 forbidden {"fields":["depts"]}`},
		{"范围外的人", li, liu, req{DisplayName: ptr("x")}, "404 not_found"},
		{"改系统管理员", li, root, req{DisplayName: ptr("x"), Depts: depts(mem(3, "主管", true, 1))}, `403 forbidden {"fields":["display_name","depts"]}`},
		// 主部门在范围外的兼职人员：资料不能改，范围内那条的职务和排序可以改，不能增删或换主部门。
		{"兼职人员的资料", li, qian, req{Phone: ptr("13900000003")}, `403 forbidden {"fields":["phone"]}`},
		{"兼职人员范围内的职务", li, qian, req{Depts: depts(mem(4, "职员", true, 1), mem(32, "顾问", false, 5))}, "200"},
		{"兼职人员范围外的职务", li, qian, req{Depts: depts(mem(4, "主管", true, 1), mem(32, "顾问", false, 5))}, `403 forbidden {"fields":["depts"]}`},
		{"兼职人员移出范围内的部门", li, qian, req{Depts: depts(mem(4, "职员", true, 1))}, `403 forbidden {"fields":["depts"]}`},
		{"主部门在范围内，范围外的条目原样保留", li, zhang, req{Depts: depts(mem(32, "组长", true, 1), mem(4, "职员", false, 1))}, "200"},
		{"主部门在范围内，删掉范围外的条目", li, zhang, req{Depts: depts(mem(32, "组长", true, 1))}, `403 forbidden {"fields":["depts"]}`},
		{"把主部门换到范围外", li, zhang, req{Depts: depts(mem(4, "职员", true, 1), mem(32, "组长", false, 1))}, `403 forbidden {"fields":["depts"]}`},
	} {
		e.logs()
		want(t, c.name, e.call(t, c.user, "PATCH", fmt.Sprint("/users/", c.to), c.req, nil), c.want)
		switch {
		case c.want == "200":
			e.wantLogs(t, c.name, fmt.Sprint("admin.user.update user:", c.to))
		case c.want[:3] != "403" || c.want == "403 builtin_account":
			e.wantLogs(t, c.name)
		}
	}
	// 不再是财务部的直属成员：自动撤销部门管理员角色，记在日志里。
	e.logs()
	want(t, "离开管理的部门", e.call(t, root, "PATCH", fmt.Sprint("/users/", zhang), req{Depts: depts(mem(32, "组长", true, 1))}, nil), "200")
	raw, _ := json.Marshal(e.audits[0].Detail)
	if string(raw) != `{"changes":{"depts":[[{"dept_id":32,"title":"组长","primary":true,"sort":1},{"dept_id":4,"title":"职员","sort":1}],`+
		`[{"dept_id":32,"title":"组长","primary":true,"sort":1}]]},"revoked_roles":[{"role":"dept_admin","dept":{"id":4,"name":"财务部"}}]}` {
		t.Errorf("日志 = %s", raw)
	}
	want(t, "角色已撤销", e.call(t, zhang, "GET", "/users", nil, nil), "403 forbidden")
	if got := e.row(t, "SELECT CONCAT_WS(' ', username, employee_no, display_name, pinyin, phone, email) FROM users WHERE id = ?", wang); got !=
		"t0009 t0009 王强 wangqiang 13900000001 wang@example.com" {
		t.Errorf("王强 = %s", got)
	}
	// 改办公室：日志里有前后的值，通讯录跟着更新。
	e.logs()
	var u protocol.AdminUser
	was, pushed := e.row(t, "SELECT org_seq FROM users WHERE id = ?", wang), e.orgN
	want(t, "清空办公室", e.call(t, root, "PATCH", fmt.Sprint("/users/", wang), req{Office: ptr("")}, &u), "200")
	if raw, _ := json.Marshal(e.audits[0].Detail); u.Office != "" || string(raw) != `{"changes":{"office":["`+strings.Repeat("楼", 64)+`",""]}}` {
		t.Errorf("办公室 = %q，日志 = %s", u.Office, raw)
	}
	if e.row(t, "SELECT org_seq FROM users WHERE id = ?", wang) == was || e.orgN != pushed+1 {
		t.Error("改了办公室没有更新通讯录")
	}
	// 没有变化时不取号、不推送。
	seq, n := e.row(t, "SELECT seq FROM org_state"), e.orgN
	want(t, "没有变化", e.call(t, root, "PATCH", fmt.Sprint("/users/", wang), req{DisplayName: ptr("王强"), Office: ptr("")}, nil), "200")
	if e.row(t, "SELECT seq FROM org_state") != seq || e.orgN != n {
		t.Error("没有变化也取了号或推送了")
	}
}

// 改自己的签名和后台改人员同时进行时不会死锁，变更序号也不会倒退。
func TestConcurrentOrgWrites(t *testing.T) {
	e := newEnv(t)
	store := org.NewMySQLStore(e.conn)
	errs := make(chan error, 40)
	for i := range 20 {
		go func() {
			errs <- store.UpdateProfile(context.Background(), wang, ptr(fmt.Sprint("签名", i)), nil, t0)
		}()
		go func() {
			a := &Actor{UserID: root}
			_, err := e.svc.UpdateUser(context.Background(), a, wang, protocol.AdminUserUpdateRequest{DisplayName: ptr(fmt.Sprint("王强", i))})
			errs <- err
		}()
	}
	for range 40 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if got := e.row(t, "SELECT CONCAT(o.seq, ' ', u.org_seq) FROM org_state o JOIN users u ON u.id = ?", wang); got != "41 41" {
		t.Errorf("变更序号 = %s", got)
	}
}
