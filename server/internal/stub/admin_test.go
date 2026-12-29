package stub

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// ---- 管理后台测试共用 ----

// adminToken 用 Windows 终端登录，返回访问令牌。
func adminToken(t *testing.T, srv *httptest.Server, username string) string {
	t.Helper()
	return login(t, srv, username, protocol.PlatformWindows).AccessToken
}

func adminDo(t *testing.T, srv *httptest.Server, token, method, path string, body any) result {
	t.Helper()
	return call(t, srv, method, path, token, "", body)
}

// adminWant 检查 HTTP 状态并解出响应体。
func adminWant[T any](t *testing.T, r result, status int) T {
	t.Helper()
	if r.status != status {
		t.Fatalf("got %d %s, want %d", r.status, r.body, status)
	}
	return decode[T](t, r.body)
}

// adminLocked 在 mu 内读写接口桩的状态。
func adminLocked(s *Server, f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// adminLogs 返回动作为 action 的操作日志，从旧到新。
func adminLogs(s *Server, action string) []protocol.AuditLogEntry {
	var out []protocol.AuditLogEntry
	adminLocked(s, func() {
		for _, rec := range s.auditDB().logs {
			if rec.entry.Action == action {
				out = append(out, rec.entry)
			}
		}
	})
	return out
}

// adminRaw 发一个任意内容类型的请求，返回结果和响应头（下载、上传用）。
func adminRaw(t *testing.T, srv *httptest.Server, token, method, path, contentType string, body io.Reader) (result, http.Header) {
	t.Helper()
	if body == nil {
		body = http.NoBody
	}
	req, err := http.NewRequest(method, srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return result{status: resp.StatusCode, body: b}, resp.Header
}

// adminUpload 以 multipart/form-data 上传导入文件。
func adminUpload(t *testing.T, srv *httptest.Server, token, name string, data []byte) result {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(data)
	_ = w.Close()
	r, _ := adminRaw(t, srv, token, http.MethodPost, "/api/v1/admin/import", w.FormDataContentType(), &buf)
	return r
}

// adminSheetXML 从 xlsx 里取第 n 个工作表的 XML。
func adminSheetXML(t *testing.T, data []byte, n int) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("not a zip: %v", err)
	}
	f, err := zr.Open("xl/worksheets/sheet" + strconv.Itoa(n) + ".xml")
	if err != nil {
		t.Fatalf("sheet %d: %v", n, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// adminWaitFor 轮询直到 cond 成立，最多 10 秒。
func adminWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timeout waiting for %s", what)
}

func adminUserIDs(items []protocol.AdminUser) []int64 {
	ids := []int64{}
	for _, u := range items {
		ids = append(ids, u.ID)
	}
	slices.Sort(ids)
	return ids
}

func adminFields(t *testing.T, e protocol.Error) map[string]any {
	t.Helper()
	f, ok := e.Details["fields"].(map[string]any)
	if !ok {
		t.Fatalf("details = %v", e.Details)
	}
	return f
}

// ---- 权限 ----

func TestAdminAccessAndScope(t *testing.T) {
	s, srv := newTestServer(t)
	apiErr(t, adminDo(t, srv, "", http.MethodGet, "/api/v1/admin/users", nil), http.StatusUnauthorized, protocol.CodeUnauthorized)

	plain := adminToken(t, srv, "IT0012") // 张伟，普通用户
	for range 2 {
		apiErr(t, adminDo(t, srv, plain, http.MethodGet, "/api/v1/admin/users", nil), http.StatusForbidden, protocol.CodeForbidden)
	}
	denied := adminLogs(s, "admin.denied")
	if len(denied) != 1 || denied[0].ActorRole != protocol.AuditActorUser || denied[0].Detail["path"] != "/api/v1/admin/users" {
		t.Fatalf("admin.denied = %+v", denied)
	}

	dept := adminToken(t, srv, "IT0002") // 李娜，信息技术部的部门管理员
	apiErr(t, adminDo(t, srv, dept, http.MethodGet, "/api/v1/admin/roles", nil), http.StatusForbidden, protocol.CodeForbidden)
	if denied = adminLogs(s, "admin.denied"); len(denied) != 2 || denied[1].ActorRole != protocol.AuditActorDeptAdmin {
		t.Fatalf("admin.denied = %+v", denied)
	}
	list := adminWant[protocol.AdminUserListResponse](t, adminDo(t, srv, dept, http.MethodGet, "/api/v1/admin/users", nil), http.StatusOK)
	if got := adminUserIDs(list.Items); !slices.Equal(got, []int64{9, 12, 17, 19, 21, 31, 35}) || list.Total != 7 {
		t.Fatalf("dept admin sees %v (total %d)", got, list.Total)
	}
	apiErr(t, adminDo(t, srv, dept, http.MethodGet, "/api/v1/admin/users/51", nil), http.StatusNotFound, protocol.CodeNotFound)
	if q := adminLogs(s, "admin.user.query"); len(q) != 1 || q[0].ActorRole != protocol.AuditActorDeptAdmin || q[0].Detail["total"] != float64(7) {
		t.Fatalf("admin.user.query = %+v", q)
	}
}

// ---- 人员 ----

func TestAdminUserList(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	get := func(query string) protocol.AdminUserListResponse {
		t.Helper()
		return adminWant[protocol.AdminUserListResponse](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/users"+query, nil), http.StatusOK)
	}
	all := get("")
	if all.Total != 9 || len(all.Items) != 9 {
		t.Fatalf("all = %d / %d", all.Total, len(all.Items))
	}
	states := map[int64]protocol.AdminUser{}
	for _, u := range all.Items {
		states[u.ID] = u
	}
	if u := states[35]; u.State != protocol.AdminUserStateDisabled || u.DisabledReason != "离职" || u.DisabledAt == nil {
		t.Fatalf("35 = %+v", u)
	}
	if states[31].State != protocol.AdminUserStateNotActivated || states[9].State != protocol.AdminUserStateActive ||
		states[9].LastLoginAt == nil || states[17].Email != "zhangwei@corp.local" || states[17].Source != protocol.AdminSourceImport {
		t.Fatalf("states = %+v", states)
	}

	if p := get("?page=3&page_size=4"); p.Total != 9 || len(p.Items) != 1 {
		t.Fatalf("page 3 = %+v", p)
	}
	if p := get("?page=9"); p.Total != 9 || len(p.Items) != 0 {
		t.Fatalf("page 9 = %+v", p)
	}
	for query, want := range map[string][]int64{
		"?state=disabled":             {35},
		"?dept_id=3":                  {9, 12, 17, 19, 21, 31, 35},
		"?dept_id=3&direct_only=true": {9, 12, 21, 31, 35},
		"?q=张":                        {17},
		"?role=dept_admin":            {21},
		"?source=register":            {19},
		"?joined_from=2016-01-01":     {17, 31, 35},
	} {
		if got := adminUserIDs(get(query).Items); !slices.Equal(got, want) {
			t.Fatalf("%s = %v, want %v", query, got, want)
		}
	}
	for query, field := range map[string]string{"?page_size=101": "page_size", "?state=bogus": "state", "?joined_to=2026-13-01": "joined_to"} {
		e := apiErr(t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/users"+query, nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
		if adminFields(t, e)[field] == nil {
			t.Fatalf("%s: %v", query, e.Details)
		}
	}
	if n := len(adminLogs(s, "admin.user.query")); n != 8 { // 只有第一页写（page=3、page=9 不写）
		t.Fatalf("admin.user.query x%d", n)
	}

	u := adminWant[protocol.AdminUser](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/users/17", nil), http.StatusOK)
	if u.Username != "IT0012" || u.EmployeeNo != "IT0012" || u.Depts[0].DeptID != 32 {
		t.Fatalf("user 17 = %+v", u)
	}
	if v := adminLogs(s, "admin.user.view"); len(v) != 2 || v[1].Target != "user:17" || v[1].TargetLabel != "张伟（IT0012）" ||
		v[1].IP != "127.0.0.1" { // 第一条是示例日志
		t.Fatalf("admin.user.view = %+v", v)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/users/abc", nil), http.StatusNotFound, protocol.CodeNotFound)
}

func TestAdminCreateAndUpdateUser(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	dept := adminToken(t, srv, "IT0002")
	const users = "/api/v1/admin/users"

	e := apiErr(t, adminDo(t, srv, sys, http.MethodPost, users, map[string]any{}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	for _, f := range []string{"display_name", "employee_no", "phone", "depts"} {
		if adminFields(t, e)[f] != "required" {
			t.Fatalf("fields = %v", e.Details)
		}
	}
	req := protocol.AdminUserCreateRequest{DisplayName: "孙悦", EmployeeNo: "IT0050", Phone: "13900000050", Email: "SunYue@corp.local", Office: " 三楼 306 ",
		Depts: []protocol.OrgMembership{{DeptID: 32, Title: "运维工程师", Primary: true}}}
	created := adminWant[protocol.AdminUserCreateResponse](t, adminDo(t, srv, sys, http.MethodPost, users, req), http.StatusCreated)
	nu := created.User
	if nu.State != protocol.AdminUserStateNotActivated || nu.Source != protocol.AdminSourceManual || nu.Email != "sunyue@corp.local" || nu.Office != "三楼 306" ||
		len(created.InitialPassword) < 12 || nu.Depts[0].Sort != 2 || nu.LastLoginAt != nil {
		t.Fatalf("created = %+v", created)
	}
	l := decode[protocol.AuthLoginResponse](t, postLogin(t, srv, "IT0050", created.InitialPassword, protocol.PlatformAndroid).body)
	if l.User.ID != nu.ID || !l.MustChangePassword {
		t.Fatalf("login new user = %+v", l)
	}
	adminLocked(s, func() {
		if m := s.convs[1024].members[nu.ID]; m == nil || !convActive(m) { // 运维组的上级信息技术部的部门群
			t.Error("new user not in dept group 1024")
		}
	})

	for _, no := range []string{"IT0050", "it0041"} { // 已有账号、已有待审核的注册申请
		req.EmployeeNo = no
		apiErr(t, adminDo(t, srv, sys, http.MethodPost, users, req), http.StatusConflict, protocol.CodeAuthUsernameTaken)
	}
	req.EmployeeNo, req.Phone, req.Email = "IT0051", "13800000012", ""
	e = apiErr(t, adminDo(t, srv, sys, http.MethodPost, users, req), http.StatusConflict, protocol.CodeConflict)
	if e.Details["field"] != "phone" || e.Details["user_id"] != float64(17) {
		t.Fatalf("dup phone = %v", e.Details)
	}
	req.Phone, req.Depts[0].DeptID = "13900000051", 7
	e = apiErr(t, adminDo(t, srv, dept, http.MethodPost, users, req), http.StatusForbidden, protocol.CodeForbidden)
	if f, _ := e.Details["fields"].([]any); len(f) != 1 || f[0] != "depts" {
		t.Fatalf("forbidden details = %v", e.Details)
	}
	req.Depts[0].DeptID = 33
	byDept := adminWant[protocol.AdminUserCreateResponse](t, adminDo(t, srv, dept, http.MethodPost, users, req), http.StatusCreated)
	if c := adminLogs(s, "admin.user.create"); len(c) != 2 || c[1].ActorRole != protocol.AuditActorDeptAdmin || c[1].Target != "user:"+strconv.FormatInt(byDept.User.ID, 10) {
		t.Fatalf("admin.user.create = %+v", c)
	}

	name, office := "张伟伟", strings.Repeat("楼", 65)
	apiErr(t, adminDo(t, srv, sys, http.MethodPatch, users+"/17", protocol.AdminUserUpdateRequest{Office: &office}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	office = "二楼 201"
	u := adminWant[protocol.AdminUser](t, adminDo(t, srv, sys, http.MethodPatch, users+"/17",
		protocol.AdminUserUpdateRequest{DisplayName: &name, Office: &office}), http.StatusOK)
	if u.DisplayName != name || u.Office != office {
		t.Fatalf("patched = %+v", u)
	}
	up := adminLogs(s, "admin.user.update")
	if ch, _ := up[len(up)-1].Detail["changes"].(map[string]any); ch["display_name"] == nil {
		t.Fatalf("admin.user.update = %+v", up)
	}
	e = apiErr(t, adminDo(t, srv, dept, http.MethodPatch, users+"/9", protocol.AdminUserUpdateRequest{DisplayName: &name}),
		http.StatusForbidden, protocol.CodeForbidden)
	if f, _ := e.Details["fields"].([]any); len(f) != 1 || f[0] != "display_name" {
		t.Fatalf("forbidden details = %v", e.Details)
	}
	no := "IT0099"
	apiErr(t, adminDo(t, srv, dept, http.MethodPatch, users+"/17", protocol.AdminUserUpdateRequest{EmployeeNo: &no}),
		http.StatusForbidden, protocol.CodeForbidden)
	no = "it0010"
	apiErr(t, adminDo(t, srv, sys, http.MethodPatch, users+"/17", protocol.AdminUserUpdateRequest{EmployeeNo: &no}),
		http.StatusConflict, protocol.CodeAuthUsernameTaken)
	e = apiErr(t, adminDo(t, srv, sys, http.MethodPatch, users+"/17", map[string]any{"depts": []any{}}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if adminFields(t, e)["depts"] != "required" {
		t.Fatalf("fields = %v", e.Details)
	}

	// 李娜调离信息技术部：部门管理员角色随之撤销，部门群 1024 也退出。
	u = adminWant[protocol.AdminUser](t, adminDo(t, srv, sys, http.MethodPatch, users+"/21", protocol.AdminUserUpdateRequest{
		Depts: &[]protocol.OrgMembership{{DeptID: 4, Title: "部门副主任", Primary: true}}}), http.StatusOK)
	if len(u.Roles) != 0 || len(u.Depts) != 1 {
		t.Fatalf("moved 21 = %+v", u)
	}
	adminLocked(s, func() {
		if m := s.convs[1024].members[21]; m == nil || m.status != protocol.ConvStatusRemoved {
			t.Error("21 still in dept group 1024")
		}
	})
}

func TestAdminDisableAndEnable(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	dept := adminToken(t, srv, "IT0002")
	const users = "/api/v1/admin/users/"

	apiErr(t, adminDo(t, srv, dept, http.MethodPost, users+"9/disable", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, adminDo(t, srv, dept, http.MethodPost, users+"41/disable", nil), http.StatusNotFound, protocol.CodeNotFound)
	e := apiErr(t, adminDo(t, srv, sys, http.MethodPost, users+"17/disable",
		protocol.AdminUserDisableRequest{Reason: strings.Repeat("长", 33)}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if adminFields(t, e)["reason"] != "too_long" {
		t.Fatalf("fields = %v", e.Details)
	}

	l17 := login(t, srv, "IT0012", protocol.PlatformAndroid)
	c := authed(t, srv, l17)
	res := adminWant[protocol.AdminUserDisableResponse](t, adminDo(t, srv, sys, http.MethodPost, users+"17/disable",
		protocol.AdminUserDisableRequest{Reason: "离职"}), http.StatusOK)
	if res.User.State != protocol.AdminUserStateDisabled || res.User.DisabledReason != "离职" || res.TransferredGroups != 0 {
		t.Fatalf("disable = %+v", res)
	}
	f := c.read()
	if k := decode[protocol.WSKickedEvent](t, f.D); f.T != protocol.FrameEventPush || k.Reason != protocol.WSKickAccountDisabled {
		t.Fatalf("frame = %+v", f)
	}
	c.expectClose(protocol.WSCloseKicked)
	// 登录被吊销。（停用账号再登录返回 account_disabled 由登录接口负责，本文件不测。）
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/auth/me", l17.AccessToken, "", nil), http.StatusUnauthorized, protocol.CodeUnauthorized)
	adminLocked(s, func() {
		if m := s.convs[1024].members[17]; m == nil || m.status != protocol.ConvStatusRemoved {
			t.Error("disabled user still in dept group")
		}
	})
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, users+"17/disable", nil), http.StatusConflict, protocol.CodeConflict)

	en := adminWant[protocol.AdminUser](t, adminDo(t, srv, sys, http.MethodPost, users+"17/enable", nil), http.StatusOK)
	if en.State != protocol.AdminUserStateActive || en.DisabledReason != "" {
		t.Fatalf("enable = %+v", en)
	}
	adminLocked(s, func() {
		if m := s.convs[1024].members[17]; m == nil || !convActive(m) {
			t.Error("enabled user not back in dept group")
		}
	})
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, users+"17/enable", nil), http.StatusConflict, protocol.CodeConflict)
	login(t, srv, "IT0012", protocol.PlatformWeb)

	// 最后一名系统管理员、本人。
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, users+"9/disable", nil), http.StatusConflict, protocol.CodeAdminLastSysadmin)
	adminWant[protocol.AdminUser](t, adminDo(t, srv, sys, http.MethodPut, users+"12/roles",
		protocol.AdminSetRolesRequest{Roles: []protocol.AdminRoleGrant{{Role: protocol.AuthRoleSysadmin}}}), http.StatusOK)
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, users+"9/disable", nil), http.StatusConflict, protocol.CodeAdminSelfOperation)
	apiErr(t, adminDo(t, srv, sys, http.MethodPut, users+"9/roles", protocol.AdminSetRolesRequest{Roles: []protocol.AdminRoleGrant{}}),
		http.StatusConflict, protocol.CodeAdminSelfOperation)

	// 系统内置管理员（示例数据里没有，测试里把赵磊标成内置）。
	adminLocked(s, func() { s.adminDB().meta[12].builtin = true })
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, users+"12/disable", nil), http.StatusForbidden, protocol.CodeAdminBuiltinAccount)
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, users+"12/reset-password", nil), http.StatusForbidden, protocol.CodeAdminBuiltinAccount)
	apiErr(t, adminDo(t, srv, sys, http.MethodPut, users+"12/roles", protocol.AdminSetRolesRequest{Roles: []protocol.AdminRoleGrant{}}),
		http.StatusForbidden, protocol.CodeAdminBuiltinAccount)
	if v := adminWant[protocol.AdminUser](t, adminDo(t, srv, sys, http.MethodGet, users+"12", nil), http.StatusOK); !v.Builtin || v.EmployeeNo != "" {
		t.Fatalf("builtin = %+v", v)
	}

	// 停用群主：群 1102 转给入群最早的王强，部门管理员角色撤销。
	res = adminWant[protocol.AdminUserDisableResponse](t, adminDo(t, srv, sys, http.MethodPost, users+"21/disable", nil), http.StatusOK)
	if res.TransferredGroups != 1 || res.UntransferredGroups != 0 || len(res.User.Roles) != 0 {
		t.Fatalf("disable 21 = %+v", res)
	}
	adminLocked(s, func() {
		g := s.convs[1102]
		if g.ownerID != 9 || g.members[9].role != protocol.ConvRoleOwner || g.members[21].role != protocol.ConvRoleMember {
			t.Errorf("1102 owner = %d", g.ownerID)
		}
	})
	logs := adminLogs(s, "admin.user.disable")
	if d := logs[len(logs)-1].Detail; d["revoked_devices"] != float64(1) || d["transferred"] != nil {
		t.Fatalf("disable log = %+v", d)
	}
	logs = adminLogs(s, "admin.user.disable_cleanup")
	if d := logs[len(logs)-1].Detail; len(d["transferred"].([]any)) != 1 || d["removed_shares"] != float64(0) {
		t.Fatalf("disable_cleanup log = %+v", d)
	}
}

func TestAdminPasswordAndLock(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	const users = "/api/v1/admin/users/"

	c := connect(t, srv, "IT0012", protocol.PlatformAndroid)
	pw := adminWant[protocol.AdminPasswordResetResponse](t, adminDo(t, srv, sys, http.MethodPost, users+"17/reset-password", nil), http.StatusOK)
	if !pw.MustChangePassword || len(pw.InitialPassword) != 12 {
		t.Fatalf("reset = %+v", pw)
	}
	if k := decode[protocol.WSKickedEvent](t, c.read().D); k.Reason != protocol.WSKickAdmin {
		t.Fatalf("kicked = %+v", k)
	}
	c.expectClose(protocol.WSCloseKicked)
	apiErr(t, postLogin(t, srv, "IT0012", samplePassword, protocol.PlatformWeb), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	if r := postLogin(t, srv, "IT0012", pw.InitialPassword, protocol.PlatformWeb); r.status != http.StatusOK {
		t.Fatalf("login with new password: %d %s", r.status, r.body)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, users+"35/reset-password", nil), http.StatusConflict, protocol.CodeConflict)

	for range 5 {
		postLogin(t, srv, "IT0019", "Wrong123", protocol.PlatformWindows)
	}
	locked := adminWant[protocol.AdminLockedUserListResponse](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/locked-users", nil), http.StatusOK)
	if len(locked.Items) != 1 || locked.Items[0].User.ID != 19 || locked.Items[0].FailedCount != 5 ||
		locked.Items[0].LockedUntil.Sub(locked.Items[0].LockedAt) != 15*time.Minute {
		t.Fatalf("locked = %+v", locked)
	}
	if u := adminWant[protocol.AdminUser](t, adminDo(t, srv, sys, http.MethodGet, users+"19", nil), http.StatusOK); u.State != protocol.AdminUserStateLocked || u.LockedUntil == nil {
		t.Fatalf("19 = %+v", u)
	}
	if r := adminDo(t, srv, sys, http.MethodPost, users+"19/unlock", nil); r.status != http.StatusNoContent {
		t.Fatalf("unlock: %d %s", r.status, r.body)
	}
	login(t, srv, "IT0019", protocol.PlatformWindows)
	if r := adminDo(t, srv, sys, http.MethodPost, users+"19/unlock", nil); r.status != http.StatusNoContent {
		t.Fatalf("unlock again: %d", r.status)
	}
	if n := len(adminLogs(s, "admin.user.unlock")); n != 1 {
		t.Fatalf("admin.user.unlock x%d", n)
	}
	dept := adminToken(t, srv, "IT0002")
	apiErr(t, adminDo(t, srv, dept, http.MethodGet, "/api/v1/admin/locked-users", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, adminDo(t, srv, dept, http.MethodPost, users+"17/unlock", nil), http.StatusForbidden, protocol.CodeForbidden)
}

func TestAdminBatchAndExport(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	dept := adminToken(t, srv, "IT0002")
	const batch = "/api/v1/admin/users/batch"

	res := adminWant[protocol.AdminUserBatchResponse](t, adminDo(t, srv, dept, http.MethodPost, batch, protocol.AdminUserBatchRequest{
		Action: protocol.AdminBatchResetPassword, UserIDs: []int64{17, 51, 9}}), http.StatusOK)
	if r := res.Items; len(r) != 3 || !r[0].OK || r[0].InitialPassword == "" || r[1].Err.Code != protocol.CodeNotFound ||
		r[2].Err.Code != protocol.CodeForbidden {
		t.Fatalf("batch = %+v", res)
	}
	res = adminWant[protocol.AdminUserBatchResponse](t, adminDo(t, srv, dept, http.MethodPost, batch, protocol.AdminUserBatchRequest{
		Action: protocol.AdminBatchMoveDept, UserIDs: []int64{17}, FromDeptID: 32, ToDeptID: 33}), http.StatusOK)
	adminLocked(s, func() {
		if !res.Items[0].OK || primaryDept(s.users[17]) != 33 {
			t.Errorf("move = %+v", res)
		}
	})
	apiErr(t, adminDo(t, srv, dept, http.MethodPost, batch, protocol.AdminUserBatchRequest{
		Action: protocol.AdminBatchMoveDept, UserIDs: []int64{17}, FromDeptID: 33, ToDeptID: 7}), http.StatusForbidden, protocol.CodeForbidden)
	e := apiErr(t, adminDo(t, srv, sys, http.MethodPost, batch, protocol.AdminUserBatchRequest{Action: "x"}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if f := adminFields(t, e); f["action"] != "invalid" || f["user_ids"] != "required" {
		t.Fatalf("fields = %v", e.Details)
	}

	r, h := adminRaw(t, srv, sys, http.MethodPost, "/api/v1/admin/users/export", "application/json", strings.NewReader(`{"dept_id":3}`))
	if r.status != http.StatusOK || h.Get("Content-Type") != adminXLSXMime || !strings.Contains(h.Get("Content-Disposition"), "filename*=UTF-8''") {
		t.Fatalf("export: %d %v", r.status, h)
	}
	if x := adminSheetXML(t, r.body, 1); !strings.Contains(x, "张伟") || strings.Contains(x, "周敏") {
		t.Fatalf("export sheet = %s", x)
	}
	if ex := adminLogs(s, "admin.user.export"); len(ex) != 1 || ex[0].Detail["count"] != float64(7) {
		t.Fatalf("admin.user.export = %+v", ex)
	}
}

// ---- 人员检索与管理角色 ----

func TestAdminSearchAndRoles(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	dept := adminToken(t, srv, "IT0002")
	search := func(token, query string) []int64 {
		t.Helper()
		res := adminWant[protocol.AdminUserSearchResponse](t, adminDo(t, srv, token, http.MethodGet, "/api/v1/admin/user-search"+query, nil), http.StatusOK)
		ids := []int64{}
		for _, h := range res.Items {
			ids = append(ids, h.User.ID)
		}
		return ids
	}
	if got := search(sys, "?q=zw"); !slices.Equal(got, []int64{17}) {
		t.Fatalf("zw = %v", got)
	}
	if got := search(sys, "?q=吴"); !slices.Equal(got, []int64{19, 51}) {
		t.Fatalf("吴 = %v", got)
	}
	if got := search(dept, "?q=吴"); !slices.Equal(got, []int64{19}) { // 吴刚在保卫处，不在李娜的管理范围
		t.Fatalf("dept admin 吴 = %v", got)
	}
	if got := search(sys, "?q=w&limit=1"); len(got) != 1 {
		t.Fatalf("limit 1 = %v", got)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/user-search?q=", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/user-search?q=w&limit=51", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	long := apiErr(t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/user-search?q="+strings.Repeat("王", 101), nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if fmt.Sprint(long.Details) != "map[fields:map[q:too_long]]" {
		t.Errorf("101 字 = %v", long.Details)
	}

	roles := adminWant[protocol.AdminRoleListResponse](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/roles", nil), http.StatusOK)
	if len(roles.Items) != 2 || roles.Items[0].User.ID != 9 || roles.Items[1].Dept == nil || roles.Items[1].Dept.ID != 3 {
		t.Fatalf("roles = %+v", roles)
	}
	const path = "/api/v1/admin/users/17/roles"
	for grant, why := range map[protocol.AdminRoleGrant]string{
		{Role: protocol.AuthRoleDeptAdmin, DeptID: 33}: "not_direct_member",
		{Role: protocol.AuthRoleDeptAdmin}:             "dept_required",
		{Role: protocol.AuthRoleDeptAdmin, DeptID: 99}: "dept_not_found",
		{Role: "auditor"}:                              "invalid_role",
	} {
		e := apiErr(t, adminDo(t, srv, sys, http.MethodPut, path, protocol.AdminSetRolesRequest{Roles: []protocol.AdminRoleGrant{grant}}),
			http.StatusBadRequest, protocol.CodeInvalidRequest)
		if adminFields(t, e)["roles"] != why {
			t.Fatalf("%+v: %v", grant, e.Details)
		}
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodPut, path, map[string]any{}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, adminDo(t, srv, sys, http.MethodPut, "/api/v1/admin/users/35/roles", protocol.AdminSetRolesRequest{
		Roles: []protocol.AdminRoleGrant{{Role: protocol.AuthRoleDeptAdmin, DeptID: 3}}}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	u := adminWant[protocol.AdminUser](t, adminDo(t, srv, sys, http.MethodPut, path, protocol.AdminSetRolesRequest{
		Roles: []protocol.AdminRoleGrant{{Role: protocol.AuthRoleDeptAdmin, DeptID: 32}}}), http.StatusOK)
	if len(u.Roles) != 1 || u.Roles[0].Dept.ID != 32 {
		t.Fatalf("roles 17 = %+v", u.Roles)
	}
	if l := adminLogs(s, "admin.role.update"); len(l) != 1 || l[0].Target != "user:17" {
		t.Fatalf("admin.role.update = %+v", l)
	}
	apiErr(t, adminDo(t, srv, dept, http.MethodPut, path, protocol.AdminSetRolesRequest{Roles: []protocol.AdminRoleGrant{}}),
		http.StatusForbidden, protocol.CodeForbidden)
}
