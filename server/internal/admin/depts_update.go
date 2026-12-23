package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 修改和移动部门（docs/api/http/admin.md「PATCH /api/v1/admin/depts/{dept_id}」）。

func (h *Handler) updateDept(c *gin.Context, a *Actor) (int, any, error) {
	ctx, id := c.Request.Context(), pathID(c, "dept_id")
	var req protocol.AdminDeptUpdateRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	err := h.svc.change(ctx, a, sysOnly, func(x *change) error {
		d, err := x.dept(id)
		if err != nil {
			return err
		}
		return x.updateDept(ctx, d, req)
	})
	if err != nil {
		return 0, nil, err
	}
	v, err := h.svc.deptView(ctx, id)
	return http.StatusOK, v, err
}

// dept 找在部门树上的部门。
func (x *change) dept(id int64) (*org.Dept, error) {
	d, ok := x.a.snap.Dept(id)
	if !ok || !x.a.snap.Live(id) {
		return nil, notFound("部门不存在")
	}
	return d, nil
}

// updateDept 只改 req 里出现的字段。移动部门时排到新的同级最后，并要求客户端全量同步通讯录。
func (x *change) updateDept(ctx context.Context, d *org.Dept, req protocol.AdminDeptUpdateRequest) error {
	snap := x.a.snap
	codes, err := deptCodes(ctx, x.q)
	if err != nil {
		return err
	}
	name, parent, code, leaders := d.Name, d.ParentID, codes[d.ID], d.LeaderIDs
	fields := map[string]string{}
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		checkText(fields, "name", name)
	}
	if req.Code != nil {
		code = strings.TrimSpace(*req.Code)
		checkCode(fields, code)
	}
	if req.ParentID != nil {
		parent = *req.ParentID
		switch {
		case d.ParentID == 0:
			fields["parent_id"] = "root_cannot_move"
		case parent <= 0:
			fields["parent_id"] = "required"
		case slices.Contains(snap.Subtree(d.ID), parent):
			fields["parent_id"] = "cycle"
		case isolated(snap, d.ID, parent):
			fields["parent_id"] = "isolated"
		}
	}
	if req.LeaderIDs != nil {
		leaders = []int64{}
		for _, id := range *req.LeaderIDs {
			u, ok := snap.User(id)
			switch {
			case slices.Contains(leaders, id):
				fields["leader_ids"] = "duplicate"
			case !ok || !slices.ContainsFunc(u.Depts, func(m org.Membership) bool { return m.DeptID == d.ID }):
				fields["leader_ids"] = "not_direct_member"
			}
			leaders = append(leaders, id)
		}
	}
	if len(fields) > 0 {
		return invalidFields(fields)
	}
	if parent != 0 && !snap.Live(parent) {
		return notFound("上级部门不存在")
	}
	if err := x.checkDeptUnique(ctx, parent, name, code, d.ID); err != nil {
		return err
	}

	changes := map[string]any{}
	if name != d.Name {
		changes["name"] = []any{d.Name, name}
		x.spacesChanged([]int64{d.ID}, snap.ActiveIn(d.ID)...)
	}
	if code != codes[d.ID] {
		changes["code"] = []any{codes[d.ID], code}
	}
	if !slices.Equal(leaders, d.LeaderIDs) {
		changes["leader_ids"] = []any{append([]int64{}, d.LeaderIDs...), leaders}
	}
	sort := d.Sort
	if parent != d.ParentID {
		changes["parent_id"] = []any{d.ParentID, parent}
		sort = lastDeptSort(snap, parent)
		if err := x.moveDept(ctx, d, parent); err != nil {
			return err
		}
	}
	x.log(entry{action: "admin.dept.update", target: deptTarget(d.ID), label: name, summary: "修改部门 " + name,
		detail: map[string]any{"name": name, "parent_id": parent, "changes": changes}})
	if len(changes) == 0 {
		return nil
	}
	seq, err := x.next(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(append([]int64{}, leaders...))
	if err != nil {
		return err
	}
	return x.q.UpdateDepartment(ctx, db.UpdateDepartmentParams{ParentID: nullID(parent), Name: name, Sort: int32(sort), //nolint:gosec // 同上
		Code: nullString(code), LeaderIds: raw, OrgSeq: seq, UpdatedAt: x.now, ID: d.ID})
}

// isolated 报告把部门 id 移到 parent 下面后，启用中的部门隔离规则的双方会不会成为上下级：那样下级部门的人会看不到自己部门的人。
func isolated(snap *org.Snapshot, id, parent int64) bool {
	sub, above := snap.Subtree(id), snap.Ancestors(parent)
	return slices.ContainsFunc(snap.Rules(), func(r org.Rule) bool {
		in := func(i, j int) bool { return slices.Contains(sub, r.DeptIDs[i]) && slices.Contains(above, r.DeptIDs[j]) }
		return r.Enabled && r.Kind == org.RuleDeptIsolation && (in(0, 1) || in(1, 0))
	})
}

// moveDept 取要求全量同步的变更序号，更新 d 和全部下级的路径，并通知成员：各级上级部门的空间随之增减。
func (x *change) moveDept(ctx context.Context, d *org.Dept, parent int64) error {
	snap := x.a.snap
	if _, err := x.nextFull(ctx); err != nil {
		return err
	}
	from, to := deptPath(snap, d.ParentID), deptPath(snap, parent)
	for _, id := range snap.Subtree(d.ID) {
		path := to + strings.TrimPrefix(deptPath(snap, id), from)
		if err := x.q.SetDepartmentPath(ctx, db.SetDepartmentPathParams{Path: path, ID: id}); err != nil {
			return fmt.Errorf("更新部门 %d 的路径：%w", id, err)
		}
	}
	x.spacesChanged(append(slices.Clone(snap.Ancestors(d.ParentID)), snap.Ancestors(parent)...), snap.ActiveIn(d.ID)...)
	return nil
}
