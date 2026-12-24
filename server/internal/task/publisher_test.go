package task

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"im/server/internal/db"
)

var (
	kindIndex = Kind{Name: "test.index", Queue: "test.a"}
	kindThumb = Kind{Name: "test.thumb", Queue: "test.b"}
)

func TestID(t *testing.T) {
	id := NewID()
	if id == NewID() {
		t.Fatal("两次 NewID 相同")
	}
	got, err := ParseID(id.String())
	if err != nil || got != id || len(id.String()) != 32 {
		t.Fatalf("ParseID(%s) = %v %v", id, got, err)
	}
	for _, s := range []string{"", "zz", id.String()[:30]} {
		if _, err := ParseID(s); err == nil {
			t.Errorf("ParseID(%q) 应报错", s)
		}
	}
}

func TestTopologyNames(t *testing.T) {
	topo := DefaultTopology()
	want := []string{"im.search.index.retry.10s", "im.search.index.retry.1m", "im.search.index.retry.5m", "im.search.index.retry.30m"}
	for i, w := range want {
		if got := topo.RetryQueue("search.index", i); got != w {
			t.Errorf("第 %d 级 = %s，应为 %s", i, got, w)
		}
	}
	if topo.Queue("search.index") != "im.search.index" || topo.DeadQueue() != "im.dead" {
		t.Errorf("队列名 = %s %s", topo.Queue("search.index"), topo.DeadQueue())
	}
	if delayLabel(200*time.Millisecond) != "200ms" {
		t.Errorf("毫秒级 = %s", delayLabel(200*time.Millisecond))
	}
}

// 事务回滚时任务不写入，提交后才有。
func TestEnqueueInTransaction(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Enqueue(ctx, tx, kindIndex, map[string]int{"msg_id": 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback()
	if n := e.outboxCount(t); n != 0 {
		t.Fatalf("回滚后 outbox 有 %d 条", n)
	}
	e.enqueue(t, kindIndex, map[string]int{"msg_id": 2})
	if n := e.outboxCount(t); n != 1 {
		t.Fatalf("提交后 outbox 有 %d 条", n)
	}
	if _, err := Enqueue(ctx, e.db, Kind{Name: "x"}, nil, time.Now()); err == nil {
		t.Error("没有队列的任务类型应报错")
	}
	if _, err := Enqueue(ctx, e.db, kindIndex, func() {}, time.Now()); err == nil {
		t.Error("不能序列化的内容应报错")
	}
}

func TestPublisher(t *testing.T) {
	e := newEnv(t, kindIndex.Queue, kindThumb.Queue)
	ctx := context.Background()
	ch := e.channel(t)
	p := NewPublisher(e.db, e.conn, e.topo, slog.Default())
	defer p.closeChannel()

	// 空 outbox。
	if n, err := p.publishPending(ctx); err != nil || n != 0 {
		t.Fatalf("空 outbox = %d %v", n, err)
	}
	id1 := e.enqueue(t, kindIndex, map[string]int{"msg_id": 1})
	id2 := e.enqueue(t, kindThumb, map[string]string{"blob": "b1"})
	id3 := e.enqueue(t, kindIndex, map[string]int{"msg_id": 3})
	if s, err := Outbox(ctx, e.db, time.Now().Add(5*time.Second)); err != nil || s.Pending != 3 || s.OldestSeconds < 4 {
		t.Errorf("积压 = %+v %v", s, err)
	}
	if n, err := p.publishPending(ctx); err != nil || n != 3 {
		t.Fatalf("投递 = %d %v", n, err)
	}
	if n := e.outboxCount(t); n != 0 {
		t.Errorf("确认后 outbox 应删掉，还有 %d 条", n)
	}
	if s, _ := Outbox(ctx, e.db, time.Now()); s != (OutboxStats{}) {
		t.Errorf("投递完的积压 = %+v", s)
	}

	// 队列和重试队列都建好了，任务按顺序在各自的队列里，带任务 ID、类型、持久化标记。
	for level := range e.topo.Delays {
		if n := messages(t, ch, e.topo.RetryQueue(kindIndex.Queue, level)); n != 0 {
			t.Errorf("重试队列 %d 有 %d 条", level, n)
		}
	}
	for _, want := range []struct {
		queue string
		id    ID
		kind  string
		body  string
	}{
		{kindIndex.Queue, id1, kindIndex.Name, `{"msg_id":1}`},
		{kindIndex.Queue, id3, kindIndex.Name, `{"msg_id":3}`},
		{kindThumb.Queue, id2, kindThumb.Name, `{"blob":"b1"}`},
	} {
		d := get(t, ch, e.topo.Queue(want.queue), 5*time.Second)
		if d.MessageId != want.id.String() || d.Type != want.kind || d.DeliveryMode != 2 || !sameJSON(d.Body, want.body) {
			t.Errorf("消息 = id %s type %s mode %d body %s", d.MessageId, d.Type, d.DeliveryMode, d.Body)
		}
		if attempts(d.Headers) != 0 {
			t.Errorf("新任务的失败次数 = %v", d.Headers[headerAttempts])
		}
	}
}

// 有一个队列建不了（已有同名队列，参数不同）时，只留下它的任务，别的照常投递。
func TestPublisherRefusedQueue(t *testing.T) {
	e := newEnv(t, kindIndex.Queue, kindThumb.Queue)
	ch := e.channel(t)
	if _, err := ch.QueueDeclare(e.topo.Queue(kindIndex.Queue), true, false, false, false, quorum()); err != nil {
		t.Fatal(err)
	}
	e.enqueue(t, kindIndex, 1)
	e.enqueue(t, kindThumb, 2)
	p := NewPublisher(e.db, e.conn, e.topo, nil)
	defer p.closeChannel()
	for i, want := range []int{0, 1, 0} {
		if n, err := p.publishPending(context.Background()); n != want || err != nil {
			t.Errorf("第 %d 次投递 = %d %v，应为 %d", i+1, n, err, want)
		}
	}
	if d := get(t, ch, e.topo.Queue(kindThumb.Queue), 5*time.Second); string(d.Body) != "2" || e.outboxCount(t) != 1 {
		t.Errorf("投递出去的 = %s，outbox 还有 %d 条", d.Body, e.outboxCount(t))
	}
	if got := p.skip(time.Now().Add(refusedRetry)); len(got) != 1 {
		t.Errorf("过一会儿要再试：%q", got)
	}
}

// sameJSON 按内容比较 JSON：MySQL 的 JSON 列取出时会重排格式（冒号后加空格、键重新排序）。
func sameJSON(got []byte, want string) bool {
	var a, b any
	return json.Unmarshal(got, &a) == nil && json.Unmarshal([]byte(want), &b) == nil && reflect.DeepEqual(a, b)
}

// Run 在 Kick 后马上投递，ctx 结束后退出。
func TestPublisherRun(t *testing.T) {
	e := newEnv(t, kindIndex.Queue)
	ch := e.channel(t)
	p := NewPublisher(e.db, e.conn, e.topo, slog.Default())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()

	// 一批以上：outbox 里放 publishBatch+5 条。
	q := db.New(e.db)
	for i := range publishBatch + 5 {
		body, _ := json.Marshal(map[string]int{"n": i})
		id := NewID()
		if err := q.InsertOutbox(ctx, db.InsertOutboxParams{TaskID: id[:], Queue: kindIndex.Queue, Kind: kindIndex.Name, Payload: body, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	p.Kick()
	p.Kick() // 不阻塞
	deadline := time.Now().Add(10 * time.Second)
	for e.outboxCount(t) > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("10 秒内没投递完，还剩 %d 条", e.outboxCount(t))
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := messages(t, ch, e.topo.Queue(kindIndex.Queue)); n != publishBatch+5 {
		t.Errorf("队列里有 %d 条", n)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 结束后 Run 没有退出")
	}
}
