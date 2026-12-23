package admin

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// depts 取部门树：“上级/部门 名称 编号 领导 管理员 直属/合计”。
func (e *env) depts(t *testing.T, by int64) []string {
	t.Helper()
	var resp protocol.AdminDeptListResponse
	want(t, "部门树", e.call(t, by, "GET", "/depts", nil, &resp), "200")
	var out []string
	for _, d := range resp.Items {
		out = append(out, deptLine(d))
	}
	return out
}

func deptLine(d protocol.AdminDept) string {
	parent := int64(0)
	if d.ParentID != nil {
		parent = *d.ParentID
	}
	names := func(us []protocol.UserRef) (s string) {
		for _, u := range us {
			s += u.DisplayName
		}
		return s
	}
	return strings.Join([]string{fmt.Sprint(parent, "/", d.ID), d.Name, d.Code, names(d.Leaders), names(d.Admins),
		fmt.Sprint(d.MemberCount, "/", d.TotalCount)}, " ")
}

func TestDeptTree(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "UPDATE departments SET code = 'D-01', leader_ids = '[17, 21]' WHERE id = 3")
	// 停用的陈静不算；钱敏在财务部和运维组，合计里只算一次。
	if got := e.depts(t, root); !slices.Equal(got, []string{"0/1 本单位    1/7", "1/3 信息技术部 D-01 张伟李娜 李娜 3/5", "1/4 财务部    3/3", "3/32 运维组    2/2"}) {
		t.Errorf("系统管理员 = %q", got)
	}
	// 部门管理员：所管部门和下级完整，上级只有名称和位置，看不到别的部门。
	if got := e.depts(t, li); !slices.Equal(got, []string{"0/1 本单位    0/0", "1/3 信息技术部 D-01 张伟李娜 李娜 3/5", "3/32 运维组    2/2"}) {
		t.Errorf("部门管理员 = %q", got)
	}
}

func TestCreateDept(t *testing.T) {
	e := newEnv(t)
	type req = protocol.AdminDeptCreateRequest
	long := fmt.Sprintf("%033d", 0)
	e.exec(t, "UPDATE departments SET code = 'D-01' WHERE id = 3")
	for _, c := range []struct {
		name string
		by   int64
		req  req
		want string
	}{
		{"空请求", root, req{LeaderIDs: []int64{li}}, `400 invalid_request {"fields":{"leader_ids":"not_direct_member","name":"required","parent_id":"required"}}`},
		{"太长", root, req{ParentID: 1, Name: long, Code: long}, `400 invalid_request {"fields":{"code":"too_long","name":"too_long"}}`},
		{"上级不存在", root, req{ParentID: 99, Name: "新部门"}, "404 not_found"},
		{"同级重名", root, req{ParentID: 1, Name: " 财务部 "}, `409 conflict {"field":"name"}`},
		{"编号重复，不分大小写", root, req{ParentID: 1, Name: "新部门", Code: "d-01"}, `409 conflict {"field":"code"}`},
		{"部门管理员在自己的部门下建", li, req{ParentID: 3, Name: "新部门"}, "403 forbidden"},
	} {
		want(t, c.name, e.call(t, c.by, "POST", "/depts", c.req, nil), c.want)
	}
	e.logs()
	var d protocol.AdminDept
	want(t, "新建", e.call(t, root, "POST", "/depts", req{ParentID: 3, Name: " 财务部 ", Code: "D-02"}, &d), "201") // 不同上级下可以同名
	if deptLine(d) != fmt.Sprintf("3/%d 财务部 D-02   0/0", d.ID) || d.Sort != 4 || e.orgN != 1 {
		t.Errorf("新部门 = %+v，推送 %d 次", d, e.orgN)
	}
	if p := e.row(t, "SELECT CONCAT(path, source, org_seq) FROM departments WHERE id = ?", d.ID); p != fmt.Sprintf("/1/3/%d/manual2", d.ID) {
		t.Errorf("库里 = %s", p)
	}
	e.wantLogs(t, "新建", fmt.Sprint("admin.dept.create dept:", d.ID))
}
