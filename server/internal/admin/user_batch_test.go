package admin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// 锁定账号输错 5 次。
func (e *env) lock(t *testing.T, no string) {
	t.Helper()
	for range 5 {
		e.login(t, no, "wrong")
	}
	want(t, "锁定后登录", e.login(t, no, "Passw0rd"), "account_locked")
}

func TestResetPassword(t *testing.T) {
	e := newEnv(t)
	e.setPassword(t, wang, "Passw0rd")
	want(t, "先登录", e.login(t, "T0009", "Passw0rd"), "ok")
	e.lock(t, "T0009")
	e.logs()
	path := fmt.Sprint("/users/", wang, "/reset-password")
	var resp protocol.AdminPasswordResetResponse
	want(t, "部门管理员重置", e.call(t, li, "POST", path, nil, &resp), "200")
	if len(resp.InitialPassword) != 12 || !resp.MustChangePassword || len(e.kicks) != 1 || e.orgN != 0 {
		t.Errorf("响应 %+v，踢下线 %v，推送 %d 次", resp, e.kicks, e.orgN)
	}
	if len(e.audits) != 1 || e.audits[0].Detail["revoked_devices"] != 1 || len(e.audits[0].Detail) != 1 {
		t.Errorf("日志 = %+v", e.audits)
	}
	e.wantLogs(t, "重置", fmt.Sprint("admin.user.reset_password user:", wang))
	// 上一次已经提交、却没有返回成功：登录已经失效，长连接还在。再重置一次会断开，别人的不动。
	e.connect(wang, "dv_x1", "dv_x2")
	e.connect(li, "dv_l1")
	e.kicks = nil
	want(t, "还连着时再重置", e.call(t, li, "POST", path, nil, &resp), "200")
	if fmt.Sprint(e.kicks) != "[dv_x1 admin dv_x2 admin]" || !e.Online("dv_l1") {
		t.Errorf("还连着时再重置，踢下线 %v", e.kicks)
	}
	want(t, "旧密码", e.login(t, "T0009", "Passw0rd"), "wrong_password")
	want(t, "新密码，锁定已解除", e.login(t, "T0009", resp.InitialPassword), "ok change")

	e.exec(t, "UPDATE users SET source = 'builtin' WHERE id = ?", boss)
	for _, c := range []struct {
		name string
		by   int64
		user int64
		want string
	}{
		{"内置管理员", root, boss, "403 builtin_account"},
		{"已禁用", root, chen, "409 conflict"},
		{"不存在", root, 99, "404 not_found"},
		{"部门管理员重置系统管理员", li, root, "403 forbidden"},
		{"部门管理员重置主部门在范围外的人", li, qian, "403 forbidden"},
		{"部门管理员重置范围外的人", li, liu, "404 not_found"},
		{"系统管理员重置另一个系统管理员", root, li, "200"},
	} {
		want(t, c.name, e.call(t, c.by, "POST", fmt.Sprint("/users/", c.user, "/reset-password"), nil, nil), c.want)
	}

	// 主部门在范围内，但还管理别的部门：拿到初始密码就能替他管理那个部门，所以不让部门管理员重置。
	admin := func(dept int64) {
		e.exec(t, "INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, 'dept_admin', ?, ?)", zhang, dept, t0)
	}
	path = fmt.Sprint("/users/", zhang, "/reset-password")
	admin(32)
	want(t, "对方管理的部门也在范围内", e.call(t, li, "POST", path, nil, nil), "200")
	admin(4)
	want(t, "对方还管理范围外的部门", e.call(t, li, "POST", path, nil, nil), "403 forbidden")
	var batch protocol.AdminUserBatchResponse
	want(t, "批量", e.call(t, li, "POST", "/users/batch", protocol.AdminUserBatchRequest{Action: "reset_password", UserIDs: []int64{zhang, wang}}, &batch), "200")
	if r := batch.Items; r[0].OK || r[0].Err.Code != "forbidden" || r[0].InitialPassword != "" || !r[1].OK {
		t.Errorf("批量 = %+v", r)
	}
	want(t, "系统管理员可以重置", e.call(t, root, "POST", path, nil, nil), "200")
}

func TestLockedUsers(t *testing.T) {
	e := newEnv(t)
	e.setPassword(t, wang, "Passw0rd")
	e.setPassword(t, liu, "Passw0rd")
	e.lock(t, "T0009")
	e.now = t0.Add(time.Minute)
	e.lock(t, "T0041")
	e.logs()
	list := func() []protocol.AdminLockedUser {
		t.Helper()
		var resp protocol.AdminLockedUserListResponse
		want(t, "锁定账号", e.call(t, root, "GET", "/locked-users", nil, &resp), "200")
		return resp.Items
	}
	got := list()
	if len(got) != 2 || got[0].User.ID != liu || got[1].User != (protocol.UserRef{ID: wang, DisplayName: "王强"}) ||
		got[1].Username != "T0009" || got[1].Source != "manual" || !got[1].LockedAt.Equal(t0) || got[1].LockedUntil != t0.Add(15*time.Minute) ||
		got[1].IP != "192.0.2.9" || got[1].FailedCount != 5 {
		t.Errorf("锁定账号 = %+v", got)
	}
	e.wantLogs(t, "锁定账号", "admin.locked_user.query")
	path := fmt.Sprint("/users/", wang, "/unlock")
	want(t, "解锁", e.call(t, root, "POST", path, nil, nil), "204")
	e.wantLogs(t, "解锁", fmt.Sprint("admin.user.unlock user:", wang))
	want(t, "没有锁定", e.call(t, root, "POST", path, nil, nil), "204")
	e.wantLogs(t, "没有锁定")
	want(t, "解锁后登录", e.login(t, "T0009", "Passw0rd"), "ok")
	want(t, "不存在", e.call(t, root, "POST", "/users/99/unlock", nil, nil), "404 not_found")
	e.now = t0.Add(20 * time.Minute) // 到期自动解锁
	if got := list(); len(got) != 0 {
		t.Errorf("到期后 = %+v", got)
	}
}

func TestBatch(t *testing.T) {
	e := newEnv(t)
	type req = protocol.AdminUserBatchRequest
	many := make([]int64, 201)
	for _, c := range []struct {
		name string
		by   int64
		req  req
		want string
	}{
		{"空请求", root, req{}, `400 invalid_request {"fields":{"action":"invalid","user_ids":"required"}}`},
		{"太多", root, req{Action: "disable", UserIDs: many, Reason: fmt.Sprintf("%033d", 0)},
			`400 invalid_request {"fields":{"reason":"too_long","user_ids":"too_many"}}`},
		{"没给部门", root, req{Action: "move_dept", UserIDs: []int64{wang}, ToDeptID: 99},
			`400 invalid_request {"fields":{"from_dept_id":"required","to_dept_id":"not_found"}}`},
		{"部门在范围外", li, req{Action: "move_dept", UserIDs: []int64{wang}, FromDeptID: 32, ToDeptID: 4},
			`403 forbidden {"fields":["to_dept_id"]}`},
	} {
		want(t, c.name, e.call(t, c.by, "POST", "/users/batch", c.req, nil), c.want)
	}
	// run 执行一次批量操作，返回每个人的错误码（成功为 ok）。
	run := func(by int64, r req) (out []string, items []protocol.AdminUserBatchResult) {
		t.Helper()
		var resp protocol.AdminUserBatchResponse
		want(t, r.Action, e.call(t, by, "POST", "/users/batch", r, &resp), "200")
		for i, it := range resp.Items {
			code := "ok"
			if it.Err != nil {
				code = it.Err.Code
			}
			if it.UserID != r.UserIDs[i] || it.OK != (it.Err == nil) {
				t.Errorf("第 %d 项 = %+v", i, it)
			}
			out = append(out, code)
		}
		return out, resp.Items
	}
	check := func(name string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s：%v，应为 %v", name, got, want)
		}
	}

	// 部门管理员调部门：不在原部门的人跳过；系统管理员、主部门在范围外的人不能动；看不到的人找不到。
	e.exec(t, "INSERT INTO user_departments (user_id, dept_id, title, is_primary, sort) VALUES (?, 3, '', FALSE, 1)", qian)
	e.logs()
	got, _ := run(li, req{Action: "move_dept", UserIDs: []int64{wang, root, qian, liu, 99, li}, FromDeptID: 3, ToDeptID: 32})
	check("部门管理员调部门", got, "ok", "forbidden", "forbidden", "not_found", "not_found", "ok")
	if n := len(e.audits); n != 2 || e.audits[1].Action != "admin.denied" || fmt.Sprint(e.audits[1].Detail["user_ids"]) != fmt.Sprint([]int64{root, qian}) ||
		e.audits[1].Detail["action"] != "move_dept" || e.audits[1].Detail["path"] != prefix+"/users/batch" {
		t.Errorf("越权的日志 = %+v", e.audits)
	}
	if a := e.audits; a[0].Target != fmt.Sprint("user:", li) || a[0].Summary != "把李娜（T0021）从信息技术部调到运维组" ||
		a[0].Detail["revoked_roles"] == nil {
		t.Errorf("日志 = %+v", a)
	}
	want(t, "调走后不再是部门管理员", e.call(t, li, "GET", "/users", nil, nil), "403 forbidden")
	if s := e.row(t, "SELECT CONCAT(dept_id, title, is_primary, sort) FROM user_departments WHERE user_id = ?", li); s != "32职员11" {
		t.Errorf("调部门后 = %s", s)
	}
	got, _ = run(root, req{Action: "move_dept", UserIDs: []int64{zhang, qian}, FromDeptID: 4, ToDeptID: 3})
	check("已在目标部门", got, "conflict", "conflict")

	got, items := run(root, req{Action: "reset_password", UserIDs: []int64{wang, chen}})
	check("重置密码", got, "ok", "conflict")
	if items[0].InitialPassword == "" || items[1].InitialPassword != "" {
		t.Errorf("初始密码 = %+v", items)
	}
	want(t, "用初始密码登录", e.login(t, "T0009", items[0].InitialPassword), "ok change")
	e.logs()
	got, _ = run(root, req{Action: "disable", UserIDs: []int64{wang, root, liu, wang}, Reason: "离职"})
	check("禁用", got, "ok", "self_operation", "ok", "conflict")
	e.wantLogs(t, "禁用", fmt.Sprint("admin.user.disable user:", wang), fmt.Sprint("admin.user.disable user:", liu))
}

// fakePeople 是人员索引：记下查询的部门，返回固定的顺序。
type fakePeople struct {
	depts []int64
	limit int
	err   error
}

func (f *fakePeople) People(_ context.Context, _ string, depts []int64, limit int) ([]int64, error) {
	f.depts, f.limit = depts, limit
	return []int64{chen, wang, 99, qian}, f.err
}

func TestUserSearch(t *testing.T) {
	e := newEnv(t)
	want(t, "没有搜索服务", e.call(t, root, "GET", "/user-search?q=w", nil, nil), "503 unavailable")
	f := &fakePeople{}
	e.svc.people = f
	want(t, "没有关键词", e.call(t, root, "GET", "/user-search?q=%20&limit=51", nil, nil),
		`400 invalid_request {"fields":{"limit":"out_of_range","q":"required"}}`)
	want(t, "关键词 101 字", e.call(t, root, "GET", "/user-search?q="+url.QueryEscape(strings.Repeat("王", 101)), nil, nil), `400 invalid_request {"fields":{"q":"too_long"}}`)
	want(t, "关键词 100 字", e.call(t, root, "GET", "/user-search?q="+url.QueryEscape(strings.Repeat("王", 100)), nil, nil), "200")
	var resp protocol.AdminUserSearchResponse
	ids := func() (out []int64) {
		for _, h := range resp.Items {
			out = append(out, h.User.ID)
		}
		return out
	}
	want(t, "系统管理员", e.call(t, root, "GET", "/user-search?q=w", nil, &resp), "200")
	if !slices.Equal(ids(), []int64{chen, wang, qian}) || f.depts != nil || f.limit != 20 || resp.Items[0].State != "disabled" ||
		!slices.Equal(resp.Items[2].Depts, []protocol.DeptRef{{ID: 4, Name: "财务部"}, {ID: 32, Name: "运维组"}}) {
		t.Errorf("%+v，部门 %v，条数 %d", resp.Items, f.depts, f.limit)
	}
	want(t, "部门管理员", e.call(t, li, "GET", "/user-search?q=w&limit=5", nil, &resp), "200")
	if !slices.Equal(ids(), []int64{wang, qian}) || !slices.Equal(f.depts, []int64{3}) || f.limit != 5 {
		t.Errorf("%v，部门 %v，条数 %d", ids(), f.depts, f.limit)
	}
	f.err = errors.New("连不上")
	want(t, "搜索出错", e.call(t, root, "GET", "/user-search?q=w", nil, nil), "503 unavailable")
}
