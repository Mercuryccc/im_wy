package search

import (
	"context"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// 保留期清理：整月过期的索引直接删，边上的那个月按时间删，聊天文件随消息删，文件库的不动；没有索引时不出错。
func TestPurge(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cut := time.Date(2024, 1, 10, 16, 0, 0, 0, time.UTC)
	if docs, n, err := e.x.Purge(ctx, cut); docs != 0 || n != 0 || err != nil {
		t.Fatalf("什么都没有时 = %d, %d, %v", docs, n, err)
	}
	fileDoc := func(id, scope string, at time.Time) document {
		return document{family: files, at: at, id: id, version: 1, body: obj{"scope": scope, "at": at.UnixMilli(), "recalled": false, "name": "值班表"}}
	}
	e.x.mustWrite(t, msgDoc("m1", cut.AddDate(0, -2, 0), "十一月"), msgDoc("m2", cut.AddDate(0, -1, 0), "十二月"),
		msgDoc("m3", cut.Add(-time.Millisecond), "一月到期"), msgDoc("m4", cut, "一月没到期"),
		fileDoc("1", protocol.SearchFileScopeChat, cut.AddDate(-1, 0, 0)), fileDoc("2", protocol.SearchFileScopeChat, cut), fileDoc("s3", protocol.SearchFileScopeSpace, cut.AddDate(-1, 0, 0)))
	e.x.refresh(t, messages)
	e.x.refresh(t, files)
	docs, n, err := e.x.Purge(ctx, cut)
	if docs != 4 || n != 2 || err != nil {
		t.Errorf("清理 = %d 份、%d 个索引, %v", docs, n, err)
	}
	for id, want := range map[string]bool{"m3": false, "m4": true} {
		if got := e.source(t, messages, id) != nil; got != want {
			t.Errorf("消息 %s 还在 = %v", id, got)
		}
	}
	for id, want := range map[string]bool{"1": false, "2": true, "s3": true} {
		if got := e.source(t, files, id) != nil; got != want {
			t.Errorf("文件 %s 还在 = %v", id, got)
		}
	}
	l, err := e.x.layout(ctx, messages)
	if err != nil || len(l.live) != 1 || l.live["2024.01"] == "" {
		t.Errorf("剩下的索引 = %v, %v", l.live, err)
	}

	// 按编号删的文件走建索引的队列
	tx, err := e.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, filesGoneBatch+1)
	ids[filesGoneBatch] = 2
	if err := FilesGone(ctx, e.in.q.WithTx(tx), ids); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	tasks := e.tasks(t)
	if len(tasks) != 2 {
		t.Fatalf("任务 = %d 个", len(tasks))
	}
	e.handle(t, tasks)
	e.x.refresh(t, files)
	if e.source(t, files, "2") != nil || e.source(t, files, "s3") == nil {
		t.Error("应当只删掉文件 2")
	}
}
