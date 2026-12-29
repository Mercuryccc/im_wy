package stub

// 管理后台 · 人员与管理角色：docs/api/http/admin.md「人员」「管理角色」的接口桩。

import (
	"cmp"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/protocol"
)

const (
	adminExportMaxRows = 5000
	adminBatchMax      = 200
	adminSearchDefault = 20
	adminSearchMax     = 50
	adminEmailMax      = 128
	adminXLSXMime      = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

var (
	adminEmployeeNoRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	adminPhoneRe      = regexp.MustCompile(`^[0-9]{11}$`)
	adminEmailRe      = regexp.MustCompile(`^[!-?A-~]+@[!-?A-~]+\.[!-?A-~]+$`)
)

// ---- 字段校验 ----

func adminCheckName(fields map[string]any, key, v string) {
	switch {
	case v == "":
		fields[key] = "required"
	case utf8.RuneCountInString(v) > adminNameMax:
		fields[key] = "too_long"
	}
}

func adminCheckEmployeeNo(fields map[string]any, v string) {
	switch {
	case v == "":
		fields["employee_no"] = "required"
	case utf8.RuneCountInString(v) > 32:
		fields["employee_no"] = "too_long"
	case !adminEmployeeNoRe.MatchString(v):
		fields["employee_no"] = "invalid"
	}
}

func adminCheckPhone(fields map[string]any, v string) {
	switch {
	case v == "":
		fields["phone"] = "required"
	case !adminPhoneRe.MatchString(v):
		fields["phone"] = "invalid"
	}
}

// adminCheckEmail 校验邮箱；空表示不填。
func adminCheckEmail(fields map[string]any, v string) {
	switch {
	case v == "":
	case utf8.RuneCountInString(v) > adminEmailMax:
		fields["email"] = "too_long"
	case !adminEmailRe.MatchString(v):
		fields["email"] = "invalid"
	}
}

// adminCheckDate 校验 YYYY-MM-DD；空表示不填。
func adminCheckDate(fields map[string]any, key, v string) {
	if v == "" {
		return
	}
	if _, err := time.Parse(time.DateOnly, v); err != nil {
		fields[key] = "invalid"
	}
}

// ---- 列表与筛选 ----

// adminUserFilter 是人员列表和导出共用的筛选条件。
type adminUserFilter struct {
	DeptID     int64  `json:"dept_id,omitempty"`
	DirectOnly bool   `json:"direct_only,omitempty"`
	State      string `json:"state,omitempty"`
	Source     string `json:"source,omitempty"`
	Role       string `json:"role,omitempty"`
	JoinedFrom string `json:"joined_from,omitempty"`
	JoinedTo   string `json:"joined_to,omitempty"`
	Q          string `json:"q,omitempty"`
}

func (s *Server) adminCheckFilter(f adminUserFilter) *apiError {
	fields := map[string]any{}
	if f.DeptID != 0 && s.depts[f.DeptID] == nil {
		fields["dept_id"] = "not_found"
	}
	enums := []struct {
		key, v string
		ok     []string
	}{
		{"state", f.State, []string{protocol.AdminUserStateActive, protocol.AdminUserStateNotActivated,
			protocol.AdminUserStateLocked, protocol.AdminUserStateDisabled}},
		{"source", f.Source, []string{protocol.AdminSourceBuiltin, protocol.AdminSourceManual,
			protocol.AdminSourceImport, protocol.AdminSourceRegister}},
		{"role", f.Role, []string{protocol.AuthRoleSysadmin, protocol.AuthRoleDeptAdmin}},
	}
	for _, en := range enums {
		if en.v != "" && !slices.Contains(en.ok, en.v) {
			fields[en.key] = "invalid"
		}
	}
	adminCheckDate(fields, "joined_from", f.JoinedFrom)
	adminCheckDate(fields, "joined_to", f.JoinedTo)
	if len(fields) > 0 {
		return invalidRequest(fields)
	}
	return nil
}

// adminFilterUsers 按筛选条件找人；部门管理员只找得到管理范围内的。按主部门里的排序、再按工号排列。
func (s *Server) adminFilterUsers(r *adminReq, f adminUserFilter) []*user {
	var depts []int64
	if f.DeptID != 0 {
		depts = []int64{f.DeptID}
		if !f.DirectOnly {
			depts = s.subDepts(f.DeptID)
		}
	}
	q := strings.ToLower(strings.TrimSpace(f.Q))
	var out []*user
	for _, u := range s.sortedUsers() {
		m := s.adminMeta(u)
		switch {
		case !r.sees(u),
			depts != nil && !inDepts(u, depts),
			f.State != "" && s.adminUserState(u) != f.State,
			f.Source != "" && m.source != f.Source,
			f.Role != "" && !slices.ContainsFunc(u.roles, func(x protocol.AuthRole) bool { return x.Role == f.Role }),
			f.JoinedFrom != "" && (m.joinedOn == "" || m.joinedOn < f.JoinedFrom),
			f.JoinedTo != "" && (m.joinedOn == "" || m.joinedOn > f.JoinedTo),
			q != "" && !strings.Contains(strings.ToLower(u.name), q) && !strings.Contains(strings.ToLower(u.username), q) &&
				!strings.Contains(u.phone, q) && !strings.Contains(m.email, q):
			continue
		}
		out = append(out, u)
	}
	sortOf := func(u *user) int {
		if len(u.depts) == 0 {
			return 0
		}
		return u.depts[0].Sort
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := sortOf(out[i]), sortOf(out[j]); a != b {
			return a < b
		}
		return strings.ToLower(out[i].username) < strings.ToLower(out[j].username)
	})
	return out
}

func (s *Server) adminListUsers(r *adminReq) (int, any, *apiError) {
	var q protocol.AdminUserListRequest
	if e := adminQuery(r.c, &q); e != nil {
		return 0, nil, e
	}
	f := adminUserFilter{DeptID: q.DeptID, DirectOnly: q.DirectOnly, State: q.State, Source: q.Source, Role: q.Role,
		JoinedFrom: q.JoinedFrom, JoinedTo: q.JoinedTo, Q: q.Q}
	if e := s.adminCheckFilter(f); e != nil {
		return 0, nil, e
	}
	us := s.adminFilterUsers(r, f)
	start, end, e := adminPaging(q.Page, q.PageSize, len(us))
	if e != nil {
		return 0, nil, e
	}
	items := make([]protocol.AdminUser, 0, end-start)
	for _, u := range us[start:end] {
		items = append(items, s.adminUserView(u))
	}
	if q.Page <= 1 {
		detail := details(f)
		detail["total"] = len(us)
		s.adminLog(r, "admin.user.query", "", "", fmt.Sprintf("查询人员，共 %d 人", len(us)), detail)
	}
	return http.StatusOK, protocol.AdminUserListResponse{Items: items, Total: len(us)}, nil
}

func (s *Server) adminGetUser(r *adminReq) (int, any, *apiError) {
	u, e := s.adminFindUser(r)
	if e != nil {
		return 0, nil, e
	}
	s.adminLog(r, "admin.user.view", fmt.Sprintf("user:%d", u.id), adminUserLabel(u), "查看"+adminUserLabel(u)+"的资料", nil)
	return http.StatusOK, s.adminUserView(u), nil
}

// ---- 新建与修改 ----

func adminCheckOffice(fields map[string]any, v string) {
	if utf8.RuneCountInString(v) > 64 {
		fields["office"] = "too_long"
	}
}

func (s *Server) adminCreateUser(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminUserCreateRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	name, no := strings.TrimSpace(req.DisplayName), strings.TrimSpace(req.EmployeeNo)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	fields := map[string]any{}
	adminCheckName(fields, "display_name", name)
	adminCheckEmployeeNo(fields, no)
	adminCheckPhone(fields, req.Phone)
	adminCheckEmail(fields, email)
	adminCheckDate(fields, "joined_on", req.JoinedOn)
	office := strings.TrimSpace(req.Office)
	adminCheckOffice(fields, office)
	depts, why := s.adminCheckDepts(req.Depts, 0)
	if why != "" {
		fields["depts"] = why
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	for _, m := range depts {
		if !r.inScope(m.DeptID) {
			return 0, nil, fail(http.StatusForbidden, protocol.CodeForbidden, "只能把人员建在你管理的部门里",
				details(protocol.AdminForbiddenDetails{Fields: []string{"depts"}}))
		}
	}
	if s.adminUsernameTaken(no, 0) {
		return 0, nil, fail(http.StatusConflict, protocol.CodeAuthUsernameTaken, "工号 "+no+" 已有账号或待审核的注册申请", nil)
	}
	if o := s.adminPhoneOwner(req.Phone, 0); o != nil {
		return 0, nil, adminDupError(r, "phone", o)
	}
	if o := s.adminEmailOwner(email, 0); o != nil {
		return 0, nil, adminDupError(r, "email", o)
	}
	st := s.adminDB()
	pw := s.adminNewPassword()
	u := &user{
		id: s.newID(), username: no, name: name, password: pw, mustChange: st.login.Password.ForceChangeAfterReset,
		roles: []protocol.AuthRole{}, depts: depts, phone: req.Phone, office: office, createdAt: s.now().UTC().Truncate(time.Millisecond),
	}
	s.users[u.id], s.byName[no] = u, u
	st.meta[u.id] = &adminUserMeta{source: protocol.AdminSourceManual, email: email, joinedOn: req.JoinedOn}
	s.adminDropRejectedReg(no)
	s.adminApplyFieldScopes(u)
	s.adminSyncGroups(u)
	s.orgPushChanged()
	s.adminLog(r, "admin.user.create", fmt.Sprintf("user:%d", u.id), adminUserLabel(u), "新建人员 "+adminUserLabel(u),
		map[string]any{"employee_no": no, "display_name": name, "depts": depts})
	return http.StatusCreated, protocol.AdminUserCreateResponse{User: s.adminUserView(u), InitialPassword: pw}, nil
}

// adminDeptsChangeAllowed 判断部门管理员能否把此人的所属部门改成 next（docs/api/http/admin.md「角色与管理范围」）：
// 范围外的条目必须原样保留；增删范围内的部门或换主部门时，要求原来和改后的主部门都在管理范围内。
func (s *Server) adminDeptsChangeAllowed(r *adminReq, u *user, next []protocol.OrgMembership) bool {
	part := func(list []protocol.OrgMembership, in bool) []protocol.OrgMembership {
		var out []protocol.OrgMembership
		for _, m := range list {
			if r.inScope(m.DeptID) == in {
				out = append(out, m)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].DeptID < out[j].DeptID })
		return out
	}
	if !slices.Equal(part(u.depts, false), part(next, false)) {
		return false
	}
	ids := func(list []protocol.OrgMembership) []int64 {
		var out []int64
		for _, m := range list {
			out = append(out, m.DeptID)
		}
		return out
	}
	oldIn, newIn := ids(part(u.depts, true)), ids(part(next, true))
	nextPrimary := next[0].DeptID
	if slices.Equal(oldIn, newIn) && primaryDept(u) == nextPrimary {
		return true // 只改职务和排序
	}
	return r.managesPrimary(u) && r.inScope(nextPrimary)
}

// adminKeepDeptRoles 撤销此人在已不是直属成员的部门的部门管理员角色，返回撤销的角色。
func adminKeepDeptRoles(u *user) []protocol.AuthRole {
	revoked := []protocol.AuthRole{}
	kept := []protocol.AuthRole{}
	for _, r := range u.roles {
		if r.Role == protocol.AuthRoleDeptAdmin && r.Dept != nil &&
			!slices.ContainsFunc(u.depts, func(m protocol.OrgMembership) bool { return m.DeptID == r.Dept.ID }) {
			revoked = append(revoked, r)
			continue
		}
		kept = append(kept, r)
	}
	u.roles = kept
	return revoked
}

func (s *Server) adminUpdateUser(r *adminReq) (int, any, *apiError) {
	u, e := s.adminFindUser(r)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.AdminUserUpdateRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	fields := map[string]any{}
	var given []string
	var name, no, email string
	if req.DisplayName != nil {
		name = strings.TrimSpace(*req.DisplayName)
		adminCheckName(fields, "display_name", name)
		given = append(given, "display_name")
	}
	if req.EmployeeNo != nil {
		no = strings.TrimSpace(*req.EmployeeNo)
		adminCheckEmployeeNo(fields, no)
		given = append(given, "employee_no")
	}
	if req.Phone != nil {
		adminCheckPhone(fields, *req.Phone)
		given = append(given, "phone")
	}
	if req.Email != nil {
		email = strings.ToLower(strings.TrimSpace(*req.Email))
		adminCheckEmail(fields, email)
		given = append(given, "email")
	}
	if req.JoinedOn != nil {
		adminCheckDate(fields, "joined_on", *req.JoinedOn)
		given = append(given, "joined_on")
	}
	var office string
	if req.Office != nil {
		office = strings.TrimSpace(*req.Office)
		adminCheckOffice(fields, office)
		given = append(given, "office")
	}
	var depts []protocol.OrgMembership
	if req.Depts != nil {
		var why string
		if depts, why = s.adminCheckDepts(*req.Depts, u.id); why != "" {
			fields["depts"] = why
		}
		given = append(given, "depts")
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	if !r.sys {
		var denied []string
		for _, f := range given {
			switch {
			case isSysadmin(u), f == "employee_no",
				f == "depts" && !s.adminDeptsChangeAllowed(r, u, depts),
				f != "depts" && !r.managesPrimary(u):
				denied = append(denied, f)
			}
		}
		if len(denied) > 0 {
			return 0, nil, fail(http.StatusForbidden, protocol.CodeForbidden, "部门管理员不能修改这些字段",
				details(protocol.AdminForbiddenDetails{Fields: denied}))
		}
	}
	m := s.adminMeta(u)
	if m.builtin && ((req.EmployeeNo != nil && no != u.username) || (req.Depts != nil && !slices.Equal(depts, u.depts))) {
		return 0, nil, fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount, "系统内置管理员的工号和部门不能修改", nil)
	}
	if req.EmployeeNo != nil && !strings.EqualFold(no, u.username) && s.adminUsernameTaken(no, u.id) {
		return 0, nil, fail(http.StatusConflict, protocol.CodeAuthUsernameTaken, "工号 "+no+" 已有账号或待审核的注册申请", nil)
	}
	if req.Phone != nil {
		if o := s.adminPhoneOwner(*req.Phone, u.id); o != nil {
			return 0, nil, adminDupError(r, "phone", o)
		}
	}
	if req.Email != nil {
		if o := s.adminEmailOwner(email, u.id); o != nil {
			return 0, nil, adminDupError(r, "email", o)
		}
	}

	changes := map[string]any{}
	if req.DisplayName != nil && name != u.name {
		changes["display_name"], u.name = []any{u.name, name}, name
	}
	if req.EmployeeNo != nil && no != u.username {
		changes["employee_no"] = []any{u.username, no}
		delete(s.byName, u.username)
		u.username, s.byName[no] = no, u
		s.adminDropRejectedReg(no)
	}
	if req.Phone != nil && *req.Phone != u.phone {
		changes["phone"], u.phone = []any{u.phone, *req.Phone}, *req.Phone
	}
	if req.Email != nil && email != m.email {
		changes["email"], m.email = []any{m.email, email}, email
	}
	if req.JoinedOn != nil && *req.JoinedOn != m.joinedOn {
		changes["joined_on"], m.joinedOn = []any{m.joinedOn, *req.JoinedOn}, *req.JoinedOn
	}
	if req.Office != nil && office != u.office {
		changes["office"], u.office = []any{u.office, office}, office
	}
	revoked := []protocol.AuthRole{}
	if req.Depts != nil && !slices.Equal(depts, u.depts) {
		changes["depts"], u.depts = []any{u.depts, depts}, depts
		revoked = adminKeepDeptRoles(u)
		s.adminSyncGroups(u)
	}
	if len(changes) > 0 {
		s.orgPushChanged()
	}
	detail := map[string]any{"changes": changes}
	if len(revoked) > 0 {
		detail["revoked_roles"] = revoked
	}
	s.adminLog(r, "admin.user.update", fmt.Sprintf("user:%d", u.id), adminUserLabel(u), "修改"+adminUserLabel(u)+"的资料", detail)
	return http.StatusOK, s.adminUserView(u), nil
}

// ---- 禁用、恢复、重置密码、解锁 ----

// adminLastSysadmin 判断此人是不是最后一名账号正常（未禁用）的系统管理员。
func (s *Server) adminLastSysadmin(u *user) bool {
	if !isSysadmin(u) || u.disabled {
		return false
	}
	for _, o := range s.users {
		if o.id != u.id && !o.disabled && isSysadmin(o) {
			return false
		}
	}
	return true
}

// adminWriteCheck 是部门管理员对此人做写操作的条件：不是系统管理员、主部门在管理范围内。
func adminWriteCheck(r *adminReq, u *user, msg string) *apiError {
	if !r.sys && (isSysadmin(u) || !r.managesPrimary(u)) {
		return forbidden(msg)
	}
	return nil
}

func (s *Server) adminDisable(r *adminReq, u *user, reason string) (*protocol.AdminUserDisableResponse, *apiError) {
	if e := adminWriteCheck(r, u, "不能禁用系统管理员或主部门不在你管理范围内的人员"); e != nil {
		return nil, e
	}
	m := s.adminMeta(u)
	switch {
	case m.builtin:
		return nil, fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount, "系统内置管理员不能禁用", nil)
	case u.disabled:
		return nil, conflictMsg("账号已经是禁用状态")
	case s.adminLastSysadmin(u):
		return nil, fail(http.StatusConflict, protocol.CodeAdminLastSysadmin, "至少要保留一名账号正常的系统管理员", nil)
	case u.id == r.u.id:
		return nil, fail(http.StatusConflict, protocol.CodeAdminSelfOperation, "不能禁用自己", nil)
	}
	devices := s.adminRevokeAll(u, protocol.WSKickAccountDisabled, "账号已被停用，如有疑问请联系管理员")
	transferred, untransferred := s.convUserDisabled(u.id)
	revoked := u.roles
	u.roles, u.disabled = []protocol.AuthRole{}, true
	now := s.now().UTC().Truncate(time.Millisecond)
	m.disabledReason, m.disabledAt = reason, &now
	s.adminSyncGroups(u)
	s.orgPushChanged()
	summary := "禁用账号 " + adminUserLabel(u)
	if reason != "" {
		summary += "，原因：" + reason
	}
	target := fmt.Sprintf("user:%d", u.id)
	s.adminLog(r, "admin.user.disable", target, adminUserLabel(u), summary, map[string]any{"reason": reason, "revoked_devices": devices, "revoked_roles": revoked})
	if len(transferred)+len(untransferred) > 0 {
		s.adminLog(r, "admin.user.disable_cleanup", target, adminUserLabel(u), fmt.Sprintf("禁用账号 %s后转让群主 %d 个群，删除文件夹共享 0 个", adminUserLabel(u), len(transferred)),
			map[string]any{"transferred": transferred, "untransferred": untransferred, "removed_shares": 0}) // 接口桩不删共享
	}
	return &protocol.AdminUserDisableResponse{User: s.adminUserView(u), TransferredGroups: len(transferred),
		UntransferredGroups: len(untransferred)}, nil
}

func (s *Server) adminDisableUser(r *adminReq) (int, any, *apiError) {
	u, e := s.adminFindUser(r)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.AdminUserDisableRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	reason := strings.TrimSpace(req.Reason)
	if utf8.RuneCountInString(reason) > adminNameMax {
		return 0, nil, badField("reason", "too_long")
	}
	resp, e := s.adminDisable(r, u, reason)
	if e != nil {
		return 0, nil, e
	}
	return http.StatusOK, resp, nil
}

func (s *Server) adminEnableUser(r *adminReq) (int, any, *apiError) {
	u, e := s.adminFindUser(r)
	if e != nil {
		return 0, nil, e
	}
	if e := adminWriteCheck(r, u, "不能恢复主部门不在你管理范围内的人员"); e != nil {
		return 0, nil, e
	}
	if !u.disabled {
		return 0, nil, conflictMsg("账号不是禁用状态")
	}
	m := s.adminMeta(u)
	u.disabled, m.disabledReason, m.disabledAt = false, "", nil
	s.adminSyncGroups(u)
	s.orgPushChanged()
	s.adminLog(r, "admin.user.enable", fmt.Sprintf("user:%d", u.id), adminUserLabel(u), "恢复账号 "+adminUserLabel(u), nil)
	return http.StatusOK, s.adminUserView(u), nil
}

func (s *Server) adminResetPw(r *adminReq, u *user) (*protocol.AdminPasswordResetResponse, *apiError) {
	if e := adminWriteCheck(r, u, "不能重置系统管理员或主部门不在你管理范围内的人员的密码"); e != nil {
		return nil, e
	}
	if !r.sys && slices.ContainsFunc(u.roles, func(g protocol.AuthRole) bool { return g.Dept != nil && !r.inScope(g.Dept.ID) }) {
		return nil, forbidden("此人还管理你管理范围外的部门，请联系系统管理员重置密码")
	}
	switch {
	case s.adminMeta(u).builtin:
		return nil, fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount,
			"系统内置管理员的密码不能在后台重置，请本人修改或在服务器上用 imctl 重置", nil)
	case u.disabled:
		return nil, conflictMsg("账号已禁用，不能重置密码")
	}
	pw := s.adminNewPassword()
	u.password, u.mustChange = pw, s.adminDB().login.Password.ForceChangeAfterReset
	delete(s.failures, u.username)
	devices := s.adminRevokeAll(u, protocol.WSKickAdmin, "管理员已将你的账号下线，请重新登录")
	s.adminLog(r, "admin.user.reset_password", fmt.Sprintf("user:%d", u.id), adminUserLabel(u),
		"重置"+adminUserLabel(u)+"的密码", map[string]any{"revoked_devices": devices})
	return &protocol.AdminPasswordResetResponse{InitialPassword: pw, MustChangePassword: u.mustChange}, nil
}

func (s *Server) adminResetPassword(r *adminReq) (int, any, *apiError) {
	u, e := s.adminFindUser(r)
	if e != nil {
		return 0, nil, e
	}
	resp, e := s.adminResetPw(r, u)
	if e != nil {
		return 0, nil, e
	}
	return http.StatusOK, resp, nil
}

func (s *Server) adminUnlockUser(r *adminReq) (int, any, *apiError) {
	u, e := s.adminFindUser(r)
	if e != nil {
		return 0, nil, e
	}
	if s.adminLockedUntil(u) == nil {
		return http.StatusNoContent, nil, nil // 没有锁定：不写日志
	}
	delete(s.failures, u.username)
	s.adminLog(r, "admin.user.unlock", fmt.Sprintf("user:%d", u.id), adminUserLabel(u), "解除"+adminUserLabel(u)+"的锁定", nil)
	return http.StatusNoContent, nil, nil
}

// ---- 批量操作与导出 ----

// adminMoveDept 把此人在 from 部门的所属关系换成 to 部门；本来不在 from 的人跳过（返回 false）。
func (s *Server) adminMoveDept(r *adminReq, u *user, from, to int64) (bool, *apiError) {
	i := slices.IndexFunc(u.depts, func(m protocol.OrgMembership) bool { return m.DeptID == from })
	if i < 0 {
		return false, nil
	}
	if e := adminWriteCheck(r, u, "不能调整系统管理员或主部门不在你管理范围内的人员"); e != nil {
		return false, e
	}
	switch {
	case s.adminMeta(u).builtin:
		return false, fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount, "系统内置管理员的部门不能修改", nil)
	case from != to && slices.ContainsFunc(u.depts, func(m protocol.OrgMembership) bool { return m.DeptID == to }):
		return false, conflictMsg("此人已在目标部门")
	}
	before := slices.Clone(u.depts)
	u.depts[i].DeptID = to
	revoked := adminKeepDeptRoles(u)
	s.adminSyncGroups(u)
	s.orgPushChanged()
	detail := map[string]any{"changes": map[string]any{"depts": []any{before, u.depts}}}
	if len(revoked) > 0 {
		detail["revoked_roles"] = revoked
	}
	s.adminLog(r, "admin.user.update", fmt.Sprintf("user:%d", u.id), adminUserLabel(u),
		fmt.Sprintf("把%s从%s调到%s", adminUserLabel(u), s.deptRef(from).Name, s.deptRef(to).Name), detail)
	return true, nil
}

func (s *Server) adminBatchUsers(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminUserBatchRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	reason := strings.TrimSpace(req.Reason)
	fields := map[string]any{}
	switch req.Action {
	case protocol.AdminBatchDisable, protocol.AdminBatchResetPassword:
	case protocol.AdminBatchMoveDept:
		for key, id := range map[string]int64{"from_dept_id": req.FromDeptID, "to_dept_id": req.ToDeptID} {
			switch {
			case id <= 0:
				fields[key] = "required"
			case s.depts[id] == nil:
				fields[key] = "not_found"
			}
		}
	default:
		fields["action"] = "invalid"
	}
	switch {
	case len(req.UserIDs) == 0:
		fields["user_ids"] = "required"
	case len(req.UserIDs) > adminBatchMax:
		fields["user_ids"] = "too_many"
	}
	if utf8.RuneCountInString(reason) > adminNameMax {
		fields["reason"] = "too_long"
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	if req.Action == protocol.AdminBatchMoveDept && (!r.inScope(req.FromDeptID) || !r.inScope(req.ToDeptID)) {
		return 0, nil, fail(http.StatusForbidden, protocol.CodeForbidden, "只能在你管理的部门之间调整",
			details(protocol.AdminForbiddenDetails{Fields: []string{"from_dept_id", "to_dept_id"}}))
	}
	items := make([]protocol.AdminUserBatchResult, 0, len(req.UserIDs))
	for _, id := range req.UserIDs {
		res := protocol.AdminUserBatchResult{UserID: id}
		var e *apiError
		if u := s.users[id]; u == nil || !r.sees(u) {
			e = notFoundMsg("人员不存在")
		} else {
			switch req.Action {
			case protocol.AdminBatchDisable:
				_, e = s.adminDisable(r, u, reason)
			case protocol.AdminBatchResetPassword:
				var p *protocol.AdminPasswordResetResponse
				if p, e = s.adminResetPw(r, u); e == nil {
					res.InitialPassword = p.InitialPassword
				}
			case protocol.AdminBatchMoveDept:
				_, e = s.adminMoveDept(r, u, req.FromDeptID, req.ToDeptID)
			}
		}
		res.OK = e == nil
		if e != nil {
			res.Err = &protocol.Error{Code: e.Code, Msg: e.Msg}
		}
		items = append(items, res)
	}
	return http.StatusOK, protocol.AdminUserBatchResponse{Items: items}, nil
}

var adminSourceLabels = map[string]string{
	protocol.AdminSourceBuiltin: "系统内置", protocol.AdminSourceManual: "后台新建",
	protocol.AdminSourceImport: "Excel 导入", protocol.AdminSourceRegister: "自助注册",
}

var adminStateLabels = map[string]string{
	protocol.AdminUserStateActive: "正常", protocol.AdminUserStateNotActivated: "待激活",
	protocol.AdminUserStateLocked: "锁定中", protocol.AdminUserStateDisabled: "已禁用",
}

func (s *Server) adminExportUsers(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminUserExportRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	var us []*user
	detail := map[string]any{}
	if len(req.UserIDs) > 0 {
		for _, id := range req.UserIDs {
			if u := s.users[id]; u != nil && r.sees(u) && !slices.Contains(us, u) {
				us = append(us, u)
			}
		}
		detail["user_ids"] = req.UserIDs
	} else {
		f := adminUserFilter{DeptID: req.DeptID, DirectOnly: req.DirectOnly, State: req.State, Source: req.Source,
			Role: req.Role, JoinedFrom: req.JoinedFrom, JoinedTo: req.JoinedTo, Q: req.Q}
		if e := s.adminCheckFilter(f); e != nil {
			return 0, nil, e
		}
		us = s.adminFilterUsers(r, f)
		detail = details(f)
	}
	if len(us) > adminExportMaxRows {
		return 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "一次最多导出 5000 人，请缩小范围",
			map[string]any{"max_rows": adminExportMaxRows})
	}
	rows := [][]string{{"姓名", "工号", "手机号", "邮箱", "入职日期", "部门", "职务", "账号来源", "状态", "最近登录"}}
	for _, u := range us {
		m := s.adminMeta(u)
		title, last := "", ""
		if len(u.depts) > 0 {
			title = u.depts[0].Title
		}
		if t := s.adminLastLogin(u); t != nil {
			last = t.Local().Format("2006-01-02 15:04")
		}
		rows = append(rows, []string{u.name, u.username, u.phone, m.email, m.joinedOn, s.adminDeptLines(u), title,
			adminSourceLabels[m.source], adminStateLabels[s.adminUserState(u)], last})
	}
	detail["count"] = len(us)
	s.adminLog(r, "admin.user.export", "", "", fmt.Sprintf("导出人员 %d 人", len(us)), detail)
	return http.StatusOK, &adminDownload{name: "人员-" + s.now().Format("20060102") + ".xlsx", mime: adminXLSXMime,
		data: adminXLSX([]adminSheet{{name: "人员", rows: rows}})}, nil
}

// ---- 锁定账号与人员检索 ----

func (s *Server) adminLockedUsers(r *adminReq) (int, any, *apiError) {
	now := s.now()
	items := []protocol.AdminLockedUser{}
	for name, f := range s.failures {
		u := s.byName[name]
		if u == nil || f.lockedUntil.IsZero() || !now.Before(f.lockedUntil) {
			continue
		}
		until := f.lockedUntil.UTC().Truncate(time.Millisecond)
		items = append(items, protocol.AdminLockedUser{User: s.userRef(u.id), Username: u.username, Source: s.adminMeta(u).source,
			LockedAt: until.Add(-s.lockDuration), LockedUntil: until, FailedCount: f.count})
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].LockedAt.Equal(items[j].LockedAt) {
			return items[i].LockedAt.After(items[j].LockedAt)
		}
		return items[i].User.ID < items[j].User.ID
	})
	s.adminLog(r, "admin.locked_user.query", "", "", fmt.Sprintf("查看锁定账号，共 %d 个", len(items)),
		map[string]any{"total": len(items)})
	return http.StatusOK, protocol.AdminLockedUserListResponse{Items: items}, nil
}

// adminMatch 是人员检索的相关度：完全相同 4，开头相同 3，包含 2，部门名包含 1，不命中 0。
func (s *Server) adminMatch(u *user, q string) int {
	keys := []string{strings.ToLower(u.name), u.pinyin, u.initials, strings.ToLower(u.username)}
	best := 0
	for _, k := range keys {
		switch {
		case k == "":
		case k == q:
			best = max(best, 4)
		case strings.HasPrefix(k, q):
			best = max(best, 3)
		case strings.Contains(k, q):
			best = max(best, 2)
		}
	}
	if best == 0 {
		for _, m := range u.depts {
			if strings.Contains(strings.ToLower(s.deptRef(m.DeptID).Name), q) {
				return 1
			}
		}
	}
	return best
}

func (s *Server) adminSearchUsers(r *adminReq) (int, any, *apiError) {
	var q protocol.AdminUserSearchRequest
	if e := adminQuery(r.c, &q); e != nil {
		return 0, nil, e
	}
	text := strings.ToLower(strings.TrimSpace(q.Q))
	fields := map[string]any{}
	if text == "" {
		fields["q"] = "required"
	} else if utf8.RuneCountInString(text) > searchQueryMax {
		fields["q"] = "too_long"
	}
	if q.Limit < 0 || q.Limit > adminSearchMax {
		fields["limit"] = "out_of_range"
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	type hit struct {
		u     *user
		score int
	}
	var hits []hit
	for _, u := range s.sortedUsers() {
		if score := s.adminMatch(u, text); score > 0 && r.sees(u) {
			hits = append(hits, hit{u, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	items := []protocol.AdminUserSearchHit{}
	for _, h := range hits[:min(len(hits), cmp.Or(q.Limit, adminSearchDefault))] {
		depts := []protocol.DeptRef{}
		for _, m := range h.u.depts {
			depts = append(depts, s.deptRef(m.DeptID))
		}
		items = append(items, protocol.AdminUserSearchHit{User: s.userRef(h.u.id), Username: h.u.username, Depts: depts,
			State: s.adminUserState(h.u)})
	}
	return http.StatusOK, protocol.AdminUserSearchResponse{Items: items}, nil
}

// ---- 管理角色 ----

func (s *Server) adminListRoles(_ *adminReq) (int, any, *apiError) {
	items := []protocol.AdminRoleHolder{}
	for _, want := range []string{protocol.AuthRoleSysadmin, protocol.AuthRoleDeptAdmin} {
		for _, u := range s.sortedUsers() {
			for _, role := range u.roles {
				if role.Role == want {
					items = append(items, protocol.AdminRoleHolder{User: s.userRef(u.id), Username: u.username, Role: role.Role, Dept: role.Dept})
				}
			}
		}
	}
	return http.StatusOK, protocol.AdminRoleListResponse{Items: items}, nil
}

func (s *Server) adminSetRoles(r *adminReq) (int, any, *apiError) {
	u, e := s.adminFindUser(r)
	if e != nil {
		return 0, nil, e
	}
	var req protocol.AdminSetRolesRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	if req.Roles == nil {
		return 0, nil, badField("roles", "required")
	}
	roles := []protocol.AuthRole{}
	why := ""
	for _, g := range req.Roles {
		switch {
		case g.Role == protocol.AuthRoleSysadmin:
			if !isSysadmin(&user{roles: roles}) {
				roles = append(roles, protocol.AuthRole{Role: g.Role})
			}
		case g.Role != protocol.AuthRoleDeptAdmin:
			why = "invalid_role"
		case g.DeptID <= 0:
			why = "dept_required"
		case s.depts[g.DeptID] == nil:
			why = "dept_not_found"
		case !slices.ContainsFunc(u.depts, func(m protocol.OrgMembership) bool { return m.DeptID == g.DeptID }):
			why = "not_direct_member"
		case !slices.ContainsFunc(roles, func(x protocol.AuthRole) bool { return x.Dept != nil && x.Dept.ID == g.DeptID }):
			ref := s.deptRef(g.DeptID)
			roles = append(roles, protocol.AuthRole{Role: g.Role, Dept: &ref})
		}
	}
	if why == "" && len(roles) > 0 && u.disabled {
		why = "account_disabled"
	}
	if why != "" {
		return 0, nil, badField("roles", why)
	}
	if isSysadmin(u) && !isSysadmin(&user{roles: roles}) {
		switch {
		case s.adminMeta(u).builtin:
			return 0, nil, fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount, "系统内置管理员的系统管理员角色不能撤销", nil)
		case s.adminLastSysadmin(u):
			return 0, nil, fail(http.StatusConflict, protocol.CodeAdminLastSysadmin, "至少要保留一名账号正常的系统管理员", nil)
		case u.id == r.u.id:
			return 0, nil, fail(http.StatusConflict, protocol.CodeAdminSelfOperation, "不能撤销自己的系统管理员角色", nil)
		}
	}
	before := u.roles
	u.roles = roles
	s.adminSyncGroups(u)
	s.adminLog(r, "admin.role.update", fmt.Sprintf("user:%d", u.id), adminUserLabel(u), "设置"+adminUserLabel(u)+"的管理角色",
		map[string]any{"before": before, "after": roles})
	return http.StatusOK, s.adminUserView(u), nil
}
