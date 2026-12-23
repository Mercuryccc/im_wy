package admin

import (
	"context"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 管理角色（docs/api/http/admin.md「管理角色」）。

func (h *Handler) listRoles(c *gin.Context, a *Actor) (int, any, error) {
	all, err := people(c.Request.Context(), h.svc.q, a.snap, 0)
	if err != nil {
		return 0, nil, err
	}
	resp := protocol.AdminRoleListResponse{Items: []protocol.AdminRoleHolder{}}
	for _, want := range []string{protocol.AuthRoleSysadmin, protocol.AuthRoleDeptAdmin} {
		for _, p := range all {
			for _, r := range p.roles {
				if r.Role == want {
					resp.Items = append(resp.Items, protocol.AdminRoleHolder{User: p.ref(), Username: p.Username, Role: r.Role, Dept: r.Dept})
				}
			}
		}
	}
	return http.StatusOK, resp, nil
}

// checkRoles 检查要给 p 设的角色并去掉重复的；不合格时返回原因。
func (x *change) checkRoles(p *person, list []protocol.AdminRoleGrant) (roles []protocol.AuthRole, why string) {
	roles = []protocol.AuthRole{}
	for _, g := range list {
		d, ok := x.a.snap.Dept(g.DeptID)
		switch {
		case g.Role == protocol.AuthRoleSysadmin:
			if !hasRole(roles, g.Role) {
				roles = append(roles, protocol.AuthRole{Role: g.Role})
			}
		case g.Role != protocol.AuthRoleDeptAdmin:
			return nil, "invalid_role"
		case g.DeptID <= 0:
			return nil, "dept_required"
		case !ok || !x.a.snap.Live(g.DeptID):
			return nil, "dept_not_found"
		case !p.memberOf(g.DeptID):
			return nil, "not_direct_member"
		case !adminOf(roles, g.DeptID):
			roles = append(roles, protocol.AuthRole{Role: g.Role, Dept: &protocol.DeptRef{ID: d.ID, Name: d.Name}})
		}
	}
	if len(roles) > 0 && p.disabled() {
		return nil, "account_disabled"
	}
	return roles, ""
}

// memberOf 报告此人是不是部门的直属成员。
func (p *person) memberOf(deptID int64) bool {
	return slices.ContainsFunc(p.depts, func(m protocol.OrgMembership) bool { return m.DeptID == deptID })
}

// adminOf 报告角色里有没有这个部门的部门管理员。
func adminOf(roles []protocol.AuthRole, deptID int64) bool {
	return slices.ContainsFunc(roles, func(r protocol.AuthRole) bool { return r.Dept != nil && r.Dept.ID == deptID })
}

func (h *Handler) setRoles(c *gin.Context, a *Actor) (int, any, error) {
	ctx, userID := c.Request.Context(), pathID(c, "user_id")
	var req protocol.AdminSetRolesRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	if req.Roles == nil {
		return 0, nil, invalid("roles", "required")
	}
	err := h.svc.change(ctx, a, sysOnly, func(x *change) error {
		p, err := find(ctx, x.q, x.a, userID)
		if err != nil {
			return err
		}
		roles, why := x.checkRoles(p, req.Roles)
		if why != "" {
			return invalid("roles", why)
		}
		if p.sysadmin() && !hasRole(roles, protocol.AuthRoleSysadmin) {
			last, err := x.lastSysadmin(ctx, p)
			switch {
			case err != nil:
				return err
			case p.builtin():
				return fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount, "系统内置管理员的系统管理员角色不能撤销", nil)
			case last:
				return errLastSysadmin()
			case p.ID == a.UserID:
				return fail(http.StatusConflict, protocol.CodeAdminSelfOperation, "不能撤销自己的系统管理员角色", nil)
			}
		}
		x.log(entry{action: "admin.role.update", target: p.target(), label: p.label(), summary: "设置 " + p.label() + " 的管理角色",
			detail: map[string]any{"before": p.roles, "after": roles}})
		return x.saveRoles(ctx, p, roles)
	})
	if err != nil {
		return 0, nil, err
	}
	u, err := h.svc.reread(ctx, userID)
	return http.StatusOK, u, err
}

// saveRoles 把 p 的管理角色换成 roles，没变的不动（保留任命时间）。
func (x *change) saveRoles(ctx context.Context, p *person, roles []protocol.AuthRole) error {
	same := func(a, b protocol.AuthRole) bool { return a.Role == b.Role && deptOf(a) == deptOf(b) }
	for _, r := range p.roles {
		if !slices.ContainsFunc(roles, func(n protocol.AuthRole) bool { return same(n, r) }) {
			if err := x.dropRole(ctx, p.ID, r); err != nil {
				return err
			}
		}
	}
	for _, r := range roles {
		if !slices.ContainsFunc(p.roles, func(o protocol.AuthRole) bool { return same(o, r) }) {
			if err := x.addRole(ctx, p.ID, r.Role, deptOf(r)); err != nil {
				return err
			}
		}
	}
	return nil
}

// deptOf 是部门管理员角色的部门；系统管理员为 0。
func deptOf(r protocol.AuthRole) int64 {
	if r.Dept == nil {
		return 0
	}
	return r.Dept.ID
}

func (x *change) addRole(ctx context.Context, userID int64, role string, deptID int64) error {
	x.spacesChanged(x.a.snap.Subtree(deptID), userID)
	return x.q.InsertUserRole(ctx, db.InsertUserRoleParams{UserID: userID, Role: role, DeptID: deptID, CreatedAt: x.now})
}

func (x *change) dropRole(ctx context.Context, userID int64, r protocol.AuthRole) error {
	x.spacesChanged(x.a.snap.Subtree(deptOf(r)), userID)
	return x.q.DeleteUserRole(ctx, db.DeleteUserRoleParams{UserID: userID, Role: r.Role, DeptID: deptOf(r)})
}
