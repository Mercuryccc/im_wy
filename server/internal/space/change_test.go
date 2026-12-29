package space

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 影响搜索结果的写操作都安排建索引，并且让受影响的文件的 rev 变大；不影响的（建目录、目录改名）不安排。
func TestOnChange(t *testing.T) {
	e := newEnv(t)
	var got []int64
	e.svc.onChange = func(_ context.Context, _ *db.Queries, ids []int64) error { got = append(got, ids...); return nil }
	e.svc.onMoveDir = func(_ context.Context, _ *db.Queries, dir int64) error { got = append(got, -dir); return nil }
	sp := e.spaceID(t, wang, protocol.SpaceListQuery{Kind: protocol.SpaceKindPersonal})
	rev := func(id int64) (n int64) {
		t.Helper()
		e.one(t, &n, "SELECT rev FROM space_entries WHERE id = ?", id)
		return n
	}
	last := map[int64]int64{}
	step := func(name string, do func(), want []int64, bumped ...int64) {
		t.Helper()
		got = nil
		if do(); !slices.Equal(got, want) {
			t.Errorf("%s：安排建索引的 = %v，应为 %v", name, got, want)
		}
		for _, id := range bumped {
			if n := rev(id); n <= last[id] {
				t.Errorf("%s：%d 的 rev = %d，没有变大", name, id, n)
			}
			last[id] = rev(id)
		}
	}
	post := func(path, body string) func() {
		return func() { t.Helper(); e.call(t, wang, "POST", fmt.Sprintf("/%d%s", sp, path), body, 200, nil) }
	}
	rename := func(id int64, name string) func() {
		return func() {
			t.Helper()
			e.call(t, wang, "PATCH", fmt.Sprintf("/%d/entries/%d", sp, id), fmt.Sprintf(`{"name": %q}`, name), 200, nil)
		}
	}
	var a, b, f int64
	step("建目录", func() { a, b = e.mkdir(t, wang, sp, 0, "甲"), e.mkdir(t, wang, sp, 0, "乙") }, nil)
	got = nil
	put := func(parent int64, name, data string, want int) int64 {
		t.Helper()
		out, _ := e.add(t, wang, sp, parent, e.upload(t, wang, sp, name, data), "", want)
		return out.ID
	}
	f = put(a, "1.txt", "one", 201)
	if !slices.Equal(got, []int64{f}) {
		t.Errorf("上传：安排建索引的 = %v", got)
	}
	last[f] = rev(f)
	step("新版本", func() { put(a, "1.txt", "two", 200) }, []int64{f}, f)
	step("恢复旧版本", post(fmt.Sprintf("/entries/%d/versions/1/restore", f), ""), []int64{f}, f)
	step("文件改名", rename(f, "2.txt"), []int64{f}, f)
	step("目录改名", rename(a, "丙"), nil)
	step("移动文件", post(fmt.Sprintf("/entries/%d/move", f), fmt.Sprintf(`{"parent_id": %d}`, b)), []int64{f}, f)
	step("移动目录", post(fmt.Sprintf("/entries/%d/move", b), fmt.Sprintf(`{"parent_id": %d}`, a)), []int64{-b}, f)
	step("删除目录", func() { e.del(t, wang, sp, a) }, []int64{a}, f)
	step("恢复目录", post(fmt.Sprintf("/trash/%d/restore", a), ""), []int64{a}, f)
	step("删除文件", func() { e.del(t, wang, sp, f) }, []int64{f}, f)
	step("恢复文件", post(fmt.Sprintf("/trash/%d/restore", f), ""), []int64{f}, f)

	// 安排不上时整个操作回滚
	e.svc.onChange = func(context.Context, *db.Queries, []int64) error { return errors.New("写不进 outbox") }
	e.call(t, wang, "DELETE", fmt.Sprintf("/%d/entries/%d", sp, f), "", 500, nil)
	if rev(f) != last[f] {
		t.Error("没安排上建索引却删除了")
	}
	e.svc.onChange = func(_ context.Context, _ *db.Queries, ids []int64) error { got = append(got, ids...); return nil }

	e.del(t, wang, sp, a)
	step("彻底删除目录", func() { e.call(t, wang, "DELETE", fmt.Sprintf("/%d/trash/%d", sp, a), "", 204, nil) }, []int64{f})
	g := put(0, "3.txt", "three", 201)
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", wang)
	step("删除空间", func() { e.call(t, admin, "DELETE", fmt.Sprintf("/%d", sp), "", 204, nil) }, []int64{g})
}
