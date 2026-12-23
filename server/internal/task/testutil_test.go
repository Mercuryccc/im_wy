package task

import (
	"context"
	"database/sql"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/mq"
	"im/server/internal/mq/mqtest"
	"im/server/internal/mysql/mysqltest"
)

// env 是一次集成测试用的 MySQL 库、RabbitMQ 连接和带随机前缀的拓扑；队列在测试结束时删除。
type env struct {
	db   *sql.DB
	dsn  string
	conn *mq.Conn
	topo Topology
}

func newEnv(t *testing.T, queues ...string) *env {
	t.Helper()
	sqlDB, dsn := mysqltest.NewDSN(t)
	conn, prefix := mqtest.New(t)
	topo := testTopology(prefix)
	e := &env{db: sqlDB, dsn: dsn, conn: conn, topo: topo}
	t.Cleanup(func() {
		ch, err := conn.Channel(context.Background())
		if err != nil {
			return
		}
		defer func() { _ = ch.Close() }()
		for _, q := range queues {
			_ = topo.DeleteQueues(ch, q)
		}
		_, _ = ch.QueueDelete(topo.DeadQueue(), false, false, false)
	})
	return e
}

func testTopology(prefix string) Topology {
	return Topology{
		Prefix: prefix,
		Delays: []time.Duration{200 * time.Millisecond, 400 * time.Millisecond, 600 * time.Millisecond, 800 * time.Millisecond},
	}
}

// channel 返回一个普通通道，测试结束时关闭。
func (e *env) channel(t *testing.T) *amqp.Channel {
	t.Helper()
	ch, err := e.conn.Channel(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ch.Close() })
	return ch
}

// enqueue 在一个事务里写一个任务并提交。
func (e *env) enqueue(t *testing.T, kind Kind, payload any) ID {
	t.Helper()
	ctx := context.Background()
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := Enqueue(ctx, tx, kind, payload, time.Now())
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) outboxCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow("SELECT COUNT(*) FROM outbox").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// get 从队列取一条消息并确认；等到 timeout 仍没有就失败。
func get(t *testing.T, ch *amqp.Channel, queue string, timeout time.Duration) amqp.Delivery {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		d, ok, err := ch.Get(queue, true)
		if err != nil {
			t.Fatalf("从 %s 取消息：%v", queue, err)
		}
		if ok {
			return d
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s 里 %v 内没有消息", queue, timeout)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// messages 返回队列里现有的消息数。
func messages(t *testing.T, ch *amqp.Channel, queue string) int {
	t.Helper()
	q, err := ch.QueueDeclarePassive(queue, true, false, false, false, quorum())
	if err != nil {
		t.Fatalf("查看队列 %s：%v", queue, err)
	}
	return q.Messages
}

// waitFor 每 50 毫秒检查一次 ok，timeout 内不成立就失败。
func waitFor(t *testing.T, timeout time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("%v 内没有等到：%s", timeout, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// startWorker 在后台运行 Worker，返回停止并等它退出的函数（测试结束时也会调用）。
func startWorker(t *testing.T, w *Worker) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	var once bool
	stop = func() {
		if once {
			return
		}
		once = true
		cancel()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("Worker 停止后 20 秒没有退出")
		}
	}
	t.Cleanup(stop)
	return stop
}

// publishAll 把 outbox 里的任务都投递出去；一次最多投 publishBatch 个，和 Publisher.Run 一样接着投。
func (e *env) publishAll(t *testing.T) {
	t.Helper()
	p := NewPublisher(e.db, e.conn, e.topo, nil)
	defer p.closeChannel()
	for n := publishBatch; n == publishBatch; {
		var err error
		if n, err = p.publishPending(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := e.outboxCount(t); n != 0 {
		t.Fatalf("outbox 还有 %d 条", n)
	}
}

// count 执行一条 SELECT COUNT(*)。
func (e *env) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
