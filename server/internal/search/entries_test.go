package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/file"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/space"
	"im/server/internal/task"
)

// entry 在空间 space 的 path 里建一个目录项（blob 为空时是目录），不安排建索引；文件的最后修改时间在公告之前的那天。
func (e *env) entry(t *testing.T, space int64, path, name string, blob *file.BlobID) int64 {
	t.Helper()
	e.seq++
	at := noticeT0.AddDate(0, 0, -1).Add(time.Duration(e.seq) * time.Minute)
	insert := func(q string, args ...any) int64 {
		t.Helper()
		res, err := e.conn.Exec(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	var fileID any
	if blob != nil {
		fileID = insert(`INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, space_id, bound_at, created_at)
			VALUES (?, ?, '', 'user', 1, 'space', ?, ?, ?)`, blob[:], name, space, at, at)
	}
	id := insert(`INSERT INTO space_entries (space_id, parent_id, path, is_dir, name, name_key, file_id, version, updated_by, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 1, 1, ?)`, space, e.seq, path, blob == nil, name, name, fileID, at)
	if blob != nil {
		insert("INSERT INTO space_file_versions (entry_id, version, file_id, size, created_by, created_at) VALUES (?, 1, ?, 1, 1, ?)", id, fileID, at)
	}
	return id
}

func (e *env) entriesChanged(t *testing.T, ids ...int64) {
	t.Helper()
	if err := EntriesChanged(context.Background(), db.New(e.conn), ids); err != nil {
		t.Fatal(err)
	}
}

// tree 在空间 7 里建“甲/乙/”，里面有 a.txt（有正文）、b.pdf（没有正文），根目录有 c.txt；返回目录甲和三个文件。
func (e *env) tree(t *testing.T) (dir, a, b, c int64) {
	t.Helper()
	txt, pdf := e.blob(t, "txt"), e.blob(t, "pdf")
	e.setText(t, txt, "锅炉房巡检")
	dir = e.entry(t, 7, "/", "甲", nil)
	sub := e.entry(t, 7, fmt.Sprintf("/%d/", dir), "乙", nil)
	under := fmt.Sprintf("/%d/%d/", dir, sub)
	return dir, e.entry(t, 7, under, "a.txt", &txt), e.entry(t, 7, under, "b.pdf", &pdf), e.entry(t, 7, "/", "c.txt", &txt)
}

// 只要 MySQL：各种任务读出来的文档，和对账时应有的数量、版本。
func TestEntryDocuments(t *testing.T) {
	ctx := context.Background()
	e := &env{conn: mysqltest.New(t)}
	kek, err := file.NewKEK(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if e.disk, err = file.NewDisk(t.TempDir(), kek); err != nil {
		t.Fatal(err)
	}
	e.in = NewIndexer(e.conn, nil, file.New(file.Config{DB: e.conn, Disk: e.disk}), nil, nil)
	dir, a, b, c := e.tree(t)
	bySetText := e.take(t, QueueText)
	// docs 是这些任务读出来的文档：“文档 ID 版本”，正文真的能读出来；只知道有正文、没带上的标“缺正文”。
	docs := func(tasks []*task.Task) (out []string, first document) {
		t.Helper()
		bt := &batch{tasks: tasks, errs: make([]error, len(tasks))}
		load := e.in.loadEntries
		if tasks[0].Kind == KindFile.Name {
			load, bt.many = e.in.loadTexts, map[int]bool{}
		}
		if err := load(ctx, bt); err != nil {
			t.Fatal(err)
		}
		for i, d := range bt.docs {
			if i == 0 {
				first = d
			}
			s := fmt.Sprint(d.id, " ", d.version)
			if d.body == nil {
				s = d.id + " 删除"
			}
			if d.load != nil {
				more, err := d.load()
				s += fmt.Sprint(" ", more["text"], err)
			}
			if d.bare {
				s += " 缺正文"
			}
			out = append(out, s)
		}
		slices.Sort(out)
		return out, first
	}
	want := func(name string, tasks []*task.Task, want ...string) document {
		t.Helper()
		got, first := docs(tasks)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s = %q，应为 %q", name, got, want)
		}
		return first
	}
	withText := func(id, version int64) string { return fmt.Sprintf("space-%d %d 锅炉房巡检<nil>", id, version) }
	bare := func(id, version int64) string { return fmt.Sprintf("space-%d %d 缺正文", id, version) }
	named := func(ids ...int64) []*task.Task {
		p, _ := json.Marshal(fileJob{Entries: ids})
		return []*task.Task{{Kind: KindFile.Name, Payload: p}}
	}
	want("正文抽取好了", bySetText, withText(a, 2), withText(c, 2))
	want("补这几个的正文", named(a, b, 1<<40), withText(a, 2), fmt.Sprintf("space-%d 1", b))

	e.entriesChanged(t, a)
	tasks := e.tasks(t)
	if s := KindEntry.Summary(tasks[0].Payload); s != fmt.Sprintf("目录项 %d", a) {
		t.Errorf("任务说明 = %q", s)
	}
	doc := want("一个文件", tasks, bare(a, 1)).body.(obj)
	if doc["name"] != "a.txt" || doc["scope"] != "space" || doc["space_id"] != int64(7) || doc["recalled"] != false || len(doc["dirs"].([]int64)) != 2 ||
		doc["dirs"].([]int64)[0] != dir || doc["text"] != nil {
		t.Errorf("文档 = %v", doc)
	}
	if err := DirMoved(ctx, db.New(e.conn), dir); err != nil { // 移动目录：更新搜索索引，知识库里没有位置，只补没有状态的
		t.Fatal(err)
	}
	var moved string
	if err := e.conn.QueryRow("SELECT GROUP_CONCAT(kind, ' ', payload ORDER BY id SEPARATOR '；') FROM outbox").Scan(&moved); err != nil ||
		moved != fmt.Sprintf(`search.index_entry {"entries": [%d]}；ai.kb_index {"entries": [%d], "missing": true}`, dir, dir) {
		t.Errorf("移动目录安排的任务 = %s，%v", moved, err)
	}
	e.tasks(t)
	// 目录：更新下面各级的文件；修订号变了，版本更大
	e.exec(t, "UPDATE space_entries SET trash_id = ?, rev = 3 WHERE id IN (?, ?, ?)", dir, dir, a, b)
	e.entriesChanged(t, dir)
	if d := want("目录", e.tasks(t), bare(a, 7), fmt.Sprintf("space-%d 7", b)); d.body.(obj)["recalled"] != true {
		t.Errorf("回收站里的文档 = %v", d.body)
	}
	want("补目录里的", named(a), withText(a, 8))

	to := noticeT0
	days, err := e.in.wantDays(ctx, files, time.Time{}, to)
	if err != nil || !reflect.DeepEqual(days, map[string]tally{"2026-01-10": {total: 3, recalled: 2, text: 2}}) {
		t.Errorf("每天应有 %v，%v", days, err)
	}
	states, err := e.in.wantStates(ctx, files, time.Time{}, to)
	if err != nil || len(states) != 3 || states[entryKey(a)].version != 8 || states[entryKey(b)].version != 7 || states[entryKey(c)].version != 2 {
		t.Errorf("应有的版本 %v，%v", states, err)
	}
	var n int
	for next := chain(e.in.allFiles(), e.in.allEntries()); ; {
		docs, more, err := next(ctx)
		if n += len(docs); err != nil || !more {
			break
		}
	}
	if n != 3 {
		t.Errorf("重建读到 %d 份，应为 3 份", n)
	}

	// 彻底删除以后
	e.exec(t, "DELETE FROM space_entries WHERE id = ?", a)
	e.entriesChanged(t, a, c)
	want("彻底删除的", e.tasks(t), fmt.Sprintf("space-%d 删除", a), bare(c, 1))
	fixed := &batch{}
	if err := e.in.loadBroken(ctx, files, fixed, map[string][]int{}, [][]byte{[]byte(entryKey(a)), []byte(entryKey(c))}); err != nil || len(fixed.docs) != 2 ||
		fixed.docs[0].id != entryKey(c) || fixed.docs[0].load == nil || fixed.docs[1].body != nil {
		t.Errorf("补写 = %v，%v", fixed.docs, err)
	}

	e.entriesChanged(t) // 没有要更新的
	e.entriesChanged(t, make([]int64, entryBatch+1)...)
	if n := len(e.tasks(t)); n != 2 {
		t.Errorf("%d 个目录项分成 %d 个任务", entryBatch+1, n)
	}
}

// fakeSpaces 是每个人能搜的范围；复核时只去掉已经不在的，好看出 Elasticsearch 里的过滤对不对。权限判断在 internal/space 里测。
type fakeSpaces map[int64]*space.Scope

func (f fakeSpaces) SearchScope(_ context.Context, userID, spaceID int64) (*space.Scope, error) {
	scope := f[userID]
	switch {
	case spaceID == 0 && scope == nil:
		return &space.Scope{}, nil
	case spaceID != 0 && (scope == nil || !slices.Contains(scope.Spaces, spaceID)):
		return nil, &file.Error{Status: http.StatusNotFound, Body: protocol.Error{Code: protocol.CodeNotFound}}
	case spaceID != 0:
		return &space.Scope{Spaces: []int64{spaceID}}, nil
	}
	return scope, nil
}

type fakeFound struct {
	fakeSpaces
	q *db.Queries
}

func (f fakeFound) SearchResults(ctx context.Context, userID, _ int64, ids []int64) (map[int64]space.Found, error) {
	if f.fakeSpaces[userID] == nil { // 一个空间也打不开的人
		return nil, nil
	}
	rows, err := f.q.LiveFileEntries(ctx, ids)
	out := map[int64]space.Found{}
	for _, r := range rows {
		out[r.ID] = space.Found{SpaceEntry: r, Path: "甲/乙"}
	}
	return out, err
}

func (f fakeSpaces) Names(_ context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	for _, id := range ids {
		out[id] = fmt.Sprint("空间", id)
	}
	return out, nil
}

func (f fakeSpaces) SearchResults(context.Context, int64, int64, []int64) (map[int64]space.Found, error) {
	return nil, nil
}

func (e *env) foundEntries(t *testing.T, user int64, params string) []int64 {
	t.Helper()
	res, fail := e.searchFiles(t, user, "scope=space&"+params)
	if fail != "" {
		t.Fatalf("搜 %s：%s", params, fail)
	}
	out := []int64{}
	for _, it := range res.Items {
		out = append(out, it.EntryID)
	}
	return out
}

// 用假的 Elasticsearch：查询带上权限过滤，结果按 MySQL 复核、补上位置。
func TestSpaceFilesRecheck(t *testing.T) {
	e := &env{conn: mysqltest.New(t)}
	blob := file.BlobID{1}
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, thumb_status, created_at) VALUES (?, 1, 'x', 'none', ?)", blob[:], noticeT0)
	a := e.entry(t, 7, "/3/", "巡检.pdf", &blob)
	gone := e.entry(t, 7, "/3/", "巡检.pdf", &blob)
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", gone)
	e.spaces = fakeFound{fakeSpaces{1: {Spaces: []int64{7}, Folders: []int64{3}}, 2: {}}, db.New(e.conn)}
	var asked []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked, _ = io.ReadAll(r.Body)
		var hits []obj
		for _, id := range []int64{a, gone} {
			hits = append(hits, obj{"_id": entryKey(id), "sort": []int64{1, id},
				"highlight": obj{"name": []string{"\uE000巡检\uE001.pdf"}, "text": []string{"每周\uE000巡检\uE001"}}})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(obj{"hits": obj{"total": obj{"value": 2, "relation": "eq"}, "hits": hits}})
	}))
	defer srv.Close()
	e.x = NewIndex(es.New(srv.URL, "", ""), "")

	res, fail := e.searchFiles(t, 1, "scope=space&q=巡检")
	if fail != "" || len(res.Items) != 1 {
		t.Fatalf("搜到 %+v，%s", res, fail)
	}
	if it := res.Items[0]; it.EntryID != a || it.SpaceID != 7 || it.Path != "甲/乙" || it.File.ID == 0 || it.File.Name != "巡检.pdf" ||
		it.File.Mime != "application/pdf" || it.ModifiedBy != 1 || it.ModifiedAt == nil || show(it.NameHighlight) != "[巡检].pdf" ||
		len(it.ContentHighlights) != 1 || it.ConvID != 0 {
		t.Errorf("命中 = %+v", it)
	}
	for _, part := range []string{`{"term":{"scope":"space"}}`, `{"term":{"recalled":false}}`, `{"terms":{"space_id":[7]}}`, `{"terms":{"dirs":[3]}}`} {
		if !bytes.Contains(asked, []byte(part)) {
			t.Errorf("查询 %s 里没有 %s", asked, part)
		}
	}
	asked = nil
	if got := e.foundEntries(t, 2, "q=巡检"); len(got) != 0 || asked != nil {
		t.Errorf("什么都看不到的人搜到 %v，查询 %s", got, asked)
	}
	if _, fail := e.searchFiles(t, 1, "scope=space&space_id=8&q=巡检"); fail != "404 not_found" {
		t.Errorf("无权访问的空间 = %s", fail)
	}
	e.x = nil // 没有设置 Elasticsearch
	if _, fail := e.searchFiles(t, 1, "scope=space&q=巡检"); fail != "503 unavailable" {
		t.Errorf("搜索关闭时 = %s", fail)
	}
}

// ---- 下面对着真实的 MySQL 和 Elasticsearch ----

func TestIndexEntries(t *testing.T) {
	e := newEnv(t)
	dir, a, b, c := e.tree(t)
	e.entriesChanged(t, dir, c)
	e.index(t)
	if d := e.source(t, files, entryKey(a)); d["text"] != "锅炉房巡检" || d["name"] != "a.txt" || len(d["dirs"].([]any)) != 2 {
		t.Errorf("文档 = %v", d)
	}
	if e.source(t, files, entryKey(b)) == nil || e.source(t, files, entryKey(dir)) != nil {
		t.Error("应当只有文件进索引")
	}
	index := e.x.indexName(files, allPeriod, 0)
	if it := item(t, e.runReconcile(t), index); it.Action != protocol.MonitorReconcileOK || it.ESCount != 3 {
		t.Errorf("对账 = %+v", it)
	}

	// 任务丢了：改名的文件修改时间换了一天，不能被当成多余的删掉；彻底删除的去掉
	e.exec(t, "UPDATE space_entries SET name = '新的.txt', rev = rev + 1, updated_at = updated_at + INTERVAL 3 DAY WHERE id = ?", c)
	e.exec(t, "DELETE FROM space_entries WHERE id = ?", b)
	res := e.runReconcile(t)
	if it := item(t, res, index); it.Action != protocol.MonitorReconcileRepaired || res.Partial {
		t.Errorf("对账 = %+v，%+v", it, res)
	}
	if d := e.source(t, files, entryKey(c)); d["name"] != "新的.txt" || d["text"] != "锅炉房巡检" {
		t.Errorf("改名的 = %v", d)
	}
	if e.source(t, files, entryKey(b)) != nil {
		t.Error("彻底删除的还在索引里")
	}
	if it := item(t, e.runReconcile(t), index); it.Action != protocol.MonitorReconcileOK || it.ESCount != 2 {
		t.Errorf("修好以后 = %+v", it)
	}
	if res, err := e.runReindex(t); err != nil || res.Stats["docs_indexed"] != int64(4) { // 2 个文件，知识库也是 2 份
		t.Errorf("重建 = %+v，%v", res, err)
	}
	if d := e.source(t, files, entryKey(a)); d["text"] != "锅炉房巡检" {
		t.Errorf("重建以后 = %v", d)
	}
}

func TestSearchSpaceFiles(t *testing.T) {
	e := newEnv(t)
	dir, a, b, c := e.tree(t)
	e.entriesChanged(t, dir, c)
	e.index(t)
	e.spaces = fakeFound{fakeSpaces{1: {Spaces: []int64{7}}, 2: {Folders: []int64{dir}}, 3: {Spaces: []int64{8}}}, db.New(e.conn)}
	want := func(name string, got []int64, want ...int64) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v，应为 %v", name, got, want)
		}
	}
	want("能访问空间的人，正文", e.foundEntries(t, 1, "q=锅炉房"), c, a)
	want("只共享了文件夹", e.foundEntries(t, 2, "q=锅炉房"), a)
	want("文件名", e.foundEntries(t, 2, "q=b.pdf"), b)
	want("别的空间的人", e.foundEntries(t, 3, "q=锅炉房"))
	want("只搜一个空间", e.foundEntries(t, 1, "space_id=7&q=锅炉房"), c, a)
	res, _ := e.searchFiles(t, 1, "scope=space&q=锅炉房&limit=1")
	want("第二页", e.foundEntries(t, 1, "q=锅炉房&limit=1&cursor="+res.NextCursor), a)
	if len(res.Items[0].ContentHighlights) != 1 || show(res.Items[0].ContentHighlights[0]) != "[锅炉房]巡检" {
		t.Errorf("片段 = %+v", res.Items[0])
	}
	if res, _ := e.searchFiles(t, 1, "scope=chat&q=锅炉房"); len(res.Items) != 0 {
		t.Errorf("聊天文件里混进了文件库的 = %+v", res.Items)
	}
	e.exec(t, "UPDATE space_entries SET trash_id = ?, rev = rev + 1 WHERE id = ?", a, a)
	e.entriesChanged(t, a)
	e.index(t)
	if res, _ := e.searchFiles(t, 1, "scope=space&q=锅炉房"); res.Total != 1 {
		t.Errorf("回收站里的还算在总数里：%d", res.Total)
	}
}
