package admin

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"im/server/internal/protocol"
)

func TestVisibilityRuleChecks(t *testing.T) {
	e := newEnv(t)
	type req = protocol.AdminVisibilityRuleCreateRequest
	bad := func(s string) string { return `400 invalid_request {"fields":{` + s + `}}` }
	for _, c := range []struct {
		name string
		req  req
		want string
	}{
		{"没有种类", req{}, bad(`"kind":"invalid"`)},
		{"只有一个部门", req{Kind: "dept_isolation", DeptIDs: []int64{3, 3}, HiddenUserIDs: []int64{wang}},
			bad(`"dept_ids":"need_two","hidden_user_ids":"not_allowed"`)},
		{"部门不存在", req{Kind: "dept_isolation", DeptIDs: []int64{3, 99}}, bad(`"dept_ids":"not_found"`)},
		{"根部门", req{Kind: "dept_isolation", DeptIDs: []int64{1, 3}}, bad(`"dept_ids":"root"`)},
		{"互为上下级", req{Kind: "dept_isolation", DeptIDs: []int64{32, 3}}, bad(`"dept_ids":"nested"`)},
		{"没有隐藏的人", req{Kind: "user_hidden", DeptIDs: []int64{3}}, bad(`"dept_ids":"not_allowed","hidden_user_ids":"required","visible_dept_ids":"required"`)},
		{"人和部门不存在", req{Kind: "user_hidden", HiddenUserIDs: []int64{99}, VisibleUserIDs: []int64{98}, VisibleDeptIDs: []int64{97}},
			bad(`"hidden_user_ids":"not_found","visible_dept_ids":"not_found","visible_user_ids":"not_found"`)},
	} {
		want(t, c.name, e.call(t, root, "POST", "/visibility/rules", c.req, nil), c.want)
	}
	many := make([]int64, 201)
	for i := range many {
		many[i] = int64(1000 + i)
		e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, source, created_at, updated_at) VALUES (?, ?, '甲', 'x', 'manual', ?, ?)", many[i], fmt.Sprint("M", i), t0, t0)
	}
	e.exec(t, "UPDATE org_state SET seq = seq + 1")
	want(t, "人太多", e.call(t, root, "POST", "/visibility/rules", req{Kind: "user_hidden", HiddenUserIDs: many[:51], VisibleUserIDs: many}, nil),
		bad(`"hidden_user_ids":"too_many","visible_user_ids":"too_many"`))
}

func TestVisibilityRules(t *testing.T) {
	e := newEnv(t)
	type req = protocol.AdminVisibilityRuleCreateRequest
	type patch = protocol.AdminVisibilityRuleUpdateRequest
	seq := func() string { return e.row(t, "SELECT CONCAT(seq, '/', full_seq) FROM org_state") }
	sees := func(viewer, target int64) bool {
		t.Helper()
		snap, err := e.org.Snapshot(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return snap.Sees(viewer, target)
	}
	var iso, hide protocol.AdminVisibilityRule
	want(t, "部门隔离", e.call(t, root, "POST", "/visibility/rules", req{Kind: "dept_isolation", DeptIDs: []int64{32, 4}}, &iso), "201")
	if !iso.Enabled || !slices.Equal(iso.Depts, []protocol.DeptRef{{ID: 32, Name: "运维组"}, {ID: 4, Name: "财务部"}}) || iso.HiddenUsers != nil ||
		!iso.UpdatedAt.Equal(t0) || seq() != "2/2" || e.orgN != 1 || sees(wang, liu) || !sees(li, liu) {
		t.Errorf("规则 %+v，变更序号 %s，推送 %d 次", iso, seq(), e.orgN)
	}
	e.wantLogs(t, "新建", fmt.Sprint("admin.visibility_rule.create visibility_rule:", iso.ID))
	want(t, "同样的两个部门", e.call(t, root, "POST", "/visibility/rules", req{Kind: "dept_isolation", DeptIDs: []int64{4, 32}}, nil), "409 conflict")
	want(t, "人员隐藏，先不启用", e.call(t, root, "POST", "/visibility/rules", req{Kind: "user_hidden", Enabled: ptr(false), HiddenUserIDs: []int64{boss},
		VisibleDeptIDs: []int64{4}, VisibleUserIDs: []int64{li}}, &hide), "201")
	if !sees(wang, boss) {
		t.Error("没启用的规则不该生效")
	}
	path := func(id int64) string { return fmt.Sprint("/visibility/rules/", id) }
	want(t, "启用", e.call(t, root, "PATCH", path(hide.ID), patch{Enabled: ptr(true)}, &hide), "200")
	if !hide.Enabled || len(hide.HiddenUsers) != 1 || hide.VisibleDepts[0].Name != "财务部" || hide.VisibleUsers[0].DisplayName != "李娜" || hide.Depts != nil {
		t.Errorf("启用后 = %+v", hide)
	}

	var p protocol.AdminVisibilityPreview
	preview := func(user int64) string {
		t.Helper()
		p = protocol.AdminVisibilityPreview{}
		want(t, "预览", e.call(t, root, "GET", fmt.Sprint("/visibility/preview?user_id=", user), nil, &p), "200")
		var hidden []int64
		for _, u := range p.HiddenUsers {
			hidden = append(hidden, u.ID)
		}
		return fmt.Sprint(p.User.DisplayName, p.VisibleCount, hidden, len(p.NoChatUsers), p.MatchedRuleIDs)
	}
	e.exec(t, `INSERT INTO users (id, username, display_name, password_hash, source, created_at, updated_at) VALUES (1, 'admin', '管理员', 'x', 'builtin', ?, ?)`, t0, t0)
	e.exec(t, "UPDATE org_state SET seq = seq + 1")
	// 王强在运维组：看不到财务部的张伟（兼）、钱敏、刘洋，也看不到吴总；停用的陈静和内置管理员不算。
	for user, s := range map[int64]string{wang: fmt.Sprintf("王强2 [17 30 41 61] 4 [%d %d]", iso.ID, hide.ID), li: "李娜6 [] 0 []",
		root: fmt.Sprintf("周管理5 [61] 1 [%d]", hide.ID), liu: fmt.Sprintf("刘洋4 [9 30] 2 [%d]", iso.ID)} {
		if got := preview(user); got != s {
			t.Errorf("预览 = %s，应为 %s", got, s)
		}
	}
	want(t, "预览没给人", e.call(t, root, "GET", "/visibility/preview", nil, nil), `400 invalid_request {"fields":{"user_id":"required"}}`)
	want(t, "预览的人不存在", e.call(t, root, "GET", "/visibility/preview?user_id=99", nil, nil), "404 not_found")

	// 移动部门后隔离的双方成为上下级的，要先改规则；规则停用后可以移。
	move := func() string {
		return e.call(t, root, "PATCH", "/depts/32", protocol.AdminDeptUpdateRequest{ParentID: ptr(int64(4))}, nil)
	}
	want(t, "移到隔离的部门下面", move(), `400 invalid_request {"fields":{"parent_id":"isolated"}}`)
	want(t, "停用", e.call(t, root, "PATCH", path(iso.ID), patch{Enabled: ptr(false)}, nil), "200")
	want(t, "停用后移动", move(), "200")
	want(t, "移动后不能再启用", e.call(t, root, "PATCH", path(iso.ID), patch{Enabled: ptr(true)}, nil), `400 invalid_request {"fields":{"dept_ids":"nested"}}`)

	e.logs()
	hide.VisibleDepts = nil
	want(t, "改范围", e.call(t, root, "PATCH", path(hide.ID), patch{VisibleDeptIDs: &[]int64{}, VisibleUserIDs: &[]int64{li, li, wang}}, &hide), "200")
	if len(hide.VisibleDepts) != 0 || len(hide.VisibleUsers) != 2 || !sees(wang, boss) || sees(liu, boss) {
		t.Errorf("改后 = %+v", hide)
	}
	want(t, "范围清空", e.call(t, root, "PATCH", path(hide.ID), patch{VisibleUserIDs: &[]int64{}}, nil), `400 invalid_request {"fields":{"visible_dept_ids":"required"}}`)
	var list protocol.AdminVisibilityRuleListResponse
	want(t, "列表", e.call(t, root, "GET", "/visibility/rules", nil, &list), "200")
	if len(list.Items) != 2 || list.Items[0].ID != iso.ID || list.Items[0].Enabled || list.Items[1].ID != hide.ID {
		t.Errorf("列表 = %+v", list.Items)
	}
	want(t, "删除", e.call(t, root, "DELETE", path(hide.ID), nil, nil), "204")
	want(t, "再删一次", e.call(t, root, "DELETE", path(hide.ID), nil, nil), "404 not_found")
	want(t, "改不存在的", e.call(t, root, "PATCH", path(hide.ID), patch{}, nil), "404 not_found")
	e.wantLogs(t, "修改和删除", fmt.Sprint("admin.visibility_rule.update visibility_rule:", hide.ID), fmt.Sprint("admin.visibility_rule.delete visibility_rule:", hide.ID))
	if !sees(liu, boss) {
		t.Error("删除后应该看得到")
	}
}
