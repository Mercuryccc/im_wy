package stub

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

func TestAdminDepts(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	dept := adminToken(t, srv, "IT0002")
	const depts = "/api/v1/admin/depts"
	list := func(token string) map[int64]protocol.AdminDept {
		t.Helper()
		res := adminWant[protocol.AdminDeptListResponse](t, adminDo(t, srv, token, http.MethodGet, depts, nil), http.StatusOK)
		out := map[int64]protocol.AdminDept{}
		for _, d := range res.Items {
			out[d.ID] = d
		}
		return out
	}

	all := list(sys)
	it := all[3]
	if len(all) != 6 || it.Code != "D-0102" || it.MemberCount != 4 || it.TotalCount != 6 || len(it.Leaders) != 2 ||
		len(it.Admins) != 1 || it.Admins[0] != (protocol.AdminUserRef{ID: 21, DisplayName: "李娜", DeptName: "信息技术部", Title: "部门副主任"}) || *it.ParentID != 1 || all[1].ParentID != nil {
		t.Fatalf("depts = %+v", all)
	}
	mine := list(dept)
	if len(mine) != 4 || mine[1].Code != "" || mine[1].MemberCount != 0 || mine[32].Code != "D-010201" || mine[7].ID != 0 {
		t.Fatalf("dept admin depts = %+v", mine)
	}
	apiErr(t, adminDo(t, srv, dept, http.MethodPost, depts, protocol.AdminDeptCreateRequest{ParentID: 3, Name: "数据组"}),
		http.StatusForbidden, protocol.CodeForbidden)

	e := apiErr(t, adminDo(t, srv, sys, http.MethodPost, depts, protocol.AdminDeptCreateRequest{ParentID: 3, Name: "运维组"}),
		http.StatusConflict, protocol.CodeConflict)
	if e.Details["field"] != "name" {
		t.Fatalf("dup name = %v", e.Details)
	}
	e = apiErr(t, adminDo(t, srv, sys, http.MethodPost, depts, protocol.AdminDeptCreateRequest{ParentID: 3, Name: "数据组", Code: "D-0102"}),
		http.StatusConflict, protocol.CodeConflict)
	if e.Details["field"] != "code" {
		t.Fatalf("dup code = %v", e.Details)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, depts, protocol.AdminDeptCreateRequest{ParentID: 3}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, depts, protocol.AdminDeptCreateRequest{ParentID: 99, Name: "数据组"}), http.StatusNotFound, protocol.CodeNotFound)
	nd := adminWant[protocol.AdminDept](t, adminDo(t, srv, sys, http.MethodPost, depts,
		protocol.AdminDeptCreateRequest{ParentID: 3, Name: "数据组", Code: "D-010203"}), http.StatusCreated)
	if nd.Sort != 3 || nd.Code != "D-010203" || nd.MemberCount != 0 {
		t.Fatalf("created = %+v", nd)
	}
	path := depts + "/" + strconv.FormatInt(nd.ID, 10)
	var groupID int64
	adminLocked(s, func() {
		groupID = s.depts[nd.ID].groupConvID
		if g := s.convs[groupID]; g == nil || g.deptID != nd.ID || g.name != "数据组" {
			t.Error("dept group not created")
		}
	})

	name := "数据与平台组"
	if d := adminWant[protocol.AdminDept](t, adminDo(t, srv, sys, http.MethodPatch, path, protocol.AdminDeptUpdateRequest{Name: &name}), http.StatusOK); d.Name != name {
		t.Fatalf("renamed = %+v", d)
	}
	adminLocked(s, func() {
		if s.convs[groupID].name != name {
			t.Error("dept group not renamed")
		}
	})
	sub := int64(32)
	e = apiErr(t, adminDo(t, srv, sys, http.MethodPatch, depts+"/3", protocol.AdminDeptUpdateRequest{ParentID: &sub}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	if adminFields(t, e)["parent_id"] != "cycle" {
		t.Fatalf("cycle = %v", e.Details)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodPatch, path, protocol.AdminDeptUpdateRequest{LeaderIDs: &[]int64{17}}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	if d := adminWant[protocol.AdminDept](t, adminDo(t, srv, sys, http.MethodPatch, depts+"/32",
		protocol.AdminDeptUpdateRequest{LeaderIDs: &[]int64{17}}), http.StatusOK); len(d.Leaders) != 1 || d.Leaders[0].ID != 17 {
		t.Fatalf("leaders = %+v", d)
	}

	e = apiErr(t, adminDo(t, srv, sys, http.MethodPost, depts+"/sort", protocol.AdminDeptSortRequest{ParentID: 3, DeptIDs: []int64{33}}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	if exp, _ := e.Details["expected"].([]any); len(exp) != 3 {
		t.Fatalf("sort details = %v", e.Details)
	}
	if r := adminDo(t, srv, sys, http.MethodPost, depts+"/sort", protocol.AdminDeptSortRequest{ParentID: 3, DeptIDs: []int64{nd.ID, 33, 32}}); r.status != http.StatusNoContent {
		t.Fatalf("sort: %d %s", r.status, r.body)
	}
	if all = list(sys); all[nd.ID].Sort != 1 || all[33].Sort != 2 || all[32].Sort != 3 {
		t.Fatalf("after sort = %+v", all)
	}

	e = apiErr(t, adminDo(t, srv, sys, http.MethodDelete, depts+"/3", nil), http.StatusConflict, protocol.CodeAdminDeptNotEmpty)
	if e.Details["members"] != float64(5) || e.Details["children"] != float64(3) {
		t.Fatalf("not empty = %v", e.Details)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodDelete, depts+"/1", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if r := adminDo(t, srv, sys, http.MethodDelete, path, nil); r.status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodDelete, path, nil), http.StatusNotFound, protocol.CodeNotFound)

	d := adminWant[protocol.AdminDept](t, adminDo(t, srv, sys, http.MethodPut, depts+"/32/admins",
		protocol.AdminDeptAdminsRequest{UserIDs: []int64{17}}), http.StatusOK)
	if len(d.Admins) != 1 || d.Admins[0].ID != 17 {
		t.Fatalf("admins = %+v", d)
	}
	adminLocked(s, func() {
		if !slices.ContainsFunc(s.users[17].roles, func(r protocol.AuthRole) bool { return r.Dept != nil && r.Dept.ID == 32 }) {
			t.Error("17 is not dept admin of 32")
		}
	})
	e = apiErr(t, adminDo(t, srv, sys, http.MethodPut, depts+"/32/admins", protocol.AdminDeptAdminsRequest{UserIDs: []int64{19}}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	if adminFields(t, e)["user_ids"] != "not_direct_member" {
		t.Fatalf("admins = %v", e.Details)
	}
	if d = adminWant[protocol.AdminDept](t, adminDo(t, srv, sys, http.MethodPut, depts+"/32/admins",
		protocol.AdminDeptAdminsRequest{UserIDs: []int64{}}), http.StatusOK); len(d.Admins) != 0 {
		t.Fatalf("admins cleared = %+v", d)
	}
	for _, action := range []string{"admin.dept.create", "admin.dept.update", "admin.dept.sort", "admin.dept.delete", "admin.dept.set_admins"} {
		if len(adminLogs(s, action)) == 0 {
			t.Fatalf("no %s log", action)
		}
	}
}

func TestAdminRegistrations(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	dept := adminToken(t, srv, "IT0002")
	const regs = "/api/v1/admin/registrations"
	list := func(token, query string) protocol.AdminRegistrationListResponse {
		t.Helper()
		return adminWant[protocol.AdminRegistrationListResponse](t, adminDo(t, srv, token, http.MethodGet, regs+query, nil), http.StatusOK)
	}
	ids := func(res protocol.AdminRegistrationListResponse) []int64 {
		out := []int64{}
		for _, r := range res.Items {
			out = append(out, r.ID)
		}
		return out
	}

	mine := list(dept, "")
	if got := ids(mine); !slices.Equal(got, []int64{7002, 7001, 7000}) || mine.Total != 3 || mine.PendingCount != 1 {
		t.Fatalf("dept admin regs = %v %+v", got, mine)
	}
	if r := mine.Items[1]; r.Status != protocol.AuthRegStatusRejected || r.RejectReason == "" || r.Reviewer == nil || r.Reviewer.ID != 9 {
		t.Fatalf("rejected = %+v", r)
	}
	if got := ids(list(dept, "?days=7")); !slices.Equal(got, []int64{7002, 7001}) { // 7000 是 30 天前通过的
		t.Fatalf("days=7 = %v", got)
	}
	all := list(sys, "")
	if got := ids(all); !slices.Equal(got, []int64{7003, 7002, 7001, 7000}) || all.PendingCount != 2 { // 待审核的按提交时间从早到晚
		t.Fatalf("sysadmin regs = %v", got)
	}
	if got := ids(list(sys, "?status=pending&page=2&page_size=1")); !slices.Equal(got, []int64{7002}) {
		t.Fatalf("page 2 = %v", got)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, regs+"?status=bogus", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)

	v1 := protocol.AdminRegistrationApproveRequest{Version: 1} // 退回的请求也用它，字段相同
	apiErr(t, adminDo(t, srv, dept, http.MethodPost, regs+"/7002/approve", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, adminDo(t, srv, dept, http.MethodPost, regs+"/7002/reject", protocol.AdminRegistrationRejectRequest{Version: 2}), http.StatusConflict,
		protocol.CodeAdminRegistrationReviewed) // 申请人改过，版本不一致
	apiErr(t, adminDo(t, srv, dept, http.MethodPost, regs+"/7003/approve", v1), http.StatusNotFound, protocol.CodeNotFound)
	ok := adminWant[protocol.AdminRegistration](t, adminDo(t, srv, dept, http.MethodPost, regs+"/7002/approve", v1), http.StatusOK)
	if ok.Status != protocol.AuthRegStatusApproved || ok.UserID == 0 || ok.Reviewer == nil || ok.Reviewer.ID != 21 || ok.ReviewedAt == nil {
		t.Fatalf("approved = %+v", ok)
	}
	l := login(t, srv, "IT0041", protocol.PlatformAndroid)
	if l.User.ID != ok.UserID || l.MustChangePassword {
		t.Fatalf("login approved = %+v", l)
	}
	u := adminWant[protocol.AdminUser](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/users/"+strconv.FormatInt(ok.UserID, 10), nil), http.StatusOK)
	if u.Source != protocol.AdminSourceRegister || u.Depts[0].DeptID != 33 || u.Depts[0].Title != "网络工程师" || u.Phone != "13800000041" || u.DisplayName != "孙悦" {
		t.Fatalf("approved user = %+v", u)
	}
	apiErr(t, adminDo(t, srv, dept, http.MethodPost, regs+"/7002/approve", v1), http.StatusConflict, protocol.CodeAdminRegistrationReviewed)
	apiErr(t, adminDo(t, srv, dept, http.MethodPost, regs+"/7002/reject", v1), http.StatusConflict, protocol.CodeAdminRegistrationReviewed)

	apiErr(t, adminDo(t, srv, sys, http.MethodPost, regs+"/7003/reject",
		protocol.AdminRegistrationRejectRequest{Version: 1, Reason: strings.Repeat("长", 201)}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	rj := adminWant[protocol.AdminRegistration](t, adminDo(t, srv, sys, http.MethodPost, regs+"/7003/reject",
		protocol.AdminRegistrationRejectRequest{Version: 1, Reason: "保卫处没有这个岗位"}), http.StatusOK)
	if rj.Status != protocol.AuthRegStatusRejected || rj.RejectReason != "保卫处没有这个岗位" {
		t.Fatalf("rejected = %+v", rj)
	}
	e := apiErr(t, postLogin(t, srv, "BW0052", samplePassword, protocol.PlatformWeb), http.StatusForbidden, protocol.CodeAuthRegistrationRejected)
	if e.Details["reason"] != "保卫处没有这个岗位" {
		t.Fatalf("login rejected = %v", e.Details)
	}

	// 申请人修改后重新提交（由注册接口改 Server.regs）：回到待审核。
	adminLocked(s, func() { s.regs["BW0052"] = registration{status: protocol.AuthRegStatusPending} })
	if all = list(sys, "?status=pending"); !slices.Equal(ids(all), []int64{7003}) || all.Items[0].Reviewer != nil {
		t.Fatalf("resubmitted = %+v", all)
	}
	// 申请期间工号已被后台新建。
	adminLocked(s, func() {
		s.users[17].username = "BW0052"
		s.byName["BW0052"] = s.users[17]
	})
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, regs+"/7003/approve", v1), http.StatusConflict, protocol.CodeAuthUsernameTaken)

	if n := len(adminLogs(s, "admin.registration.approve")); n != 2 { // 含 1 条示例日志
		t.Fatalf("approve logs x%d", n)
	}
	if n := len(adminLogs(s, "admin.registration.query")); n != 4 { // 第 2 页和参数错误不写
		t.Fatalf("query logs x%d", n)
	}
}

func TestAdminVisibility(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	const rules = "/api/v1/admin/visibility/rules"
	preview := func(userID int64) protocol.AdminVisibilityPreview {
		t.Helper()
		return adminWant[protocol.AdminVisibilityPreview](t, adminDo(t, srv, sys, http.MethodGet,
			"/api/v1/admin/visibility/preview?user_id="+strconv.FormatInt(userID, 10), nil), http.StatusOK)
	}
	hidden := func(p protocol.AdminVisibilityPreview) []int64 {
		out := []int64{}
		for _, u := range p.HiddenUsers {
			out = append(out, u.ID)
		}
		return out
	}

	res := adminWant[protocol.AdminVisibilityRuleListResponse](t, adminDo(t, srv, sys, http.MethodGet, rules, nil), http.StatusOK)
	if len(res.Items) != 1 || res.Items[0].ID != 501 || res.Items[0].HiddenUsers[0] != (protocol.AdminUserRef{ID: 12, DisplayName: "赵磊", DeptName: "信息技术部", Title: "部门主任"}) || len(res.Items[0].VisibleUsers) != 1 {
		t.Fatalf("rules = %+v", res)
	}
	for body, field := range map[string]string{
		`{"kind":"dept_isolation","dept_ids":[4]}`:                              "dept_ids",
		`{"kind":"dept_isolation","dept_ids":[3,32]}`:                           "dept_ids",
		`{"kind":"user_hidden","hidden_user_ids":[51]}`:                         "visible_dept_ids",
		`{"kind":"user_hidden","hidden_user_ids":[999],"visible_user_ids":[9]}`: "hidden_user_ids",
		`{"kind":"x"}`: "kind",
	} {
		r, _ := adminRaw(t, srv, sys, http.MethodPost, rules, "application/json", strings.NewReader(body))
		if adminFields(t, apiErr(t, r, http.StatusBadRequest, protocol.CodeInvalidRequest))[field] == nil {
			t.Fatalf("%s: %s", body, r.body)
		}
	}
	iso := adminWant[protocol.AdminVisibilityRule](t, adminDo(t, srv, sys, http.MethodPost, rules,
		protocol.AdminVisibilityRuleCreateRequest{Kind: protocol.AdminRuleDeptIsolation, DeptIDs: []int64{4, 7}}), http.StatusCreated)
	if !iso.Enabled || len(iso.Depts) != 2 || iso.HiddenUsers != nil {
		t.Fatalf("created = %+v", iso)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodPost, rules,
		protocol.AdminVisibilityRuleCreateRequest{Kind: protocol.AdminRuleDeptIsolation, DeptIDs: []int64{7, 4}}), http.StatusConflict, protocol.CodeConflict)

	// 吴刚（保卫处）：看不到赵磊（人员隐藏），也看不到综合办公室的李娜、周敏（部门隔离）。
	p := preview(51)
	if got := hidden(p); !slices.Equal(got, []int64{12, 21, 41}) || !slices.Equal(p.MatchedRuleIDs, []int64{501, iso.ID}) ||
		p.VisibleCount != 4 || len(p.NoChatUsers) != 3 {
		t.Fatalf("preview 51 = %+v", p)
	}
	if got := hidden(preview(41)); !slices.Equal(got, []int64{51}) { // 周敏在规则 501 的 visible_users 里
		t.Fatalf("preview 41 = %v", got)
	}
	if got := hidden(preview(12)); len(got) != 0 { // 被隐藏的人自己看别人不受影响
		t.Fatalf("preview 12 = %v", got)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/visibility/preview", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/visibility/preview?user_id=999", nil), http.StatusNotFound, protocol.CodeNotFound)

	path := rules + "/" + strconv.FormatInt(iso.ID, 10)
	off := false
	if r := adminWant[protocol.AdminVisibilityRule](t, adminDo(t, srv, sys, http.MethodPatch, path,
		protocol.AdminVisibilityRuleUpdateRequest{Enabled: &off}), http.StatusOK); r.Enabled {
		t.Fatalf("disabled rule = %+v", r)
	}
	if got := hidden(preview(51)); !slices.Equal(got, []int64{12}) {
		t.Fatalf("preview 51 after disabling = %v", got)
	}
	if r := adminDo(t, srv, sys, http.MethodDelete, path, nil); r.status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}
	apiErr(t, adminDo(t, srv, sys, http.MethodDelete, path, nil), http.StatusNotFound, protocol.CodeNotFound)

	// 删除部门时规则里引用了它：dept_not_empty 带 visibility_rules。
	adminWant[protocol.AdminVisibilityRule](t, adminDo(t, srv, sys, http.MethodPost, rules,
		protocol.AdminVisibilityRuleCreateRequest{Kind: protocol.AdminRuleUserHidden, HiddenUserIDs: []int64{51}, VisibleDeptIDs: []int64{33}}),
		http.StatusCreated)
	adminLocked(s, func() {
		for _, u := range s.users {
			u.depts = slices.DeleteFunc(u.depts, func(m protocol.OrgMembership) bool { return m.DeptID == 33 })
		}
	})
	e := apiErr(t, adminDo(t, srv, sys, http.MethodDelete, "/api/v1/admin/depts/33", nil), http.StatusConflict, protocol.CodeAdminDeptNotEmpty)
	if e.Details["visibility_rules"] != float64(1) || e.Details["members"] != nil {
		t.Fatalf("not empty = %v", e.Details)
	}

	fields := adminWant[protocol.AdminFieldVisibilityList](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/admin/visibility/fields", nil), http.StatusOK)
	if len(fields.Items) != 3 || len(fields.Overrides) != 2 || fields.Overrides[0].DisplayName != "赵磊" {
		t.Fatalf("fields = %+v", fields)
	}
	put := protocol.AdminFieldVisibilityList{
		Items: []protocol.AdminFieldVisibility{{Field: protocol.OrgFieldPhone, Scope: protocol.AdminFieldScopeAll},
			{Field: protocol.OrgFieldExtension, Scope: protocol.AdminFieldScopeAll}, {Field: protocol.OrgFieldOffice, Scope: protocol.AdminFieldScopeSameDept}},
		Overrides: []protocol.AdminFieldOverride{{UserID: 12, Field: protocol.OrgFieldPhone, Scope: protocol.AdminFieldScopeNobody}},
	}
	if got := adminWant[protocol.AdminFieldVisibilityList](t, adminDo(t, srv, sys, http.MethodPut, "/api/v1/admin/visibility/fields", put), http.StatusOK); len(got.Overrides) != 1 {
		t.Fatalf("put fields = %+v", got)
	}
	adminLocked(s, func() {
		if !slices.Equal(s.users[12].hidden, []string{protocol.OrgFieldPhone, protocol.OrgFieldOffice}) ||
			!slices.Equal(s.users[21].hidden, []string{protocol.OrgFieldOffice}) {
			t.Errorf("hidden 12 = %v, 21 = %v", s.users[12].hidden, s.users[21].hidden)
		}
	})
	put.Items = put.Items[:1]
	e = apiErr(t, adminDo(t, srv, sys, http.MethodPut, "/api/v1/admin/visibility/fields", put), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if adminFields(t, e)["items"] != "incomplete" {
		t.Fatalf("incomplete = %v", e.Details)
	}
	dept := adminToken(t, srv, "IT0002")
	apiErr(t, adminDo(t, srv, dept, http.MethodGet, rules, nil), http.StatusForbidden, protocol.CodeForbidden)
	for _, action := range []string{"admin.visibility_rule.create", "admin.visibility_rule.update", "admin.visibility_rule.delete", "admin.field_visibility.update"} {
		if len(adminLogs(s, action)) == 0 {
			t.Fatalf("no %s log", action)
		}
	}
}
