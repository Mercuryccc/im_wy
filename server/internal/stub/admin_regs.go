package stub

// 管理后台 · 注册审核：docs/api/http/admin.md「注册审核」的接口桩。
// 申请的状态以 Server.regs 为准（登录接口据它返回 registration_pending、registration_rejected），
// 姓名、部门、提交时间等内容以账号模块的申请记录（authSt(s).apps）为准；本模块只记申请 ID、审核人和开通的账号。

import (
	"cmp"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/protocol"
)

const (
	adminRegDaysDefault = 30
	adminRejectMax      = 200
)

// adminReg 是一条注册申请。
type adminReg struct {
	id           int64
	version      int
	username     string
	name         string
	deptID       int64
	title        string
	phone        string
	note         string
	platform     string
	ip           string
	submittedAt  time.Time
	status       string
	reviewerID   int64
	reviewedAt   *time.Time
	rejectReason string
	userID       int64
}

// adminSeedRegs 给示例注册申请编号、记审核人：7000 IT0019（吴昊，李娜通过）、7001 IT0040（吴涛，王强退回）、
// 7002 IT0041（孙悦，待审核）、7003 BW0052（孙丽，待审核，李娜的管理范围外）。内容在账号模块的 authSeed 里。
func adminSeedRegs(s *Server, _ time.Time) {
	s.adminDB().regs = map[string]*adminReg{
		"IT0019": {id: 7000, username: "IT0019", status: protocol.AuthRegStatusApproved, reviewerID: 21, userID: 19},
		"IT0040": {id: 7001, username: "IT0040", status: protocol.AuthRegStatusRejected, reviewerID: 9, rejectReason: s.regs["IT0040"].reason},
		"IT0041": {id: 7002, username: "IT0041", status: protocol.AuthRegStatusPending},
		"BW0052": {id: 7003, username: "BW0052", status: protocol.AuthRegStatusPending},
	}
}

// adminFillReg 从账号模块的申请记录取申请内容；已处理的申请再取审核时间。调用方持有 mu。
func (s *Server) adminFillReg(rec *adminReg) {
	a := authSt(s).apps[rec.username]
	if a == nil {
		return
	}
	q := a.req
	rec.name, rec.deptID, rec.title, rec.phone, rec.note, rec.platform = q.Name, q.DeptID, q.Title, q.Phone, q.Note, q.Platform
	rec.ip, rec.submittedAt, rec.version = a.ip, a.submittedAt, max(a.version, 1)
	if rec.status != protocol.AuthRegStatusPending && a.reviewedAt != nil {
		rec.reviewedAt = a.reviewedAt
	}
}

// adminSyncRegs 让本模块的申请记录与 Server.regs 一致：别的模块新加的申请补一条记录，
// 被退回后重新提交的回到待审核，Server.regs 里已没有的待审核、已退回申请删掉；已通过的保留。
func (s *Server) adminSyncRegs() {
	st := s.adminDB()
	now := s.now().UTC().Truncate(time.Millisecond)
	for name, reg := range s.regs {
		rec := st.regs[name]
		if rec == nil || rec.status == protocol.AuthRegStatusApproved {
			rec = &adminReg{id: s.newID(), username: name, status: reg.status, submittedAt: now}
			if reg.status == protocol.AuthRegStatusRejected {
				rec.rejectReason, rec.reviewedAt = reg.reason, &now
			}
			st.regs[name] = rec
			continue
		}
		switch {
		case rec.status == protocol.AuthRegStatusRejected && reg.status == protocol.AuthRegStatusPending:
			rec.status, rec.reviewerID, rec.reviewedAt, rec.rejectReason, rec.submittedAt = reg.status, 0, nil, "", now
		case rec.status == protocol.AuthRegStatusPending && reg.status == protocol.AuthRegStatusRejected:
			rec.status, rec.rejectReason, rec.reviewedAt = reg.status, reg.reason, &now
		}
	}
	for name, rec := range st.regs {
		if _, ok := s.regs[name]; !ok && rec.status != protocol.AuthRegStatusApproved {
			delete(st.regs, name)
			continue
		}
		s.adminFillReg(rec)
	}
}

func (s *Server) adminRegView(rec *adminReg) protocol.AdminRegistration {
	v := protocol.AdminRegistration{ID: rec.id, Version: max(rec.version, 1), Status: rec.status, Name: rec.name, Username: rec.username,
		Dept: s.deptRef(rec.deptID), Title: rec.title, Phone: rec.phone, Note: rec.note, Platform: rec.platform, IP: rec.ip,
		SubmittedAt: rec.submittedAt.UTC().Truncate(time.Millisecond)}
	if rec.reviewerID != 0 {
		ref := s.userRef(rec.reviewerID)
		v.Reviewer = &ref
	}
	if rec.reviewedAt != nil {
		t := rec.reviewedAt.UTC().Truncate(time.Millisecond)
		v.ReviewedAt = &t
	}
	switch rec.status {
	case protocol.AuthRegStatusRejected:
		v.RejectReason = rec.rejectReason
	case protocol.AuthRegStatusApproved:
		v.UserID = rec.userID
	}
	return v
}

// adminRegLabel 是日志里的申请说明，例如“唐亮（IT0041）”。
func adminRegLabel(rec *adminReg) string {
	return fmt.Sprintf("%s（%s）", rec.name, rec.username)
}

// adminFindReg 按路径参数 reg_id 找申请；申请的部门不在部门管理员的管理范围内时返回 not_found。
func (s *Server) adminFindReg(r *adminReq) (*adminReg, *apiError) {
	id, e := pathID(r.c, "reg_id")
	if e != nil {
		return nil, e
	}
	s.adminSyncRegs()
	for _, rec := range s.adminDB().regs {
		if rec.id == id && r.inScope(rec.deptID) {
			return rec, nil
		}
	}
	return nil, notFoundMsg("注册申请不存在")
}

func (s *Server) adminListRegs(r *adminReq) (int, any, *apiError) {
	var q protocol.AdminRegistrationListRequest
	if e := adminQuery(r.c, &q); e != nil {
		return 0, nil, e
	}
	fields := map[string]any{}
	switch q.Status {
	case "", protocol.AuthRegStatusPending, protocol.AuthRegStatusApproved, protocol.AuthRegStatusRejected:
	default:
		fields["status"] = "invalid"
	}
	if q.Days < 0 {
		fields["days"] = "out_of_range"
	}
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	s.adminSyncRegs()
	since := s.now().AddDate(0, 0, -cmp.Or(q.Days, adminRegDaysDefault))
	var pending, done []*adminReg
	pendingCount := 0
	for _, rec := range s.adminDB().regs {
		if !r.inScope(rec.deptID) {
			continue
		}
		if rec.status == protocol.AuthRegStatusPending {
			pendingCount++
		}
		switch {
		case q.Status != "" && rec.status != q.Status:
		case rec.status == protocol.AuthRegStatusPending:
			pending = append(pending, rec)
		case rec.reviewedAt == nil || !rec.reviewedAt.Before(since):
			done = append(done, rec)
		}
	}
	sort.Slice(pending, func(i, j int) bool {
		if a, b := pending[i].submittedAt, pending[j].submittedAt; !a.Equal(b) {
			return a.Before(b)
		}
		return pending[i].id < pending[j].id
	})
	reviewed := func(rec *adminReg) time.Time {
		if rec.reviewedAt != nil {
			return *rec.reviewedAt
		}
		return rec.submittedAt
	}
	sort.Slice(done, func(i, j int) bool {
		if a, b := reviewed(done[i]), reviewed(done[j]); !a.Equal(b) {
			return a.After(b)
		}
		return done[i].id > done[j].id
	})
	all := append(pending, done...)
	start, end, e := adminPaging(q.Page, q.PageSize, len(all))
	if e != nil {
		return 0, nil, e
	}
	items := make([]protocol.AdminRegistration, 0, end-start)
	for _, rec := range all[start:end] {
		items = append(items, s.adminRegView(rec))
	}
	if q.Page <= 1 {
		s.adminLog(r, "admin.registration.query", "", "", fmt.Sprintf("查看注册申请，共 %d 条", len(all)),
			map[string]any{"status": q.Status, "total": len(all)})
	}
	return http.StatusOK, protocol.AdminRegistrationListResponse{Items: items, Total: len(all), PendingCount: pendingCount}, nil
}

// adminRegReviewable 检查申请还待审核，并且内容还是管理员看到的那一版。
func adminRegReviewable(rec *adminReg, version int) *apiError {
	switch {
	case rec.status != protocol.AuthRegStatusPending:
		return fail(http.StatusConflict, protocol.CodeAdminRegistrationReviewed, "这条申请已被处理过，请刷新", nil)
	case version != max(rec.version, 1):
		return fail(http.StatusConflict, protocol.CodeAdminRegistrationReviewed, "申请人刚修改过这条申请，请刷新后再审核", nil)
	}
	return nil
}

func (s *Server) adminApproveReg(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminRegistrationApproveRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	if req.Version <= 0 {
		return 0, nil, badField("version", "required")
	}
	rec, e := s.adminFindReg(r)
	if e != nil {
		return 0, nil, e
	}
	if e := adminRegReviewable(rec, req.Version); e != nil {
		return 0, nil, e
	}
	for _, u := range s.users {
		if strings.EqualFold(u.username, rec.username) {
			return 0, nil, fail(http.StatusConflict, protocol.CodeAuthUsernameTaken, "工号 "+rec.username+" 已经有账号", nil)
		}
	}
	if s.depts[rec.deptID] == nil {
		return 0, nil, conflictMsg("申请的部门已不存在，请退回申请")
	}
	now := s.now().UTC().Truncate(time.Millisecond)
	password := s.authPasswordOf(rec.username) // 申请时设置的密码；示例申请都是示例密码
	if password == "" {
		password = samplePassword
	}
	u := &user{id: s.newID(), username: rec.username, name: rec.name, password: password, roles: []protocol.AuthRole{},
		depts: []protocol.OrgMembership{{DeptID: rec.deptID, Title: rec.title, Primary: true,
			Sort: s.adminLastSort(rec.deptID, 0)}}, phone: rec.phone, createdAt: now}
	s.users[u.id], s.byName[u.username] = u, u
	s.adminDB().meta[u.id] = &adminUserMeta{source: protocol.AdminSourceRegister}
	delete(s.regs, rec.username)
	s.authNoteReview(rec.username, r.u)
	rec.status, rec.reviewerID, rec.reviewedAt, rec.userID = protocol.AuthRegStatusApproved, r.u.id, &now, u.id
	s.adminApplyFieldScopes(u)
	s.adminSyncGroups(u)
	s.orgPushChanged()
	s.adminLog(r, "admin.registration.approve", fmt.Sprintf("registration:%d", rec.id), adminRegLabel(rec),
		"通过 "+adminRegLabel(rec)+" 的注册申请",
		map[string]any{"username": rec.username, "name": rec.name, "dept_id": rec.deptID, "user_id": u.id})
	return http.StatusOK, s.adminRegView(rec), nil
}

func (s *Server) adminRejectReg(r *adminReq) (int, any, *apiError) {
	var req protocol.AdminRegistrationRejectRequest
	if e := adminBody(r.c, &req); e != nil {
		return 0, nil, e
	}
	if req.Version <= 0 {
		return 0, nil, badField("version", "required")
	}
	rec, e := s.adminFindReg(r)
	if e != nil {
		return 0, nil, e
	}
	reason := strings.TrimSpace(req.Reason)
	if utf8.RuneCountInString(reason) > adminRejectMax {
		return 0, nil, badField("reason", "too_long")
	}
	if e := adminRegReviewable(rec, req.Version); e != nil {
		return 0, nil, e
	}
	now := s.now().UTC().Truncate(time.Millisecond)
	s.regs[rec.username] = registration{status: protocol.AuthRegStatusRejected, reason: reason}
	s.authNoteReview(rec.username, r.u)
	rec.status, rec.reviewerID, rec.reviewedAt, rec.rejectReason = protocol.AuthRegStatusRejected, r.u.id, &now, reason
	s.adminLog(r, "admin.registration.reject", fmt.Sprintf("registration:%d", rec.id), adminRegLabel(rec),
		"退回 "+adminRegLabel(rec)+" 的注册申请",
		map[string]any{"username": rec.username, "name": rec.name, "dept_id": rec.deptID, "reason": reason})
	return http.StatusOK, s.adminRegView(rec), nil
}
