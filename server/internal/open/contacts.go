package open

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 开放接口的通讯录（docs/api/open.md「通讯录」）：只有可见范围内、启用、没有被「人员隐藏」规则隐藏的人，字段只有姓名、部门和工号。

const (
	contactPage    = 50
	contactPageMax = 200
	resolveMax     = 100
)

// contacts 是一个应用看到的通讯录。
type contacts struct {
	snap  *org.Snapshot
	scope *protocol.OpenVisibleScope
	depts []int64 // 可见范围内的部门，先上级后下级
}

func (s *Service) contacts(x *call) (*contacts, error) {
	snap, err := s.Org.Snapshot(x.ctx)
	if err != nil {
		return nil, err
	}
	c := &contacts{snap: snap, scope: &x.app.VisibleScope, depts: snap.LiveDepts()}
	if !c.scope.All {
		c.depts = slices.DeleteFunc(c.depts, func(id int64) bool {
			return !slices.ContainsFunc(snap.Ancestors(id), func(up int64) bool { return slices.Contains(c.scope.DeptIDs, up) })
		})
	}
	return c, nil
}

func (c *contacts) sees(id int64) bool {
	return c.snap.Active(id) && inScope(c.snap, c.scope, id) && !c.snap.Hidden(id)
}

func (c *contacts) view(u *org.User) protocol.OpenContactUser {
	v := protocol.OpenContactUser{UserID: u.ID, Name: u.DisplayName, EmployeeNo: u.Username, Depts: []protocol.OpenUserDept{}}
	for _, m := range u.Depts {
		if slices.Contains(c.depts, m.DeptID) {
			v.Depts = append(v.Depts, protocol.OpenUserDept{ID: m.DeptID, Name: c.name(m.DeptID), IsPrimary: m.Primary})
		}
	}
	return v
}

func (c *contacts) name(deptID int64) string {
	d, ok := c.snap.Dept(deptID)
	if !ok {
		return ""
	}
	return d.Name
}

func (s *Service) contactDepts(x *call) (int, any, error) {
	c, err := s.contacts(x)
	if err != nil {
		return 0, nil, err
	}
	resp := protocol.OpenDeptsResponse{Items: make([]protocol.OpenDept, len(c.depts))}
	for i, id := range c.depts {
		d, _ := c.snap.Dept(id)
		resp.Items[i] = protocol.OpenDept{ID: d.ID, Name: d.Name, Sort: d.Sort}
		if d.ParentID != 0 {
			resp.Items[i].ParentID = &d.ParentID
		}
	}
	x.detail["count"] = len(resp.Items)
	return http.StatusOK, resp, nil
}

func (s *Service) contactUsers(x *call) (int, any, error) {
	var q protocol.OpenContactUsersQuery
	if x.ShouldBindQuery(&q) != nil {
		return 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "参数不对：dept_id、limit 要是数字，recursive 只能是 true 或 false", nil)
	}
	fields := map[string]string{}
	if x.Query("limit") == "" {
		q.Limit = contactPage
	}
	if q.Limit < 1 || q.Limit > contactPageMax {
		fields["limit"] = "out_of_range"
	}
	after, err := strconv.ParseInt(q.Cursor, 10, 64) // 上一页最后一人的 ID
	if q.Cursor != "" && (err != nil || after <= 0) {
		fields["cursor"] = "invalid"
	}
	if len(fields) > 0 {
		return 0, nil, invalidFields(fields)
	}
	c, err := s.contacts(x)
	if err != nil {
		return 0, nil, err
	}
	if x.Query("dept_id") != "" {
		x.target = fmt.Sprintf("dept:%d", q.DeptID)
		if !slices.Contains(c.depts, q.DeptID) {
			return 0, nil, fail(http.StatusNotFound, protocol.CodeNotFound, "部门不存在或不在可见范围内", nil)
		}
		x.label = c.name(q.DeptID)
	}
	resp := protocol.OpenContactUsersResponse{Items: []protocol.OpenContactUser{}}
	for _, u := range c.snap.Users() {
		if u.ID <= after || !c.sees(u.ID) || q.DeptID != 0 && !inDept(c.snap, u, q.DeptID, q.Recursive) {
			continue
		}
		if len(resp.Items) == q.Limit {
			resp.NextCursor = strconv.FormatInt(resp.Items[q.Limit-1].UserID, 10)
			break
		}
		resp.Items = append(resp.Items, c.view(u))
	}
	x.detail["count"] = len(resp.Items)
	return http.StatusOK, resp, nil
}

// inDept 报告这个人在不在部门里；recursive 时在它的下级部门也算。
func inDept(snap *org.Snapshot, u *org.User, deptID int64, recursive bool) bool {
	if recursive {
		return slices.Contains(snap.DeptsOf(u.ID), deptID)
	}
	return slices.ContainsFunc(u.Depts, func(m org.Membership) bool { return m.DeptID == deptID })
}

func (s *Service) contactUser(x *call) (int, any, error) {
	c, err := s.contacts(x)
	if err != nil {
		return 0, nil, err
	}
	id, _ := strconv.ParseInt(x.Param("id"), 10, 64)
	x.target = fmt.Sprintf("user:%d", id)
	if !c.sees(id) {
		return 0, nil, fail(http.StatusNotFound, protocol.CodeNotFound, "人员不存在、已停用或不在可见范围内", nil)
	}
	u, _ := c.snap.User(id)
	x.label = u.DisplayName
	return http.StatusOK, c.view(u), nil
}

// normPhone 去掉空格、- 和开头的 +86。
func normPhone(v string) string {
	return strings.TrimPrefix(strings.NewReplacer(" ", "", "-", "").Replace(v), "+86")
}

// contactResolve 按工号、手机号或邮箱换 user_id。日志里只写条数，不写手机号和邮箱。
func (s *Service) contactResolve(x *call) (int, any, error) {
	var req protocol.OpenResolveRequest
	if err := x.bind(&req); err != nil {
		return 0, nil, err
	}
	fields := map[string]string{}
	if len(req.Values) == 0 {
		fields["values"] = "required"
	} else if len(req.Values) > resolveMax {
		fields["values"] = "too_many"
	}
	norm := func(v string) string { return v }
	switch req.IDType {
	case protocol.OpenIDTypeEmployeeNo:
	case protocol.OpenIDTypeMobile:
		norm = normPhone
	case protocol.OpenIDTypeEmail:
		norm = func(v string) string { return strings.ToLower(strings.TrimSpace(v)) }
	default:
		fields["id_type"] = "invalid"
	}
	if len(fields) > 0 {
		return 0, nil, invalidFields(fields)
	}
	c, err := s.contacts(x)
	if err != nil {
		return 0, nil, err
	}
	keys := make([]string, len(req.Values))
	for i, v := range req.Values {
		keys[i] = norm(v)
	}
	ids := map[string]int64{}
	if req.IDType == protocol.OpenIDTypeEmail {
		rows, err := s.q.UsersByEmail(x.ctx, nullStrings(keys))
		if err != nil {
			return 0, nil, err
		}
		for _, r := range rows {
			ids[norm(r.Email.String)] = r.ID
		}
	} else {
		for _, u := range c.snap.Users() {
			if req.IDType == protocol.OpenIDTypeMobile {
				ids[normPhone(u.Phone)] = u.ID
			} else {
				ids[u.Username] = u.ID
			}
		}
	}
	resp := protocol.OpenResolveResponse{Items: make([]protocol.OpenResolveItem, len(keys))}
	found := 0
	for i, k := range keys {
		resp.Items[i].Value = req.Values[i]
		if id, ok := ids[k]; ok && k != "" && c.sees(id) { // 没填手机号的人不能按空的对上
			resp.Items[i].UserID = &id
			found++
		}
	}
	x.detail["id_type"], x.detail["count"], x.detail["found"] = req.IDType, len(keys), found
	return http.StatusOK, resp, nil
}
