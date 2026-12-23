package search

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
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
	bySetText := e.tasks(t)
	// docs 是这些任务读出来的文档：“文档 ID 版本”，正文真的能读出来。
	docs := func(tasks []*task.Task) (out []string, first document) {
		t.Helper()
		bt := &batch{tasks: tasks, errs: make([]error, len(tasks))}
		if err := e.in.loadFiles(ctx, bt, nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := e.in.loadEntries(ctx, bt); err != nil {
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
			if d.text != nil {
				text, err := d.text()
				s += fmt.Sprint(" ", text, err)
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
	want("正文抽取好了", bySetText, withText(a, 2), withText(c, 2))

	e.entriesChanged(t, a)
	tasks := e.tasks(t)
	if s := KindEntry.Summary(tasks[0].Payload); s != fmt.Sprintf("目录项 %d", a) {
		t.Errorf("任务说明 = %q", s)
	}
	doc := want("一个文件", tasks, withText(a, 2)).body.(obj)
	if doc["name"] != "a.txt" || doc["scope"] != "space" || doc["space_id"] != int64(7) || doc["recalled"] != false || len(doc["dirs"].([]int64)) != 2 ||
		doc["dirs"].([]int64)[0] != dir || doc["text"] != nil {
		t.Errorf("文档 = %v", doc)
	}
	// 目录：更新下面各级的文件；修订号变了，版本更大
	e.exec(t, "UPDATE space_entries SET trash_id = ?, rev = 3 WHERE id IN (?, ?)", dir, a, b)
	e.entriesChanged(t, dir)
	if d := want("目录", e.tasks(t), withText(a, 8), fmt.Sprintf("space-%d 7", b)); d.body.(obj)["recalled"] != true {
		t.Errorf("回收站里的文档 = %v", d.body)
	}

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
	want("彻底删除的", e.tasks(t), fmt.Sprintf("space-%d 删除", a), withText(c, 2))
	fixed := &batch{}
	if err := e.in.loadBroken(ctx, files, fixed, map[string][]int{}, [][]byte{[]byte(entryKey(a)), []byte(entryKey(c))}); err != nil || len(fixed.docs) != 2 ||
		fixed.docs[0].id != entryKey(c) || fixed.docs[1].body != nil {
		t.Errorf("补写 = %v，%v", fixed.docs, err)
	}

	e.entriesChanged(t) // 没有要更新的
	e.entriesChanged(t, make([]int64, entryBatch+1)...)
	if n := len(e.tasks(t)); n != 2 {
		t.Errorf("%d 个目录项分成 %d 个任务", entryBatch+1, n)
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
	if res, err := e.runReindex(t); err != nil || res.Stats["docs_indexed"] != int64(2) {
		t.Errorf("重建 = %+v，%v", res, err)
	}
	if d := e.source(t, files, entryKey(a)); d["text"] != "锅炉房巡检" {
		t.Errorf("重建以后 = %v", d)
	}
}
