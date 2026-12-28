package space

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/file"
	"im/server/internal/protocol"
)

// blob 存一份内容，返回它的 ID。
func (e *env) blob(t *testing.T, data string) file.BlobID {
	t.Helper()
	id, wrapped, err := e.disk.PutBlob([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, created_at) VALUES (?, ?, ?, ?)", id[:], len(data), wrapped, t0)
	return id
}

func (e *env) one(t *testing.T, dst any, q string, args ...any) {
	t.Helper()
	if err := e.conn.QueryRowContext(context.Background(), q, args...).Scan(dst); err != nil {
		t.Fatalf("%s：%v", q, err)
	}
}

func TestRename(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	dir := e.mkdir(t, wang, sp, 0, "技术方案")
	e.mkdir(t, wang, sp, 0, "归档")
	f := e.put(t, sp, dir, "报告.bin", 5, 0)
	blob := e.blob(t, "hello")
	fid := e.exec(t, `INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, space_id, bound_at, created_at)
		VALUES (?, '报告.bin', 'application/octet-stream', 'user', ?, 'space', ?, ?, ?)`, blob[:], wang, sp, t0, t0)
	e.exec(t, "UPDATE space_entries SET file_id = ? WHERE id = ?", fid, f)

	var out protocol.SpaceEntry
	at := func(id int64) string { return fmt.Sprintf("/%d/entries/%d", sp, id) }
	e.call(t, li, "PATCH", at(f), `{"name": " 报告.txt "}`, 200, &out)
	if out.Name != "报告.txt" || out.File == nil || out.File.Name != "报告.txt" || out.File.Mime != "text/plain; charset=utf-8" || out.Version != 1 || out.UpdatedBy.ID != li {
		t.Errorf("改名后 = %+v %+v", out, out.File)
	}
	var name, mime, text string
	e.one(t, &name, "SELECT name FROM files WHERE id = ?", fid)
	e.one(t, &mime, "SELECT mime FROM files WHERE id = ?", fid)
	e.one(t, &text, "SELECT text_status FROM blobs WHERE id = ?", blob[:])
	if name != "报告.txt" || mime != "text/plain; charset=utf-8" || text != "pending" { // 改成文本的名称后补排正文抽取
		t.Errorf("文件记录 = %s %s %s", name, mime, text)
	}
	e.call(t, li, "PATCH", at(f), `{"name": "报告.TXT"}`, 200, nil) // 只改大小写
	err := e.call(t, wang, "PATCH", at(dir), `{"name": "归档"}`, 409, nil)
	if wantCode(t, err, protocol.CodeSpaceNameExists); err.Details["suggested_name"] != "归档 (1)" {
		t.Errorf("details = %v", err.Details)
	}
	wantCode(t, e.call(t, wang, "PATCH", at(dir), `{"name": "a?"}`, 400, nil), protocol.CodeInvalidRequest)
	wantCode(t, e.call(t, qian, "PATCH", at(dir), `{"name": "x"}`, 404, nil), protocol.CodeNotFound)
	if last := e.audits[len(e.audits)-1]; last.Action != "space.rename" || last.Role != "" || !strings.HasPrefix(last.Target, "space_entry:") ||
		!strings.HasSuffix(last.Summary, "空间：把“报告.txt”改名为“报告.TXT”") || last.Detail["from_name"] != "报告.txt" || last.Detail["name"] != "报告.TXT" {
		t.Errorf("操作日志 = %+v", last)
	}
}

func TestMove(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	a := e.mkdir(t, wang, sp, 0, "a")
	b := e.mkdir(t, wang, sp, a, "b")
	c := e.mkdir(t, wang, sp, b, "c")
	f := e.put(t, sp, c, "x.txt", 5, 0)
	d := e.mkdir(t, wang, sp, 0, "d")
	e.flush()
	move := func(user, id, parent int64, want int, out any) protocol.Error {
		t.Helper()
		return e.call(t, user, "POST", fmt.Sprintf("/%d/entries/%d/move", sp, id), fmt.Sprintf(`{"parent_id": %d}`, parent), want, out)
	}
	var out protocol.SpaceEntry
	move(wang, b, d, 200, &out)
	if out.ParentID != d || out.DirCount != 1 {
		t.Errorf("移动后 = %+v", out)
	}
	if got, want := e.flush(), []string{fmt.Sprintf("[9 17 19 21 50] [%d %d]", a, d)}; !slices.Equal(got, want) {
		t.Errorf("推送 = %v，应为 %v", got, want)
	}
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", sp, f), "", 200, &out)
	if want := []protocol.SpacePathItem{{ID: d, Name: "d"}, {ID: b, Name: "b"}, {ID: c, Name: "c"}}; !slices.Equal(*out.Path, want) {
		t.Errorf("下级的路径 = %+v", *out.Path)
	}
	move(wang, b, d, 200, nil) // 移到原来的目录，不算修改
	if got := e.flush(); len(got) != 0 {
		t.Errorf("没有变化时的推送 = %v", got)
	}
	for _, x := range []struct {
		id, to int64
		reason string
	}{{d, d, "inside_self"}, {d, c, "inside_self"}} {
		if err := move(wang, x.id, x.to, 400, nil); fmt.Sprint(err.Details["fields"]) != "map[parent_id:"+x.reason+"]" {
			t.Errorf("%d → %d = %v", x.id, x.to, err)
		}
	}
	e.mkdir(t, wang, sp, a, "B")
	if err := move(wang, b, a, 409, nil); err.Code != protocol.CodeSpaceNameExists || err.Details["suggested_name"] != "b (1)" {
		t.Errorf("同名 = %+v", err)
	}
	wantCode(t, move(wang, b, 99999, 404, nil), protocol.CodeNotFound)
	wantCode(t, move(wang, b, f, 404, nil), protocol.CodeNotFound)
	wantCode(t, move(qian, b, 0, 404, nil), protocol.CodeNotFound)

	// b、c 两级移到第 19 级目录下超过 20 级；文件可以放进第 20 级目录
	parent := int64(0)
	var deep []int64
	for i := range maxDepth {
		parent = e.mkdir(t, wang, sp, parent, fmt.Sprintf("第%d级", i+1))
		deep = append(deep, parent)
	}
	if err := move(wang, b, deep[18], 400, nil); fmt.Sprint(err.Details["fields"]) != "map[parent_id:too_deep]" {
		t.Errorf("太深 = %v", err)
	}
	move(wang, b, deep[17], 200, nil)
	move(wang, f, deep[19], 200, nil)
}

// 目录连同内容作为一项进回收站，名称让出来，其中的共享一并删除；之前单独删除的仍是单独的一项。
func TestDelete(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, li, personal)
	top := e.mkdir(t, li, sp, 0, "上级")
	a := e.mkdir(t, li, sp, top, "资料")
	b := e.mkdir(t, li, sp, a, "内层")
	f1 := e.put(t, sp, b, "1.txt", 1, 0)
	f2, _ := e.putFile(t, li, sp, b, "2.txt", "ab")
	e.share(t, sp, a, qian, "edit")
	e.share(t, sp, b, wang, "view")
	path := func(id int64) string { return fmt.Sprintf("/%d/entries/%d", sp, id) }

	wantCode(t, e.call(t, wang, "DELETE", path(f1), "", 403, nil), protocol.CodeSpaceReadOnly)
	for _, m := range [][2]string{{"DELETE", ""}, {"PATCH", `{"name": "x"}`}} { // 不能动共享给自己的文件夹本身
		wantCode(t, e.call(t, qian, m[0], path(a), m[1], 403, nil), protocol.CodeForbidden)
	}
	wantCode(t, e.call(t, qian, "POST", path(a)+"/move", fmt.Sprintf(`{"parent_id": %d}`, b), 403, nil), protocol.CodeForbidden)
	wantCode(t, e.call(t, qian, "POST", path(b)+"/move", fmt.Sprintf(`{"parent_id": %d}`, top), 404, nil), protocol.CodeNotFound)
	for _, id := range []int64{b, f2} { // 里面的能改名，只读的人不能
		var out protocol.SpaceEntry
		if e.call(t, qian, "PATCH", path(id), fmt.Sprintf(`{"name": "改过%d"}`, id), 200, &out); out.Name != fmt.Sprintf("改过%d", id) {
			t.Errorf("改名后 = %+v", out)
		}
		wantCode(t, e.call(t, wang, "PATCH", path(id), `{"name": "x"}`, 403, nil), protocol.CodeSpaceReadOnly)
	}
	e.call(t, qian, "PATCH", path(b), `{"name": "内层"}`, 200, nil)
	e.call(t, qian, "DELETE", path(f1), "", 204, nil)
	e.flush()
	e.call(t, li, "DELETE", path(a), "", 204, nil)

	var lost []int64
	for _, p := range e.pushes {
		if p.d == (protocol.SpaceUpdatedEvent{Kind: "space_updated", SpaceID: sp}) {
			lost = append(lost, p.users...)
		}
	}
	slices.Sort(lost)
	if !slices.Equal(lost, []int64{wang, qian}) {
		t.Errorf("失去共享的人 = %v", lost)
	}
	for _, id := range []int64{a, b, f1, f2} {
		for _, u := range []int64{li, qian, wang} {
			wantCode(t, e.call(t, u, "GET", path(id), "", 404, nil), protocol.CodeNotFound)
		}
	}
	var n int
	if e.one(t, &n, "SELECT COUNT(*) FROM space_shares"); n != 0 {
		t.Errorf("还有 %d 条共享", n)
	}
	var where string
	e.one(t, &where, `SELECT CONCAT_WS(',', (SELECT original_path FROM space_entries WHERE id = ?),
		(SELECT original_path FROM space_entries WHERE id = ?),
		(SELECT GROUP_CONCAT(trash_id ORDER BY id) FROM space_entries WHERE space_id = ?))`, a, f1, sp)
	if want := fmt.Sprintf("上级,上级 / 资料 / 内层,%d,%d,%d,%d", a, a, f1, a); where != want {
		t.Errorf("回收站 = %s，应为 %s", where, want)
	}
	e.mkdir(t, li, sp, top, "资料") // 名称已经让出来
	wantCode(t, e.call(t, li, "DELETE", path(a), "", 404, nil), protocol.CodeNotFound)
	if last := e.audits[len(e.audits)-2]; last.Action != "space.delete" || last.Detail["name"] != "资料" {
		t.Errorf("操作日志 = %+v", last)
	}
}
