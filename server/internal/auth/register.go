package auth

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"im/server/internal/protocol"
)

// 自助注册（docs/api/http/auth.md「GET /api/v1/auth/register/departments」至「PUT /api/v1/auth/register」）。
// 申请放在 registrations 表，审核通过才建账号；审核由「管理后台与审计 · 管理后台接口」做。

const (
	regNameMaxLen     = 32
	regTitleMaxLen    = 32
	regNoteMaxLen     = 200
	usernameMaxLen    = 32
	regStatusApproved = protocol.AuthRegStatusApproved
)

var (
	phonePattern    = regexp.MustCompile(`^[0-9]{11}$`)
	usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// CheckUsername 检查工号的格式（1–32 个字符，只含字母、数字、- 和 _），注册和后台共用；合格时返回空串，否则返回原因。
func CheckUsername(v string) string {
	switch {
	case strings.TrimSpace(v) == "":
		return "required"
	case utf8.RuneCountInString(v) > usernameMaxLen:
		return "too_long"
	case !usernamePattern.MatchString(v):
		return "invalid"
	}
	return ""
}

// checkGivenUsername 检查登录、查申请时填的工号：不查字符，写错了按工号或密码不对处理；过长的直接拒绝，不进操作日志。
func checkGivenUsername(v string) string {
	switch {
	case v == "":
		return "required"
	case utf8.RuneCountInString(v) > usernameMaxLen:
		return "too_long"
	}
	return ""
}

// RegisterDepts 是 GET /api/v1/auth/register/departments。
func (s *Service) RegisterDepts(ctx context.Context) (*protocol.AuthRegisterDeptListResponse, error) {
	items, err := s.depts.ForRegistration(ctx)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []protocol.AuthRegisterDept{}
	}
	return &protocol.AuthRegisterDeptListResponse{Items: items}, nil
}

// checkApplication 校验申请内容；needPassword 为 false 时密码可不填（修改申请时沿用原密码）。
func (s *Service) checkApplication(ctx context.Context, r protocol.AuthRegisterRequest, needPassword bool) (*Error, error) {
	fields := map[string]string{}
	switch {
	case strings.TrimSpace(r.Name) == "":
		fields["name"] = "required"
	case utf8.RuneCountInString(r.Name) > regNameMaxLen:
		fields["name"] = "too_long"
	}
	if r.DeptID == 0 {
		fields["dept_id"] = "required"
	} else {
		depts, err := s.depts.ForRegistration(ctx)
		if err != nil {
			return nil, err
		}
		ok := false
		for _, d := range depts {
			ok = ok || d.ID == r.DeptID
		}
		if !ok {
			fields["dept_id"] = "not_found" // 部门不存在，或不在注册页的部门列表里（设了隔离）
		}
	}
	if utf8.RuneCountInString(r.Title) > regTitleMaxLen {
		fields["title"] = "too_long"
	}
	if reason := CheckUsername(r.Username); reason != "" {
		fields["username"] = reason
	}
	switch {
	case r.Phone == "":
		fields["phone"] = "required"
	case !phonePattern.MatchString(r.Phone):
		fields["phone"] = "invalid"
	}
	if needPassword && r.Password == "" {
		fields["password"] = "required"
	}
	if utf8.RuneCountInString(r.Note) > regNoteMaxLen {
		fields["note"] = "too_long"
	}
	if r.Platform != "" && deviceClass(r.Platform) == "" {
		fields["platform"] = "invalid"
	}
	if len(fields) > 0 {
		return invalidRequest(fields), nil
	}
	return nil, nil
}

func errUsernameTaken() *Error {
	return newError(http.StatusConflict, protocol.CodeAuthUsernameTaken, "该工号已有账号或注册申请；已申请的请查询进度或修改申请", nil)
}

// usernameTaken 判断工号是否已有账号或其他申请（不区分大小写，免得出现只差大小写的两个工号）；selfID 是正在修改的申请，不算。
func (s *Service) usernameTaken(ctx context.Context, username string, selfID int64) (bool, error) {
	if _, err := s.store.UserByUsername(ctx, username); err == nil {
		return true, nil
	} else if !errors.Is(err, ErrNotFound) {
		return false, err
	}
	r, err := s.store.RegistrationByUsername(ctx, username)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return r.ID != selfID, nil
}

// Register 是 POST /api/v1/auth/register：校验顺序是字段 → 工号是否已占用 → 密码规则。
func (s *Service) Register(ctx context.Context, req protocol.AuthRegisterRequest, ip string) (*protocol.AuthRegistration, error) {
	if e, err := s.checkApplication(ctx, req, true); e != nil || err != nil {
		return nil, errOr(e, err)
	}
	taken, err := s.usernameTaken(ctx, req.Username, 0)
	if err != nil {
		return nil, err
	}
	if taken {
		return nil, errUsernameTaken()
	}
	st, err := s.loginSettings(ctx)
	if err != nil {
		return nil, err
	}
	if failed := failedRules(st.Password, req.Username, req.Password); len(failed) > 0 {
		return nil, weakPassword(st.Password, failed, "密码不符合密码要求")
	}
	hash, err := s.hasher.Hash(req.Password)
	if err != nil {
		return nil, err
	}
	r := Registration{Username: req.Username, Name: req.Name, Phone: req.Phone, DeptID: req.DeptID, Title: req.Title,
		Note: req.Note, PasswordHash: hash, Status: protocol.AuthRegStatusPending, Platform: req.Platform, IP: ip,
		SubmittedAt: s.now()}
	if err := s.store.CreateRegistration(ctx, r); errors.Is(err, ErrDuplicate) {
		return nil, errUsernameTaken()
	} else if err != nil {
		return nil, err
	}
	s.recordUnknown(ctx, "auth.register_submitted", req.Username, ip, "提交注册申请："+req.Name,
		map[string]any{"username": req.Username, "name": req.Name, "dept_id": req.DeptID})
	return s.registrationView(ctx, r, protocol.AuthRegStatusPending)
}

// checkApplicant 用工号和申请时设置的密码找到申请；密码错误计入登录的失败次数，没有申请时与密码错误的结果相同。
// 账号已开通的申请按已通过处理，用账号现在的密码校验。
func (s *Service) checkApplicant(ctx context.Context, username, password, ip string) (Registration, *Error, error) {
	fields := map[string]string{}
	if reason := checkGivenUsername(username); reason != "" {
		fields["username"] = reason
	}
	if password == "" {
		fields["password"] = "required"
	}
	if len(fields) > 0 {
		return Registration{}, invalidRequest(fields), nil
	}
	st, err := s.loginSettings(ctx)
	if err != nil {
		return Registration{}, nil, err
	}
	reg, err := s.store.RegistrationByUsername(ctx, username)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Registration{}, nil, err
	}
	found := err == nil && reg.Username == username
	u, err := s.store.UserByUsername(ctx, username)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Registration{}, nil, err
	}
	hasUser := err == nil && u.Username == username

	if !hasUser {
		want := ""
		if found {
			want = reg.PasswordHash
		}
		e, err := s.checkOtherPassword(ctx, username, want, password, wrongLogin, st.Password, ip)
		return reg, e, err
	}
	// 工号已有账号：失败计数记在账号上。没有申请（管理员建的账号）时总按密码错误处理。
	var e *Error
	err = s.store.InTx(ctx, func(tx Store) error {
		lu, err := tx.LockUser(ctx, u.ID)
		if err != nil {
			return err
		}
		want := ""
		switch {
		case found && reg.Status == regStatusApproved:
			want = lu.PasswordHash
		case found:
			want = reg.PasswordHash
		}
		e, err = s.checkUserPassword(ctx, tx, lu, want, password, wrongLogin, st.Password, ip)
		return err
	})
	if err == nil {
		s.recordLocked(ctx, u, e, ip)
	}
	return reg, e, err
}

// RegisterStatus 是 POST /api/v1/auth/register/status。
func (s *Service) RegisterStatus(ctx context.Context, req protocol.AuthRegisterStatusRequest, ip string) (*protocol.AuthRegistration, error) {
	reg, e, err := s.checkApplicant(ctx, req.Username, req.Password, ip)
	if e != nil || err != nil {
		return nil, errOr(e, err)
	}
	return s.registrationView(ctx, reg, reg.Status)
}

// RegisterUpdate 是 PUT /api/v1/auth/register：审核中的可以改，提交时间不变；被退回的改后回到审核中，
// 提交时间更新，审核记录和退回原因清空。可以改工号；不填新密码时沿用原密码，并按改后的工号重新校验密码规则。
func (s *Service) RegisterUpdate(ctx context.Context, req protocol.AuthRegisterUpdateRequest, ip string) (*protocol.AuthRegistration, error) {
	reg, e, err := s.checkApplicant(ctx, req.Username, req.Password, ip)
	if e != nil || err != nil {
		return nil, errOr(e, err)
	}
	approved := newError(http.StatusConflict, protocol.CodeAuthAlreadyApproved, "申请已通过，请直接登录", nil)
	if reg.Status == regStatusApproved {
		return nil, approved
	}
	app := req.Application
	if e, err := s.checkApplication(ctx, app, false); e != nil || err != nil {
		return nil, errOr(e, err)
	}
	if app.Username != reg.Username {
		taken, err := s.usernameTaken(ctx, app.Username, reg.ID)
		if err != nil {
			return nil, err
		}
		if taken {
			return nil, errUsernameTaken()
		}
	}
	st, err := s.loginSettings(ctx)
	if err != nil {
		return nil, err
	}
	password := app.Password
	if password == "" {
		password = req.Password // 沿用原密码：上面已用它校验通过
	}
	if failed := failedRules(st.Password, app.Username, password); len(failed) > 0 {
		return nil, weakPassword(st.Password, failed, "密码不符合密码要求")
	}
	if app.Password != "" {
		if reg.PasswordHash, err = s.hasher.Hash(app.Password); err != nil {
			return nil, err
		}
	}
	reg.Username, reg.Name, reg.Phone, reg.DeptID = app.Username, app.Name, app.Phone, app.DeptID
	reg.Title, reg.Note, reg.Platform, reg.IP = app.Title, app.Note, app.Platform, ip
	if reg.Status == protocol.AuthRegStatusRejected {
		reg.SubmittedAt = s.now()
		reg.ReviewerID, reg.ReviewerRole, reg.ReviewedAt, reg.RejectReason = 0, "", nil, ""
	}
	reg.Status = protocol.AuthRegStatusPending
	err = s.store.InTx(ctx, func(tx Store) error {
		status, err := tx.LockRegistration(ctx, reg.ID)
		switch {
		case err != nil:
			return err
		case status == regStatusApproved: // 管理员刚通过
			return approved
		}
		return tx.UpdateRegistration(ctx, reg)
	})
	if errors.Is(err, ErrDuplicate) {
		return nil, errUsernameTaken()
	} else if err != nil {
		return nil, err
	}
	s.audit.Record(ctx, AuditEntry{Action: "auth.register_updated", Target: "registration:" + strconv.FormatInt(reg.ID, 10), TargetLabel: reg.Username, IP: ip,
		Summary: "工号 " + reg.Username + " 修改注册申请：" + reg.Name,
		Detail:  map[string]any{"username": reg.Username, "name": reg.Name, "dept_id": reg.DeptID, "old_username": req.Username}})
	return s.registrationView(ctx, reg, reg.Status)
}

// registrationView 是申请进度对象。
func (s *Service) registrationView(ctx context.Context, r Registration, status string) (*protocol.AuthRegistration, error) {
	names, err := s.depts.Names(ctx, []int64{r.DeptID})
	if err != nil {
		return nil, err
	}
	v := &protocol.AuthRegistration{Status: status, Username: r.Username, Name: r.Name, DeptID: r.DeptID,
		DeptName: names[r.DeptID], Title: r.Title, Phone: r.Phone, Note: r.Note, SubmittedAt: r.SubmittedAt}
	if status != protocol.AuthRegStatusPending && r.ReviewedAt != nil {
		v.ReviewedAt = r.ReviewedAt
		if r.ReviewerID != 0 {
			u, err := s.store.UserByID(ctx, r.ReviewerID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			v.Reviewer = &protocol.AuthReviewer{Name: u.DisplayName, Role: r.ReviewerRole}
		}
	}
	if status == protocol.AuthRegStatusRejected && r.RejectReason != "" {
		reason := r.RejectReason
		v.RejectReason = &reason
	}
	return v, nil
}

// errOr 返回业务错误 e，没有时返回内部错误 err。
func errOr(e *Error, err error) error {
	if e != nil {
		return e
	}
	return err
}
