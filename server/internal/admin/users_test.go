package admin

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// list 是 user 用查询条件 q 看到的人：“姓名:状态”。
func (e *env) list(t *testing.T, user int64, q string) []string {
	t.Helper()
	var resp protocol.AdminUserListResponse
	want(t, "列表 "+q, e.call(t, user, "GET", "/users"+q, nil, &resp), "200")
	out := []string{}
	for _, u := range resp.Items {
		out = append(out, u.DisplayName+":"+u.State)
	}
	return out
}

func TestListUsers(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "UPDATE users SET email = 'li@example.com', joined_on = '2020-03-01' WHERE id = ?", li)
	e.exec(t, "UPDATE users SET joined_on = '2021-07-01', last_login_at = NULL WHERE id = ?", liu)
	e.exec(t, "UPDATE users SET failed_count = 5, locked_until = ? WHERE id = ?", t0.Add(time.Minute), wang)
	e.exec(t, "UPDATE users SET failed_count = 5, locked_until = ?, source = 'import' WHERE id = ?", t0, zhang) // 锁定已到期
	e.exec(t, "UPDATE user_departments SET sort = 2 WHERE user_id IN (?, ?)", qian, boss)
	e.exec(t, "UPDATE org_state SET seq = seq + 1")
	for _, c := range []struct {
		user int64
		q    string
		want []string
	}{
		// 按主部门里的排序、再按工号；部门管理员只看到至少一个所属部门在管理范围内的人，含兼职的。
		{root, "", []string{"王强:locked", "张伟:active", "李娜:active", "陈静:disabled", "刘洋:not_activated", "周管理:active", "钱敏:active", "吴总:active"}},
		{li, "", []string{"王强:locked", "张伟:active", "李娜:active", "周管理:active", "钱敏:active"}},
		{root, "?dept_id=3", []string{"王强:locked", "张伟:active", "李娜:active", "周管理:active", "钱敏:active"}},
		{root, "?dept_id=3&direct_only=true", []string{"张伟:active", "李娜:active", "周管理:active"}},
		{li, "?dept_id=4", []string{"张伟:active", "钱敏:active"}},
		{root, "?state=locked", []string{"王强:locked"}},
		{root, "?state=disabled", []string{"陈静:disabled"}},
		{li, "?state=disabled", []string{}},
		{root, "?source=import", []string{"张伟:active"}},
		{root, "?role=sysadmin", []string{"周管理:active", "吴总:active"}},
		{root, "?role=dept_admin", []string{"李娜:active"}},
		{root, "?joined_from=2020-03-01&joined_to=2021-06-30", []string{"李娜:active"}},
		{root, "?joined_from=2020-03-02", []string{"刘洋:not_activated"}},
		{root, "?q=LI@EXAMPLE", []string{"李娜:active"}},
		{root, "?q=t0041", []string{"刘洋:not_activated"}},
		{root, "?q=13700000030", []string{"钱敏:active"}},
		{root, "?q=%E9%92%B1", []string{"钱敏:active"}},
		{li, "?q=t0041", []string{}},
		{root, "?page=2&page_size=3", []string{"陈静:disabled", "刘洋:not_activated", "周管理:active"}},
		{root, "?page=9", []string{}},
	} {
		if got := e.list(t, c.user, c.q); !slices.Equal(got, c.want) {
			t.Errorf("用户 %d %s：%q，应为 %q", c.user, c.q, got, c.want)
		}
	}
	e.audits = nil
	e.list(t, li, "?dept_id=3&page_size=2")
	if a := e.audits; len(a) != 1 || a[0].Action != "admin.user.query" || a[0].Role != "dept_admin" ||
		fmt.Sprint(a[0].Detail) != "map[dept_id:3 total:5]" {
		t.Errorf("查询日志 = %+v", a)
	}
	e.audits = nil
	e.list(t, li, "?page=2")
	e.wantLogs(t, "翻页不写日志")
	e.list(t, li, "?page=2&page_size=1&q=T")
	if a := e.audits; len(a) != 1 || a[0].Detail["page"] != 2 || a[0].Detail["q"] != "T" {
		t.Errorf("直接从第 2 页查起的日志 = %+v", a)
	}
	e.logs()
	e.list(t, li, "?page=3&page_size=1&q=T")
	e.wantLogs(t, "接着翻页")
	e.list(t, root, "?page=3&page_size=1&q=T")
	e.wantLogs(t, "换一个人", "admin.user.query")
	want(t, "参数不对", e.call(t, root, "GET", "/users?dept_id=99&state=x&source=x&role=x&joined_from=2020-13-01&joined_to=x", nil, nil),
		`400 invalid_request {"fields":{"dept_id":"not_found","joined_from":"invalid","joined_to":"invalid","role":"invalid","source":"invalid","state":"invalid"}}`)
	want(t, "页大小", e.call(t, root, "GET", "/users?page=-1&page_size=101", nil, nil),
		`400 invalid_request {"fields":{"page":"out_of_range","page_size":"out_of_range"}}`)
}

func TestGetUser(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "UPDATE users SET disabled_reason = '离职', disabled_at = ? WHERE id = ?", t0, chen)
	var u protocol.AdminUser
	want(t, "详情", e.call(t, root, "GET", fmt.Sprint("/users/", li), nil, &u), "200")
	if u.EmployeeNo != "T0021" || u.Phone != "13700000021" || len(u.Roles) != 1 || u.Roles[0].Dept.Name != "信息技术部" ||
		len(u.Depts) != 1 || !u.Depts[0].Primary || u.LastLoginAt == nil || !u.CreatedAt.Equal(t0) {
		t.Errorf("详情 = %+v", u)
	}
	e.wantLogs(t, "详情", "admin.user.view user:21")
	want(t, "已禁用", e.call(t, root, "GET", fmt.Sprint("/users/", chen), nil, &u), "200")
	if u.State != "disabled" || u.DisabledReason != "离职" || u.DisabledAt == nil {
		t.Errorf("已禁用 = %+v", u)
	}
	e.logs()
	want(t, "兼职的", e.call(t, li, "GET", fmt.Sprint("/users/", qian), nil, &u), "200")
	if len(u.Depts) != 2 || u.Depts[0].DeptID != 4 {
		t.Errorf("所属部门 = %+v", u.Depts)
	}
	e.logs()
	want(t, "范围外的", e.call(t, li, "GET", fmt.Sprint("/users/", liu), nil, nil), "404 not_found")
	want(t, "不存在", e.call(t, root, "GET", "/users/999", nil, nil), "404 not_found")
	want(t, "格式不对", e.call(t, root, "GET", "/users/x", nil, nil), "404 not_found")
	e.wantLogs(t, "找不到的不写日志")
}
