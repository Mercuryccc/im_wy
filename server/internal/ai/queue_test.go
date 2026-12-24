package ai

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// queueing 让几个人依次来排队，记下各人看到的位置和结果。
type queueing struct {
	p   *pool
	mu  sync.Mutex
	log []string
}

func (q *queueing) join(ctx context.Context, name string) {
	say := func(s string) {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.log = append(q.log, name+s)
	}
	go func() {
		err := q.p.wait(ctx, 1, 1, func(pos int) { say(fmt.Sprint(pos)) })
		say(map[error]string{nil: "轮到", errFull: "满了", errGone: "换一个", context.Canceled: "不等了"}[err])
	}()
	synctest.Wait()
}

func (q *queueing) got() []string {
	synctest.Wait()
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.log
	q.log = nil
	slices.Sort(out)
	return out
}

func TestQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := &queueing{p: newPool(time.Now)}
		check := func(what string, want ...string) {
			t.Helper()
			if got := q.got(); !slices.Equal(got, want) {
				t.Errorf("%s = %q，应为 %q", what, got, want)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		q.join(t.Context(), "甲")
		q.join(ctx, "乙")
		q.join(t.Context(), "丙")
		q.join(t.Context(), "丁")
		check("第一个直接轮到，后面的排队", "丁3", "丙2", "乙1", "甲轮到")
		if q.p.take(1, 1) {
			t.Error("有人排队时不能插队")
		}
		cancel()
		time.Sleep(time.Second)
		check("有人不等了，后面的往前移", "丁2", "丙1", "乙不等了")
		q.p.release(1)
		time.Sleep(time.Second)
		check("空出位置，轮到最前面的", "丁1", "丙轮到")
		time.Sleep(10 * time.Second)
		check("位置没变就不通知")
		q.p.changed(1, 2, false)
		check("并发上限调大，马上轮到", "丁轮到")

		q.join(t.Context(), "戊")
		q.p.changed(1, 2, true)
		check("停用后不用再等", "戊1", "戊换一个")
		q.p.lane(1).limit = 1
		q.join(t.Context(), "己")
		for range downAfter {
			q.p.report(1, faulty("返回 500"))
		}
		check("连续失败后不用再等", "己1", "己换一个")
		q.p.release(1)
		q.p.release(1)
		if l := q.p.lane(1); l.busy != 0 || len(l.queue) != 0 {
			t.Errorf("都完了以后 = %+v", l)
		}

		all, stop := context.WithCancel(t.Context())
		for range queueMax + 1 {
			q.join(all, "")
		}
		q.got()
		q.join(all, "")
		check("最多排 100 个", "满了")
		stop()
		synctest.Wait()
		if l := q.p.lane(1); l.busy != 1 || len(l.queue) != 0 {
			t.Errorf("都不等了以后 = %d %d", l.busy, len(l.queue))
		}
	})
}

// 不等了和轮到同时发生时，位置不能丢。
// 推送位置的回调崩溃时，不能留在队里占掉以后的位置。
func TestQueuedPanics(t *testing.T) {
	p := newPool(time.Now)
	p.take(1, 1)
	func() {
		defer func() { _ = recover() }()
		_ = p.wait(t.Context(), 1, 1, func(int) { panic("回调崩溃") })
	}()
	if p.release(1); !p.take(1, 1) {
		t.Errorf("位置没有让出来：%+v", p.lane(1))
	}
}

func TestLeaveWhileAdmitted(t *testing.T) {
	p := newPool(time.Now)
	for range 200 {
		if !p.take(1, 1) {
			t.Fatal("位置没有还回来")
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		queued := make(chan struct{})
		go func() { done <- p.wait(ctx, 1, 1, func(int) { close(queued) }) }()
		<-queued
		go cancel()
		p.release(1)
		if err := <-done; err == nil {
			p.release(1)
		} else if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}
