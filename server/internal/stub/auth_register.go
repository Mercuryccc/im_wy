package stub

// 自助注册（可选部门、提交申请、查询进度、修改申请）：docs/api/http/auth.md 的接口桩。
// 申请的状态放在 Server.regs（后台模块审核时改它），申请的内容放在 auth 模块的状态里。

import (
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

const (
	authNameMaxLen  = 32
	authTitleMaxLen = 32
	authNoteMaxLen  = 200
)

var authPhonePattern = regexp.MustCompile(`^[0-9]{11}$`)

// authApp 是一份注册申请的内容。
type authApp struct {
	req         protocol.AuthRegisterRequest // Password 是申请时设置的密码
	version     int                          // 每改一次加 1，示例数据是 0，按 1 算
	ip          string                       // 最近一次提交的来源 IP
	submittedAt time.Time
	reviewedAt  *time.Time
	reviewer    *protocol.AuthReviewer
}

// authSeed 装入示例注册申请的内容，与 docs/api/stub.md「示例账号」一致；密码都是示例密码。
// 后台的注册审核（admin_regs.go）也读这里的内容。IT0040、IT0041、BW0052 的状态在 Server.regs 里；吴昊（IT0019）的申请已通过，账号已开通，所以不在 Server.regs 里。
func authSeed(s *Server) {
	now := s.now().UTC().Truncate(time.Minute)
	submitted := now.Add(-26 * time.Hour)
	reviewed := submitted.Add(39 * time.Minute)
	approvedAt := now.Add(-30*24*time.Hour + time.Hour)
	st := authSt(s)
	st.apps["IT0019"] = &authApp{
		req: protocol.AuthRegisterRequest{Name: "吴昊", DeptID: 33, Title: "网络工程师", Username: "IT0019",
			Phone: "13800000019", Password: samplePassword, Platform: protocol.PlatformWindows},
		ip: "10.10.3.19", submittedAt: now.Add(-30 * 24 * time.Hour), reviewedAt: &approvedAt,
		reviewer: &protocol.AuthReviewer{Name: "李娜", Role: protocol.AuthRoleDeptAdmin},
	}
	st.apps["IT0040"] = &authApp{
		req: protocol.AuthRegisterRequest{Name: "吴涛", DeptID: 3, Title: "运维工程师", Username: "IT0040",
			Phone: "13800000040", Password: samplePassword, Note: "新入职，申请开通聊天工作台账号。", Platform: protocol.PlatformWeb},
		ip: "10.10.3.40", submittedAt: submitted, reviewedAt: &reviewed,
		reviewer: &protocol.AuthReviewer{Name: "王强", Role: protocol.AuthRoleSysadmin},
	}
	st.apps["IT0041"] = &authApp{
		req: protocol.AuthRegisterRequest{Name: "孙悦", DeptID: 33, Title: "网络工程师", Username: "IT0041",
			Phone: "13800000041", Password: samplePassword, Platform: protocol.PlatformAndroid},
		ip: "10.10.3.41", submittedAt: now.Add(-time.Hour),
	}
	// 保卫处的待审核申请，在李娜（信息技术部的部门管理员）的管理范围外。
	s.regs["BW0052"] = registration{status: protocol.AuthRegStatusPending}
	st.apps["BW0052"] = &authApp{
		req: protocol.AuthRegisterRequest{Name: "孙丽", DeptID: 7, Title: "保安员", Username: "BW0052",
			Phone: "13700000052", Password: samplePassword, Platform: protocol.PlatformAndroid},
		ip: "10.10.30.12", submittedAt: now.Add(-4 * time.Hour),
	}
}

// authPasswordOf 返回工号应有的密码：已有账号用账号的密码，还不能登录的申请用申请时设置的密码；都没有时为空。调用方持有 mu。
func (s *Server) authPasswordOf(username string) string {
	if u := s.byName[username]; u != nil {
		return u.password
	}
	if _, ok := s.regs[username]; ok {
		if a := authSt(s).apps[username]; a != nil {
			return a.req.Password
		}
		return samplePassword
	}
	return ""
}

// authLookup 返回工号的注册申请、状态和退回原因；没有申请时 a 为 nil。
// Server.regs 里有记录时以它为准；没有记录、账号已开通、又有申请内容时为已通过。调用方持有 mu。
func (s *Server) authLookup(username string) (a *authApp, status, reason string) {
	a = authSt(s).apps[username]
	if a == nil {
		return nil, "", ""
	}
	if reg, ok := s.regs[username]; ok {
		return a, reg.status, reg.reason
	}
	if s.byName[username] != nil {
		return a, protocol.AuthRegStatusApproved, ""
	}
	return nil, "", ""
}

// authNoteReview 记下审核时间和审核人，供后台模块通过或退回申请时调用（状态仍由后台模块改 Server.regs）。调用方持有 mu。
func (s *Server) authNoteReview(username string, reviewer *user) {
	a := authSt(s).apps[username]
	if a == nil {
		return
	}
	t := s.now().UTC().Truncate(time.Millisecond)
	role := protocol.AuthRoleDeptAdmin
	if isSysadmin(reviewer) {
		role = protocol.AuthRoleSysadmin
	}
	a.reviewedAt, a.reviewer = &t, &protocol.AuthReviewer{Name: reviewer.name, Role: role}
}

// authRegView 是申请进度对象。
func (s *Server) authRegView(a *authApp, status, reason string) protocol.AuthRegistration {
	v := protocol.AuthRegistration{
		Status:      status,
		Username:    a.req.Username,
		Name:        a.req.Name,
		DeptID:      a.req.DeptID,
		Title:       a.req.Title,
		Phone:       a.req.Phone,
		Note:        a.req.Note,
		SubmittedAt: a.submittedAt,
	}
	if d := s.depts[a.req.DeptID]; d != nil {
		v.DeptName = d.name
	}
	if status != protocol.AuthRegStatusPending {
		v.ReviewedAt, v.Reviewer = a.reviewedAt, a.reviewer
	}
	if status == protocol.AuthRegStatusRejected && reason != "" {
		v.RejectReason = &reason
	}
	return v
}

// authCheckApp 校验申请内容的字段；needPassword 为 false 时密码可不填（修改申请时沿用原密码）。
func (s *Server) authCheckApp(r protocol.AuthRegisterRequest, needPassword bool) *apiError {
	fields := map[string]any{}
	switch {
	case strings.TrimSpace(r.Name) == "":
		fields["name"] = "required"
	case utf8.RuneCountInString(r.Name) > authNameMaxLen:
		fields["name"] = "too_long"
	}
	switch {
	case r.DeptID == 0:
		fields["dept_id"] = "required"
	case s.depts[r.DeptID] == nil:
		fields["dept_id"] = "not_found"
	}
	if utf8.RuneCountInString(r.Title) > authTitleMaxLen {
		fields["title"] = "too_long"
	}
	if reason := auth.CheckUsername(r.Username); reason != "" {
		fields["username"] = reason
	}
	switch {
	case r.Phone == "":
		fields["phone"] = "required"
	case !authPhonePattern.MatchString(r.Phone):
		fields["phone"] = "invalid"
	}
	if needPassword && r.Password == "" {
		fields["password"] = "required"
	}
	if utf8.RuneCountInString(r.Note) > authNoteMaxLen {
		fields["note"] = "too_long"
	}
	if r.Platform != "" && deviceClass(r.Platform) == "" {
		fields["platform"] = "invalid"
	}
	if len(fields) > 0 {
		return invalidRequest(fields)
	}
	return nil
}

// authTaken 判断工号是否已有账号或注册申请。
func (s *Server) authTaken(username string) bool {
	_, pending := s.regs[username]
	return pending || s.byName[username] != nil
}

func authTakenErr() *apiError {
	return fail(http.StatusConflict, protocol.CodeAuthUsernameTaken, "该工号已有账号或注册申请；已申请的请查询进度或修改申请", nil)
}

func authWeakErr(failed []string) *apiError {
	return fail(http.StatusBadRequest, protocol.CodeAuthWeakPassword, "密码不符合密码要求",
		details(protocol.AuthWeakPasswordDetails{FailedRules: failed, MinLength: minPasswordLen}))
}

func (s *Server) authRegisterDepts(c *gin.Context) {
	items := []protocol.AuthRegisterDept{}
	for _, d := range s.orgDeptOrder() {
		items = append(items, protocol.AuthRegisterDept{ID: d.id, Name: d.name, ParentID: orgParentID(d)})
	}
	reply(c, http.StatusOK, protocol.AuthRegisterDeptListResponse{Items: items}, nil)
}

func (s *Server) authRegister(c *gin.Context) {
	var req protocol.AuthRegisterRequest
	if !bindJSON(c, &req) {
		return
	}
	if e := s.authCheckApp(req, true); e != nil {
		reply(c, 0, nil, e)
		return
	}
	if s.authTaken(req.Username) {
		reply(c, 0, nil, authTakenErr())
		return
	}
	if failed := failedRules(req.Username, req.Password); len(failed) > 0 {
		reply(c, 0, nil, authWeakErr(failed))
		return
	}
	a := &authApp{req: req, version: 1, ip: c.ClientIP(), submittedAt: s.now().UTC().Truncate(time.Millisecond)}
	authSt(s).apps[req.Username] = a
	s.regs[req.Username] = registration{status: protocol.AuthRegStatusPending}
	reply(c, http.StatusCreated, s.authRegView(a, protocol.AuthRegStatusPending, ""), nil)
}

// authCheckApplicant 校验工号和申请时设置的密码；密码错误计入登录的失败次数，没有申请时与密码错误的结果相同。
func (s *Server) authCheckApplicant(username, password string) (*authApp, string, string, *apiError) {
	fields := map[string]any{}
	if reason := auth.CheckGivenUsername(username); reason != "" {
		fields["username"] = reason
	}
	if password == "" {
		fields["password"] = "required"
	}
	if len(fields) > 0 {
		return nil, "", "", invalidRequest(fields)
	}
	a, status, reason := s.authLookup(username)
	want := ""
	if a != nil {
		want = s.authPasswordOf(username)
	}
	if e := s.authVerify(username, password, want, s.now(), http.StatusUnauthorized, protocol.CodeAuthWrongPassword, "工号或密码错误"); e != nil {
		return nil, "", "", e
	}
	return a, status, reason, nil
}

func (s *Server) authRegisterStatus(c *gin.Context) {
	var req protocol.AuthRegisterStatusRequest
	if !bindJSON(c, &req) {
		return
	}
	a, status, reason, e := s.authCheckApplicant(req.Username, req.Password)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, s.authRegView(a, status, reason), nil)
}

func (s *Server) authRegisterUpdate(c *gin.Context) {
	var req protocol.AuthRegisterUpdateRequest
	if !bindJSON(c, &req) {
		return
	}
	a, status, _, e := s.authCheckApplicant(req.Username, req.Password)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	if status == protocol.AuthRegStatusApproved {
		reply(c, 0, nil, fail(http.StatusConflict, protocol.CodeAuthAlreadyApproved, "申请已通过，请直接登录", nil))
		return
	}
	app := req.Application
	if e := s.authCheckApp(app, false); e != nil {
		reply(c, 0, nil, e)
		return
	}
	if app.Username != req.Username && s.authTaken(app.Username) {
		reply(c, 0, nil, authTakenErr())
		return
	}
	if app.Password == "" {
		app.Password = a.req.Password
	}
	if failed := failedRules(app.Username, app.Password); len(failed) > 0 {
		reply(c, 0, nil, authWeakErr(failed))
		return
	}
	st := authSt(s)
	delete(s.regs, req.Username)
	delete(st.apps, req.Username)
	a.req, a.ip = app, c.ClientIP()
	a.version++
	if status == protocol.AuthRegStatusRejected { // 修改后重新提交：回到审核中，退回原因和审核记录清空
		a.submittedAt = s.now().UTC().Truncate(time.Millisecond)
		a.reviewedAt, a.reviewer = nil, nil
	}
	st.apps[app.Username] = a
	s.regs[app.Username] = registration{status: protocol.AuthRegStatusPending}
	reply(c, http.StatusOK, s.authRegView(a, protocol.AuthRegStatusPending, ""), nil)
}
