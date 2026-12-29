package search

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"im/server/internal/es"
	"im/server/internal/im"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

func (e *env) runReconcile(t *testing.T) task.Result {
	t.Helper()
	res, err := e.in.reconcile(context.Background(), &task.JobRun{})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		e.x.refresh(t, f)
	}
	return res
}

// item 是一次对账里某个索引的结果。
func item(t *testing.T, res task.Result, index string) protocol.MonitorReconcileItem {
	t.Helper()
	items := res.Stats["items"].([]protocol.MonitorReconcileItem)
	i := slices.IndexFunc(items, func(it protocol.MonitorReconcileItem) bool { return it.Index == index })
	if i < 0 {
		t.Fatalf("没有 %s 的结果：%+v", index, items)
	}
	return items[i]
}

// 验收：每日按月对账，缺的补写、多的删除、撤回标记没跟上的改过来；差超过 100 条并且超过 1% 时只提示重建。
func TestReconcile(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1)
	at := time.Date(2026, 11, 5, 3, 0, 0, 0, time.UTC) // 早就过了的月份，不受测试运行的时间影响
	const n = 400
	var docs []document
	for i := 1; i <= n; i++ {
		m := e.send(t, conv, 1, protocol.MsgKindText, "评审"+strconv.Itoa(i))
		m.CreatedAt = at.Add(time.Duration(i) * time.Minute)
		e.exec(t, "UPDATE messages SET created_at = ? WHERE id = ?", m.CreatedAt, m.ID[:])
		docs = append(docs, messageDocumentOf(m))
	}
	e.tasks(t)
	index := e.x.indexName(messages, "2026.11", 0)

	// 一条都没建：只提示重建，不动它
	res := e.runReconcile(t)
	if it := item(t, res, index); it.Action != protocol.MonitorReconcileReindex || it.MySQLCount != n || it.ESCount != 0 || it.Missing != n ||
		res.Stats["reindex_needed"] != 1 || res.Stats["repaired"] != int64(0) {
		t.Errorf("全缺时 = %+v，%+v", it, res)
	}

	fake := docs[0]
	fake.id = "0193ffff-0000-7000-8000-000000000001"
	e.x.mustWrite(t, append(docs[:n-1:n-1], fake)...) // 缺最后一条，多一条 MySQL 里没有的
	e.exec(t, "UPDATE messages SET recalled_at = ? WHERE seq = 7", t0)
	e.x.refresh(t, messages)
	res = e.runReconcile(t)
	if it := item(t, res, index); it.Action != protocol.MonitorReconcileRepaired || it.Missing != 1 || it.Extra != 1 || res.Stats["repaired"] != int64(3) || res.Partial {
		t.Errorf("差几条时 = %+v，%+v", it, res)
	}
	if d := e.source(t, messages, docs[n-1].id); d["text"] != "评审400" {
		t.Errorf("缺的没补上：%v", d)
	}
	if e.source(t, messages, fake.id) != nil {
		t.Error("多的没删掉")
	}
	if d := e.source(t, messages, docs[6].id); d["recalled"] != true {
		t.Errorf("撤回标记没改过来：%v", d)
	}
	res = e.runReconcile(t)
	if it := item(t, res, index); it.Action != protocol.MonitorReconcileOK || it.ESCount != n || res.Stats["repaired"] != int64(0) {
		t.Errorf("修好以后 = %+v，%+v", it, res)
	}
}

// 只有零宽字符、控制字符或空格的消息，建索引和对账都要算有文字，不然永远对不上。
func TestReconcileInvisible(t *testing.T) {
	conn := mysqltest.New(t)
	e := &env{conn: conn, store: im.NewStore(conn), in: NewIndexer(conn, nil, nil, nil, nil)}
	conv, want := e.group(t, 1), 0
	for _, text := range []string{"\u200b", "\u0001", " ", "\u00ad\ufeff", "正常的", ""} {
		if m := e.send(t, conv, 1, protocol.MsgKindText, text); indexable(m.Kind, m.ContentText) {
			want++
		}
	}
	from, to := t0.Add(-time.Hour), t0.Add(time.Hour)
	days, err := e.in.wantDays(t.Context(), messages, from, to)
	if n := days[t0.Format(time.DateOnly)].total; err != nil || want != 5 || n != int64(want) {
		t.Errorf("按天数 = %+v %v，要建索引的有 %d 条", days, err, want)
	}
	if states, err := e.in.wantStates(t.Context(), messages, from, to); err != nil || len(states) != want {
		t.Errorf("逐条看 = %d 条 %v", len(states), err)
	}
}

// 只有几条消息的月份全缺了也直接补，不用重建；这时连索引都还没有。
func TestReconcileSmallMonth(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1)
	for i := 1; i <= 3; i++ {
		m := e.send(t, conv, 1, protocol.MsgKindText, "评审"+strconv.Itoa(i))
		e.exec(t, "UPDATE messages SET created_at = '2026-10-05 03:00:00' WHERE id = ?", m.ID[:])
	}
	e.tasks(t)
	index := e.x.indexName(messages, "2026.10", 0)
	res := e.runReconcile(t)
	if it := item(t, res, index); it.Action != protocol.MonitorReconcileRepaired || it.Missing != 3 || res.Stats["repaired"] != int64(3) {
		t.Errorf("对账 = %+v，%+v", it, res)
	}
	if it := item(t, e.runReconcile(t), index); it.Action != protocol.MonitorReconcileOK || it.ESCount != 3 {
		t.Errorf("补好以后 = %+v", it)
	}
}

// 比库里最早一条消息还早的，不管有多少都直接删：保留期清理当时没能从索引里删掉的。
func TestReconcilePurgesLeft(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1)
	m := e.send(t, conv, 1, protocol.MsgKindText, "评审")
	oldest := time.Date(2026, 10, 5, 3, 0, 0, 0, time.UTC)
	e.exec(t, "UPDATE messages SET created_at = ? WHERE id = ?", oldest, m.ID[:])
	m.CreatedAt = oldest
	e.tasks(t)
	docs := []document{messageDocumentOf(m)}
	const n = 150
	for i := range n {
		docs = append(docs, msgDoc("old"+strconv.Itoa(i), oldest.AddDate(0, 0, -40).Add(time.Duration(i)*time.Minute), "过期"))
	}
	docs = append(docs, msgDoc("edge", oldest.Add(-time.Millisecond), "过期"))
	e.x.mustWrite(t, docs...)
	e.x.refresh(t, messages)
	res := e.runReconcile(t)
	if res.Stats["repaired"] != int64(n+1) || res.Stats["extra"] != int64(n+1) || res.Stats["reindex_needed"] != 0 {
		t.Errorf("对账 = %+v", res)
	}
	if e.source(t, messages, "edge") != nil || e.source(t, messages, docs[0].id) == nil {
		t.Error("过期的要删掉，还在的要留下")
	}
}

// 搜索服务连得上但不回应：很快记为没做成，不一直占着定时任务队列；模板建没建好都一样。
func TestReconcileNoReply(t *testing.T) {
	t.Parallel()
	stop := make(chan struct{})
	var quiet atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if quiet.Load() {
			<-stop
		}
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("{}"))
		}
	}))
	defer srv.Close()
	defer close(stop)
	for _, ready := range []bool{false, true} {
		x := NewIndex(es.New(srv.URL, "", ""), "")
		if quiet.Store(false); ready {
			if err := x.ensureTemplates(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		quiet.Store(true)
		s := NewIndexer(nil, x, nil, nil, nil)
		s.probeMax = 100 * time.Millisecond
		start := time.Now()
		if _, err := s.reconcile(t.Context(), &task.JobRun{}); !errors.Is(err, es.ErrUnavailable) || time.Since(start) > 5*time.Second {
			t.Errorf("模板建好 %v：%v，用了 %v", ready, err, time.Since(start))
		}
	}
}

func TestNeedsReindex(t *testing.T) {
	for _, c := range []struct {
		gap, total int64
		want       bool
	}{{1, 30, false}, {100, 100, false}, {101, 101, true}, {101, 10_100, false}, {102, 10_100, true}, {5000, 1_000_000, false}} {
		if got := needsReindex(c.gap, c.total); got != c.want {
			t.Errorf("needsReindex(%d, %d) = %v", c.gap, c.total, got)
		}
	}
}

func TestDrained(t *testing.T) {
	ctx := context.Background()
	if ok, err := (&Indexer{}).drained(ctx, 0); !ok || err != nil {
		t.Errorf("没有队列时 = %v，%v", ok, err)
	}
	left, calls := int64(3), 0
	s := &Indexer{Backlog: func(context.Context) (int64, error) { calls++; left--; return left, nil }}
	if ok, err := s.drained(ctx, time.Millisecond); !ok || err != nil || calls != 3 {
		t.Errorf("等到做完 = %v，%v，看了 %d 次", ok, err, calls)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	s.Backlog = func(context.Context) (int64, error) { return 1, nil }
	stop := make(chan struct{})
	close(stop)
	if ok, err := s.drained(task.WithStop(ctx, stop), time.Hour); ok || !errors.Is(err, task.ErrStopped) {
		t.Errorf("im-worker 要停时 = %v %v，应马上返回", ok, err)
	}
	if ok, err := s.drained(stopped, time.Hour); ok || err == nil {
		t.Errorf("停止时 = %v，%v", ok, err)
	}
}

// 正文抽取好了但没进索引的文件也能对出来。
func TestReconcileFiles(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1)
	old := func(id [16]byte) {
		e.exec(t, "UPDATE messages SET created_at = '2026-11-05 03:00:00' WHERE id = ?", id[:])
	}
	const n = 120
	var last int64
	pdf := e.blob(t, "PDF 原文")
	for i := range n {
		blob := pdf
		if i > 0 {
			blob = e.blob(t, "原文"+strconv.Itoa(i))
		}
		m, id := e.sendFile(t, conv, 1, protocol.MsgKindFile, "文件"+strconv.Itoa(i)+".pdf", blob)
		old(m.ID)
		if i == 0 {
			last = id
		}
	}
	e.index(t)
	e.setText(t, pdf, "锅炉房巡检")
	e.tasks(t) // 任务丢了
	index := e.x.indexName(files, allPeriod, 0)
	res := e.runReconcile(t)
	if it := item(t, res, index); it.Action != protocol.MonitorReconcileRepaired || it.MySQLCount != n || it.Missing != 0 || res.Stats["repaired"] != int64(1) {
		t.Errorf("对账 = %+v，%+v", it, res)
	}
	if d := e.source(t, files, strconv.FormatInt(last, 10)); d["text"] != "锅炉房巡检" {
		t.Errorf("补写后的文档 = %v", d)
	}
}
