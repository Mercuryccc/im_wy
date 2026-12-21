package kv_test

import (
	"context"
	"testing"
	"time"

	"im/server/internal/kv/kvtest"
	"im/server/internal/protocol"
	"im/server/internal/servicetest"
)

// 验收：Redis 重启丢了在线状态后，随客户端的下一次心跳或重连重建。CI 的 Redis 不开 AOF，重启即清空。
func TestDisruptivePresenceRebuilt(t *testing.T) {
	id := servicetest.Container(t, "IM_TEST_REDIS_CONTAINER")
	c, _ := kvtest.New(t)
	ctx := context.Background()
	p := c.Presences(0)
	now := time.Now()
	if err := p.Connect(ctx, 12, "dev-a", now); err != nil {
		t.Fatal(err)
	}
	if err := p.Connect(ctx, 21, "dev-b", now); err != nil {
		t.Fatal(err)
	}

	servicetest.Restart(t, id)
	servicetest.WaitFor(t, time.Minute, "Redis 重启后仍不可用", func() bool { return c.Ping(ctx) == nil })

	m, err := p.Get(ctx, []int64{12, 21}, now)
	if err != nil {
		t.Fatal(err)
	}
	if m[12].Status != protocol.OrgPresenceOffline || m[21].Status != protocol.OrgPresenceOffline {
		t.Fatalf("重启后在线状态应已丢失：%+v", m)
	}
	// 12 的网关收到心跳，21 的客户端重连。
	if err := p.Heartbeat(ctx, 12, "dev-a", now); err != nil {
		t.Fatal(err)
	}
	if err := p.Connect(ctx, 21, "dev-b", now); err != nil {
		t.Fatal(err)
	}
	m, _ = p.Get(ctx, []int64{12, 21}, now)
	if m[12].Status != protocol.OrgPresenceOnline || m[21].Status != protocol.OrgPresenceOnline {
		t.Errorf("重建后 = %+v", m)
	}
}
