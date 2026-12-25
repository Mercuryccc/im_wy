package space

import (
	"encoding/base64"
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

	// b.docx 当前版本已入库；a.txt 的状态是换版本以前的；C.txt 还没排进队列
	e.exec(t, `INSERT INTO ai_index_jobs (entry_id, space_id, file_id, version, status, queued_at, updated_at)
		SELECT id, space_id, IF(id = ?, file_id, 1), 1, 'done', ?, ? FROM space_entries WHERE id = ? OR name = 'a.txt'`, big, t0, t0, big)
	var resp protocol.SpaceEntriesResponse
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries?sort=name", sp), "", 200, &resp)
	d, f := resp.Items[1], resp.Items[3]
	for i, want := range []string{"", "", "", protocol.SpaceKBDone, ""} {
		if resp.Items[i].KBStatus != want {
			t.Errorf("%s 的知识库状态 = %q", resp.Items[i].Name, resp.Items[i].KBStatus)
		}
	}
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
	if one.Path == nil || len(*one.Path) != 0 || one.KBStatus != protocol.SpaceKBDone {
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

// 名称按拼音排：同音的按名称，数字按字符比；时间、大小相同的也按这个次序。翻页中途有增删改名，没变的项不重复也不漏。
func TestEntriesByPinyin(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	want := []string{"安全", "制度", "报告.docx", "报告2.docx", "Beta.txt", "采购.docx", "第10章.docx", "第2章.docx", "反感.docx", "方案.docx", "zz.txt", "（一）.txt"}
	ids := map[string]int64{}
	for _, name := range []string{"zz.txt", "第2章.docx", "制度", "方案.docx", "报告2.docx", "（一）.txt", "Beta.txt", "安全", "采购.docx", "反感.docx", "报告.docx", "第10章.docx"} {
		size := int64(5)
		if name == "安全" || name == "制度" {
			size = -1
		}
		ids[name] = e.put(t, sp, 0, name, size, 1)
	}
	for _, q := range []string{"sort=name", "sort=updated_at&order=asc", "sort=size&order=asc"} {
		for _, limit := range []string{"", "&limit=1", "&limit=5"} {
			if got := e.names(t, wang, sp, q+limit); !slices.Equal(got, want) {
				t.Errorf("%s%s = %v，应为 %v", q, limit, got, want)
			}
		}
	}

	var p1, p2 protocol.SpaceEntriesResponse
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries?sort=name&limit=6", sp), "", 200, &p1) // 到“采购”
	rename := func(from, to string) {
		e.exec(t, "UPDATE space_entries SET name = ?, name_key = ? WHERE id = ?", to, strings.ToLower(to), ids[from])
	}
	rename("采购.docx", "资料.docx")     // 上一页的最后一项改到后面
	rename("zz.txt", "aa.txt")       // 没翻到的改到前面
	e.put(t, sp, 0, "表格.xlsx", 5, 1) // 前面新加的
	e.put(t, sp, 0, "地图.png", 5, 1)  // 后面新加的
	e.exec(t, "UPDATE space_entries SET trash_id = id, name_key = NULL WHERE id = ?", ids["报告.docx"])
	e.call(t, wang, "GET", fmt.Sprintf("/%d/entries?sort=name&cursor=%s", sp, p1.NextCursor), "", 200, &p2)
	var got []string
	for _, x := range p2.Items {
		got = append(got, x.Name)
	}
	if after := []string{"第10章.docx", "第2章.docx", "地图.png", "反感.docx", "方案.docx", "资料.docx", "（一）.txt"}; !slices.Equal(got, after) {
		t.Errorf("第二页 = %v，应为 %v", got, after)
	}

	old := base64.RawURLEncoding.EncodeToString([]byte(`{"f":true,"s":"采购.docx","i":7}`)) // 按拼音排序以前的游标
	wantCode(t, e.call(t, wang, "GET", fmt.Sprintf("/%d/entries?sort=name&cursor=%s", sp, old), "", 400, nil), protocol.CodeInvalidRequest)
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
