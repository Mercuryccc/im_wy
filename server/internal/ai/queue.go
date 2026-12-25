package ai

import (
	"context"
	"errors"
	"slices"
	"time"
)

// 各提供方的并发和排队（docs/api/http/ai.md「排队与并发」）：同时进行的不超过上限，多出来的先来先到。

const queueMax = 100 // 一个提供方最多排这么多人

var (
	errFull = errors.New("排队的人满了")
	errGone = errors.New("提供方现在不能用") // 排队时提供方停用、删除或连续失败：重新选模型
)

// waiter 是一个排队的人；轮到时收到 nil，不用再等时收到 errGone。
type waiter chan error

// take 占一个位置，没有空位时返回 false。
func (p *pool) take(id int64, limit int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lane(id)
	l.limit = limit
	if l.busy >= limit || len(l.queue) > 0 {
		return false
	}
	l.busy++
	return true
}

// room 报告现在占得到位置或排得进去。
func (p *pool) room(id int64, limit int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lane(id)
	return l.busy < limit || len(l.queue) < queueMax
}

// wait 占一个位置，没有空位时排队，轮到才返回；位置变了就调 moved，每秒最多一次。返回 nil 时用完要 release。
func (p *pool) wait(ctx context.Context, id int64, limit int, moved func(pos int)) error {
	if p.take(id, limit) {
		return nil
	}
	w := make(waiter, 1)
	p.mu.Lock()
	l := p.lane(id)
	if len(l.queue) >= queueMax {
		p.mu.Unlock()
		return errFull
	}
	l.queue = append(l.queue, w)
	l.admit() // take 之后可能正好空出了位置
	pos := slices.Index(l.queue, w) + 1
	p.mu.Unlock()
	turned := false
	defer func() {
		if !turned { // 停止了，或者 moved 崩溃了：不能占着位置
			p.leave(id, w)
		}
	}()

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for last := 0; ; {
		if pos > 0 && pos != last {
			moved(pos)
			last = pos
		}
		select {
		case err := <-w:
			turned = true
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			p.mu.Lock()
			pos = slices.Index(l.queue, w) + 1
			p.mu.Unlock()
		}
	}
}

// leave 不排了；正好轮到时把位置让给下一个。
func (p *pool) leave(id int64, w waiter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lane(id)
	if i := slices.Index(l.queue, w); i >= 0 {
		l.queue = slices.Delete(l.queue, i, i+1)
	} else if err := <-w; err == nil {
		l.busy--
		l.admit()
	}
}

func (p *pool) release(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lane(id)
	l.busy--
	l.admit()
}

// changed 在管理员改了提供方以后调：失败从头计，按新的并发上限放人；gone 表示停用或删除了，排队的人都不用再等。
func (p *pool) changed(id int64, limit int, gone bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.lane(id)
	l.health, l.fails, l.worked, l.limit = health{}, 0, false, limit
	if gone {
		l.dismiss()
	}
	l.admit()
}

// admit 按先后让排队的人补上空位。
func (l *lane) admit() {
	for l.busy < l.limit && len(l.queue) > 0 {
		l.queue[0] <- nil
		l.queue = l.queue[1:]
		l.busy++
	}
}

func (l *lane) dismiss() {
	for _, w := range l.queue {
		w <- errGone
	}
	l.queue = nil
}
