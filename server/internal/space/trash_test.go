package space

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"im/server/internal/protocol"
	"im/server/internal/settings"
	"im/server/internal/task"
)

// trash 列出回收站：“名称@原来的目录”，按 limit 一页一页取完。
func (e *env) trash(t *testing.T, user, space int64, limit int) []string {
	t.Helper()
	out := []string{}
	for cursor := ""; ; {
		var resp protocol.SpaceTrashResponse
		e.call(t, user, "GET", fmt.Sprintf("/%d/trash?limit=%d&cursor=%s", space, limit, cursor), "", 200, &resp)
		for _, x := range resp.Items {
			out = append(out, x.Entry.Name+"@"+x.OriginalPath)
		}
		if cursor = resp.NextCursor; cursor == "" {
			return out
		}
	}
}

func (e *env) del(t *testing.T, user, space, id int64) {
	t.Helper()
	e.call(t, user, "DELETE", fmt.Sprintf("/%d/entries/%d", space, id), "", 204, nil)
}

func TestTrash(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	a := e.mkdir(t, wang, sp, 0, "技术方案")
	b := e.mkdir(t, wang, sp, a, "2026")
	f1, id1 := e.putFile(t, wang, sp, b, "1.txt", "one")
	f2, _ := e.putFile(t, wang, sp, b, "2.txt", "two")
	f3, _ := e.putFile(t, wang, sp, 0, "3.txt", "three")
	e.del(t, wang, sp, f1)
	e.now = t0.Add(time.Minute) // 同一时刻删除的按 ID
	e.del(t, li, sp, b)
	e.del(t, li, sp, f3)
	want := []string{"3.txt@", "2026@技术方案", "1.txt@技术方案 / 2026"}
	for _, limit := range []int{1, 2, 50} {
		if got := e.trash(t, wang, sp, limit); !slices.Equal(got, want) {
			t.Errorf("limit=%d：%v，应为 %v", limit, got, want)
		}
	}
	var resp protocol.SpaceTrashResponse
	e.call(t, wang, "GET", fmt.Sprintf("/%d/trash", sp), "", 200, &resp)
	if d := resp.Items[1]; d.Entry.ID != b || d.Entry.FileCount != 1 || d.DeletedBy.ID != li || !d.DeletedAt.Equal(e.now) || !d.PurgeAt.Equal(e.now.Add(30*24*time.Hour)) {
		t.Errorf("回收站里的目录 = %+v", d)
	}
	if n := e.used(t, sp); n != 11 {
		t.Errorf("回收站里的也算已用：%d", n)
	}

	restore := func(user, id int64, body string, want int) (out protocol.SpaceEntry, err protocol.Error) {
		t.Helper()
		err = e.call(t, user, "POST", fmt.Sprintf("/%d/trash/%d/restore", sp, id), body, want, &out)
		return out, err
	}
	// 原目录还在回收站里：恢复到根目录
	if out, _ := restore(zhang, f1, "", 200); out.ParentID != 0 || out.UpdatedBy.ID != zhang || out.File.ID != id1 {
		t.Errorf("恢复到根目录 = %+v", out)
	}
	if r := e.readers(t, id1); len(r) != 5 {
		t.Errorf("恢复后能读的人 = %v", r)
	}
	// 上级目录期间被移动过：恢复到移动后的位置，其中的内容一起恢复
	c := e.mkdir(t, wang, sp, 0, "归档")
	e.call(t, wang, "POST", fmt.Sprintf("/%d/entries/%d/move", sp, a), fmt.Sprintf(`{"parent_id": %d}`, c), 200, nil)
	_, err := restore(wang, f2, "", 404) // 随目录删除的不能单独恢复
	wantCode(t, err, protocol.CodeNotFound)
	e.mkdir(t, wang, sp, a, "2026")
	_, err = restore(wang, b, "", 409)
	if wantCode(t, err, protocol.CodeSpaceNameExists); err.Details["suggested_name"] != "2026 (1)" {
		t.Errorf("恢复时同名 = %v", err.Details)
	}
	wantCode(t, e.call(t, wang, "POST", fmt.Sprintf("/%d/trash/%d/restore", sp, b), `{"name": "a/b"}`, 400, nil), protocol.CodeInvalidRequest)
	if out, _ := restore(wang, b, `{"name": "2026 旧"}`, 200); out.ParentID != a || out.Name != "2026 旧" || out.FileCount != 1 {
		t.Errorf("恢复目录 = %+v", out)
	}
	var one protocol.SpaceEntry
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", sp, f2), "", 200, &one)
	if fmt.Sprint(*one.Path) != fmt.Sprintf("[{%d 归档} {%d 技术方案} {%d 2026 旧}]", c, a, b) {
		t.Errorf("恢复后的路径 = %v", *one.Path)
	}
	if out, _ := restore(wang, f3, `{"name": "3.md"}`, 200); out.File.Name != "3.md" {
		t.Errorf("恢复时改名 = %+v", out.File)
	}
	if got := e.trash(t, wang, sp, 50); len(got) != 0 {
		t.Errorf("全部恢复后 = %v", got)
	}

	// 只读成员看不到回收站，被共享的人和不是成员的人当作不存在
	e.exec(t, "INSERT INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?)", sp, wu, t0)
	e.del(t, wang, sp, f3)
	mine := e.spaceID(t, wang, personal)
	inner := e.mkdir(t, wang, mine, 0, "共享")
	e.share(t, mine, inner, qian, "edit")
	for _, m := range [][2]string{{"GET", "/trash"}, {"POST", fmt.Sprintf("/trash/%d/restore", f3)}} {
		wantCode(t, e.call(t, wu, m[0], fmt.Sprintf("/%d%s", sp, m[1]), "", 403, nil), protocol.CodeSpaceReadOnly)
		wantCode(t, e.call(t, qian, m[0], fmt.Sprintf("/%d%s", sp, m[1]), "", 404, nil), protocol.CodeNotFound)
		wantCode(t, e.call(t, qian, m[0], fmt.Sprintf("/%d%s", mine, m[1]), "", 404, nil), protocol.CodeNotFound)
	}
}

// 移动后上级目录变深，恢复目录会超过 20 级时恢复到根目录。
func TestRestoreTooDeep(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, personal)
	p := e.mkdir(t, wang, sp, 0, "p")
	x := e.mkdir(t, wang, sp, p, "x")
	y := e.mkdir(t, wang, sp, x, "y")
	e.del(t, wang, sp, x)
	parent := int64(0)
	for i := range maxDepth - 2 {
		parent = e.mkdir(t, wang, sp, parent, fmt.Sprintf("第%d级", i+1))
	}
	e.call(t, wang, "POST", fmt.Sprintf("/%d/entries/%d/move", sp, p), fmt.Sprintf(`{"parent_id": %d}`, parent), 200, nil)
	var out protocol.SpaceEntry
	e.call(t, wang, "POST", fmt.Sprintf("/%d/trash/%d/restore", sp, x), "", 200, &out)
	if out.ParentID != 0 || out.DirCount != 1 {
		t.Errorf("恢复后 = %+v", out)
	}
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", sp, y), "", 200, &out)
	if len(*out.Path) != 1 {
		t.Errorf("下级的路径 = %v", *out.Path)
	}
}

// 彻底删除只有空间管理员能做：目录项、全部版本和文件记录都删掉，腾出容量；之前单独删除的下级不连带删。
func TestPurge(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	a := e.mkdir(t, wang, sp, 0, "a")
	e.putFile(t, wang, sp, a, "1.txt", "one")
	f2, _ := e.putFile(t, wang, sp, a, "2.txt", "second")
	f3, id3 := e.putFile(t, wang, sp, 0, "3.txt", "3")
	e.add(t, wang, sp, 0, e.upload(t, wang, sp, "3.txt", "33"), "", 200)
	keep, _ := e.putFile(t, wang, sp, 0, "留着.txt", "keep")
	for _, id := range []int64{f2, a, f3} {
		e.now = e.now.Add(time.Minute)
		e.del(t, wang, sp, id)
	}
	e.flush()
	path := fmt.Sprintf("/%d/trash", sp)
	item := func(id int64) string { return fmt.Sprintf("%s/%d", path, id) }
	wantCode(t, e.call(t, wang, "DELETE", item(a), "", 403, nil), protocol.CodeForbidden)
	wantCode(t, e.call(t, wang, "DELETE", path, "", 403, nil), protocol.CodeForbidden)
	wantCode(t, e.call(t, qian, "DELETE", item(a), "", 404, nil), protocol.CodeNotFound)
	wantCode(t, e.call(t, li, "DELETE", item(keep), "", 404, nil), protocol.CodeNotFound) // 不在回收站里
	e.call(t, li, "DELETE", item(a), "", 204, nil)
	if n := e.used(t, sp); n != 13 {
		t.Errorf("已用 = %d，应为 13", n)
	}
	if got := e.trash(t, li, sp, 50); !slices.Equal(got, []string{"3.txt@", "2.txt@a"}) {
		t.Errorf("回收站 = %v", got)
	}
	last := e.pushes[len(e.pushes)-1]
	if slices.Sort(last.users); !slices.Equal(last.users, []int64{wang, zhang, wu, li, zhao}) || last.d != (protocol.SpaceUpdatedEvent{Kind: "space_updated", SpaceID: sp}) {
		t.Errorf("推送 = %+v", last)
	}
	var resp protocol.SpaceEmptyTrashResponse
	e.call(t, li, "DELETE", path, "", 200, &resp)
	if resp.PurgedCount != 2 || resp.FreedBytes != 9 || e.used(t, sp) != 4 {
		t.Errorf("清空 = %+v，已用 %d", resp, e.used(t, sp))
	}
	var left string
	e.one(t, &left, "SELECT CONCAT_WS(',', (SELECT COUNT(*) FROM space_entries), (SELECT COUNT(*) FROM space_file_versions), (SELECT COUNT(*) FROM files))")
	if left != "1,1,1" || len(e.readers(t, id3)) != 0 {
		t.Errorf("剩下 = %s", left)
	}
	var names []string
	for _, a := range e.audits[len(e.audits)-2:] {
		names = append(names, fmt.Sprint(a.Action, a.Detail["freed_bytes"]))
	}
	if !slices.Equal(names, []string{"space.purge3", "space.empty_trash9"}) {
		t.Errorf("操作日志 = %v", names)
	}
}

// 每日任务只清理满 30 天的。
func TestPurgeExpired(t *testing.T) {
	e := newEnv(t)
	sp, mine := e.spaceID(t, wang, dept3), e.spaceID(t, wang, personal)
	for i := range purgeBatch + 5 {
		id, _ := e.putFile(t, wang, sp, 0, fmt.Sprintf("%d.txt", i), "x")
		e.exec(t, "UPDATE space_entries SET trash_id = id, name_key = NULL, deleted_at = ?, deleted_by = ? WHERE id = ?", t0, wang, id)
	}
	dir := e.mkdir(t, wang, mine, 0, "目录")
	e.putFile(t, wang, mine, dir, "a.txt", "aa")
	e.del(t, wang, mine, dir)
	fresh, _ := e.putFile(t, wang, mine, 0, "b.txt", "bbb")
	e.now = t0.Add(time.Hour)
	e.del(t, wang, mine, fresh)

	run := func() map[string]any {
		t.Helper()
		res, err := e.svc.purgeExpired(context.Background(), task.NewJobRun(e.conn, 1))
		if err != nil || res.Partial {
			t.Fatalf("%+v，%v", res, err)
		}
		return res.Stats
	}
	e.now = t0.Add(trashKeep - time.Millisecond)
	e.audits = nil
	if st := run(); st["items_purged"] != 0 || len(e.audits) != 0 {
		t.Errorf("没到期就清理了 %v，日志 %+v", st, e.audits)
	}
	e.now = t0.Add(trashKeep)
	if st := run(); st["items_purged"] != purgeBatch+6 || st["bytes_freed"] != int64(purgeBatch+7) || st["spaces"] != 2 {
		t.Errorf("清理 = %v", st)
	}
	if a := e.audits; len(a) != 1 || a[0].Action != "space.trash_purge" || a[0].Role != protocol.AuditActorSystem || a[0].ActorID != 0 || a[0].Detail["items_purged"] != purgeBatch+6 {
		t.Errorf("清理的日志 = %+v", a)
	}
	if e.used(t, sp) != 0 || e.used(t, mine) != 3 {
		t.Errorf("已用 = %d、%d", e.used(t, sp), e.used(t, mine))
	}
	if got := e.trash(t, wang, mine, 50); !slices.Equal(got, []string{"b.txt@"}) {
		t.Errorf("没到期的 = %v", got)
	}
}

// 后台改了默认容量，只影响之后新建的空间；回收站天数在下一次清理时按新值算。
func TestSettings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	old := e.spaceID(t, wang, personal)
	st := settings.DefaultMessages()
	st.PersonalSpaceQuota, st.DeptSpaceQuota, st.GroupSpaceQuota, st.TrashKeepDays = 1000, 3000, 2000, 7
	if _, err := settings.New(e.conn).SetMessages(ctx, admin, st); err != nil {
		t.Fatal(err)
	}
	if sp := e.get(t, wang, old); sp.QuotaBytes != personalQuota {
		t.Errorf("已有空间的容量变成 %d", sp.QuotaBytes)
	}
	if sp := e.get(t, qian, e.spaceID(t, qian, personal)); sp.QuotaBytes != 1000 {
		t.Errorf("新个人空间 = %d", sp.QuotaBytes)
	}
	if sp := e.get(t, qian, e.spaceID(t, qian, protocol.SpaceListQuery{DeptID: 4})); sp.QuotaBytes != 3000 {
		t.Errorf("新部门空间 = %d", sp.QuotaBytes)
	}
	conv := e.group(t, "群", wang, wu)
	if sp, err := e.svc.Open(ctx, Actor{UserID: wang}, conv); err != nil || sp.QuotaBytes != 2000 {
		t.Errorf("新群空间 = %+v，%v", sp, err)
	}
	if keep, err := e.svc.trashKeep(ctx); err != nil || keep != 7*24*time.Hour {
		t.Errorf("回收站保留 %v，%v", keep, err)
	}
}
