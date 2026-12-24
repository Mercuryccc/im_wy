package kv_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"im/server/internal/kv"
	"im/server/internal/kv/kvtest"
)

func TestClient(t *testing.T) {
	c, rdb := kvtest.New(t)
	ctx := context.Background()

	// 不带过期时间的写入被拒绝。
	if err := c.Set(ctx, "a", "1", 0); !errors.Is(err, kv.ErrNoTTL) {
		t.Errorf("Set 不带过期时间 = %v", err)
	}
	if _, err := c.SetNX(ctx, "a", "1", -time.Second); !errors.Is(err, kv.ErrNoTTL) {
		t.Errorf("SetNX 不带过期时间 = %v", err)
	}

	if err := c.Set(ctx, "a", "1", time.Minute); err != nil {
		t.Fatal(err)
	}
	// 键名加了前缀，并带过期时间。
	if d, err := rdb.PTTL(ctx, c.Key("a")).Result(); err != nil || d <= 0 || d > time.Minute {
		t.Errorf("实际的键 %s 过期时间 = %v, %v", c.Key("a"), d, err)
	}
	if n, _ := rdb.Exists(ctx, "a").Result(); n != 0 {
		t.Error("不应写出没有前缀的键")
	}
	if v, ok, err := c.Get(ctx, "a"); err != nil || !ok || v != "1" {
		t.Errorf("Get = %q %v %v", v, ok, err)
	}
	if _, ok, err := c.Get(ctx, "missing"); err != nil || ok {
		t.Errorf("Get 不存在的键 = %v %v", ok, err)
	}
	if d, ok, err := c.TTL(ctx, "a"); err != nil || !ok || d <= 0 {
		t.Errorf("TTL = %v %v %v", d, ok, err)
	}

	// SetNX：已存在时不改。
	if ok, err := c.SetNX(ctx, "a", "2", time.Minute); err != nil || ok {
		t.Errorf("SetNX 已存在 = %v %v", ok, err)
	}
	if ok, err := c.SetNX(ctx, "b", "2", time.Minute); err != nil || !ok {
		t.Errorf("SetNX 不存在 = %v %v", ok, err)
	}

	// GetDel：取到后就没有了；并发取同一个键只有一个能取到。
	if err := c.Set(ctx, "once", "x", time.Minute); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := 0
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok, err := c.GetDel(ctx, "once"); err == nil && ok {
				mu.Lock()
				got++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if got != 1 {
		t.Errorf("并发 GetDel 取到 %d 次，应为 1 次", got)
	}

	if err := c.Del(ctx, "a", "b"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c.Get(ctx, "a"); ok {
		t.Error("Del 后仍存在")
	}
	if err := c.Ping(ctx); err != nil {
		t.Error(err)
	}
}

func TestMemory(t *testing.T) {
	c, _ := kvtest.New(t)
	if used, limit, err := c.Memory(context.Background()); err != nil || used < 100<<10 || limit < 0 {
		t.Errorf("= %d %d %v", used, limit, err)
	}
}
