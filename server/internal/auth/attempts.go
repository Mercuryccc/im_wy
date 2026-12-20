package auth

import (
	"context"
	"sync"
	"time"
)

// MemoryAttempts 是放在进程内存里的 AttemptCounter，「即时通讯 · Redis 与异步任务框架」合并后换成 Redis。
// 和 Redis 一样是可丢失的临时数据：im-server 重启或主备切换后清零。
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
