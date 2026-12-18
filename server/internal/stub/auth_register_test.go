package stub

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func authApplication(username string) protocol.AuthRegisterRequest {
	return protocol.AuthRegisterRequest{Name: "郑洁", DeptID: 32, Title: "运维工程师", Username: username,
		Phone: "13900000042", Password: "Better2027", Platform: protocol.PlatformWeb}
}

func authRegStatus(t *testing.T, srv *httptest.Server, username, password string) result {
	t.Helper()
	return call(t, srv, http.MethodPost, "/api/v1/auth/register/status", "", "",
		protocol.AuthRegisterStatusRequest{Username: username, Password: password})
}

func authRegUpdate(t *testing.T, srv *httptest.Server, username, password string, app protocol.AuthRegisterRequest) result {
	t.Helper()
	return call(t, srv, http.MethodPut, "/api/v1/auth/register", "", "",
		protocol.AuthRegisterUpdateRequest{Username: username, Password: password, Application: app})
}

func authRegOK(t *testing.T, r result, status int) protocol.AuthRegistration {
	t.Helper()
	if r.status != status {
		t.Fatalf("got %d %s, want %d", r.status, r.body, status)
	}
	return decode[protocol.AuthRegistration](t, r.body)
}

// authFields 返回 invalid_request 的 details.fields。
func authFields(t *testing.T, r result) map[string]any {
	t.Helper()
	fields, _ := apiErr(t, r, http.StatusBadRequest, protocol.CodeInvalidRequest).Details["fields"].(map[string]any)
	return fields
}

func TestAuthRegisterDepartments(t *testing.T) {
	_, srv := newTestServer(t)
	r := call(t, srv, http.MethodGet, "/api/v1/auth/register/departments", "", "", nil)
	items := decode[protocol.AuthRegisterDeptListResponse](t, r.body).Items
	var ids []int64
	for _, d := range items {
		ids = append(ids, d.ID)
	}
	if r.status != http.StatusOK || fmt.Sprint(ids) != "[1 4 3 32 33 7]" || items[0].ParentID != nil ||
		items[2].Name != "信息技术部" || items[2].ParentID == nil || *items[2].ParentID != 1 {
		t.Fatalf("departments = %d %s", r.status, r.body)
	}
}

func TestAuthRegisterSubmit(t *testing.T) {
	_, srv := newTestServer(t)
	post := func(req protocol.AuthRegisterRequest) result {
		return call(t, srv, http.MethodPost, "/api/v1/auth/register", "", "", req)
	}

	fields := authFields(t, post(protocol.AuthRegisterRequest{}))
	for _, f := range []string{"name", "dept_id", "username", "phone", "password"} {
		if fields[f] != "required" {
			t.Fatalf("fields = %v, want %s required", fields, f)
		}
	}
	bad := authApplication("IT0042")
	bad.Phone, bad.DeptID, bad.Platform, bad.Note = "1390000", 999, "mac", strings.Repeat("字", 201)
	fields = authFields(t, post(bad))
	if fields["phone"] != "invalid" || fields["dept_id"] != "not_found" || fields["platform"] != "invalid" || fields["note"] != "too_long" {
		t.Fatalf("fields = %v", fields)
	}
	apiErr(t, post(authApplication("IT0021")), http.StatusConflict, protocol.CodeAuthUsernameTaken) // 已有账号
	apiErr(t, post(authApplication("IT0041")), http.StatusConflict, protocol.CodeAuthUsernameTaken) // 已有申请
	weak := authApplication("IT0042")
	weak.Password = "it0042"
	apiErr(t, post(weak), http.StatusBadRequest, protocol.CodeAuthWeakPassword)

	reg := authRegOK(t, post(authApplication("IT0042")), http.StatusCreated)
	if reg.Status != protocol.AuthRegStatusPending || reg.DeptName != "运维组" || reg.Title != "运维工程师" || reg.SubmittedAt.IsZero() ||
		reg.ReviewedAt != nil || reg.Reviewer != nil || reg.RejectReason != nil {
		t.Fatalf("register = %+v", reg)
	}
	apiErr(t, post(authApplication("IT0042")), http.StatusConflict, protocol.CodeAuthUsernameTaken)

	// 登录和查询进度都用申请时设置的密码。
	apiErr(t, postLogin(t, srv, "IT0042", "Better2027", protocol.PlatformWeb), http.StatusForbidden, protocol.CodeAuthRegistrationPending)
	if got := authRegOK(t, authRegStatus(t, srv, "IT0042", "Better2027"), http.StatusOK); got.Status != protocol.AuthRegStatusPending || got.Name != "郑洁" {
		t.Fatalf("status = %+v", got)
	}
	e := apiErr(t, authRegStatus(t, srv, "IT0042", samplePassword), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	if e.Details["remaining_attempts"] != float64(4) {
		t.Fatalf("details = %v", e.Details)
	}
}

func TestAuthRegisterRejectedAndResubmit(t *testing.T) {
	_, srv := newTestServer(t)
	old := authRegOK(t, authRegStatus(t, srv, "IT0040", samplePassword), http.StatusOK)
	if old.Status != protocol.AuthRegStatusRejected || old.Name != "吴涛" || old.RejectReason == nil ||
		*old.RejectReason != "工号与人事记录不一致，请核对后重新提交。" || old.ReviewedAt == nil ||
		old.Reviewer == nil || *old.Reviewer != (protocol.AuthReviewer{Name: "王强", Role: protocol.AuthRoleSysadmin}) {
		t.Fatalf("IT0040 = %+v", old)
	}
	// 没有申请的工号（含已有账号的人）与密码错误的结果相同。
	apiErr(t, authRegStatus(t, srv, "IT0021", samplePassword), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	apiErr(t, authRegStatus(t, srv, "IT9999", samplePassword), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	authFields(t, authRegStatus(t, srv, "", ""))

	app := authApplication("IT0042")
	app.Password = "" // 不填则沿用原密码
	apiErr(t, authRegUpdate(t, srv, "IT0040", "Wrong123", app), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	taken := app
	taken.Username = "IT0021"
	apiErr(t, authRegUpdate(t, srv, "IT0040", samplePassword, taken), http.StatusConflict, protocol.CodeAuthUsernameTaken)
	badPhone := app
	badPhone.Phone = "12"
	if f := authFields(t, authRegUpdate(t, srv, "IT0040", samplePassword, badPhone)); f["phone"] != "invalid" {
		t.Fatalf("fields = %v", f)
	}

	// 改了工号重新提交：回到审核中，退回原因和审核记录清空，提交时间更新。
	reg := authRegOK(t, authRegUpdate(t, srv, "IT0040", samplePassword, app), http.StatusOK)
	if reg.Status != protocol.AuthRegStatusPending || reg.Username != "IT0042" || reg.RejectReason != nil ||
		reg.Reviewer != nil || reg.ReviewedAt != nil || !reg.SubmittedAt.After(old.SubmittedAt) {
		t.Fatalf("resubmit = %+v", reg)
	}
	apiErr(t, authRegStatus(t, srv, "IT0040", samplePassword), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	apiErr(t, postLogin(t, srv, "IT0042", samplePassword, protocol.PlatformWeb), http.StatusForbidden, protocol.CodeAuthRegistrationPending)

	// 审核中也可以改，提交时间不变。
	app.Title = "系统工程师"
	again := authRegOK(t, authRegUpdate(t, srv, "IT0042", samplePassword, app), http.StatusOK)
	if again.Status != protocol.AuthRegStatusPending || again.Title != "系统工程师" || !again.SubmittedAt.Equal(reg.SubmittedAt) {
		t.Fatalf("update pending = %+v", again)
	}
}

func TestAuthRegisterApproved(t *testing.T) {
	s, srv := newTestServer(t)
	// 示例数据里吴昊的申请已通过。
	if reg := authRegOK(t, authRegStatus(t, srv, "IT0019", samplePassword), http.StatusOK); reg.Status != protocol.AuthRegStatusApproved ||
		reg.Name != "吴昊" || reg.Reviewer == nil || reg.Reviewer.Role != protocol.AuthRoleDeptAdmin {
		t.Fatalf("IT0019 = %+v", reg)
	}
	apiErr(t, authRegUpdate(t, srv, "IT0019", samplePassword, authApplication("IT0019")), http.StatusConflict, protocol.CodeAuthAlreadyApproved)

	// 模拟后台模块通过 IT0041 的申请：按申请开通账号，删掉 Server.regs 里的记录，记下审核人。
	s.mu.Lock()
	a := authSt(s).apps["IT0041"]
	u := &user{id: s.newID(), username: "IT0041", name: a.req.Name, password: a.req.Password, roles: []protocol.AuthRole{},
		depts: []protocol.OrgMembership{{DeptID: a.req.DeptID, Title: a.req.Title, Primary: true}}, createdAt: time.Now()}
	s.users[u.id], s.byName[u.username] = u, u
	delete(s.regs, "IT0041")
	s.authNoteReview("IT0041", s.users[21])
	s.mu.Unlock()

	reg := authRegOK(t, authRegStatus(t, srv, "IT0041", samplePassword), http.StatusOK)
	if reg.Status != protocol.AuthRegStatusApproved || reg.ReviewedAt == nil || reg.RejectReason != nil ||
		reg.Reviewer == nil || *reg.Reviewer != (protocol.AuthReviewer{Name: "李娜", Role: protocol.AuthRoleDeptAdmin}) {
		t.Fatalf("approved = %+v", reg)
	}
	apiErr(t, authRegUpdate(t, srv, "IT0041", samplePassword, authApplication("IT0041")), http.StatusConflict, protocol.CodeAuthAlreadyApproved)
	login(t, srv, "IT0041", protocol.PlatformWindows)
}
