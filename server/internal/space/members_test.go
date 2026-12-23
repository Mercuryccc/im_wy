package space

import (
	"fmt"
	"slices"
	"testing"

	"im/server/internal/protocol"
)

// members 列出成员：“姓名:权限”，按 limit 一页一页取完。
func (e *env) members(t *testing.T, user, space int64, query string, limit int) []string {
	t.Helper()
	out := []string{}
	for cursor := ""; ; {
		var resp protocol.SpaceMembersResponse
		e.call(t, user, "GET", fmt.Sprintf("/%d/members?limit=%d&cursor=%s&%s", space, limit, cursor, query), "", 200, &resp)
		for _, m := range resp.Items {
			out = append(out, m.User.DisplayName+":"+m.Perm)
		}
		if cursor = resp.NextCursor; cursor == "" {
			return out
		}
	}
}

func TestMembers(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, li, dept3)
	set := func(user, target int64, perm string, want int) protocol.Error {
		t.Helper()
		return e.call(t, user, "PATCH", fmt.Sprintf("/%d/members/%d", sp, target), fmt.Sprintf(`{"perm": %q}`, perm), want, nil)
	}
	set(li, wu, "readonly", 200)
	if last := e.pushes[len(e.pushes)-1]; !slices.Equal(last.users, []int64{wu}) || last.d != (protocol.SpaceUpdatedEvent{Kind: "space_updated", SpaceID: sp}) {
		t.Errorf("推送 = %+v", last)
	}
	if last := e.audits[len(e.audits)-1]; last.Action != "space.set_perm" || last.Detail["user_id"] != int64(wu) || last.Detail["perm"] != "readonly" {
		t.Errorf("操作日志 = %+v", last)
	}
	n := len(e.pushes)
	set(li, wu, "readonly", 200) // 没有变化不推
	if len(e.pushes) != n {
		t.Error("没有变化也推了")
	}
	all := []string{"李娜:admin", "赵磊:admin", "吴昊:readonly", "王强:readwrite", "张伟:readwrite"}
	for _, limit := range []int{1, 2, 50} {
		if got := e.members(t, zhao, sp, "", limit); !slices.Equal(got, all) {
			t.Errorf("limit=%d：%v", limit, got)
		}
	}
	for q, want := range map[string][]string{
		"perm=readonly": {"吴昊:readonly"}, "keyword=wq": {"王强:readwrite"}, "keyword=ZHANG": {"张伟:readwrite"}, "keyword=t0021": {"李娜:admin"},
		"keyword=%E5%BC%A0": {"张伟:readwrite"}, "keyword=wq&perm=admin": {},
	} {
		if got := e.members(t, li, sp, q, 50); !slices.Equal(got, want) {
			t.Errorf("%s = %v，应为 %v", q, got, want)
		}
	}
	var one protocol.Space
	if e.call(t, wu, "GET", fmt.Sprintf("/%d", sp), "", 200, &one); one.MyPerm != "readonly" {
		t.Errorf("设为只读后 = %s", one.MyPerm)
	}
	// 调离部门后保留只读设置，再回来仍是只读
	e.org(t, "UPDATE user_departments SET dept_id = 4 WHERE user_id = ?", wu)
	wantCode(t, set(li, wu, "readwrite", 404), protocol.CodeNotFound)
	e.org(t, "UPDATE user_departments SET dept_id = 32 WHERE user_id = ?", wu)
	if got := e.members(t, li, sp, "keyword=wuhao", 50); !slices.Equal(got, []string{"吴昊:readonly"}) {
		t.Errorf("再加入后 = %v", got)
	}
	set(li, wu, "readwrite", 200)
	if e.call(t, wu, "GET", fmt.Sprintf("/%d", sp), "", 200, &one); one.MyPerm != "readwrite" {
		t.Errorf("恢复读写后 = %s", one.MyPerm)
	}

	wantCode(t, set(li, zhao, "readonly", 403), protocol.CodeForbidden) // 空间管理员
	wantCode(t, set(li, li, "readonly", 403), protocol.CodeForbidden)
	wantCode(t, set(wang, wu, "readonly", 403), protocol.CodeForbidden)
	wantCode(t, set(li, qian, "readonly", 404), protocol.CodeNotFound)
	wantCode(t, set(li, 99999, "readonly", 404), protocol.CodeNotFound)
	wantCode(t, set(qian, wu, "readonly", 404), protocol.CodeNotFound)
	wantCode(t, set(li, wu, "admin", 400), protocol.CodeInvalidRequest)
	path := fmt.Sprintf("/%d/members", sp)
	wantCode(t, e.call(t, wang, "GET", path, "", 403, nil), protocol.CodeForbidden)
	wantCode(t, e.call(t, admin, "GET", path, "", 404, nil), protocol.CodeNotFound) // 系统管理员没有额外权限
	for _, q := range []string{"?perm=x", "?limit=201", "?cursor=x"} {
		wantCode(t, e.call(t, li, "GET", path+q, "", 400, nil), protocol.CodeInvalidRequest)
	}
	mine := e.spaceID(t, li, personal)
	wantCode(t, e.call(t, li, "GET", fmt.Sprintf("/%d/members", mine), "", 400, nil), protocol.CodeInvalidRequest)

	// 群空间：群主是空间管理员
	conv := e.group(t, "项目周会", wang, qian, zhang)
	g := e.exec(t, "INSERT INTO spaces (kind, owner_ref, quota_bytes, created_at) VALUES ('group', ?, 100, ?)", conv, t0)
	e.call(t, wang, "PATCH", fmt.Sprintf("/%d/members/%d", g, qian), `{"perm": "readonly"}`, 200, nil)
	if got := e.members(t, wang, g, "", 50); !slices.Equal(got, []string{"王强:admin", "钱敏:readonly", "张伟:readwrite"}) {
		t.Errorf("群空间成员 = %v", got)
	}
	e.exec(t, "UPDATE conversation_members SET status = 'dissolved' WHERE conv_id = ?", conv)
	wantCode(t, e.call(t, wang, "GET", fmt.Sprintf("/%d/members", g), "", 403, nil), protocol.CodeForbidden)
}
