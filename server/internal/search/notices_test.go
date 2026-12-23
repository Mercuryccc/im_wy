package search

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// noticeT0 早就过了，对账时不受测试运行的时间影响。
var noticeT0 = t0.AddDate(-1, 0, 0)

// notice 写一条已发布的公告和它的接收人，并像 im-server 那样安排建索引；第 n 条晚 n 分钟。
func (e *env) notice(t *testing.T, publisher int64, title, body string, readers ...int64) int64 {
	t.Helper()
	e.seq++
	res, err := e.conn.Exec(`INSERT INTO announcements (title, summary, body, attachments, scope, scope_kind, important, publisher_id,
		publish_dept_id, status, recipient_count, published_at) VALUES (?, '', ?, '[]', '{}', 'users', TRUE, ?, 1, 'published', ?, ?)`,
		title, body, publisher, len(readers), noticeT0.Add(time.Duration(e.seq)*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	for _, u := range readers {
		e.exec(t, "INSERT INTO announcement_recipients (ann_id, user_id, need_ack) VALUES (?, ?, TRUE)", id, u)
	}
	e.noticeChanged(t, id)
	return id
}

func (e *env) noticeChanged(t *testing.T, id int64) {
	t.Helper()
	if err := NoticeChanged(context.Background(), db.New(e.conn), id); err != nil {
		t.Fatal(err)
	}
}

func (e *env) recallNotice(t *testing.T, id int64) {
	t.Helper()
	e.exec(t, "UPDATE announcements SET recalled_at = ? WHERE id = ?", t0, id)
	e.noticeChanged(t, id)
}

// 只要 MySQL：任务读出来的文档，和对账时应有的数量、版本。
func TestNoticeDocuments(t *testing.T) {
	ctx := context.Background()
	e := &env{conn: mysqltest.New(t)}
	e.in = NewIndexer(e.conn, nil, nil, nil, nil)
	a := e.notice(t, 5, "元旦\uE000安排", "<p>放假 <strong>1</strong>天</p><p>值班见附件</p>", 1, 2)
	b := e.notice(t, 5, "撤回的", "<p>正文</p>", 1)
	e.recallNotice(t, b)
	half := e.notice(t, 5, "没发布完的", "<p>正文</p>", 1)
	e.exec(t, "UPDATE announcements SET status = 'publishing' WHERE id = ?", half)
	tasks := append(e.tasks(t), &task.Task{Kind: KindNotice.Name, Payload: json.RawMessage(`{"notice":0}`)})
	if s := KindNotice.Summary(tasks[0].Payload); s != fmt.Sprintf("公告 %d", a) {
		t.Errorf("任务说明 = %q", s)
	}
	bt := &batch{tasks: tasks, errs: make([]error, len(tasks))}
	want, ids := noticeTasks(bt)
	if err := e.in.loadNotices(ctx, bt, want, ids); err != nil {
		t.Fatal(err)
	}
	if len(bt.errs) != 5 || bt.errs[4] == nil || !slices.Equal(ids, []int64{a, b, half}) || len(bt.docs) != 3 { // b 有两个任务
		t.Fatalf("错误 %v，公告 %v，%d 份文档", bt.errs, ids, len(bt.docs))
	}
	body := bt.docs[0].body.(obj)
	if body["title"] != "元旦安排" || body["text"] != "放假 1天 值班见附件" || body["recalled"] != false || !reflect.DeepEqual(body["readers"], []int64{1, 2, 5}) {
		t.Errorf("文档 = %v", body)
	}
	if d := bt.docs[1]; d.version != 2 || d.body.(obj)["recalled"] != true {
		t.Errorf("撤回后的文档 = %+v", d)
	}

	to := noticeT0.Add(time.Hour)
	days, err := e.in.wantDays(ctx, notices, time.Time{}, to)
	if err != nil || !reflect.DeepEqual(days, map[string]tally{"2026-01-11": {total: 2, recalled: 1}}) {
		t.Errorf("每天应有 %v，%v", days, err)
	}
	states, err := e.in.wantStates(ctx, notices, noticeT0, to)
	if err != nil || len(states) != 2 || states[strconv.FormatInt(a, 10)].version != 1 || states[strconv.FormatInt(b, 10)].version != 2 {
		t.Errorf("应有的版本 %v，%v", states, err)
	}
	fixed := &batch{}
	key := []byte(strconv.FormatInt(b, 10))
	if err := e.in.loadBroken(ctx, notices, fixed, map[string][]int{string(key): {0}}, [][]byte{key}); err != nil || len(fixed.docs) != 1 {
		t.Errorf("补写 = %v，%v", fixed.docs, err)
	}
	next := e.in.allNotices()
	if docs, more, err := next(ctx); err != nil || !more || len(docs) != 2 {
		t.Errorf("重建读到 %d 份，%v，%v", len(docs), more, err)
	}
	if _, more, err := next(ctx); err != nil || more {
		t.Errorf("读完以后 = %v，%v", more, err)
	}
}

// ---- 下面对着真实的 MySQL 和 Elasticsearch ----

func TestIndexNotices(t *testing.T) {
	e := newEnv(t)
	a := e.notice(t, 5, "元旦放假安排", "<p>锅炉房照常巡检</p>", 1, 2)
	b := e.notice(t, 5, "巡检通知", "<p>元旦前完成</p>", 1)
	e.index(t)
	doc := func(id int64) map[string]any { t.Helper(); return e.source(t, notices, strconv.FormatInt(id, 10)) }
	if d := doc(a); d["title"] != "元旦放假安排" || d["text"] != "锅炉房照常巡检" || d["recalled"] != false || fmt.Sprint(d["readers"]) != "[1 2 5]" {
		t.Errorf("文档 = %v", d)
	}
	e.recallNotice(t, a)
	e.index(t)
	if d := doc(a); d["recalled"] != true {
		t.Errorf("撤回后的文档 = %v", d)
	}

	// 对账：任务丢了的补上
	c := e.notice(t, 5, "补发的巡检安排", "<p>正文</p>", 1)
	e.recallNotice(t, b)
	e.tasks(t)
	res := e.runReconcile(t)
	if it := item(t, res, e.x.indexName(notices, allPeriod, 0)); it.Action != protocol.MonitorReconcileRepaired || it.Missing != 1 || it.MySQLCount != 3 ||
		res.Stats["repaired"] != int64(2) {
		t.Errorf("对账 = %+v，%+v", it, res)
	}
	if doc(c) == nil || doc(b)["recalled"] != true {
		t.Errorf("对账以后 = %v，%v", doc(c), doc(b))
	}
	// 重建
	if res, err := e.runReindex(t); err != nil || res.Stats["docs_indexed"] != int64(3) {
		t.Fatalf("重建 = %+v，%v", res, err)
	}
	if doc(a) == nil || doc(b) == nil || doc(c) == nil {
		t.Error("重建以后缺了公告")
	}
}
