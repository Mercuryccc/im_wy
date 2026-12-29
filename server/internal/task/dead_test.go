package task

import (
	"context"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

// killed 是被取走太多次、由 RabbitMQ 转进死信的消息头：先失败过一次，在重试队列里过期回来的。
func killed(topo Topology, queue string, at time.Time) amqp.Table {
	retry := topo.RetryQueue(queue, 0)
	return amqp.Table{
		headerAttempts:         int32(1),
		"x-first-death-queue":  retry,
		"x-first-death-reason": "expired",
		"x-death": []any{
			amqp.Table{"queue": topo.Queue(queue), "reason": "delivery_limit", "count": int64(1), "time": at},
			amqp.Table{"queue": retry, "reason": "expired", "count": int64(1), "time": at.Add(-time.Hour)},
		},
	}
}

func TestLastDeath(t *testing.T) {
	topo, at := DefaultTopology(), time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC)
	h := killed(topo, "search.index", at)
	if q, got := lastDeath(h); q != "im.search.index" || !got.Equal(at) {
		t.Errorf("= %s %v", q, got)
	}
	deaths := h["x-death"].([]any)
	deaths[0], deaths[1] = deaths[1], deaths[0]
	if q, got := lastDeath(h); q != "im.search.index" || !got.Equal(at) {
		t.Errorf("顺序反过来 = %s %v", q, got)
	}
	if q, _ := lastDeath(amqp.Table{"x-last-death-queue": "im.job"}); q != "im.job" {
		t.Errorf("只有最近一次的队列名 = %s", q)
	}
	for name, want := range map[string]string{"im.search.index.retry.10s": "im.search.index", "im.job.retry.30m": "im.job", "im.job": "im.job", "im.a.retry.7s": "im.a.retry.7s"} {
		if got := topo.WorkQueue(name); got != want {
			t.Errorf("%s 的工作队列 = %s", name, got)
		}
	}
}

// 同一个定时任务在队列里有两份、其中一份进了死信时，重新投递后会真的再运行一次，运行记录有结果。
func TestRequeueDuplicateJob(t *testing.T) {
	for _, name := range []string{"死信先转存", "另一份正在运行时转存"} {
		conn, topo, ctx := mysqltest.New(t), DefaultTopology(), context.Background()
		at, runs := time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC), 0
		during := func() {}
		reg := NewRegistry()
		reg.AddJob(Job{Kind: "verify", Label: "校验", Run: func(context.Context, *JobRun) (Result, error) {
			runs++
			during()
			return Result{Summary: "做完了"}, nil
		}})
		w := NewWorker(conn, nil, topo, reg, nil)
		run, err := TriggerJob(ctx, conn, reg, "verify", protocol.MonitorTriggerManual, 1, at)
		if err != nil {
			t.Fatal(err)
		}
		var id, payload []byte
		if err := conn.QueryRow("SELECT task_id, payload FROM outbox").Scan(&id, &payload); err != nil {
			t.Fatal(err)
		}
		tid, _ := idFromBytes(id)
		if _, err := conn.Exec("DELETE FROM outbox"); err != nil { // 两份都已经投递出去
			t.Fatal(err)
		}
		store := func() {
			if err := w.storeDead(ctx, amqp.Delivery{MessageId: tid.String(), Type: JobKind.Name, Body: payload, Headers: killed(topo, JobKind.Queue, at)}); err != nil {
				t.Error(err)
			}
		}
		take := func() {
			if err := w.run(ctx, &Task{ID: tid, Kind: JobKind.Name, Payload: payload, db: conn}); err != nil {
				t.Error(err)
			}
		}
		want := 1
		if name == "死信先转存" {
			store()
		} else {
			during, want = func() { during = func() {}; store() }, 2
		}
		take()
		if done, _, err := Requeue(ctx, conn, topo, reg, DeadAction{IDs: []int64{1}}, 9, at); done != 1 || err != nil {
			t.Fatalf("%s：重新投递 = %d %v", name, done, err)
		}
		take()
		if r, err := db.New(conn).GetJobRun(ctx, run); err != nil || r.Status != protocol.MonitorRunSucceeded || r.Summary != "做完了" || runs != want {
			t.Errorf("%s：运行了 %d 次，记录 = %+v %v", name, runs, r, err)
		}
	}
}

// 被取走太多次的任务记在工作队列名下，能重新投递；定时任务的运行记录跟着失败和恢复；没有登记的队列跳过。
func TestStoreDead(t *testing.T) {
	conn, topo, ctx := mysqltest.New(t), DefaultTopology(), context.Background()
	at := time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC)
	reg := NewRegistry()
	reg.AddJob(Job{Kind: "verify", Label: "校验", Run: func(context.Context, *JobRun) (Result, error) { return Result{}, nil }})
	w, q := NewWorker(conn, nil, topo, reg, nil), db.New(conn)
	run, err := TriggerJob(ctx, conn, reg, "verify", protocol.MonitorTriggerManual, 1, at)
	if err != nil {
		t.Fatal(err)
	}
	var id, payload []byte
	if err := conn.QueryRow("SELECT task_id, payload FROM outbox").Scan(&id, &payload); err != nil {
		t.Fatal(err)
	}
	tid, _ := idFromBytes(id)
	if _, err := conn.Exec("DELETE FROM outbox"); err != nil {
		t.Fatal(err)
	}
	dead := amqp.Delivery{MessageId: tid.String(), Type: JobKind.Name, Body: payload, Headers: killed(topo, JobKind.Queue, at)}
	other := amqp.Delivery{MessageId: NewID().String(), Type: "x", Body: []byte("1"), Headers: killed(topo, "gone", at)}
	for _, d := range []amqp.Delivery{dead, dead, other} {
		if err := w.storeDead(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := DeadCounts(ctx, conn); err != nil || len(n) != 2 || n["im.job"] != 1 || n["im.gone"] != 1 {
		t.Errorf("死信 = %v %v", n, err)
	}
	status := func(want string, finished bool) {
		t.Helper()
		if r, err := q.GetJobRun(ctx, run); err != nil || r.Status != want || r.FinishedAt.Valid != finished || (r.Error != "") != finished {
			t.Errorf("运行记录 = %+v %v，应为 %s", r, err, want)
		}
	}
	status(protocol.MonitorRunFailed, true)

	if _, err := conn.Exec("UPDATE dead_tasks SET queue = 'im.job.retry.10s' WHERE queue = 'im.job'"); err != nil { // 以前记错的
		t.Fatal(err)
	}
	if done, skipped, err := Requeue(ctx, conn, topo, reg, DeadAction{IDs: []int64{1, 2, 3}}, 9, at); done != 1 || skipped != 2 || err != nil {
		t.Errorf("重新投递 = %d %d %v", done, skipped, err)
	}
	status(protocol.MonitorRunRunning, false)
	rows, err := q.LockOutboxBatch(ctx, db.LockOutboxBatchParams{Skip: []string{""}, Limit: 10})
	if err != nil || len(rows) != 1 || rows[0].Queue != JobKind.Queue || string(rows[0].TaskID) != string(id) {
		t.Errorf("outbox = %+v %v", rows, err)
	}
	if rows, err = q.LockOutboxBatch(ctx, db.LockOutboxBatchParams{Skip: []string{"", JobKind.Queue}, Limit: 10}); err != nil || len(rows) != 0 {
		t.Errorf("跳过的队列 = %+v %v", rows, err)
	}
	if n, _ := DeadCounts(ctx, conn); len(n) != 1 || n["im.gone"] != 1 {
		t.Errorf("跳过的留在死信里：%v", n)
	}
}

// 重新投递的不带原来的时间。
func TestRequeueSince(t *testing.T) {
	conn, topo, reg := mysqltest.New(t), DefaultTopology(), NewRegistry()
	kind := Kind{Name: "x", Queue: "a"}
	reg.Handle(kind, func(context.Context, *Task) error { return nil })
	now := time.Now()
	d := amqp.Delivery{MessageId: NewID().String(), Type: kind.Name, Body: []byte(`{"since": 1798513600979, "entries": [4]}`), Headers: killed(topo, kind.Queue, now)}
	if err := NewWorker(conn, nil, topo, reg, nil).storeDead(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if done, _, err := Requeue(t.Context(), conn, topo, reg, DeadAction{Queue: "im.a"}, 9, now); done != 1 || err != nil {
		t.Fatalf("重新投递 = %d %v", done, err)
	}
	var payload string
	if err := conn.QueryRow("SELECT payload FROM outbox").Scan(&payload); err != nil || payload != `{"entries": [4]}` {
		t.Errorf("任务内容 = %s %v", payload, err)
	}
}
