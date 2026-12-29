package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/es"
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

func (e *env) searchNotices(t *testing.T, user int64, params string) (*protocol.SearchNoticesResponse, string) {
	t.Helper()
	r := gin.New()
	NewHandler(NewService(e.conn, e.x, e.store, nil), func(*gin.Context) {}, func(*gin.Context) int64 { return user }).Register(r)
	code, body := get(r, "/api/v1/search/notices?"+params)
	if code != 200 {
		var f struct{ Err protocol.Error }
		_ = json.Unmarshal(body, &f)
		return nil, strconv.Itoa(code) + " " + f.Err.Code
	}
	var res protocol.SearchNoticesResponse
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	return &res, ""
}

// foundNotices 是搜到的公告 ID，按返回的顺序。
func (e *env) foundNotices(t *testing.T, user int64, params string) []int64 {
	t.Helper()
	res, fail := e.searchNotices(t, user, params)
	if fail != "" {
		t.Fatalf("搜 %s：%s", params, fail)
	}
	out := []int64{}
	for _, it := range res.Items {
		out = append(out, it.NoticeID)
	}
	return out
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
	if len(bt.errs) != 5 || bt.errs[4] == nil || !slices.Equal(ids, []int64{a, b, half}) || len(bt.docs) != 2 || !slices.Equal(bt.owner[1], []int{1, 2}) { // b 有两个任务，只写一次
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

// 索引返回的内容不可信：不是接收人的、撤回的、没发布完的都要在 MySQL 复核时去掉。Elasticsearch 用假的代替。
func TestNoticeRecheck(t *testing.T) {
	e := &env{conn: mysqltest.New(t)}
	mine := e.notice(t, 5, "评审安排", "<p>三楼</p>", 1)
	other := e.notice(t, 5, "评审安排", "<p>三楼</p>", 2)
	gone := e.notice(t, 5, "评审安排", "<p>三楼</p>", 1)
	e.recallNotice(t, gone)
	half := e.notice(t, 5, "评审安排", "<p>三楼</p>", 1)
	e.exec(t, "UPDATE announcements SET status = 'publishing' WHERE id = ?", half)
	var asked []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked, _ = io.ReadAll(r.Body)
		var hits []obj
		for _, id := range []int64{mine, other, gone, half} {
			hits = append(hits, obj{"_id": strconv.FormatInt(id, 10), "sort": []int64{1, id},
				"highlight": obj{"title": []string{"\uE000评审\uE001安排"}, "text": []string{"\uE000三楼\uE001"}}})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(obj{"hits": obj{"total": obj{"value": 4, "relation": "eq"}, "hits": hits}})
	}))
	defer srv.Close()
	e.x = NewIndex(es.New(srv.URL, "", ""), "")

	res, fail := e.searchNotices(t, 1, "q=评审+三楼")
	if fail != "" || len(res.Items) != 1 {
		t.Fatalf("接收人搜到 %+v，%s", res, fail)
	}
	if it := res.Items[0]; it.NoticeID != mine || it.Title != "评审安排" || show(it.TitleHighlight) != "[评审]安排" || !it.Important || it.PublisherID != 5 ||
		len(it.BodyHighlights) != 1 || show(it.BodyHighlights[0]) != "[三楼]" || !it.PublishedAt.Equal(noticeT0.Add(time.Minute)) {
		t.Errorf("命中 = %+v", it)
	}
	for _, part := range []string{`{"term":{"readers":1}}`, `{"term":{"recalled":false}}`} {
		if !bytes.Contains(asked, []byte(part)) {
			t.Errorf("查询 %s 里没有 %s", asked, part)
		}
	}
	if got := e.foundNotices(t, 5, "q=评审"); !slices.Equal(got, []int64{mine, other}) {
		t.Errorf("发布人搜到 %v", got)
	}
	e.x = nil // 没有设置 Elasticsearch
	if _, fail := e.searchNotices(t, 1, "q=评审"); fail != "503 unavailable" {
		t.Errorf("搜索关闭时 = %s", fail)
	}
	if _, fail := e.searchNotices(t, 1, "q=&sort=x"); fail != "400 invalid_request" {
		t.Errorf("参数不对时 = %s", fail)
	}
}

// ---- 下面对着真实的 MySQL 和 Elasticsearch ----

func TestSearchNotices(t *testing.T) {
	e := newEnv(t)
	if got := e.foundNotices(t, 1, "q=评审"); len(got) != 0 {
		t.Errorf("还没有公告时 = %v", got)
	}
	a := e.notice(t, 5, "元旦放假安排", "<p>锅炉房<strong>照常</strong>巡检</p>", 1, 2)
	b := e.notice(t, 5, "巡检通知", "<p>元旦前完成</p>", 1)
	c := e.notice(t, 6, "巡检、巡检", "<p>巡检</p>", 2)
	e.index(t)
	want := func(name string, got []int64, want ...int64) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v，应为 %v", name, got, want)
		}
	}
	want("接收人，按时间", e.foundNotices(t, 1, "q=巡检"), b, a)
	want("只搜到自己收到的", e.foundNotices(t, 2, "q=巡检"), c, a)
	want("发布人", e.foundNotices(t, 5, "q=巡检"), b, a)
	want("无关的人", e.foundNotices(t, 9, "q=巡检"))
	want("标题和正文各有一个词", e.foundNotices(t, 1, "q=放假+锅炉房"), a)
	want("按相关度", e.foundNotices(t, 2, "sort=relevance&q=巡检"), c, a)
	want("起始时间", e.foundNotices(t, 1, "q=巡检&from="+url.QueryEscape(noticeT0.Add(2*time.Minute).Format(time.RFC3339))), b)
	res, _ := e.searchNotices(t, 1, "q=巡检&limit=1")
	want("第二页", e.foundNotices(t, 1, "q=巡检&limit=1&cursor="+res.NextCursor), a)
	res, _ = e.searchNotices(t, 1, "q=锅炉房")
	if len(res.Items) != 1 || res.Items[0].TitleHighlight != "元旦放假安排" || len(res.Items[0].BodyHighlights) != 1 ||
		show(res.Items[0].BodyHighlights[0]) != "[锅炉房]照常巡检" {
		t.Errorf("片段 = %+v", res)
	}

	e.recallNotice(t, a)
	want("刚撤回、索引还没跟上", e.foundNotices(t, 1, "q=巡检"), b)
	e.index(t)
	if res, _ := e.searchNotices(t, 1, "q=巡检"); res.Total != 1 {
		t.Errorf("撤回的公告还算在总数里：%d", res.Total)
	}
}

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
