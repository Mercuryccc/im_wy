// Package ratelimittest 给用例提供假的并发计数。
package ratelimittest

import (
	"context"
	"sync"
	"time"

	"im/server/internal/kv"
	"im/server/internal/ratelimit"
)

// New 返回只限制并发、不限制频率的 Limiter，计数在内存里。
func New() *ratelimit.Limiter { return ratelimit.New(always{}, &slots{held: map[string]int{}}, nil) }

// always 不限制频率。
type always struct{}

func (always) Allow(context.Context, string, string, kv.Limit, time.Time) (bool, time.Duration, error) {
	return true, 0, nil
}

// slots 按 name 和 subject 数同时进行的，和 kv 里的一样。
type slots struct {
	mu   sync.Mutex
	held map[string]int
}

func (s *slots) Acquire(_ context.Context, name, subject string, limit int, _ time.Duration, _ time.Time) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := name + " " + subject
	if s.held[k] >= limit {
		return "", false, nil
	}
	s.held[k]++
	return k, true, nil
}

func (s *slots) Release(_ context.Context, _, _, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held[token]--
	return nil
}
