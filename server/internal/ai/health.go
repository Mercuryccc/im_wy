package ai

import (
	"errors"
	"sync"
	"time"
)

const (
	downAfter = 3 // 连续失败这么多次就暂时不用
	downFor   = 60 * time.Second
)

// pool 记着各提供方进行中的请求、排队的人和最近的失败。放在内存里：im-server 只有一个在服务，重启时进行中的任务本来就丢了。
type pool struct {
	mu    sync.Mutex
	now   func() time.Time
	lanes map[int64]*lane
}

// lane 是一个提供方的情况。
type lane struct {
	health
	fails  int  // 连续失败的次数
	worked bool // 启动或改了提供方以后成功过
	busy   int  // 进行中的请求
	limit  int  // 并发上限
	queue  []waiter
}

// health 是一个提供方最近好不好用。
type health struct {
	downUntil time.Time // 在这以前不用它；到时间后再试，再失败一次又停用一会儿
	lastErr   string
	lastErrAt time.Time
}

func newPool(now func() time.Time) *pool { return &pool{now: now, lanes: map[int64]*lane{}} }

func (p *pool) lane(id int64) *lane {
	l := p.lanes[id]
	if l == nil {
		l = &lane{}
		p.lanes[id] = l
	}
	return l
}

// health 返回提供方的情况，down 表示暂时不用。
func (p *pool) health(id int64) (h health, down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lane(id)
	return l.health, p.now().Before(l.downUntil)
}

// report 记下一次调用的结果：成功时清零；算提供方失败的连续几次就暂时不用；其余的错误（这次的内容不合适、用户停止）不算。
func (p *pool) report(id int64, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lane(id)
	var e *callError
	switch {
	case err == nil:
		l.fails, l.downUntil, l.worked = 0, time.Time{}, true
	case errors.As(err, &e) && e.fault:
		l.lastErr, l.lastErrAt = e.reason, p.now()
		if l.fails++; l.fails >= downAfter {
			l.downUntil = p.now().Add(downFor)
			l.dismiss()
		}
	}
}
