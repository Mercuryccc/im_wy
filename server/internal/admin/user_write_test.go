package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

func mem(dept int64, title string, primary bool, sort int) protocol.OrgMembership {
	return protocol.OrgMembership{DeptID: dept, Title: title, Primary: primary, Sort: sort}
}

// row 读出一行，拼成字符串。
func (e *env) row(t *testing.T, q string, args ...any) string {
	t.Helper()
	var s string
	if err := e.conn.QueryRowContext(context.Background(), q, args...).Scan(&s); err != nil {
		t.Fatalf("%s：%v", q, err)
	}
	return s
}

// login 用工号和密码登录，返回错误码；成功时为“ok”，必须先改密时为“ok change”。
func (e *env) login(t *testing.T, no, password string) string {
	t.Helper()
	resp, err := e.auth.Login(context.Background(), protocol.AuthLoginRequest{Username: no, Password: password,
		Device: protocol.AuthLoginDevice{Platform: "windows"}}, "192.0.2.9", "")
	var ae *auth.Error
	switch {
	case errors.As(err, &ae):
		return ae.Body.Code
	case err != nil:
		t.Fatal(err)
	case resp.MustChangePassword:
		return "ok change"
	}
	return "ok"
}

func TestCreateUser(t *testing.T) {
	e := newEnv(t)
	req := protocol.AdminUserCreateRequest{DisplayName: " 唐亮 ", EmployeeNo: "IT0041", Phone: "15100009024", Email: "Tang@Example.com",
		JoinedOn: "2026-12-14", Office: " 三楼 306 ", Depts: []protocol.OrgMembership{mem(4, "", false, 7), mem(32, "机房值班员", true, 0)}}
	var resp protocol.AdminUserCreateResponse
	want(t, "新建", e.call(t, root, "POST", "/users", req, &resp), "201")
	u := resp.User
	if u.DisplayName != "唐亮" || u.Username != "IT0041" || u.EmployeeNo != "IT0041" || u.Email != "tang@example.com" ||
		u.JoinedOn != "2026-12-14" || u.Office != "三楼 306" || u.State != "not_activated" || u.Source != "manual" ||
		fmt.Sprint(u.Depts) != "[{32 机房值班员 true 2} {4  false 7}]" || len(resp.InitialPassword) != 12 {
		t.Errorf("新建的人 = %+v", resp)
	}
	if e.orgN != 1 || len(e.audits) != 1 || e.audits[0].Action != "admin.user.create" || e.audits[0].Target != fmt.Sprint("user:", u.ID) {
		t.Errorf("推送 %d 次，日志 %+v", e.orgN, e.audits)
	}
	if raw, _ := json.Marshal(e.audits); len(raw) == 0 || strings.Contains(string(raw), resp.InitialPassword) {
		t.Error("日志里有初始密码")
	}
	if got := e.row(t, "SELECT pinyin FROM users WHERE id = ?", u.ID); got != "tangliang" {
		t.Errorf("拼音 = %q", got)
	}
	want(t, "用初始密码登录", e.login(t, "IT0041", resp.InitialPassword), "ok change")
	// 人员行、所属关系行、涉及的部门和各级上级都记了这次的号，增量同步才找得到。
	if got := e.row(t, `SELECT CONCAT_WS(' ', (SELECT seq FROM org_state), (SELECT org_seq FROM users WHERE id = ?),
		(SELECT GROUP_CONCAT(org_seq) FROM user_departments WHERE user_id = ?), (SELECT GROUP_CONCAT(id, ':', org_seq ORDER BY id) FROM departments))`,
		u.ID, u.ID); got != "2 2 2,2 1:2,3:2,4:2,32:2" {
		t.Errorf("变更序号 = %s", got)
	}

	e.exec(t, `INSERT INTO registrations (username, display_name, phone, dept_id, password_hash, status, submitted_at)
		VALUES ('IT0050', '待审', '15100000050', 3, 'x', 'pending', ?), ('IT0051', '退回', '15100000051', 3, 'x', 'rejected', ?)`, t0, t0)
	e.logs()
	for _, c := range []struct {
		name string
		user int64
		edit func(r *protocol.AdminUserCreateRequest)
		want string
	}{
		{"字段都不对", root, func(r *protocol.AdminUserCreateRequest) {
			*r = protocol.AdminUserCreateRequest{EmployeeNo: "A 1", Phone: "123", Email: "x", JoinedOn: "2026-02-30", Office: strings.Repeat("楼", 65)}
		}, `400 invalid_request {"fields":{"depts":"required","display_name":"required","email":"invalid","employee_no":"invalid","joined_on":"invalid","office":"too_long","phone":"invalid"}}`},
		{"两个主部门", root, func(r *protocol.AdminUserCreateRequest) {
			r.Depts = []protocol.OrgMembership{mem(3, "a", true, 0), mem(4, "b", true, 0)}
		}, `400 invalid_request {"fields":{"depts":"primary_count"}}`},
		{"主部门没有职务", root, func(r *protocol.AdminUserCreateRequest) { r.Depts = []protocol.OrgMembership{mem(3, " ", true, 0)} },
			`400 invalid_request {"fields":{"depts":"title_required"}}`},
		{"部门不存在", root, func(r *protocol.AdminUserCreateRequest) { r.Depts = []protocol.OrgMembership{mem(99, "a", true, 0)} },
			`400 invalid_request {"fields":{"depts":"dept_not_found"}}`},
		{"工号重复，不分大小写", root, func(r *protocol.AdminUserCreateRequest) { r.EmployeeNo = "it0041" }, "409 username_taken"},
		{"工号有待审核的申请", root, func(r *protocol.AdminUserCreateRequest) { r.EmployeeNo = "IT0050" }, "409 username_taken"},
		{"手机号重复", root, func(r *protocol.AdminUserCreateRequest) { r.Phone = "13700000041" }, `409 conflict {"field":"phone","user_id":41}`},
		{"邮箱重复，不分大小写", root, func(r *protocol.AdminUserCreateRequest) { r.Email = "TANG@example.com" },
			fmt.Sprintf(`409 conflict {"field":"email","user_id":%d}`, u.ID)},
		{"部门管理员：范围外的人重复，不透露是谁", li, func(r *protocol.AdminUserCreateRequest) { r.Phone = "13700000041" }, `409 conflict {"field":"phone"}`},
		{"部门管理员：有一个部门在范围外", li, func(r *protocol.AdminUserCreateRequest) {
			r.Depts = []protocol.OrgMembership{mem(3, "a", true, 0), mem(4, "b", false, 0)}
		}, `403 forbidden {"fields":["depts"]}`},
		{"部门管理员：范围内", li, func(*protocol.AdminUserCreateRequest) {}, "201"},
		{"工号的申请已退回", root, func(r *protocol.AdminUserCreateRequest) { r.EmployeeNo, r.Phone = "IT0051", "15100000051" }, "201"},
	} {
		r := protocol.AdminUserCreateRequest{DisplayName: "新人", EmployeeNo: "IT0060", Phone: "15100000060",
			Depts: []protocol.OrgMembership{mem(32, "值班员", true, 0)}}
		c.edit(&r)
		want(t, c.name, e.call(t, c.user, "POST", "/users", r, nil), c.want)
	}
	if got := e.row(t, "SELECT GROUP_CONCAT(username) FROM registrations"); got != "IT0050" {
		t.Errorf("剩下的申请 = %s", got)
	}
}

// 邮箱只收英文字母、数字和符号；以前存的邮箱只差全半角、重音时，数据库认为重复，返回 409 而不是 500。
func TestEmailDuplicates(t *testing.T) {
	e := newEnv(t)
	req := protocol.AdminUserCreateRequest{DisplayName: "新人", EmployeeNo: "N0001", Phone: "13900000001", Email: "jose@example.invalid",
		Depts: []protocol.OrgMembership{mem(4, "会计", true, 0)}}
	for _, email := range []string{"josé@example.invalid", "ｊose@example.invalid", "jo\x01se@example.invalid", "@example.invalid", "a@b@example.invalid"} {
		bad := req
		bad.Email = email
		want(t, email, e.call(t, root, "POST", "/users", bad, nil), `400 invalid_request {"fields":{"email":"invalid"}}`)
	}
	e.exec(t, "UPDATE users SET email = 'ｊosé@example.invalid' WHERE id = ?", liu)
	want(t, "新建", e.call(t, root, "POST", "/users", req, nil), `409 conflict {"field":"email"}`)
	want(t, "修改", e.call(t, root, "PATCH", fmt.Sprint("/users/", wang), protocol.AdminUserUpdateRequest{Email: ptr("JOSE@example.invalid")}, nil),
		`409 conflict {"field":"email"}`)
	e.exec(t, "UPDATE users SET username = 'Ｎ０００１' WHERE id = ?", liu)
	req.Email = ""
	want(t, "工号只差全半角", e.call(t, root, "POST", "/users", req, nil), "409 username_taken")
}

// 有人的排序填到了上限：排在后面的人也用上限，带着这个值保存部门不会被拒绝。
func TestSortAtLimit(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "UPDATE user_departments SET sort = 1000000 WHERE user_id = ? AND dept_id = 4", liu)
	e.exec(t, "UPDATE org_state SET seq = seq + 1")
	var resp protocol.AdminUserCreateResponse
	want(t, "新建", e.call(t, root, "POST", "/users", protocol.AdminUserCreateRequest{DisplayName: "新人", EmployeeNo: "N0001", Phone: "13900000001",
		Depts: []protocol.OrgMembership{mem(4, "会计", true, 0)}}, &resp), "201")
	u := resp.User
	if u.Depts[0].Sort != 1000000 {
		t.Errorf("排序 = %d", u.Depts[0].Sort)
	}
	u.Depts[0].Title = "出纳"
	want(t, "原样带回排序", e.call(t, root, "PATCH", fmt.Sprint("/users/", u.ID), protocol.AdminUserUpdateRequest{Depts: &u.Depts}, nil), "200")
}
