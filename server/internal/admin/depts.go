package admin

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 部门树：查看和新建（docs/api/http/admin.md「部门」）。

// deptViews 是部门树上全部部门的后台资料，按 parent_id、sort 排列。
func deptViews(ctx context.Context, q *db.Queries, snap *org.Snapshot) ([]protocol.AdminDept, error) {
	codes, err := deptCodes(ctx, q)
	if err != nil {
		return nil, err
	}
	roles, err := q.ListAllRoles(ctx)
	if err != nil {
		return nil, err
	}
	refs := func(ids []int64) []protocol.UserRef {
		out := []protocol.UserRef{}
		for _, id := range ids {
			if u, ok := snap.User(id); ok {
				out = append(out, protocol.UserRef{ID: u.ID, DisplayName: u.DisplayName})
			}
		}
		return out
	}
	admins := map[int64][]int64{}
	for _, r := range roles {
		if _, ok := snap.User(r.UserID); ok && r.Role == protocol.AuthRoleDeptAdmin {
			admins[r.DeptID] = append(admins[r.DeptID], r.UserID)
		}
	}
	direct, total := map[int64]int{}, map[int64]int{}
	for _, id := range snap.ActiveUsers() {
		u, _ := snap.User(id)
		for _, m := range u.Depts {
			direct[m.DeptID]++
		}
		for _, d := range snap.DeptsOf(id) {
			total[d]++
		}
	}
	var out []protocol.AdminDept
	for _, id := range snap.LiveDepts() {
		d, _ := snap.Dept(id)
		v := briefDept(d)
		v.Code, v.Leaders, v.Admins, v.MemberCount, v.TotalCount = codes[id], refs(d.LeaderIDs), adminRefs(snap, admins[id]), direct[id], total[id]
		out = append(out, v)
	}
	parent := func(d protocol.AdminDept) int64 {
		if d.ParentID == nil {
			return 0
		}
		return *d.ParentID
	}
	slices.SortStableFunc(out, func(x, y protocol.AdminDept) int { return cmp.Compare(parent(x), parent(y)) })
	return out, nil
}

// briefDept 只有 id、parent_id、name、sort：给部门管理员看的所管部门的上级。
func briefDept(d *org.Dept) protocol.AdminDept {
	v := protocol.AdminDept{ID: d.ID, Name: d.Name, Sort: d.Sort, Leaders: []protocol.UserRef{}, Admins: []protocol.AdminUserRef{}}
	if d.ParentID != 0 {
		v.ParentID = &d.ParentID
	}
	return v
}

// deptCodes 是没有删除的部门的编号。
func deptCodes(ctx context.Context, q *db.Queries) (map[int64]string, error) {
	rows, err := q.ListDeptCodes(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Code
	}
	return out, nil
}

func (h *Handler) listDepts(c *gin.Context, a *Actor) (int, any, error) {
	all, err := deptViews(c.Request.Context(), h.svc.q, a.snap)
	if err != nil {
		return 0, nil, err
	}
	above := map[int64]bool{}
	for _, d := range a.depts {
		for _, id := range a.snap.Ancestors(d) {
			above[id] = true
		}
	}
	resp := protocol.AdminDeptListResponse{Items: []protocol.AdminDept{}}
	for _, v := range all {
		if a.inScope(v.ID) {
			resp.Items = append(resp.Items, v)
		} else if above[v.ID] {
			d, _ := a.snap.Dept(v.ID)
			resp.Items = append(resp.Items, briefDept(d))
		}
	}
	return http.StatusOK, resp, nil
}

// deptView 返回提交后的部门对象。
func (s *Service) deptView(ctx context.Context, id int64) (*protocol.AdminDept, error) {
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	all, err := deptViews(ctx, s.q, snap)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(all, func(d protocol.AdminDept) bool { return d.ID == id }); i >= 0 {
		return &all[i], nil
	}
	return nil, notFound("部门不存在")
}

func deptTarget(id int64) string { return "dept:" + strconv.FormatInt(id, 10) }

// children 返回直属下级部门，按排序。
func children(snap *org.Snapshot, parentID int64) []*org.Dept {
	var out []*org.Dept
	for _, id := range snap.LiveDepts() {
		if d, _ := snap.Dept(id); d.ParentID == parentID {
			out = append(out, d)
		}
	}
	return out
}

// lastDeptSort 是排在同级最后要用的排序号。
func lastDeptSort(snap *org.Snapshot, parentID int64) int {
	last := 0
	for _, d := range children(snap, parentID) {
		last = max(last, d.Sort)
	}
	return last + 1
}

// checkDeptUnique 检查同一上级下有没有同名部门、编号有没有别的部门在用（都不区分大小写），except 这个部门自己不算。
func (x *change) checkDeptUnique(ctx context.Context, parentID int64, name, code string, except int64) error {
	conflict := func(field, msg string) error {
		return fail(http.StatusConflict, protocol.CodeConflict, msg, map[string]any{"field": field})
	}
	for _, d := range children(x.a.snap, parentID) {
		if d.ID != except && strings.EqualFold(d.Name, name) {
			return conflict("name", "同一上级部门下已有同名部门")
		}
	}
	codes, err := deptCodes(ctx, x.q)
	if err != nil {
		return err
	}
	for id, c := range codes {
		if code != "" && id != except && strings.EqualFold(c, code) {
			return conflict("code", "部门编号已被其他部门使用")
		}
	}
	return nil
}

func checkCode(fields map[string]string, code string) {
	if utf8.RuneCountInString(code) > nameMax {
		fields["code"] = "too_long"
	}
}

func (h *Handler) createDept(c *gin.Context, a *Actor) (int, any, error) {
	ctx := c.Request.Context()
	var req protocol.AdminDeptCreateRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	name, code := strings.TrimSpace(req.Name), strings.TrimSpace(req.Code)
	fields := map[string]string{}
	checkText(fields, "name", name)
	checkCode(fields, code)
	if req.ParentID <= 0 {
		fields["parent_id"] = "required"
	}
	if len(req.LeaderIDs) > 0 {
		fields["leader_ids"] = "not_direct_member" // 新部门还没有成员
	}
	if len(fields) > 0 {
		return 0, nil, invalidFields(fields)
	}
	var id int64
	err := h.svc.change(ctx, a, sysOnly, func(x *change) (err error) {
		if !x.a.snap.Live(req.ParentID) {
			return notFound("上级部门不存在")
		}
		if err := x.checkDeptUnique(ctx, req.ParentID, name, code, 0); err != nil {
			return err
		}
		id, _, err = x.insertDept(ctx, req.ParentID, deptPath(x.a.snap, req.ParentID), name, code,
			lastDeptSort(x.a.snap, req.ParentID), protocol.AdminSourceManual)
		if err != nil {
			return err
		}
		x.log(entry{action: "admin.dept.create", target: deptTarget(id), label: name, summary: "新建部门 " + name,
			detail: map[string]any{"name": name, "parent_id": req.ParentID, "code": code}})
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	v, err := h.svc.deptView(ctx, id)
	return http.StatusCreated, v, err
}

// deptPath 是部门的物化路径，形如 /1/3/32/。
func deptPath(snap *org.Snapshot, id int64) string {
	path := "/"
	for _, d := range snap.Ancestors(id) { // 自己在最前
		path = "/" + strconv.FormatInt(d, 10) + path
	}
	return path
}

// insertDept 建部门，返回它的 ID 和路径；source 是 manual 或 import。名称和编号由调用方检查过。
func (x *change) insertDept(ctx context.Context, parentID int64, parentPath, name, code string, sort int, source string) (int64, string, error) {
	seq, err := x.next(ctx)
	if err != nil {
		return 0, "", err
	}
	id, err := x.q.InsertDepartment(ctx, db.InsertDepartmentParams{ParentID: nullID(parentID), Name: name, Sort: int32(sort), //nolint:gosec // 同级部门数远小于上限
		Source: source, Code: nullString(code), OrgSeq: seq, CreatedAt: x.now, UpdatedAt: x.now})
	if err != nil {
		return 0, "", err
	}
	path := parentPath + strconv.FormatInt(id, 10) + "/"
	return id, path, x.q.SetDepartmentPath(ctx, db.SetDepartmentPathParams{Path: path, ID: id})
}
