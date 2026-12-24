package space

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// quotas 列出全部空间的“名称 状态 已用/容量”，按 limit 一页一页取完。
func (e *env) quotas(t *testing.T, query string, limit int) []string {
	t.Helper()
	out := []string{}
	for cursor := ""; ; {
		var resp protocol.SpaceQuotaListResponse
		e.call(t, admin, "GET", fmt.Sprintf("/quotas?limit=%d&cursor=%s&%s", limit, cursor, query), "", 200, &resp)
		for _, x := range resp.Items {
			if x.MyPerm != "" {
				t.Errorf("%s 带了 my_perm", x.Name)
			}
			if (x.OwnerUsername != "") != (x.Kind == protocol.SpaceKindPersonal) {
				t.Errorf("%s 的主人工号 = %q", x.Name, x.OwnerUsername)
			}
			out = append(out, fmt.Sprintf("%s %s %d/%d", x.Name, x.State, x.UsedBytes, x.QuotaBytes))
		}
		if cursor = resp.NextCursor; cursor == "" {
			return out
		}
	}
}

func TestQuotas(t *testing.T) {
	e := newEnv(t)
	dept, mine, his := e.spaceID(t, wang, dept3), e.spaceID(t, wang, personal), e.spaceID(t, qian, personal)
	var own protocol.Space
	if e.call(t, wang, "GET", fmt.Sprintf("/%d", mine), "", 200, &own); own.OwnerUsername != "" {
		t.Errorf("本人看自己的空间也带了工号：%+v", own)
	}
	e.putFile(t, wang, dept, 0, "a.txt", "aaaaa")
	e.putFile(t, wang, mine, 0, "b.txt", "bb")
	e.putFile(t, qian, his, 0, "c.txt", "cc")
	set := func(space int64, quota int) {
		t.Helper()
		var out protocol.Space
		if e.call(t, admin, "PUT", fmt.Sprintf("/%d/quota", space), fmt.Sprintf(`{"quota_bytes": %d}`, quota), 200, &out); out.QuotaBytes != int64(quota) || out.MyPerm != "" {
			t.Errorf("调容量 = %+v", out)
		}
	}
	set(dept, 10)
	last := e.pushes[len(e.pushes)-1]
	if slices.Sort(last.users); !slices.Equal(last.users, []int64{wang, zhang, wu, li, zhao}) || last.d != (protocol.SpaceUpdatedEvent{Kind: "space_updated", SpaceID: dept}) {
		t.Errorf("推送 = %+v", last)
	}
	if a := e.audits[len(e.audits)-1]; a.Action != "space.set_quota" || a.Role != protocol.AuditActorSysadmin || !strings.HasPrefix(a.Target, "space:") || a.Detail["from_bytes"] != int64(deptQuota) || a.Detail["to_bytes"] != int64(10) {
		t.Errorf("操作日志 = %+v", a)
	}
	set(mine, 0) // 可以小于已用，之后的上传被拒绝
	set(his, 1)
	late := e.upload(t, wang, dept, "小.txt", "1")
	e.putFile(t, wang, dept, 0, "大.txt", "12345")
	set(dept, 9)
	_, full := e.add(t, wang, dept, 0, late, "", 409)
	wantCode(t, full, protocol.CodeSpaceQuotaExceeded)

	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", qian)
	top := []string{"王强的个人空间 active 2/0", "钱敏的个人空间 owner_disabled 2/1", "信息技术部空间 active 10/9"}
	all := e.quotas(t, "", 200)
	if len(all) < 4 || !slices.Equal(all[:3], top) {
		t.Errorf("全部空间 = %v", all)
	}
	for _, limit := range []int{1, 2, 50} {
		if got := e.quotas(t, "", limit); !slices.Equal(got, all) {
			t.Errorf("limit=%d：%v，应为 %v", limit, got, all)
		}
	}
	for q, want := range map[string][]string{"state=owner_disabled": top[1:2], "kind=personal": top[:2], "keyword=%E7%8E%8B": top[:1], "kind=group": {}} {
		if got := e.quotas(t, q, 50); !slices.Equal(got, want) {
			t.Errorf("%s = %v，应为 %v", q, got, want)
		}
	}
	for _, q := range []string{"?kind=x", "?state=x", "?limit=201", "?cursor=x"} {
		wantCode(t, e.call(t, admin, "GET", "/quotas"+q, "", 400, nil), protocol.CodeInvalidRequest)
	}
	quota := fmt.Sprintf("/%d/quota", dept)
	wantCode(t, e.call(t, admin, "PUT", quota, `{"quota_bytes": -1}`, 400, nil), protocol.CodeInvalidRequest)
	wantCode(t, e.call(t, admin, "PUT", quota, `{}`, 400, nil), protocol.CodeInvalidRequest)
	wantCode(t, e.call(t, admin, "PUT", "/9999/quota", `{"quota_bytes": 1}`, 404, nil), protocol.CodeNotFound)
	for _, u := range []int64{wang, li, zhao} { // 部门管理员也不行
		wantCode(t, e.call(t, u, "GET", "/quotas", "", 403, nil), protocol.CodeForbidden)
		wantCode(t, e.call(t, u, "PUT", quota, `{"quota_bytes": 1}`, 403, nil), protocol.CodeForbidden)
		wantCode(t, e.call(t, u, "DELETE", "/9999", "", 403, nil), protocol.CodeForbidden)
	}
}

func TestDeleteSpace(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, "项目周会", wang, qian, zhang)
	var g protocol.Space
	e.call(t, wang, "POST", "", fmt.Sprintf(`{"conv_id": %d}`, conv), 201, &g)
	dir := e.mkdir(t, wang, g.ID, 0, "资料")
	f, id := e.putFile(t, qian, g.ID, dir, "a.txt", "one")
	e.add(t, qian, g.ID, dir, e.upload(t, qian, g.ID, "a.txt", "two!"), "", 200)
	gone, _ := e.putFile(t, wang, g.ID, 0, "b.txt", "b")
	e.del(t, wang, g.ID, gone)
	e.call(t, wang, "PATCH", fmt.Sprintf("/%d/members/%d", g.ID, zhang), `{"perm": "readonly"}`, 200, nil)
	dept := e.spaceID(t, wang, dept3)
	_, keep := e.putFile(t, wang, dept, 0, "留着.txt", "one") // 内容和 a.txt 相同，各有各的记录
	path := fmt.Sprintf("/%d", g.ID)

	err := e.call(t, admin, "DELETE", path, "", 409, nil)
	if wantCode(t, err, protocol.CodeConflict); err.Details["state"] != "active" {
		t.Errorf("details = %v", err.Details)
	}
	e.exec(t, "UPDATE conversation_members SET status = 'dissolved' WHERE conv_id = ?", conv)
	wantCode(t, e.call(t, wang, "DELETE", path, "", 403, nil), protocol.CodeForbidden)
	e.flush()
	e.pushes, e.now = nil, t0.Add(time.Hour)
	e.call(t, admin, "DELETE", path, "", 204, nil)
	if len(e.pushes) != 1 || !slices.Equal(e.pushes[0].users, []int64{wang}) {
		t.Errorf("推送 = %+v", e.pushes)
	}
	a := e.audits[len(e.audits)-1]
	if a.Action != "space.delete_space" || a.Detail["name"] != "项目周会群空间" || a.Detail["state"] != "group_dissolved" || a.Detail["files"] != int64(3) || a.Detail["freed_bytes"] != int64(8) {
		t.Errorf("操作日志 = %+v", a)
	}
	var left string
	e.one(t, &left, `SELECT CONCAT_WS(',', (SELECT COUNT(*) FROM space_entries), (SELECT COUNT(*) FROM space_file_versions), (SELECT COUNT(*) FROM files),
		(SELECT COUNT(*) FROM space_acl), (SELECT COUNT(*) FROM spaces WHERE kind = 'group'))`)
	if left != "1,1,1,0,0" || len(e.readers(t, id)) != 0 || len(e.readers(t, keep)) == 0 {
		t.Errorf("剩下 = %s", left)
	}
	wantCode(t, e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", g.ID, f), "", 404, nil), protocol.CodeNotFound)
	wantCode(t, e.call(t, admin, "DELETE", path, "", 404, nil), protocol.CodeNotFound)

	// 停用账号的个人空间连同共享一起删除；重新启用后是新的空空间
	mine := e.spaceID(t, qian, personal)
	d := e.mkdir(t, qian, mine, 0, "共享")
	e.share(t, mine, d, wang, "view")
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", qian)
	e.call(t, admin, "DELETE", fmt.Sprintf("/%d", mine), "", 204, nil)
	e.org(t, "UPDATE users SET status = 'active' WHERE id = ?", qian)
	if again := e.spaceID(t, qian, personal); again == mine || len(e.names(t, qian, again, "")) != 0 {
		t.Errorf("重新启用后的空间 = %d", again)
	}
	var shares int
	if e.one(t, &shares, "SELECT COUNT(*) FROM space_shares"); shares != 0 {
		t.Errorf("还剩 %d 条共享", shares)
	}
}

// 删除部门时，有内容（含回收站）的部门空间不删，空的一并删掉。
func TestRemoveDept(t *testing.T) {
	e := newEnv(t)
	remove := func(dept int64) int {
		t.Helper()
		n, err := e.svc.RemoveDept(context.Background(), e.svc.q, dept)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := remove(3); n != 0 {
		t.Errorf("没有建过空间 = %d", n)
	}
	id := e.spaceID(t, zhang, protocol.SpaceListQuery{DeptID: 3})
	dir := e.mkdir(t, zhang, id, 0, "资料")
	e.call(t, zhang, "DELETE", fmt.Sprintf("/%d/entries/%d", id, dir), "", 204, nil)
	if n := remove(3); n != 1 {
		t.Errorf("回收站里有一项 = %d", n)
	}
	e.exec(t, "DELETE FROM space_entries WHERE space_id = ?", id)
	e.exec(t, "INSERT INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?)", id, wang, t0)
	var left int
	if n := remove(3); n != 0 {
		t.Errorf("空的 = %d", n)
	}
	if e.one(t, &left, "SELECT (SELECT COUNT(*) FROM spaces WHERE id = ?) + (SELECT COUNT(*) FROM space_acl WHERE space_id = ?)", id, id); left != 0 {
		t.Errorf("还剩 %d 行", left)
	}
}

// 部门的成员或管理员变化后，只通知建过空间的部门。
func TestDeptsChanged(t *testing.T) {
	e := newEnv(t)
	id := e.spaceID(t, zhang, protocol.SpaceListQuery{DeptID: 3})
	e.pushes = nil
	e.svc.DeptsChanged(context.Background(), []int64{3, 99}, []int64{zhang})
	e.svc.DeptsChanged(context.Background(), nil, []int64{zhang})
	if len(e.pushes) != 1 || !slices.Equal(e.pushes[0].users, []int64{zhang}) ||
		e.pushes[0].d != (protocol.SpaceUpdatedEvent{Kind: protocol.EventSpaceUpdated, SpaceID: id}) {
		t.Errorf("推送 = %+v", e.pushes)
	}
}

func TestGroupChanged(t *testing.T) {
	e := newEnv(t)
	conv, other := e.group(t, "项目周会", wang, qian), e.group(t, "没开群空间", wang, qian)
	var g protocol.Space
	e.call(t, wang, "POST", "", fmt.Sprintf(`{"conv_id": %d}`, conv), 201, &g)
	e.pushes = nil
	e.svc.GroupChanged(context.Background(), other, []int64{wang})
	e.svc.GroupChanged(context.Background(), conv, []int64{qian})
	if len(e.pushes) != 1 || !slices.Equal(e.pushes[0].users, []int64{qian}) || e.pushes[0].d != (protocol.SpaceUpdatedEvent{Kind: "space_updated", SpaceID: g.ID}) {
		t.Errorf("推送 = %+v", e.pushes)
	}
}

func TestNames(t *testing.T) {
	e := newEnv(t)
	var sp protocol.Space
	e.call(t, wang, "POST", "", fmt.Sprintf(`{"conv_id": %d}`, e.group(t, "项目周会", wang, qian)), 201, &sp)
	dept, mine := e.spaceID(t, wang, dept3), e.spaceID(t, wang, personal)
	got, err := e.svc.Names(context.Background(), []int64{sp.ID, dept, mine, 99999})
	if err != nil || len(got) != 3 || got[sp.ID] != "项目周会群空间" || !strings.HasSuffix(got[dept], "空间") || !strings.HasSuffix(got[mine], "的个人空间") {
		t.Errorf("空间名称 = %q，%v", got, err)
	}
	if got, err := e.svc.Names(context.Background(), nil); err != nil || len(got) != 0 {
		t.Errorf("没有空间时 = %q，%v", got, err)
	}
}
