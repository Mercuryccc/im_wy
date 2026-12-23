package admin

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 人员的列表、详情和筛选（docs/api/http/admin.md「人员」）。

const (
	pageSizeDefault = 20
	pageSizeMax     = 100
)

// person 是一个人的后台资料：用户行、组织快照里的所属部门和管理角色。
type person struct {
	db.ListAdminUsersRow
	depts []protocol.OrgMembership // 主部门在最前
	roles []protocol.AuthRole
}

// people 读出后台的人员资料，按工号排列；userID 不为 0 时只读这一个人。snap 是所属部门和部门名称的来源。
func people(ctx context.Context, q *db.Queries, snap *org.Snapshot, userID int64) ([]*person, error) {
	rows, err := q.ListAdminUsers(ctx, db.ListAdminUsersParams{UserID: userID})
	if err != nil {
		return nil, err
	}
	all, err := q.ListAllRoles(ctx)
	if err != nil {
		return nil, err
	}
	roles := map[int64][]protocol.AuthRole{}
	for _, r := range all {
		role := protocol.AuthRole{Role: r.Role}
		if r.DeptID != 0 {
			d, ok := snap.Dept(r.DeptID)
			if !ok {
				continue
			}
			role.Dept = &protocol.DeptRef{ID: d.ID, Name: d.Name}
		}
		roles[r.UserID] = append(roles[r.UserID], role)
	}
	out := make([]*person, 0, len(rows))
	for _, r := range rows {
		p := &person{ListAdminUsersRow: r, depts: []protocol.OrgMembership{}, roles: append([]protocol.AuthRole{}, roles[r.ID]...)}
		if u, ok := snap.User(r.ID); ok {
			for _, m := range u.Depts {
				if snap.Live(m.DeptID) {
					p.depts = append(p.depts, protocol.OrgMembership{DeptID: m.DeptID, Title: m.Title, Primary: m.Primary, Sort: m.Sort})
				}
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func (p *person) builtin() bool  { return p.Source == protocol.AdminSourceBuiltin }
func (p *person) disabled() bool { return p.Status != "active" }
func (p *person) locked(now time.Time) bool {
	return p.LockedUntil.Valid && now.Before(p.LockedUntil.Time)
}
func (p *person) sysadmin() bool { return hasRole(p.roles, protocol.AuthRoleSysadmin) }

// label 是操作日志里的中文说明。
func (p *person) label() string  { return userLabel(p.DisplayName, p.Username) }
func (p *person) target() string { return userTarget(p.ID) }

func (p *person) ref() protocol.UserRef {
	return protocol.UserRef{ID: p.ID, DisplayName: p.DisplayName}
}

func userTarget(id int64) string { return "user:" + strconv.FormatInt(id, 10) }

func userLabel(name, username string) string { return name + "（" + username + "）" }

func hasRole(roles []protocol.AuthRole, role string) bool {
	return slices.ContainsFunc(roles, func(r protocol.AuthRole) bool { return r.Role == role })
}

// primary 是主部门；没有所属部门（系统内置管理员）时为 0。
func (p *person) primary() int64 {
	if len(p.depts) == 0 {
		return 0
	}
	return p.depts[0].DeptID
}

// state 按“已禁用 > 锁定中 > 待激活 > 正常”的优先级。
func (p *person) state(now time.Time) string {
	switch {
	case p.disabled():
		return protocol.AdminUserStateDisabled
	case p.locked(now):
		return protocol.AdminUserStateLocked
	case !p.LastLoginAt.Valid:
		return protocol.AdminUserStateNotActivated
	}
	return protocol.AdminUserStateActive
}

func (p *person) joinedOn() string {
	if !p.JoinedOn.Valid {
		return ""
	}
	return p.JoinedOn.Time.Format(time.DateOnly)
}

func (p *person) view(now time.Time) protocol.AdminUser {
	v := protocol.AdminUser{ID: p.ID, DisplayName: p.DisplayName, Username: p.Username, EmployeeNo: p.EmployeeNo, Phone: p.Phone,
		Email: p.Email.String, JoinedOn: p.joinedOn(), Depts: p.depts, Roles: p.roles, State: p.state(now), Source: p.Source,
		Builtin: p.builtin(), LastLoginAt: timePtr(p.LastLoginAt), CreatedAt: p.CreatedAt}
	switch v.State {
	case protocol.AdminUserStateDisabled:
		v.DisabledReason, v.DisabledAt = p.DisabledReason.String, timePtr(p.DisabledAt)
	case protocol.AdminUserStateLocked:
		v.LockedUntil = timePtr(p.LockedUntil)
	}
	return v
}

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// ---- 部门管理员的条件（docs/api/http/admin.md「角色与管理范围」）----

func (a *Actor) inScope(deptID int64) bool { return a.sysadmin || a.managed[deptID] }

// sees 是能不能查看此人：至少有一个所属部门在管理范围内，含已禁用的账号。
func (a *Actor) sees(p *person) bool {
	return a.sysadmin || slices.ContainsFunc(p.depts, func(m protocol.OrgMembership) bool { return a.managed[m.DeptID] })
}

// find 读出 a 看得到的人；不存在和不在管理范围内都是 not_found。
func find(ctx context.Context, q *db.Queries, a *Actor, userID int64) (*person, error) {
	if userID > 0 {
		ps, err := people(ctx, q, a.snap, userID)
		if err != nil {
			return nil, err
		}
		if len(ps) == 1 && a.sees(ps[0]) {
			return ps[0], nil
		}
	}
	return nil, notFound("人员不存在")
}

func notFound(msg string) *Error { return fail(http.StatusNotFound, protocol.CodeNotFound, msg, nil) }

// pathID 取路径里的数字 ID；格式不对时为 0，按找不到处理。
func pathID(c *gin.Context, name string) int64 {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// ---- 列表与筛选 ----

// userFilter 是人员列表和导出共用的筛选条件。
type userFilter struct {
	DeptID     int64  `json:"dept_id,omitempty"`
	DirectOnly bool   `json:"direct_only,omitempty"`
	State      string `json:"state,omitempty"`
	Source     string `json:"source,omitempty"`
	Role       string `json:"role,omitempty"`
	JoinedFrom string `json:"joined_from,omitempty"`
	JoinedTo   string `json:"joined_to,omitempty"`
	Q          string `json:"q,omitempty"`
}

func (f userFilter) check(snap *org.Snapshot) error {
	fields := map[string]string{}
	if f.DeptID != 0 && !snap.Live(f.DeptID) {
		fields["dept_id"] = "not_found"
	}
	for _, e := range []struct {
		key, v string
		ok     []string
	}{
		{"state", f.State, []string{protocol.AdminUserStateActive, protocol.AdminUserStateNotActivated,
			protocol.AdminUserStateLocked, protocol.AdminUserStateDisabled}},
		{"source", f.Source, []string{protocol.AdminSourceBuiltin, protocol.AdminSourceManual,
			protocol.AdminSourceImport, protocol.AdminSourceRegister}},
		{"role", f.Role, []string{protocol.AuthRoleSysadmin, protocol.AuthRoleDeptAdmin}},
	} {
		if e.v != "" && !slices.Contains(e.ok, e.v) {
			fields[e.key] = "invalid"
		}
	}
	checkDate(fields, "joined_from", f.JoinedFrom)
	checkDate(fields, "joined_to", f.JoinedTo)
	if len(fields) > 0 {
		return invalidFields(fields)
	}
	return nil
}

// asMap 按 JSON 的字段把 v 换成 map，给错误的 details 和操作日志用。
func asMap(v any) map[string]any {
	out := map[string]any{}
	raw, _ := json.Marshal(v)
	_ = json.Unmarshal(raw, &out)
	return out
}

// filter 按条件找人；部门管理员只找得到管理范围内的。按主部门里的排序、再按工号排列。
func (s *Service) filter(ctx context.Context, a *Actor, f userFilter) ([]*person, error) {
	if err := f.check(a.snap); err != nil {
		return nil, err
	}
	all, err := people(ctx, s.q, a.snap, 0)
	if err != nil {
		return nil, err
	}
	scope := map[int64]bool{f.DeptID: true}
	if f.DeptID != 0 && !f.DirectOnly {
		for _, d := range a.snap.Subtree(f.DeptID) {
			scope[d] = true
		}
	}
	q, now := strings.ToLower(strings.TrimSpace(f.Q)), s.now()
	has := func(v string) bool { return strings.Contains(strings.ToLower(v), q) }
	out := all[:0]
	for _, p := range all {
		joined := p.joinedOn()
		switch {
		case !a.sees(p),
			f.DeptID != 0 && !slices.ContainsFunc(p.depts, func(m protocol.OrgMembership) bool { return scope[m.DeptID] }),
			f.State != "" && p.state(now) != f.State,
			f.Source != "" && p.Source != f.Source,
			f.Role != "" && !hasRole(p.roles, f.Role),
			f.JoinedFrom != "" && (joined == "" || joined < f.JoinedFrom),
			f.JoinedTo != "" && (joined == "" || joined > f.JoinedTo),
			q != "" && !has(p.DisplayName) && !has(p.Username) && !has(p.Phone) && !has(p.Email.String):
			continue
		}
		out = append(out, p)
	}
	sortOf := func(p *person) int {
		if len(p.depts) == 0 {
			return 0
		}
		return p.depts[0].Sort
	}
	slices.SortStableFunc(out, func(x, y *person) int { return cmp.Compare(sortOf(x), sortOf(y)) })
	return out, nil
}

// paging 换算出 total 条里这一页的起止位置。
func paging(page, size, total int) (start, end int, err error) {
	fields := map[string]string{}
	if page < 0 {
		fields["page"] = "out_of_range"
	}
	if size < 0 || size > pageSizeMax {
		fields["page_size"] = "out_of_range"
	}
	if len(fields) > 0 {
		return 0, 0, invalidFields(fields)
	}
	page, size = max(page, 1), cmp.Or(size, pageSizeDefault)
	start = total
	if page-1 < total/size+1 {
		start = min((page-1)*size, total)
	}
	return start, min(start+size, total), nil
}

func (h *Handler) listUsers(c *gin.Context, a *Actor) (int, any, error) {
	var q protocol.AdminUserListRequest
	if err := bindQuery(c, &q); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.Users(c.Request.Context(), a, q)
	return http.StatusOK, resp, err
}

// Users 是人员列表。
func (s *Service) Users(ctx context.Context, a *Actor, q protocol.AdminUserListRequest) (*protocol.AdminUserListResponse, error) {
	f := userFilter{DeptID: q.DeptID, DirectOnly: q.DirectOnly, State: q.State, Source: q.Source, Role: q.Role,
		JoinedFrom: q.JoinedFrom, JoinedTo: q.JoinedTo, Q: q.Q}
	ps, err := s.filter(ctx, a, f)
	if err != nil {
		return nil, err
	}
	start, end, err := paging(q.Page, q.PageSize, len(ps))
	if err != nil {
		return nil, err
	}
	resp := &protocol.AdminUserListResponse{Items: make([]protocol.AdminUser, 0, end-start), Total: len(ps)}
	for _, p := range ps[start:end] {
		resp.Items = append(resp.Items, p.view(s.now()))
	}
	if q.Page <= 1 { // 翻页不重复写
		detail := asMap(f) // 筛选条件
		detail["total"] = len(ps)
		s.record(ctx, a, entry{action: "admin.user.query", summary: fmt.Sprintf("查询人员，共 %d 人", len(ps)), detail: detail})
	}
	return resp, nil
}

func (h *Handler) getUser(c *gin.Context, a *Actor) (int, any, error) {
	ctx := c.Request.Context()
	p, err := find(ctx, h.svc.q, a, pathID(c, "user_id"))
	if err != nil {
		return 0, nil, err
	}
	h.svc.record(ctx, a, entry{action: "admin.user.view", target: p.target(), label: p.label(), summary: "查看 " + p.label() + " 的资料"})
	return http.StatusOK, p.view(h.svc.now()), nil
}
