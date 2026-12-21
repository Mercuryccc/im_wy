package kv_test

import (
	"context"
	"testing"
	"time"

	"im/server/internal/kv/kvtest"
)

func TestAttempts(t *testing.T) {
	c, rdb := kvtest.New(t)
	ctx := context.Background()
	a := c.Attempts()
	lock := 15 * time.Minute

	for i := 1; i <= 4; i++ {
		n, until, err := a.Fail(ctx, "E1001", t0, 5, lock)
		if err != nil || n != i || !until.IsZero() {
			t.Fatalf("第 %d 次失败 = %d %v %v", i, n, until, err)
		}
	}
	if until, _ := a.LockedUntil(ctx, "E1001", t0); !until.IsZero() {
		t.Errorf("没到阈值就锁了：%v", until)
	}
	n, until, err := a.Fail(ctx, "E1001", t0, 5, lock)
	if err != nil || n != 5 || !until.Equal(t0.Add(lock)) {
		t.Fatalf("第 5 次失败 = %d %v %v", n, until, err)
	}
	if got, _ := a.LockedUntil(ctx, "E1001", t0.Add(time.Minute)); !got.Equal(t0.Add(lock)) {
		t.Errorf("锁定中 = %v", got)
	}
	if got, _ := a.LockedUntil(ctx, "E1001", t0.Add(lock)); !got.IsZero() {
		t.Errorf("锁定到期后 = %v", got)
	}
	// 锁定到期后再失败从 1 算起。
	if n, until, _ := a.Fail(ctx, "E1001", t0.Add(lock+time.Second), 5, lock); n != 1 || !until.IsZero() {
		t.Errorf("锁定到期后再失败 = %d %v", n, until)
	}
	// 工号只存哈希，带过期时间。
	if keys, _ := rdb.Keys(ctx, c.Key("attempt:*")).Result(); len(keys) != 1 || len(keys[0]) != len(c.Key("attempt:"))+64 {
		t.Errorf("键 = %v", keys)
	}
	if d, _ := rdb.PTTL(ctx, c.Key("attempt:")+"x").Result(); d > 0 {
		t.Errorf("不存在的键有过期时间 %v", d)
	}
	if err := a.Reset(ctx, "E1001"); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := a.Fail(ctx, "E1001", t0, 5, lock); n != 1 {
		t.Errorf("清零后 = %d", n)
	}
	if got, err := a.LockedUntil(ctx, "没有记录", t0); err != nil || !got.IsZero() {
		t.Errorf("没有记录 = %v %v", got, err)
	}
	if _, _, err := a.Fail(ctx, "E1001", t0, 5, 0); err == nil {
		t.Error("锁定时长为 0 应报错")
	}
}

func TestAcquire(t *testing.T) {
	c, _ := kvtest.New(t)
	ctx := context.Background()
	var tokens []string
	for i := range 2 {
		tok, ok, err := c.Acquire(ctx, "dl", "10.0.0.1", 2, time.Minute, t0)
		if err != nil || !ok || tok == "" {
			t.Fatalf("第 %d 个 = %q %v %v", i+1, tok, ok, err)
		}
		tokens = append(tokens, tok)
	}
	if _, ok, _ := c.Acquire(ctx, "dl", "10.0.0.1", 2, time.Minute, t0); ok {
		t.Error("超过上限还拿到了")
	}
	if _, ok, _ := c.Acquire(ctx, "dl", "10.0.0.2", 2, time.Minute, t0); !ok {
		t.Error("别的 IP 不受影响")
	}
	if err := c.Release(ctx, "dl", "10.0.0.1", tokens[0]); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c.Acquire(ctx, "dl", "10.0.0.1", 2, time.Minute, t0); !ok {
		t.Error("释放后应能拿到")
	}
	// 没释放的到期后不再占位。
	if _, ok, _ := c.Acquire(ctx, "dl", "10.0.0.1", 2, time.Minute, t0.Add(time.Minute)); !ok {
		t.Error("到期后应能拿到")
	}
	if _, _, err := c.Acquire(ctx, "dl", "x", 1, 0, t0); err == nil {
		t.Error("占用时长为 0 应报错")
	}
}
