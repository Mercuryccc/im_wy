package health

import (
	"context"
	"testing"
	"time"

	"im/server/internal/kv"
	"im/server/internal/kv/kvtest"
	"im/server/internal/mq"
	"im/server/internal/mq/mqtest"
	"im/server/internal/servicetest"
)

// 验收：停掉 Redis 时 im-server 就绪检查失败，恢复后重新就绪。
func TestDisruptiveRedisDown(t *testing.T) {
	id := servicetest.Container(t, "IM_TEST_REDIS_CONTAINER")
	addr, password := kvtest.Addr(t)
	c := kv.Open(addr, password)
	defer func() { _ = c.Close() }()
	checker := New(Check{Name: "redis", Required: true, Probe: c.Ping})
	checker.ttl = 0
	ctx := context.Background()
	if !checker.Check(ctx).Ready {
		t.Fatal("开始时应就绪")
	}
	servicetest.Stop(t, id)
	started := false
	defer func() {
		if !started {
			servicetest.Start(t, id)
		}
	}()
	if checker.Check(ctx).Ready {
		t.Error("Redis 停掉后不应就绪")
	}
	servicetest.Start(t, id)
	started = true
	servicetest.WaitFor(t, time.Minute, "Redis 恢复后仍未就绪", func() bool { return checker.Check(ctx).Ready })
}

// RabbitMQ 停掉时同样不就绪，恢复后连接自动重建。
func TestDisruptiveRabbitMQDown(t *testing.T) {
	id := servicetest.Container(t, "IM_TEST_RABBITMQ_CONTAINER")
	conn := mq.New(mqtest.URL(t), "im-test")
	defer func() { _ = conn.Close() }()
	checker := New(Check{Name: "rabbitmq", Required: true, Probe: conn.Ping})
	checker.ttl = 0
	ctx := context.Background()
	if !checker.Check(ctx).Ready {
		t.Fatal("开始时应就绪")
	}
	servicetest.Stop(t, id)
	started := false
	defer func() {
		if !started {
			servicetest.Start(t, id)
		}
	}()
	if checker.Check(ctx).Ready {
		t.Error("RabbitMQ 停掉后不应就绪")
	}
	servicetest.Start(t, id)
	started = true
	servicetest.WaitFor(t, 2*time.Minute, "RabbitMQ 恢复后仍未就绪", func() bool { return checker.Check(ctx).Ready })
}
