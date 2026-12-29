package kv_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"im/server/internal/kv"
	"im/server/internal/kv/kvtest"
	"im/server/internal/protocol"
)

var t0 = time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)

func status(t *testing.T, p *kv.Presences, now time.Time, ids ...int64) map[int64]kv.Presence {
	t.Helper()
	m, err := p.Get(context.Background(), ids, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != len(ids) {
		t.Fatalf("Get 返回 %d 个，应为 %d 个", len(m), len(ids))
	}
	return m
}

func TestPresence(t *testing.T) {
	c, rdb := kvtest.New(t)
	ctx := context.Background()
	p := c.Presences(90 * time.Second)

	// 没有终端：离线；手动状态也不显示。
	if err := p.SetManual(ctx, 12, protocol.OrgPresenceBusy, "会议中"); err != nil {
		t.Fatal(err)
	}
	if s := status(t, p, t0, 12, 21)[12]; s.Status != protocol.OrgPresenceOffline || !s.Manual {
		t.Errorf("没有终端 = %+v", s)
	}
	// 连上：手动状态生效。
	if err := p.Connect(ctx, 12, "dev-a", t0); err != nil {
		t.Fatal(err)
	}
	if s := status(t, p, t0, 12)[12]; s.Status != protocol.OrgPresenceBusy || s.Note != "会议中" {
		t.Errorf("手动忙碌 = %+v", s)
	}
	if d, _ := rdb.PTTL(ctx, c.Key("presence:m:12")).Result(); d <= 6*24*time.Hour {
		t.Errorf("手动状态应保留 7 天，剩 %v", d)
	}
	if err := p.SetManual(ctx, 12, protocol.OrgPresenceAway, "外出"); err != nil {
		t.Fatal(err)
	}
	if s := status(t, p, t0, 12)[12]; s.Status != protocol.OrgPresenceAway || s.Note != "外出" || !s.Manual {
		t.Errorf("手动离开 = %+v", s)
	}
	// 恢复自动。
	if err := p.SetManual(ctx, 12, protocol.OrgPresenceOnline, ""); err != nil {
		t.Fatal(err)
	}
	if err := p.SetManual(ctx, 12, protocol.OrgPresenceOffline, ""); err == nil {
		t.Error("不能手动设为 offline")
	}
	if s := status(t, p, t0, 12)[12]; s.Status != protocol.OrgPresenceOnline || s.Manual {
		t.Errorf("自动 = %+v", s)
	}

	// 两个终端：都空闲才算离开；心跳不改空闲标记；重连后不空闲。
	_ = p.Connect(ctx, 12, "dev-b", t0)
	_ = p.SetIdle(ctx, 12, "dev-a", true, t0)
	if s := status(t, p, t0, 12)[12]; s.Status != protocol.OrgPresenceOnline {
		t.Errorf("一个终端空闲 = %+v", s)
	}
	_ = p.SetIdle(ctx, 12, "dev-b", true, t0)
	_ = p.Heartbeat(ctx, 12, "dev-a", t0.Add(30*time.Second))
	if s := status(t, p, t0.Add(30*time.Second), 12)[12]; s.Status != protocol.OrgPresenceAway {
		t.Errorf("都空闲 = %+v", s)
	}
	_ = p.Connect(ctx, 12, "dev-b", t0.Add(40*time.Second))
	if s := status(t, p, t0.Add(40*time.Second), 12)[12]; s.Status != protocol.OrgPresenceOnline {
		t.Errorf("重连后 = %+v", s)
	}

	// 终端没续期就到期：dev-a 最后续期在 t0+30s，dev-b 在 t0+40s。
	if s := status(t, p, t0.Add(125*time.Second), 12)[12]; s.Status != protocol.OrgPresenceOnline {
		t.Errorf("dev-b 未到期 = %+v", s)
	}
	if s := status(t, p, t0.Add(131*time.Second), 12)[12]; s.Status != protocol.OrgPresenceOffline {
		t.Errorf("都到期 = %+v", s)
	}
	// 写入时顺带删掉到期的终端，键带过期时间。
	_ = p.Connect(ctx, 12, "dev-c", t0.Add(200*time.Second))
	if n, _ := rdb.HLen(ctx, c.Key("presence:u:12")).Result(); n != 1 {
		t.Errorf("到期的终端没删：还有 %d 个", n)
	}
	if d, _ := rdb.PTTL(ctx, c.Key("presence:u:12")).Result(); d <= 0 || d > 90*time.Second {
		t.Errorf("在线记录的过期时间 = %v", d)
	}
	// 断开。
	_ = p.Disconnect(ctx, 12, "dev-c")
	if s := status(t, p, t0.Add(200*time.Second), 12)[12]; s.Status != protocol.OrgPresenceOffline {
		t.Errorf("断开后 = %+v", s)
	}
	if m, err := p.Get(ctx, nil, t0); err != nil || len(m) != 0 {
		t.Errorf("空列表 = %v %v", m, err)
	}
}

func TestLimiter(t *testing.T) {
	c, rdb := kvtest.New(t)
	ctx := context.Background()
	l := c.Limiter()
	lim := kv.Limit{Count: 3, Per: time.Minute} // 每 20 秒补 1 个
	for i := range 3 {
		if ok, _, err := l.Allow(ctx, "org.sync", "12", lim, t0); err != nil || !ok {
			t.Fatalf("第 %d 次 = %v %v", i+1, ok, err)
		}
	}
	ok, wait, err := l.Allow(ctx, "org.sync", "12", lim, t0)
	if err != nil || ok || wait != 20*time.Second {
		t.Errorf("超出 = %v %v %v", ok, wait, err)
	}
	// 别人、别的接口不受影响。
	if ok, _, _ := l.Allow(ctx, "org.sync", "21", lim, t0); !ok {
		t.Error("别人被限")
	}
	if ok, _, _ := l.Allow(ctx, "org.read", "12", lim, t0); !ok {
		t.Error("别的接口被限")
	}
	// 10 秒后还差半个；20 秒后补上 1 个。
	if ok, wait, _ := l.Allow(ctx, "org.sync", "12", lim, t0.Add(10*time.Second)); ok || wait != 10*time.Second {
		t.Errorf("10 秒后 = %v %v", ok, wait)
	}
	if ok, _, _ := l.Allow(ctx, "org.sync", "12", lim, t0.Add(20*time.Second)); !ok {
		t.Error("20 秒后应放行")
	}
	if ok, _, _ := l.Allow(ctx, "org.sync", "12", lim, t0.Add(20*time.Second)); ok {
		t.Error("补的 1 个已用掉")
	}
	// 还回去的可以再用；桶是满的时候不会多出来。
	if err := l.Refund(ctx, "org.sync", "12", lim, t0.Add(20*time.Second)); err != nil {
		t.Fatal(err)
	}
	if ok, _, _ := l.Allow(ctx, "org.sync", "12", lim, t0.Add(20*time.Second)); !ok {
		t.Error("还回去的 1 个应能用")
	}
	for range 2 {
		if err := l.Refund(ctx, "org.sync", "33", lim, t0); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 4 {
		if ok, _, _ := l.Allow(ctx, "org.sync", "33", lim, t0); ok != (i < 3) {
			t.Errorf("满的桶还过以后第 %d 次 = %v", i+1, ok)
		}
	}
	// 一次取几个：不够时一个都不取。
	if ok, _, _ := l.AllowN(ctx, "bytes", "12", lim, 2, t0); !ok {
		t.Error("取 2 个应放行")
	}
	if ok, wait, _ := l.AllowN(ctx, "bytes", "12", lim, 3, t0); ok || wait != 40*time.Second {
		t.Errorf("还剩 1 个时取 3 个 = %v %v", ok, wait)
	}
	if ok, _, _ := l.AllowN(ctx, "bytes", "12", lim, 1, t0); !ok {
		t.Error("没放行的不该扣")
	}
	// 至少等 1 秒；桶带过期时间。
	fast := kv.Limit{Count: 1000, Per: time.Second}
	for range 1000 {
		_, _, _ = l.Allow(ctx, "fast", "x", fast, t0)
	}
	if ok, wait, _ := l.Allow(ctx, "fast", "x", fast, t0); ok || wait != time.Second {
		t.Errorf("至少等 1 秒 = %v %v", ok, wait)
	}
	// 每小时 1 次：正好等 1 小时，不因浮点误差多出 1 毫秒（Retry-After 向上取整后会变成 3601 秒）。
	hourly := kv.Limit{Count: 1, Per: time.Hour}
	_, _, _ = l.Allow(ctx, "hourly", "x", hourly, t0)
	if ok, wait, _ := l.Allow(ctx, "hourly", "x", hourly, t0); ok || wait != time.Hour {
		t.Errorf("每小时 1 次 = %v %v", ok, wait)
	}
	if d, _ := rdb.PTTL(ctx, c.Key("rl:org.sync:12")).Result(); d <= 0 || d > 61*time.Second {
		t.Errorf("桶的过期时间 = %v", d)
	}
	if _, _, err := l.Allow(ctx, "bad", "x", kv.Limit{}, t0); err == nil {
		t.Error("不合法的限额应报错")
	}
}

// 验收：一次性码第二次取用失败。
func TestOneTimeCode(t *testing.T) {
	c, rdb := kvtest.New(t)
	ctx := context.Background()
	code := kv.NewCode()
	if len(code) != 43 || code == kv.NewCode() {
		t.Fatalf("NewCode = %q", code)
	}
	if err := c.PutOnce(ctx, "workbench", code, `{"user_id":12}`, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := c.PutOnce(ctx, "workbench", code, "x", 5*time.Minute); !errors.Is(err, kv.ErrCodeExists) {
		t.Errorf("重复写入 = %v", err)
	}
	// Redis 里不存码的原文。
	if keys, _ := rdb.Keys(ctx, c.Key("otc:*")).Result(); len(keys) != 1 || len(keys[0]) == 0 || strings.Contains(keys[0], code) {
		t.Errorf("键 = %v", keys)
	}
	// 别的用途取不到。
	if _, ok, _ := c.TakeOnce(ctx, "oidc_code", code); ok {
		t.Error("用途不同不应取到")
	}
	if v, ok, err := c.TakeOnce(ctx, "workbench", code); err != nil || !ok || v != `{"user_id":12}` {
		t.Errorf("第一次取用 = %q %v %v", v, ok, err)
	}
	if _, ok, err := c.TakeOnce(ctx, "workbench", code); err != nil || ok {
		t.Errorf("第二次取用应失败 = %v %v", ok, err)
	}
	if err := c.PutOnce(ctx, "workbench", kv.NewCode(), "x", 0); !errors.Is(err, kv.ErrNoTTL) {
		t.Errorf("不带过期时间 = %v", err)
	}
}

// 严格的限额：不补，最早那次满 1 分钟才让出一个；被拒绝的不算。
func TestWindow(t *testing.T) {
	c, rdb := kvtest.New(t)
	ctx, l, lim := context.Background(), c.Limiter(), kv.Limit{Count: 2, Per: time.Minute}
	allow := func(subject string, after time.Duration) (bool, time.Duration) {
		t.Helper()
		ok, wait, err := l.Window(ctx, "recv", subject, lim, t0.Add(after))
		if err != nil {
			t.Fatal(err)
		}
		return ok, wait
	}
	for _, s := range []struct {
		after time.Duration
		ok    bool
		wait  time.Duration
	}{{0, true, 0}, {40 * time.Second, true, 0}, {41 * time.Second, false, 19 * time.Second}, {59 * time.Second, false, time.Second}, {time.Minute, true, 0},
		{99 * time.Second, false, time.Second}, {100 * time.Second, true, 0}} {
		if ok, wait := allow("1:user:9", s.after); ok != s.ok || wait != s.wait {
			t.Errorf("%v 时 = %v %v，应为 %v %v", s.after, ok, wait, s.ok, s.wait)
		}
	}
	if ok, _ := allow("1:user:10", 41*time.Second); !ok {
		t.Error("别的接收方不受影响")
	}
	if d, _ := rdb.PTTL(ctx, c.Key("win:recv:1:user:9")).Result(); d <= 0 || d > time.Minute {
		t.Errorf("过期时间 = %v", d)
	}
	if _, _, err := l.Window(ctx, "recv", "x", kv.Limit{}, t0); err == nil {
		t.Error("没有上限应报错")
	}
}

func TestAddWithin(t *testing.T) {
	c, rdb := kvtest.New(t)
	ctx := t.Context()
	if err := c.AddWithin(ctx, "used", 1, 0); err == nil {
		t.Error("没有过期时间应报错")
	}
	if err := c.AddWithin(ctx, "used", 5, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := rdb.PExpire(ctx, c.Key("used"), time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if err := c.AddWithin(ctx, "used", 7, time.Hour); err != nil {
		t.Fatal(err)
	}
	if v, _, err := c.Get(ctx, "used"); v != "12" || err != nil {
		t.Errorf("计数 = %q %v", v, err)
	}
	if ttl := rdb.PTTL(ctx, c.Key("used")).Val(); ttl <= 0 || ttl > time.Minute {
		t.Errorf("过期时间 = %s，再加时不应延长", ttl)
	}
}

func TestAddExisting(t *testing.T) {
	c, rdb := kvtest.New(t)
	ctx := t.Context()
	if err := c.AddExisting(ctx, "n", 5); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := c.Get(ctx, "n"); ok || err != nil {
		t.Errorf("不存在的计数不该建出来：%v %v", ok, err)
	}
	if _, err := c.SetNX(ctx, "n", "100", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := c.AddExisting(ctx, "n", 5); err != nil {
		t.Fatal(err)
	}
	if v, _, err := c.Get(ctx, "n"); v != "105" || err != nil {
		t.Errorf("计数 = %q %v", v, err)
	}
	if ttl := rdb.PTTL(ctx, c.Key("n")).Val(); ttl <= 0 || ttl > time.Minute {
		t.Errorf("过期时间 = %s", ttl)
	}
}
