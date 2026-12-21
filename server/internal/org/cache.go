package org

import (
	"context"
	"sync"
)

// Cache 缓存最新的组织快照：每次取用先读组织变更序号，序号没变就用缓存，变了（含可见性规则变化）才重新读。
// 序号存在数据库里，所以 im-server 和 im-worker 各自的缓存都能发现对方或管理后台做的修改。
//
// 技术设计「服务端模块」写的是可见性计算结果缓存在 Redis；「Redis 与异步任务框架」合并前先缓存在进程内存里
// （开发计划写的是进程内缓存，docs/api/http/org.md 待确认）。
type Cache struct {
	store Store

	mu   sync.Mutex
	snap *Snapshot
	load sync.Mutex // 同一时刻只有一个请求去读库，其余等它读完
}

// NewCache 返回空的缓存，第一次取用时读库。
func NewCache(store Store) *Cache {
	return &Cache{store: store}
}

// Snapshot 返回当前的组织快照。
func (c *Cache) Snapshot(ctx context.Context) (*Snapshot, error) {
	st, err := c.store.State(ctx)
	if err != nil {
		return nil, err
	}
	if s := c.current(); s != nil && s.State == st {
		return s, nil
	}
	c.load.Lock()
	defer c.load.Unlock()
	if s := c.current(); s != nil && s.State == st {
		return s, nil // 等锁期间别人已经读好了
	}
	d, err := c.store.Load(ctx)
	if err != nil {
		return nil, err
	}
	s := newSnapshot(d)
	c.mu.Lock()
	if c.snap == nil || s.State.Seq >= c.snap.State.Seq {
		c.snap = s
	}
	c.mu.Unlock()
	return s, nil
}

func (c *Cache) current() *Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap
}
