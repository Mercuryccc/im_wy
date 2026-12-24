package notice

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

func TestComposeOptions(t *testing.T) {
	e := newEnv(t)
	for _, u := range []int64{wang, zhou, sun} { // zhou 管理的部门已删除
		wantCode(t, e.call(t, u, "GET", "/compose-options", nil, 403, nil), protocol.CodeForbidden, "")
		wantCode(t, e.call(t, u, "POST", "/scope-count", `{"scope":{"kind":"users","user_ids":[9]}}`, 403, nil), protocol.CodeForbidden, "")
	}
	var o protocol.NoticeComposeOptions
	e.call(t, admin, "GET", "/compose-options", nil, 200, &o)
	if !o.CanPublishAll || len(o.ScopeDepts)+len(o.PublishDepts) != 0 || o.DefaultPublishDept == nil || o.DefaultPublishDept.Name != "财务部" || o.AllUserCount != 8 {
		t.Errorf("系统管理员：%+v", o)
	}
	o = protocol.NoticeComposeOptions{}
	if e.call(t, root, "GET", "/compose-options", nil, 200, &o); o.DefaultPublishDept != nil {
		t.Errorf("没有主部门的系统管理员：%+v", o)
	}
	for id, want := range map[int64]bool{root: true, admin: true, li: true, wang: false, zhou: false} { // 周婷管的部门已经删除
		if ok, err := e.svc.CanPublish(t.Context(), id); err != nil || ok != want {
			t.Errorf("%d 能不能发布 = %v %v", id, ok, err)
		}
	}
	o = protocol.NoticeComposeOptions{}
	e.call(t, li, "GET", "/compose-options", nil, 200, &o)
	if o.CanPublishAll || len(o.ScopeDepts) != 1 || o.ScopeDepts[0].ID != 3 || o.DefaultPublishDept.ID != 3 ||
		len(o.PublishDepts) != 2 || o.PublishDepts[0].ID != 3 || o.PublishDepts[1].Name != "运维组" {
		t.Errorf("部门管理员：%+v", o)
	}
}

// 系统内置管理员不是接收人，哪种范围都一样；被授予系统管理员角色的员工照常接收。
func TestBuiltinAdmin(t *testing.T) {
	e := newEnv(t)
	const builtin = 1
	e.org(t, `INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at)
		VALUES (?, 'admin', '系统管理员', 'x', 'active', 'builtin', ?, ?)`, builtin, t0, t0)
	e.exec(t, "INSERT INTO user_departments (user_id, dept_id, is_primary) VALUES (?, 4, TRUE)", builtin)
	e.exec(t, "INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, 'sysadmin', 0, ?)", builtin, t0)
	var o protocol.NoticeComposeOptions
	if e.call(t, builtin, "GET", "/compose-options", nil, 200, &o); !o.CanPublishAll || o.AllUserCount != 8 {
		t.Errorf("发布页 = %+v", o)
	}
	all := protocol.NoticeScope{Kind: "all"}
	for _, c := range []struct {
		scope protocol.NoticeScope
		want  []int64
	}{
		{all, []int64{wang, zhang, li, qian, sun, zhou, admin, root}},
		{depts(4), []int64{qian, zhou, admin}},
		{protocol.NoticeScope{Kind: "users", UserIDs: []int64{builtin, admin}}, []int64{admin}},
	} {
		var r protocol.NoticeScopeCountResponse
		var n protocol.NoticeDetail
		var st protocol.NoticeStats
		var list protocol.NoticeRecipientsResponse
		e.call(t, builtin, "POST", "/scope-count", protocol.NoticeScopeCountRequest{Scope: c.scope}, 200, &r)
		e.call(t, builtin, "POST", "", protocol.NoticeCreateRequest{Title: "a", BodyHTML: "b", Scope: c.scope}, 201, &n)
		e.call(t, builtin, "GET", fmt.Sprintf("/%d/stats", n.ID), nil, 200, &st)
		e.call(t, builtin, "GET", fmt.Sprintf("/%d/recipients?status=unread", n.ID), nil, 200, &list)
		got := e.recipients(t, n.ID)
		slices.Sort(got)
		slices.Sort(c.want)
		if !slices.Equal(got, c.want) || r.RecipientCount != len(got) || n.RecipientCount != len(got) || st.UnreadCount != len(got) || len(list.Items) != len(got) ||
			n.IsRecipient || !n.PublishedByMe {
			t.Errorf("%+v：接收人 %v，预估 %d，公告 %+v，统计 %+v，名单 %d 人", c.scope, got, r.RecipientCount, n, st, len(list.Items))
		}
	}
	e.call(t, builtin, "POST", "", protocol.NoticeCreateRequest{Title: "a", BodyHTML: "b",
		Scope: protocol.NoticeScope{Kind: "users", UserIDs: []int64{builtin}}}, 400, nil) // 没有能接收的人
}

func TestScopeCount(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		user  int64
		scope string
		want  int
	}{
		{admin, `{"kind":"all"}`, 8},
		{admin, `{"kind":"depts","dept_ids":[1]}`, 6},      // 没有部门的不在“本单位”里
		{admin, `{"kind":"depts","dept_ids":[3,32,3]}`, 4}, // 含下级，每人只算一次，停用的不算
		{admin, `{"kind":"users","user_ids":[9,40,35,9]}`, 2},
		{admin, `{"kind":"users","user_ids":[35]}`, 0},
		{li, `{"kind":"depts","dept_ids":[32]}`, 2},
		{li, `{"kind":"users","user_ids":[30,21]}`, 2}, // 钱敏的主部门在外面，但也在运维组
	} {
		var r protocol.NoticeScopeCountResponse
		if e.call(t, c.user, "POST", "/scope-count", `{"scope":`+c.scope+`}`, 200, &r); r.RecipientCount != c.want {
			t.Errorf("%s = %d，应为 %d", c.scope, r.RecipientCount, c.want)
		}
	}
	for _, c := range []struct {
		user          int64
		scope         string
		status        int
		code, details string
	}{
		{li, `{"kind":"all"}`, 403, protocol.CodeNoticeScopeNotAllowed, ""},
		{li, `{"kind":"depts","dept_ids":[1,3,4]}`, 403, protocol.CodeNoticeScopeNotAllowed, `{"dept_ids":[1,4]}`},
		{li, `{"kind":"users","user_ids":[9,40,45]}`, 403, protocol.CodeNoticeScopeNotAllowed, `{"user_ids":[40,45]}`},
		{admin, `{"kind":"depts","dept_ids":[5]}`, 404, protocol.CodeNotFound, ""},
		{admin, `{"kind":"users","user_ids":[999]}`, 404, protocol.CodeNotFound, ""},
		{admin, `{}`, 400, protocol.CodeInvalidRequest, `"scope.kind":"required"`},
		{admin, `{"kind":"group"}`, 400, protocol.CodeInvalidRequest, `"scope.kind":"invalid"`},
		{admin, `{"kind":"depts"}`, 400, protocol.CodeInvalidRequest, `"scope.dept_ids":"required"`},
		{admin, `{"kind":"users","dept_ids":[3]}`, 400, protocol.CodeInvalidRequest, `"scope.user_ids":"required"`},
		{admin, `{"kind":1}`, 400, protocol.CodeInvalidRequest, "invalid_json"},
	} {
		wantCode(t, e.call(t, c.user, "POST", "/scope-count", `{"scope":`+c.scope+`}`, c.status, nil), c.code, c.details)
	}
	many := make([]int64, maxUsers+1)
	for i := range many {
		many[i] = int64(i + 1)
	}
	got := e.call(t, admin, "POST", "/scope-count", protocol.NoticeScopeCountRequest{Scope: protocol.NoticeScope{Kind: "users", UserIDs: many}}, 400, nil)
	wantCode(t, got, protocol.CodeInvalidRequest, `"scope.user_ids":"too_many"`)
	wantCode(t, e.call(t, admin, "POST", "/scope-count", `{"scope":"`+strings.Repeat("a", maxBodyBytes)+`"}`, 413, nil), protocol.CodePayloadTooLarge, "")
}

func TestCheckUpload(t *testing.T) {
	e := newEnv(t)
	for user, want := range map[int64]bool{admin: true, li: true, wang: false, zhou: false} {
		if err := e.svc.CheckUpload(context.Background(), user); (err == nil) != want {
			t.Errorf("用户 %d：%v", user, err)
		}
	}
}
