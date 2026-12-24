package auth

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// MemoryAttempts 是放在进程内存里的 AttemptCounter，没有接 Redis 时（测试）和 Redis 出错时用；im-server 平时用 kv.Attempts。
// 和 Redis 一样是可丢失的临时数据：重启后清零。
type MemoryAttempts struct {
	mu      sync.Mutex
	entries map[string]*memAttempt
	limit   int // 最多记多少个工号，超过时先清掉过期的，仍超过就随便丢一些，防止被随机工号撑满内存
}

type memAttempt struct {
	count       int
	lockedUntil time.Time
	expires     time.Time
}

// requestAttempts 是一次请求里用的失败计数：Redis 出一次错，剩下的就改用进程内存，不再连它——每连一次都要等，
// 而且回 500 会和已有工号的“密码错误”不一样，让人看出工号存不存在。
type requestAttempts struct {
	AttemptCounter
	local *MemoryAttempts
	log   *slog.Logger
}

// failed 报告 err 是不是出错；是的话换成进程内存，调用方再做一遍。
func (a *requestAttempts) failed(ctx context.Context, err error) bool {
	if err != nil {
		a.log.WarnContext(ctx, "密码失败计数用不了 Redis，这次请求改用进程内存", "err", err)
		a.AttemptCounter = a.local
	}
	return err != nil
}

func (a *requestAttempts) LockedUntil(ctx context.Context, key string, now time.Time) (time.Time, error) {
	until, err := a.AttemptCounter.LockedUntil(ctx, key, now)
	if a.failed(ctx, err) {
		return a.local.LockedUntil(ctx, key, now)
	}
	return until, nil
}

func (a *requestAttempts) Fail(ctx context.Context, key string, now time.Time, threshold int, lockFor time.Duration) (int, time.Time, error) {
	n, until, err := a.AttemptCounter.Fail(ctx, key, now, threshold, lockFor)
	if a.failed(ctx, err) {
		return a.local.Fail(ctx, key, now, threshold, lockFor)
	}
	return n, until, nil
}

func (a *requestAttempts) Reset(ctx context.Context, key string) error {
	if a.failed(ctx, a.AttemptCounter.Reset(ctx, key)) {
		return a.local.Reset(ctx, key)
	}
	return nil
}

// NewMemoryAttempts 返回空的计数器。
func NewMemoryAttempts() *MemoryAttempts {
	return &MemoryAttempts{entries: map[string]*memAttempt{}, limit: 100_000}
}

// LockedUntil 实现 AttemptCounter。
func (m *MemoryAttempts) LockedUntil(_ context.Context, key string, now time.Time) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.get(key, now)
	if e == nil || !now.Before(e.lockedUntil) {
		return time.Time{}, nil
	}
	return e.lockedUntil, nil
}

// Fail 实现 AttemptCounter。
func (m *MemoryAttempts) Fail(_ context.Context, key string, now time.Time, threshold int, lockFor time.Duration) (int, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.get(key, now)
	if e == nil {
		if len(m.entries) >= m.limit {
			m.shrink(now)
		}
		e = &memAttempt{}
		m.entries[key] = e
	}
	e.count++
	e.expires = now.Add(lockFor)
	if e.count >= threshold {
		e.lockedUntil = now.Add(lockFor)
	}
	return e.count, e.lockedUntil, nil
}

// Reset 实现 AttemptCounter。
func (m *MemoryAttempts) Reset(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, key)
	return nil
}

// get 返回未过期的计数；锁定到期或计数过期时清零。调用方持有 mu。
func (m *MemoryAttempts) get(key string, now time.Time) *memAttempt {
	e := m.entries[key]
	if e == nil {
		return nil
	}
	if !now.Before(e.expires) || (!e.lockedUntil.IsZero() && !now.Before(e.lockedUntil)) {
		delete(m.entries, key)
		return nil
	}
	return e
}

// shrink 清掉过期的计数；仍然太多时丢掉一半。调用方持有 mu。
func (m *MemoryAttempts) shrink(now time.Time) {
	for k := range m.entries {
		m.get(k, now)
	}
	for k := range m.entries {
		if len(m.entries) < m.limit/2 {
			return
		}
		delete(m.entries, k)
	}
}
