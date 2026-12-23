package space

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// names 列出目录里的名称，按 limit 一页一页取完。
func (e *env) names(t *testing.T, user, space int64, query string) []string {
	t.Helper()
	out := []string{}
	cursor := ""
	for {
		var resp protocol.SpaceEntriesResponse
		e.call(t, user, "GET", fmt.Sprintf("/%d/entries?%s&cursor=%s", space, query, cursor), "", 200, &resp)
		for _, x := range resp.Items {
			out = append(out, x.Name)
		}
		if cursor = resp.NextCursor; cursor == "" {
			return out
		}
	}
}

func TestEntries(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	dir := e.put(t, sp, 0, "技术方案", -1, 1)
	e.put(t, sp, 0, "B 目录", -1, 5)
	e.put(t, sp, 0, "a.txt", 30, 3)
	e.put(t, sp, 0, "C.txt", 10, 4)
	big := e.put(t, sp, 0, "b.docx", 500, 2)
	sub := e.put(t, sp, dir, "2026", -1, 6)
	e.put(t, sp, dir, "计划.xlsx", 5, 7)
	gone := e.put(t, sp, 0, "删掉的.txt", 1, 9)
	e.exec(t, "UPDATE space_entries SET trash_id = id, name_key = NULL, deleted_at = ? WHERE id = ?", t0, gone)

	for q, want := range map[string][]string{
		"":                                {"B 目录", "技术方案", "C.txt", "a.txt", "b.docx"},
		"order=asc":                       {"技术方案", "B 目录", "b.docx", "a.txt", "C.txt"},
		"sort=name":                       {"B 目录", "技术方案", "a.txt", "b.docx", "C.txt"},
		"sort=size":                       {"技术方案", "B 目录", "b.docx", "a.txt", "C.txt"},
		"sort=size&order=asc":             {"B 目录", "技术方案", "C.txt", "a.txt", "b.docx"},
		fmt.Sprintf("parent_id=%d", dir):  {"2026", "计划.xlsx"},
		fmt.Sprintf("parent_id=%d&", sub): {},
	} {
		for _, limit := range []string{"", "&limit=1", "&limit=2", "&limit=5"} {
			if got := e.names(t, wang, sp, q+limit); !slices.Equal(got, want) {
				t.Errorf("%s%s = %v，应为 %v", q, limit, got, want)
			}
		}
	}

	var resp protocol.SpaceEntriesResponse
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries?sort=name", sp), "", 200, &resp)
	d, f := resp.Items[1], resp.Items[3]
	if resp.DirCount != 2 || resp.FileCount != 3 || resp.MyPerm != "readwrite" || len(resp.Path) != 0 ||
		d.DirCount != 1 || d.FileCount != 1 || d.File != nil || d.UpdatedBy.DisplayName != "李娜" ||
		f.File == nil || f.File.ID != 7500 || f.File.Size != 500 || f.File.Name != "b.docx" || !strings.Contains(f.File.Mime, "wordprocessingml") || f.Version != 1 {
		t.Errorf("列表 = %+v", resp)
	}
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries?parent_id=%d", sp, sub), "", 200, &resp)
	if want := []protocol.SpacePathItem{{ID: dir, Name: "技术方案"}, {ID: sub, Name: "2026"}}; !slices.Equal(resp.Path, want) {
		t.Errorf("path = %+v", resp.Path)
	}
	var one protocol.SpaceEntry
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", sp, sub), "", 200, &one)
	if one.Path == nil || len(*one.Path) != 1 || (*one.Path)[0].ID != dir || one.MyPerm != "readwrite" ||
		one.Link != fmt.Sprintf("http://example.com/spaces/%d/entries/%d", sp, sub) {
		t.Errorf("详情 = %+v", one)
	}
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", sp, big), "", 200, &one)
	if one.Path == nil || len(*one.Path) != 0 {
		t.Errorf("根目录下的 path 应为空数组：%+v", one.Path)
	}

	for _, q := range []string{"sort=x", "order=x", "limit=0x", "limit=201", "limit=-1", "cursor=x"} {
		wantCode(t, e.call(t, wang, "GET", fmt.Sprintf("/%d/entries?%s", sp, q), "", 400, nil), protocol.CodeInvalidRequest)
	}
	// 不是成员、文件当目录、回收站里的、别的空间的，都是 not_found
	mine := e.spaceID(t, wang, personal)
	for _, c := range []struct {
		user int64
		path string
	}{
		{qian, fmt.Sprintf("/%d/entries", sp)}, {qian, fmt.Sprintf("/%d/entries/%d", sp, big)},
		{wang, fmt.Sprintf("/%d/entries?parent_id=%d", sp, big)}, {wang, fmt.Sprintf("/%d/entries/%d", sp, gone)},
		{wang, fmt.Sprintf("/%d/entries/%d", mine, big)}, {wang, fmt.Sprintf("/%d/entries?parent_id=%d", mine, dir)},
		{wang, fmt.Sprintf("/%d/entries/x", sp)}, {wang, "/99999/entries"},
	} {
		wantCode(t, e.call(t, c.user, "GET", c.path, "", 404, nil), protocol.CodeNotFound)
	}
}

// 被共享的人只看得到共享的文件夹和其中的内容，路径从共享的文件夹开始；嵌套共享按较大的权限。
func TestSharedEntries(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, li, personal)
	top := e.put(t, sp, 0, "上级", -1, 1)
	a := e.put(t, sp, top, "资料", -1, 1)
	b := e.put(t, sp, a, "内层", -1, 1)
	f := e.put(t, sp, b, "说明.txt", 5, 1)
	other := e.put(t, sp, top, "其他.txt", 5, 1)
	e.share(t, sp, a, qian, "view")
	e.share(t, sp, b, qian, "edit")
	e.share(t, sp, b, wang, "view")
	e.share(t, sp, a, chen, "edit") // 已停用

	var list protocol.SpaceEntriesResponse
	var one protocol.SpaceEntry
	e.call(t, qian, "GET", fmt.Sprintf("/%d/entries?parent_id=%d", sp, a), "", 200, &list)
	if list.MyPerm != "view" || !slices.Equal(list.Path, []protocol.SpacePathItem{{ID: a, Name: "资料"}}) {
		t.Errorf("外层 = %+v", list)
	}
	e.call(t, qian, "GET", fmt.Sprintf("/%d/entries/%d", sp, f), "", 200, &one)
	if one.MyPerm != "edit" || !slices.Equal(*one.Path, []protocol.SpacePathItem{{ID: a, Name: "资料"}, {ID: b, Name: "内层"}}) {
		t.Errorf("嵌套共享 = %+v %+v", one, one.Path)
	}
	e.call(t, qian, "GET", fmt.Sprintf("/%d/entries/%d", sp, a), "", 200, &one)
	if len(*one.Path) != 0 || one.ShareCount != 0 {
		t.Errorf("共享的文件夹自己 = %+v %+v", one, one.Path)
	}
	e.call(t, li, "GET", fmt.Sprintf("/%d/entries/%d", sp, a), "", 200, &one)
	if len(*one.Path) != 1 || one.ShareCount != 2 || one.MyPerm != "admin" {
		t.Errorf("主人看到的 = %+v %+v", one, one.Path)
	}
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d", sp, f), "", 200, nil)

	check := func(user int64, paths ...string) {
		t.Helper()
		for _, p := range paths {
			wantCode(t, e.call(t, user, "GET", fmt.Sprintf("/%d", sp)+p, "", 404, nil), protocol.CodeNotFound)
		}
	}
	item := func(id int64) string { return fmt.Sprintf("/entries/%d", id) }
	check(qian, "", "/entries", item(top), item(other), fmt.Sprintf("/entries?parent_id=%d", top))
	check(wang, item(a), item(top))
	check(zhao, item(a), item(f))
	check(chen, item(a))
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", li) // 主人停用后谁都看不到
	check(qian, item(a), item(f))
	check(li, item(a), "/entries")
}
