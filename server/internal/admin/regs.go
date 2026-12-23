package admin

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 注册审核（docs/api/http/admin.md「注册审核」）。系统管理员审核全部申请，部门管理员审核申请部门在管理范围内的。

const (
	regDaysDefault = 30
	regDaysMax     = 36500 // 再大没有意义，防止日期溢出
	rejectMax      = 200
)

type registration db.ListRegistrationsRow

func (r *registration) pending() bool  { return r.Status == protocol.AuthRegStatusPending }
func (r *registration) label() string  { return userLabel(r.DisplayName, r.Username) }
func (r *registration) target() string { return "registration:" + strconv.FormatInt(r.ID, 10) }

func (r *registration) view(snap *org.Snapshot) protocol.AdminRegistration {
	v := protocol.AdminRegistration{ID: r.ID, Version: int(r.Version), Status: r.Status, Name: r.DisplayName, Username: r.Username, Dept: protocol.DeptRef{ID: r.DeptID},
		Title: r.Title, Phone: r.Phone, Note: r.Note, Platform: r.Platform, IP: r.Ip, SubmittedAt: r.SubmittedAt,
		ReviewedAt: timePtr(r.ReviewedAt), RejectReason: r.RejectReason.String, UserID: r.UserID.Int64}
	if d, ok := snap.Dept(r.DeptID); ok {
		v.Dept.Name = d.Name
	}
	if u, ok := snap.User(r.ReviewerID.Int64); ok {
		v.Reviewer = &protocol.UserRef{ID: u.ID, DisplayName: u.DisplayName}
	}
	return v
}

// findReg 读出 a 能审核的申请；申请的部门不在管理范围内时是 not_found。
func findReg(ctx context.Context, q *db.Queries, a *Actor, id int64) (*registration, error) {
	if id > 0 {
		rows, err := q.ListRegistrations(ctx, db.ListRegistrationsParams{ID: id})
		if err != nil {
			return nil, err
		}
		if len(rows) == 1 && a.inScope(rows[0].DeptID) {
			r := registration(rows[0])
			return &r, nil
		}
	}
	return nil, notFound("注册申请不存在")
}

func (h *Handler) listRegs(c *gin.Context, a *Actor) (int, any, error) {
	ctx, s := c.Request.Context(), h.svc
	var q protocol.AdminRegistrationListRequest
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	fields := map[string]string{}
	if q.Status != "" && !slices.Contains([]string{protocol.AuthRegStatusPending, protocol.AuthRegStatusApproved, protocol.AuthRegStatusRejected}, q.Status) {
		fields["status"] = "invalid"
	}
	if q.Days < 0 {
		fields["days"] = "out_of_range"
	}
	if len(fields) > 0 {
		return 0, nil, invalidFields(fields)
	}
	since := s.now().AddDate(0, 0, -min(cmp.Or(q.Days, regDaysDefault), regDaysMax))
	rows, err := s.q.ListRegistrations(ctx, db.ListRegistrationsParams{Since: nullTime(since)})
	if err != nil {
		return 0, nil, err
	}
	resp := protocol.AdminRegistrationListResponse{Items: []protocol.AdminRegistration{}}
	var list []*registration
	for i := range rows {
		r := (*registration)(&rows[i])
		if !a.inScope(r.DeptID) {
			continue
		}
		if r.pending() {
			resp.PendingCount++
		}
		if q.Status == "" || r.Status == q.Status {
			list = append(list, r)
		}
	}
	// 待审核的在前，按提交时间从早到晚；已处理的在后，按处理时间从新到旧
	slices.SortFunc(list, func(x, y *registration) int {
		switch {
		case x.pending() != y.pending():
			if x.pending() {
				return -1
			}
			return 1
		case x.pending():
			return cmp.Or(x.SubmittedAt.Compare(y.SubmittedAt), cmp.Compare(x.ID, y.ID))
		}
		return cmp.Or(y.ReviewedAt.Time.Compare(x.ReviewedAt.Time), cmp.Compare(y.ID, x.ID))
	})
	start, end, err := paging(q.Page, q.PageSize, len(list))
	if err != nil {
		return 0, nil, err
	}
	resp.Total = len(list)
	for _, r := range list[start:end] {
		resp.Items = append(resp.Items, r.view(a.snap))
	}
	if q.Page <= 1 { // 翻页不重复写
		s.record(ctx, a, entry{action: "admin.registration.query", summary: fmt.Sprintf("查看注册申请，共 %d 条", len(list)),
			detail: map[string]any{"status": q.Status, "total": len(list)}})
	}
	return http.StatusOK, resp, nil
}

// review 在事务里锁住待审核的申请，由 fn 处理后记下审核结果，返回处理后的申请。version 是管理员看到的版本，
// 申请人后来又改过时不处理。
func (s *Service) review(ctx context.Context, a *Actor, id int64, version int, fn func(x *change, r *registration) (db.ReviewRegistrationParams, error)) (*protocol.AdminRegistration, error) {
	if version <= 0 {
		return nil, invalid("version", "required")
	}
	err := s.change(ctx, a, anyAdmin, func(x *change) error {
		if _, err := findReg(ctx, x.q, x.a, id); err != nil {
			return err
		}
		if _, err := x.q.LockRegistration(ctx, id); err != nil {
			return err
		}
		r, err := findReg(ctx, x.q, x.a, id) // 锁住以后再读：申请人可能刚改过
		if err != nil {
			return err
		}
		if !r.pending() {
			return fail(http.StatusConflict, protocol.CodeAdminRegistrationReviewed, "这条申请已被处理过，请刷新", nil)
		}
		if int(r.Version) != version {
			return fail(http.StatusConflict, protocol.CodeAdminRegistrationReviewed, "申请人刚修改过这条申请，请刷新后再审核", nil)
		}
		p, err := fn(x, r)
		if err != nil {
			return err
		}
		p.ID, p.ReviewerID, p.ReviewerRole, p.ReviewedAt = r.ID, nullID(x.a.UserID), nullString(x.a.role()), nullTime(x.now)
		return x.q.ReviewRegistration(ctx, p)
	})
	if err != nil {
		return nil, err
	}
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListRegistrations(ctx, db.ListRegistrationsParams{ID: id})
	if err != nil || len(rows) == 0 {
		return nil, cmp.Or(err, sql.ErrNoRows)
	}
	v := (*registration)(&rows[0]).view(snap)
	return &v, nil
}

func (h *Handler) approveReg(c *gin.Context, a *Actor) (int, any, error) {
	var req protocol.AdminRegistrationApproveRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	ctx := c.Request.Context()
	v, err := h.svc.review(ctx, a, pathID(c, "reg_id"), req.Version, func(x *change, r *registration) (p db.ReviewRegistrationParams, err error) {
		if !x.a.snap.Live(r.DeptID) {
			return p, conflict("申请的部门已不存在，请退回申请")
		}
		if auth.CheckUsername(r.Username) != "" { // 限制工号格式以前提交的申请
			return p, conflict("工号只能含字母、数字、- 和 _，最多 32 个字符，请退回申请")
		}
		all, err := people(ctx, x.q, x.a.snap, 0)
		if err != nil {
			return p, err
		}
		for _, o := range all {
			if strings.EqualFold(o.Username, r.Username) {
				return p, fail(http.StatusConflict, protocol.CodeAuthUsernameTaken, "工号 "+r.Username+" 已经有账号", nil)
			}
		}
		if err := x.checkUnique(all, r.Phone, "", 0); err != nil {
			return p, err
		}
		id, err := x.insertUser(ctx, newUser{name: r.DisplayName, no: r.Username, phone: r.Phone, source: protocol.AdminSourceRegister,
			passwordHash: r.PasswordHash, depts: []protocol.OrgMembership{{DeptID: r.DeptID, Title: r.Title, Primary: true, Sort: x.a.snap.LastSort(r.DeptID, 0)}}})
		if err != nil {
			return p, err
		}
		x.log(entry{action: "admin.registration.approve", target: r.target(), label: r.label(), summary: "通过 " + r.label() + " 的注册申请",
			detail: map[string]any{"username": r.Username, "name": r.DisplayName, "dept_id": r.DeptID, "user_id": id}})
		return db.ReviewRegistrationParams{Status: protocol.AuthRegStatusApproved, UserID: nullID(id)}, nil
	})
	return http.StatusOK, v, err
}

func (h *Handler) rejectReg(c *gin.Context, a *Actor) (int, any, error) {
	var req protocol.AdminRegistrationRejectRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	reason := strings.TrimSpace(req.Reason)
	if utf8.RuneCountInString(reason) > rejectMax {
		return 0, nil, invalid("reason", "too_long")
	}
	v, err := h.svc.review(c.Request.Context(), a, pathID(c, "reg_id"), req.Version, func(x *change, r *registration) (db.ReviewRegistrationParams, error) {
		x.log(entry{action: "admin.registration.reject", target: r.target(), label: r.label(), summary: "退回 " + r.label() + " 的注册申请",
			detail: map[string]any{"username": r.Username, "name": r.DisplayName, "dept_id": r.DeptID, "reason": reason}})
		return db.ReviewRegistrationParams{Status: protocol.AuthRegStatusRejected, RejectReason: nullString(reason)}, nil
	})
	return http.StatusOK, v, err
}
