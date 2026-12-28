package search

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"im/server/internal/file"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// runReindex 像 im-worker 那样跑一次重建，运行记录的 ID 是 1。
func (e *env) runReindex(t *testing.T) (task.Result, error) {
	t.Helper()
	e.x.grace = 0
	e.exec(t, "INSERT INTO job_runs (id, kind, `trigger`, status, started_at, stats) VALUES (1, 'search_reindex', 'imctl', 'running', NOW(3), '{}')")
	return e.in.reindex(context.Background(), task.NewJobRun(e.conn, 1))
}

// 验收：从 MySQL 能完整重建，旧索引删掉。
func TestReindex(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1)
	m1 := e.send(t, conv, 1, protocol.MsgKindText, "评审一")
	m2 := e.send(t, conv, 1, protocol.MsgKindText, "评审二")
	pdf := e.blob(t, "PDF 原文")
	e.setText(t, pdf, "巡检安排")
	_, f1 := e.sendFile(t, conv, 1, protocol.MsgKindFile, "季度报告.pdf", pdf)
	old := e.send(t, conv, 1, protocol.MsgKindText, "评审上个月的")
	e.exec(t, "UPDATE messages SET created_at = '2026-12-15' WHERE id = ?", old.ID[:])
	e.index(t)
	m4 := e.send(t, conv, 1, protocol.MsgKindText, "评审四")
	e.recall(t, m2)
	e.tasks(t) // 没来得及建索引，重建时补上

	res, err := e.runReindex(t)
	if err != nil || res.Partial || res.Stats["docs_indexed"] != int64(6) { // 4 条文字、1 条文件消息、1 个文件
		t.Fatalf("重建 = %+v，%v", res, err)
	}
	var pct int
	if err := e.conn.QueryRow("SELECT progress FROM job_runs WHERE id = 1").Scan(&pct); err != nil || pct != 99 { // 做完时才算 100
		t.Errorf("进度 = %d，%v", pct, err)
	}
	for _, f := range families {
		l := e.layout(t, f)
		if len(l.building) != 0 || len(l.orphans) != 0 {
			t.Errorf("%s 重建后的索引 = %+v；旧的和重建中的应该都没了", f.name, l)
		}
		for p, name := range l.live {
			if _, rev, _ := e.x.parseName(f, name); rev == 0 {
				t.Errorf("%s %s 还是旧索引 %s", f.name, p, name)
			}
		}
	}
	wantSeqs(t, "重建后", e.found(t, 1, "q=评审"), m4.Seq, m1.Seq, old.Seq)
	if d := e.source(t, messages, m2.ID.String()); d["recalled"] != true {
		t.Errorf("撤回的消息 = %v", d)
	}
	if d := e.source(t, files, strconv.FormatInt(f1, 10)); d["text"] != "巡检安排" {
		t.Errorf("文件正文 = %v", d)
	}
	m5 := e.send(t, conv, 1, protocol.MsgKindText, "评审五") // 切换后照常写，会自动刷新
	e.handle(t, e.tasks(t))
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if got := e.found(t, 1, "q=评审五"); len(got) == 1 && got[0] == m5.Seq {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("重建后新消息 5 秒内没搜到")
		}
	}
}

// 新索引缺得太多时不切换，旧索引照常用。
func TestReindexTooManyFailures(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1)
	pdf := e.blob(t, "PDF 原文")
	e.setText(t, pdf, "巡检安排")
	e.sendFile(t, conv, 1, protocol.MsgKindFile, "季度报告.pdf", pdf)
	e.index(t)
	before := e.layout(t, files)
	e.in.texts = brokenTexts{}
	if _, err := e.runReindex(t); err == nil {
		t.Error("正文都读不出来，重建应该失败")
	}
	if l := e.layout(t, files); len(l.building) != 0 || l.live[allPeriod] != before.live[allPeriod] {
		t.Errorf("失败后的索引 = %+v，应和之前一样 %+v", l, before)
	}
	if n := e.x.count(t, e.x.alias(files), "巡检"); n != 1 {
		t.Errorf("旧索引里搜到 %d 个，应为 1 个", n)
	}
}

type brokenTexts struct{ Texts }

func (brokenTexts) ReadText(file.BlobID, []byte, int64) (string, error) {
	return "", errors.New("读不出来")
}

func TestReindexHelpers(t *testing.T) {
	for _, c := range []struct {
		failed, total int64
		want          bool
	}{{0, 0, false}, {1, 100, false}, {2, 100, true}, {1, 1, true}} {
		if got := tooMany(c.failed, c.total); got != c.want {
			t.Errorf("tooMany(%d, %d) = %v", c.failed, c.total, got)
		}
	}
	var pcts []int
	p := &progress{set: func(n int) { pcts = append(pcts, n) }, total: 3000}
	for range 4 { // 读的时候又多了几条
		p.add(1000)
	}
	if !slices.Equal(pcts, []int{33, 66, 99}) {
		t.Errorf("进度 = %v", pcts)
	}
}

// 读 MySQL 出错时停下，不会卡住也不会漏报。
func TestFillStops(t *testing.T) {
	s := NewIndexer(nil, NewIndex(nil, ""), nil, nil, nil)
	boom := errors.New("读不了")
	n := 0
	_, _, err := s.fill(context.Background(), &builder{x: s.x, f: messages}, func(context.Context) ([]document, bool, error) {
		if n++; n > 3 {
			return nil, false, boom
		}
		return nil, true, nil
	})
	if !errors.Is(err, boom) || n != 4 {
		t.Errorf("err = %v，读了 %d 次", err, n)
	}
}

// im-worker 要停时重建正好在等 Elasticsearch 恢复：马上停下，不记成失败；下次从头再来，建了一半的删掉。
func TestReindexStops(t *testing.T) {
	e, audits := newKBEnv(t), &kbAudit{}
	e.x.grace, e.in.Auditor = 0, audits
	e.exec(t, "INSERT INTO job_runs (id, kind, `trigger`, status, started_at, stats) VALUES (1, 'search_reindex', 'imctl', 'running', NOW(3), '{}')")
	stop := make(chan struct{})
	close(stop)
	e.es.refuse = "/im-msg-building/_settings" // 写完了，还没换上
	if _, err := e.in.reindex(task.WithStop(t.Context(), stop), task.NewJobRun(e.conn, 1)); !errors.Is(err, task.ErrStopped) || len(*audits) != 0 {
		t.Fatalf("要停时 = %v，操作日志 %v", err, *audits)
	}
	if l := e.layout(t, messages); l.buildRev != 1 || len(l.live) != 0 {
		t.Errorf("停下时的索引 = %+v", l)
	}
	e.es.refuse = ""
	if _, err := e.in.reindex(t.Context(), task.NewJobRun(e.conn, 1)); err != nil {
		t.Fatal(err)
	}
	if l := e.layout(t, messages); l.buildRev != 0 || len(l.orphans) != 0 || len(l.live) != 1 {
		t.Errorf("再来一次以后的索引 = %+v", l)
	}
}
