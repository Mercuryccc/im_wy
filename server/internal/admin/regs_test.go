package admin

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// reg 建一条注册申请，返回 ID；status 不是 pending 时在 at 由 root 处理过。
func (e *env) reg(t *testing.T, no, status string, dept int64, at time.Time) int64 {
	t.Helper()
	hash, err := e.auth.HashPassword("Regpass88")
	if err != nil {
		t.Fatal(err)
	}
	id := e.exec(t, `INSERT INTO registrations (username, display_name, phone, dept_id, title, note, password_hash, status, platform, ip, submitted_at)
		VALUES (?, ?, ?, ?, '职员', '新来的', ?, ?, 'windows', '192.0.2.5', ?)`, no, "申请"+no, "138000000"+no[len(no)-2:], dept, hash, status, at)
	if status != "pending" {
		e.exec(t, "UPDATE registrations SET reviewer_id = ?, reviewer_role = 'sysadmin', reviewed_at = ? WHERE id = ?", root, at, id)
	}
	return id
}

func TestRegistrationList(t *testing.T) {
	e := newEnv(t)
	day := 24 * time.Hour
	e.reg(t, "R01", "pending", 32, t0.Add(-time.Hour))
	e.reg(t, "R02", "pending", 4, t0.Add(-50*day)) // 待审核的不受天数限制
	e.reg(t, "R03", "rejected", 3, t0.Add(-2*day))
	e.reg(t, "R04", "approved", 4, t0.Add(-day))
	e.reg(t, "R05", "approved", 3, t0.Add(-40*day))
	list := func(by int64, query string) (string, protocol.AdminRegistrationListResponse) {
		t.Helper()
		var resp protocol.AdminRegistrationListResponse
		want(t, query, e.call(t, by, "GET", "/registrations"+query, nil, &resp), "200")
		var nos []string
		for _, r := range resp.Items {
			nos = append(nos, r.Username)
		}
		return fmt.Sprint(strings.Join(nos, ","), " ", resp.Total, " ", resp.PendingCount), resp
	}
	for _, c := range []struct {
		by          int64
		query, want string
	}{
		{root, "", "R02,R01,R04,R03 4 2"},
		{root, "?days=60&page=2&page_size=2", "R04,R03 5 2"},
		{root, "?status=approved&days=60", "R04,R05 2 2"},
		{li, "", "R01,R03 2 1"}, // 部门管理员只看到申请部门在管理范围内的
		{li, "?status=pending", "R01 1 1"},
	} {
		if got, _ := list(c.by, c.query); got != c.want {
			t.Errorf("%d %s：%s，应为 %s", c.by, c.query, got, c.want)
		}
	}
	e.logs()
	_, resp := list(li, "")
	if r := resp.Items[0]; r.Name != "申请R01" || r.Dept != (protocol.DeptRef{ID: 32, Name: "运维组"}) || r.Title != "职员" || r.Phone != "13800000001" ||
		r.Note != "新来的" || r.Platform != "windows" || r.IP != "192.0.2.5" || r.Reviewer != nil || r.ReviewedAt != nil || r.UserID != 0 {
		t.Errorf("待审核 = %+v", r)
	}
	if r := resp.Items[1]; r.Reviewer == nil || r.Reviewer.DisplayName != "周管理" || !r.ReviewedAt.Equal(t0.Add(-2*day)) {
		t.Errorf("已退回 = %+v", r)
	}
	e.wantLogs(t, "列表", "admin.registration.query")
	want(t, "参数不对", e.call(t, root, "GET", "/registrations?status=x&days=-1", nil, nil),
		`400 invalid_request {"fields":{"days":"out_of_range","status":"invalid"}}`)
}

func TestReviewRegistration(t *testing.T) {
	e := newEnv(t)
	do := func(by, id int64, action string, body, out any) string {
		t.Helper()
		return e.call(t, by, "POST", fmt.Sprint("/registrations/", id, "/", action), body, out)
	}
	v1 := protocol.AdminRegistrationApproveRequest{Version: 1} // 退回的请求也用它，字段相同
	in, out := e.reg(t, "R01", "pending", 32, t0), e.reg(t, "R02", "pending", 4, t0)
	want(t, "不存在", do(root, 99, "approve", v1, nil), "404 not_found")
	want(t, "部门管理员通过范围外的申请", do(li, out, "approve", v1, nil), "404 not_found")
	want(t, "部门管理员退回范围外的申请", do(li, out, "reject", v1, nil), "404 not_found")
	e.logs()
	var r protocol.AdminRegistration
	want(t, "部门管理员通过", do(li, in, "approve", v1, &r), "200")
	if r.Status != "approved" || r.UserID == 0 || r.Reviewer.ID != li || !r.ReviewedAt.Equal(t0) || e.orgN != 1 {
		t.Errorf("通过后 = %+v，推送 %d 次", r, e.orgN)
	}
	e.wantLogs(t, "通过", fmt.Sprint("admin.registration.approve registration:", in))
	var u protocol.AdminUser
	want(t, "新账号", e.call(t, li, "GET", fmt.Sprint("/users/", r.UserID), nil, &u), "200")
	if u.Source != "register" || u.State != "not_activated" || u.Phone != "13800000001" ||
		!slices.Equal(u.Depts, []protocol.OrgMembership{{DeptID: 32, Title: "职员", Primary: true, Sort: 2}}) {
		t.Errorf("新账号 = %+v", u)
	}
	want(t, "用申请时的密码登录，不要求改密", e.login(t, "R01", "Regpass88"), "ok")
	want(t, "再通过一次", do(li, in, "approve", v1, nil), "409 registration_reviewed")
	want(t, "通过后退回", do(root, in, "reject", v1, nil), "409 registration_reviewed")

	want(t, "原因太长", do(root, out, "reject", protocol.AdminRegistrationRejectRequest{Version: 1, Reason: strings.Repeat("长", 201)}, nil),
		`400 invalid_request {"fields":{"reason":"too_long"}}`)
	e.logs()
	r = protocol.AdminRegistration{}
	want(t, "退回", do(root, out, "reject", protocol.AdminRegistrationRejectRequest{Version: 1, Reason: " 请核实 "}, &r), "200")
	if r.Status != "rejected" || r.RejectReason != "请核实" || r.UserID != 0 {
		t.Errorf("退回后 = %+v", r)
	}
	e.wantLogs(t, "退回", fmt.Sprint("admin.registration.reject registration:", out))
	want(t, "退回后登录", e.login(t, "R02", "Regpass88"), "registration_rejected")

	// 申请期间工号、手机号已被别人用了，或部门已经删除。
	taken, phone, gone := e.reg(t, "t0009", "pending", 32, t0), e.reg(t, "R10", "pending", 32, t0), e.reg(t, "R11", "pending", 32, t0)
	e.exec(t, "UPDATE registrations SET phone = '13700000041' WHERE id = ?", phone)
	want(t, "工号已有账号", do(root, taken, "approve", v1, nil), "409 username_taken")
	want(t, "手机号已有人用", do(root, phone, "approve", v1, nil), `409 conflict {"field":"phone","user_id":41}`)
	want(t, "手机号已有人用，那个人在管理范围外", do(li, phone, "approve", v1, nil), `409 conflict {"field":"phone"}`)
	e.exec(t, "UPDATE registrations SET dept_id = 99 WHERE id = ?", gone)
	want(t, "部门已删除", do(root, gone, "approve", v1, nil), "409 conflict")
	want(t, "部门已删除时可以退回", do(root, gone, "reject", v1, nil), "200")

	// 限制工号格式以前提交的申请。
	for i, no := range []string{"张三", " IT0012", strings.Repeat("x", 33)} {
		id := e.reg(t, "R2"+fmt.Sprint(i), "pending", 32, t0)
		e.exec(t, "UPDATE registrations SET username = ? WHERE id = ?", no, id)
		want(t, "工号格式不对："+no, do(root, id, "approve", v1, nil), "409 conflict")
	}
}

// 管理员看到申请以后，申请人又改了内容：通过、退回都不处理，刷新后按新内容审核。
func TestReviewChangedRegistration(t *testing.T) {
	e := newEnv(t)
	id := e.reg(t, "R01", "pending", 32, t0)
	seen := func() int {
		t.Helper()
		var resp protocol.AdminRegistrationListResponse
		want(t, "列表", e.call(t, root, "GET", "/registrations", nil, &resp), "200")
		return resp.Items[0].Version
	}
	old := seen()
	if _, err := e.auth.RegisterUpdate(t.Context(), protocol.AuthRegisterUpdateRequest{Username: "R01", Password: "Regpass88",
		Application: protocol.AuthRegisterRequest{Name: "换了人", DeptID: 4, Title: "主管", Username: "R99", Phone: "13800000099"}}, "192.0.2.9"); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprint("/registrations/", id)
	want(t, "没带版本", e.call(t, root, "POST", path+"/approve", nil, nil), `400 invalid_request {"fields":{"version":"required"}}`)
	want(t, "按旧内容通过", e.call(t, root, "POST", path+"/approve", protocol.AdminRegistrationApproveRequest{Version: old}, nil), "409 registration_reviewed")
	want(t, "按旧内容退回", e.call(t, root, "POST", path+"/reject", protocol.AdminRegistrationRejectRequest{Version: old}, nil), "409 registration_reviewed")
	var r protocol.AdminRegistration
	want(t, "刷新后通过", e.call(t, root, "POST", path+"/approve", protocol.AdminRegistrationApproveRequest{Version: seen()}, &r), "200")
	if r.Name != "换了人" || r.Dept.ID != 4 || r.Username != "R99" || r.Version != old+1 {
		t.Errorf("通过后 = %+v", r)
	}
}
