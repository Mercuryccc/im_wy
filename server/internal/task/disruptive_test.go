package task

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"im/server/internal/servicetest"
)

// 验收：重启 RabbitMQ 不丢已提交的任务。已投递的任务在仲裁队列里持久化；RabbitMQ 停着时提交的任务留在 outbox，
// 恢复后投递出去。
func TestDisruptiveRabbitMQRestart(t *testing.T) {
	id := servicetest.Container(t, "IM_TEST_RABBITMQ_CONTAINER")
	e := newEnv(t, kindIndex.Queue)
	ctx := context.Background()
	p := NewPublisher(e.db, e.conn, e.topo, slog.Default())
	defer p.closeChannel()

	before := e.enqueue(t, kindIndex, map[string]int{"msg_id": 1})
	if n, err := p.publishPending(ctx); err != nil || n != 1 {
		t.Fatalf("投递 = %d %v", n, err)
	}

	servicetest.Stop(t, id)
	stopped := true
	defer func() {
		if stopped {
			servicetest.Start(t, id)
		}
	}()
	during := e.enqueue(t, kindIndex, map[string]int{"msg_id": 2})
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	if _, err := p.publishPending(short); err == nil {
		t.Error("RabbitMQ 停着时投递应失败")
	}
	cancel()
	if n := e.outboxCount(t); n != 1 {
		t.Fatalf("投递失败的任务应留在 outbox，现有 %d 条", n)
	}

	servicetest.Start(t, id)
	stopped = false
	servicetest.WaitFor(t, 2*time.Minute, "RabbitMQ 重启后仍不可用", func() bool {
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return e.conn.Ping(c) == nil
	})
	servicetest.WaitFor(t, time.Minute, "RabbitMQ 恢复后 outbox 没投递出去", func() bool {
		n, err := p.publishPending(ctx)
		return err == nil && n == 1
	})
	ch := e.channel(t)
	for _, want := range []ID{before, during} {
		if d := get(t, ch, e.topo.Queue(kindIndex.Queue), 10*time.Second); d.MessageId != want.String() {
			t.Errorf("消息 = %s，应为 %s", d.MessageId, want)
		}
	}
}
