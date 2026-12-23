package admin

import (
	"context"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 部门排序、部门管理员和删除部门（docs/api/http/admin.md「部门」）。

func (h *Handler) sortDepts(c *gin.Context, a *Actor) (int, any, error) {
	ctx := c.Request.Context()
	var req protocol.AdminDeptSortRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, h.svc.change(ctx, a, sysOnly, func(x *change) error {
		if !x.a.snap.Live(req.ParentID) {
			return invalid("parent_id", "not_found")
		}
		p, _ := x.a.snap.Dept(req.ParentID)
		now := map[int64]*org.Dept{}
		expected := []int64{}
		for _, d := range children(x.a.snap, p.ID) {
			now[d.ID] = d
			expected = append(expected, d.ID)
		}
		given := slices.Clone(req.DeptIDs)
		slices.Sort(given)
		if !slices.Equal(given, slices.Sorted(slices.Values(expected))) {
			return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "排序列表必须正好是该部门的全部直属部门",
				map[string]any{"fields": map[string]string{"dept_ids": "mismatch"}, "expected": expected})
		}
		for i, id := range req.DeptIDs {
			if now[id].Sort == i+1 {
				continue
			}
			seq, err := x.next(ctx)
			if err != nil {
				return err
			}
			if err := x.q.SetDepartmentSort(ctx, db.SetDepartmentSortParams{Sort: int32(i + 1), OrgSeq: seq, UpdatedAt: x.now, ID: id}); err != nil { //nolint:gosec // 同级部门数远小于上限
				return err
			}
		}
		x.log(entry{action: "admin.dept.sort", target: deptTarget(p.ID), label: p.Name, summary: "调整 " + p.Name + " 下级部门的顺序",
			detail: map[string]any{"dept_ids": req.DeptIDs}})
		return nil
	})
}

func (h *Handler) setDeptAdmins(c *gin.Context, a *Actor) (int, any, error) {
	ctx, id := c.Request.Context(), pathID(c, "dept_id")
	var req protocol.AdminDeptAdminsRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	if req.UserIDs == nil {
		return 0, nil, invalid("user_ids", "required")
	}
	err := h.svc.change(ctx, a, sysOnly, func(x *change) error {
		d, err := x.dept(id)
		if err != nil {
			return err
		}
		all, err := people(ctx, x.q, x.a.snap, 0)
		if err != nil {
			return err
		}
		after := []int64{}
		for _, id := range req.UserIDs {
			i := slices.IndexFunc(all, func(p *person) bool { return p.ID == id })
			switch {
			case i < 0:
				return invalid("user_ids", "not_found")
			case all[i].disabled():
				return invalid("user_ids", "account_disabled")
			case !all[i].memberOf(d.ID):
				return invalid("user_ids", "not_direct_member")
			case !slices.Contains(after, id):
				after = append(after, id)
			}
		}
		before := []int64{}
		role := protocol.AuthRole{Role: protocol.AuthRoleDeptAdmin, Dept: &protocol.DeptRef{ID: d.ID, Name: d.Name}}
		for _, p := range all {
			had, keep := adminOf(p.roles, d.ID), slices.Contains(after, p.ID)
			if had {
				before = append(before, p.ID)
			}
			switch {
			case had && !keep:
				err = x.dropRole(ctx, p.ID, role)
			case !had && keep:
				err = x.addRole(ctx, p.ID, role.Role, d.ID)
			}
			if err != nil {
				return err
			}
		}
		x.log(entry{action: "admin.dept.set_admins", target: deptTarget(d.ID), label: d.Name, summary: "设置 " + d.Name + " 的部门管理员",
			detail: map[string]any{"before": before, "after": after}})
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	v, err := h.svc.deptView(ctx, id)
	return http.StatusOK, v, err
}

func (h *Handler) deleteDept(c *gin.Context, a *Actor) (int, any, error) {
	ctx, id := c.Request.Context(), pathID(c, "dept_id")
	return http.StatusNoContent, nil, h.svc.change(ctx, a, sysOnly, func(x *change) error {
		d, err := x.dept(id)
		if err != nil {
			return err
		}
		if d.ParentID == 0 {
			return invalid("dept_id", "root")
		}
		n, err := x.deptUses(ctx, d.ID)
		if err != nil {
			return err
		}
		if n.SpaceEntries, err = h.svc.spaces.RemoveDept(ctx, x.q, d.ID); err != nil {
			return err
		}
		if n != (protocol.AdminDeptNotEmptyDetails{}) {
			return fail(http.StatusConflict, protocol.CodeAdminDeptNotEmpty, "部门里还有人员、下级部门或被引用，不能删除", asMap(n))
		}
		seq, err := x.nextFull(ctx)
		if err != nil {
			return err
		}
		if err := x.q.DeleteDepartment(ctx, db.DeleteDepartmentParams{DeletedAt: nullTime(x.now), OrgSeq: seq, UpdatedAt: x.now, ID: d.ID}); err != nil {
			return err
		}
		x.log(entry{action: "admin.dept.delete", target: deptTarget(d.ID), label: d.Name, summary: "删除部门 " + d.Name,
			detail: map[string]any{"name": d.Name, "parent_id": d.ParentID}})
		// 部门已经没有成员，正常情况下不会还有部门管理员
		return x.q.DeleteDeptRoles(ctx, d.ID)
	})
}

// deptUses 数出部门里还有的人、下级部门和引用它的申请、可见性规则（没有启用的也算）。
func (x *change) deptUses(ctx context.Context, id int64) (n protocol.AdminDeptNotEmptyDetails, err error) {
	all, err := people(ctx, x.q, x.a.snap, 0)
	if err != nil {
		return n, err
	}
	for _, p := range all {
		if p.memberOf(id) {
			n.Members++
		}
	}
	n.Children = len(children(x.a.snap, id))
	regs, err := x.q.CountPendingRegistrations(ctx, id)
	n.PendingRegistrations = int(regs)
	for _, r := range x.a.snap.Rules() {
		if slices.Contains(r.DeptIDs, id) || slices.Contains(r.VisibleDeptIDs, id) {
			n.VisibilityRules++
		}
	}
	return n, err
}
