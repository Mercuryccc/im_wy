package admin

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 修改人员（docs/api/http/admin.md「PATCH /api/v1/admin/users/{user_id}」）。

func (h *Handler) updateUser(c *gin.Context, a *Actor) (int, any, error) {
	var req protocol.AdminUserUpdateRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	u, err := h.svc.UpdateUser(c.Request.Context(), a, pathID(c, "user_id"), req)
	return http.StatusOK, u, err
}

// UpdateUser 修改资料和所属部门，只改出现的字段。
func (s *Service) UpdateUser(ctx context.Context, a *Actor, userID int64, req protocol.AdminUserUpdateRequest) (*protocol.AdminUser, error) {
	err := s.change(ctx, a, anyAdmin, func(x *change) error {
		p, err := find(ctx, x.q, x.a, userID)
		if err != nil {
			return err
		}
		next, given, err := x.apply(p, req)
		if err != nil {
			return err
		}
		if err := x.mayUpdate(p, next, given); err != nil {
			return err
		}
		return x.saveUser(ctx, p, next, "修改 "+next.label()+" 的资料")
	})
	if err != nil {
		return nil, err
	}
	return s.reread(ctx, userID)
}

// apply 检查请求里出现的字段，返回改后的资料和出现了哪些字段。
func (x *change) apply(p *person, req protocol.AdminUserUpdateRequest) (next *person, given []string, err error) {
	n := *p
	fields := map[string]string{}
	if req.DisplayName != nil {
		given, n.DisplayName = append(given, "display_name"), strings.TrimSpace(*req.DisplayName)
		checkText(fields, "display_name", n.DisplayName)
	}
	if req.EmployeeNo != nil {
		given, n.EmployeeNo = append(given, "employee_no"), strings.TrimSpace(*req.EmployeeNo)
		if !p.builtin() || n.EmployeeNo != p.EmployeeNo {
			checkEmployeeNo(fields, n.EmployeeNo)
			n.Username = n.EmployeeNo
		}
	}
	if req.Phone != nil {
		given, n.Phone = append(given, "phone"), *req.Phone
		checkPhone(fields, n.Phone)
	}
	if req.Email != nil {
		given, n.Email = append(given, "email"), nullString(normEmail(*req.Email))
		checkEmail(fields, n.Email.String)
	}
	if req.JoinedOn != nil {
		given, n.JoinedOn = append(given, "joined_on"), nullDate(*req.JoinedOn)
		checkDate(fields, "joined_on", *req.JoinedOn)
	}
	if req.Office != nil {
		given, n.Office = append(given, "office"), strings.TrimSpace(*req.Office)
		checkOffice(fields, n.Office)
	}
	if req.Depts != nil {
		given = append(given, "depts")
		var why string
		if n.depts, why = checkDepts(x.a.snap, *req.Depts, p.ID); why != "" && (!p.builtin() || len(*req.Depts) > 0) {
			fields["depts"] = why
		}
	}
	if len(fields) > 0 {
		return nil, nil, invalidFields(fields)
	}
	return &n, given, nil
}

// mayUpdate 按「角色与管理范围」检查 a 能不能改这些字段。
func (x *change) mayUpdate(p, next *person, given []string) error {
	if !x.a.sysadmin {
		var denied []string
		for _, f := range given {
			switch {
			case p.sysadmin(), f == "employee_no",
				f == "depts" && !x.a.mayMove(p.depts, next.depts),
				f != "depts" && !x.a.inScope(p.primary()):
				denied = append(denied, f)
			}
		}
		if len(denied) > 0 {
			return forbidden("部门管理员不能修改这些字段", denied...)
		}
	}
	if p.builtin() && (next.EmployeeNo != p.EmployeeNo || !slices.Equal(next.depts, p.depts)) {
		return fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount, "系统内置管理员的工号和部门不能修改", nil)
	}
	return nil
}

// mayMove 判断部门管理员能不能把所属部门从 before 改成 after：管理范围外的条目必须原样保留；增删范围内的部门
// 或换主部门时，原来和改后的主部门都要在范围内（不能把人调出管理范围）；只改范围内的职务和排序时不看主部门。
func (a *Actor) mayMove(before, after []protocol.OrgMembership) bool {
	split := func(list []protocol.OrgMembership) (in []int64, out []protocol.OrgMembership) {
		for _, m := range list {
			if a.inScope(m.DeptID) {
				in = append(in, m.DeptID)
			} else {
				out = append(out, m)
			}
		}
		slices.Sort(in)
		slices.SortFunc(out, func(x, y protocol.OrgMembership) int { return cmp.Compare(x.DeptID, y.DeptID) })
		return in, out
	}
	inBefore, outBefore := split(before)
	inAfter, outAfter := split(after)
	if !slices.Equal(outBefore, outAfter) || len(before) == 0 || len(after) == 0 {
		return false
	}
	if from, to := before[0].DeptID, after[0].DeptID; !slices.Equal(inBefore, inAfter) || from != to {
		return a.inScope(from) && a.inScope(to)
	}
	return true
}

// saveUser 检查重复并写入 p → next 的变化，记一条说明为 summary 的日志。
func (x *change) saveUser(ctx context.Context, p, next *person, summary string) error {
	all, err := people(ctx, x.q, x.a.snap, 0)
	if err != nil {
		return err
	}
	changes := map[string]any{}
	set := func(field string, before, after any, changed bool) {
		if changed {
			changes[field] = []any{before, after}
		}
	}
	set("display_name", p.DisplayName, next.DisplayName, p.DisplayName != next.DisplayName)
	set("employee_no", p.EmployeeNo, next.EmployeeNo, p.EmployeeNo != next.EmployeeNo)
	set("phone", p.Phone, next.Phone, p.Phone != next.Phone)
	set("email", p.Email.String, next.Email.String, p.Email != next.Email)
	set("joined_on", p.joinedOn(), next.joinedOn(), p.joinedOn() != next.joinedOn())
	set("office", p.Office, next.Office, p.Office != next.Office)
	moved := !slices.Equal(p.depts, next.depts)
	set("depts", p.depts, next.depts, moved)
	if p.Username != next.Username {
		if err := x.checkUsername(ctx, all, next.Username, p.ID); err != nil {
			return err
		}
		if err := x.q.DeleteRejectedRegistration(ctx, next.Username); err != nil {
			return err
		}
	}
	if err := x.checkUnique(all, next.Phone, next.Email.String, p.ID); err != nil {
		return err
	}
	detail := map[string]any{"changes": changes}
	if len(changes) > 0 {
		seq, err := x.next(ctx)
		if err != nil {
			return err
		}
		pinyin, _ := org.Pinyin(next.DisplayName)
		if err := x.q.UpdateAdminUser(ctx, db.UpdateAdminUserParams{Username: next.Username, EmployeeNo: next.EmployeeNo,
			DisplayName: next.DisplayName, Pinyin: pinyin, Phone: next.Phone, Email: next.Email, JoinedOn: next.JoinedOn,
			Office: next.Office, OrgSeq: seq, UpdatedAt: x.now, ID: p.ID}); err != nil {
			return duplicate(err)
		}
	}
	if moved {
		if err := x.setDepts(ctx, p.ID, p.depts, next.depts); err != nil {
			return err
		}
		revoked, err := x.dropDeptRoles(ctx, p, next.depts)
		if err != nil {
			return err
		}
		if len(revoked) > 0 {
			detail["revoked_roles"] = revoked
		}
	}
	x.log(entry{action: "admin.user.update", target: p.target(), label: next.label(), summary: summary, detail: detail})
	return nil
}

// dropDeptRoles 撤销此人在不再是直属成员的部门的部门管理员角色，返回撤销的角色。
func (x *change) dropDeptRoles(ctx context.Context, p *person, depts []protocol.OrgMembership) ([]protocol.AuthRole, error) {
	var revoked []protocol.AuthRole
	for _, r := range p.roles {
		if r.Dept == nil || slices.ContainsFunc(depts, func(m protocol.OrgMembership) bool { return m.DeptID == r.Dept.ID }) {
			continue
		}
		if err := x.dropRole(ctx, p.ID, r); err != nil {
			return nil, err
		}
		revoked = append(revoked, r)
	}
	return revoked, nil
}
