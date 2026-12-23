package task

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

var kindBatch = Kind{Name: "test.batch", Queue: "test.batch"}

func TestCollect(t *testing.T) {
	q := QueueConfig{Batch: 3, BatchWait: 50 * time.Millisecond}
	ch := make(chan amqp.Delivery, 10)
	for range 4 {
		ch <- amqp.Delivery{}
	}
	if n := len(collect(context.Background(), amqp.Delivery{}, ch, q)); n != 3 || len(ch) != 2 {
		t.Errorf("凑了 %d 个，剩 %d 个；应满 3 个就返回", n, len(ch))
	}
	start := time.Now()
	if n := len(collect(context.Background(), <-ch, ch, q)); n != 2 || time.Since(start) < q.BatchWait {
		t.Errorf("凑了 %d 个，用了 %v；应等到时间到", n, time.Since(start))
	}
	close(ch)
	if n := len(collect(context.Background(), amqp.Delivery{}, ch, q)); n != 1 {
		t.Errorf("通道关闭后凑了 %d 个", n)
	}
}

func TestRunBatch(t *testing.T) {
	tasks := []*Task{{Kind: "a"}, {Kind: "b"}}
	w := NewWorker(nil, nil, DefaultTopology(), NewRegistry(), nil)
	run := func(ctx context.Context, h BatchHandler) ([]error, error) {
		return w.runBatch(ctx, QueueConfig{Timeout: time.Minute, batch: h}, tasks)
	}
	bg := context.Background()
	if _, err := run(bg, func(context.Context, []*Task) ([]error, error) { panic("坏") }); err == nil {
		t.Error("panic 应变成错误")
	}
	if _, err := run(bg, func(context.Context, []*Task) ([]error, error) { return []error{nil}, nil }); err == nil {
		t.Error("结果数对不上时应报错")
	}
	calls := 0
	errs, err := run(bg, func(context.Context, []*Task) ([]error, error) {
		if calls++; calls == 1 {
			return nil, Hold(errors.New("连不上"))
		}
		return []error{nil, errors.New("x")}, nil
	})
	if calls != 2 || err != nil || errs[0] != nil || errs[1] == nil {
		t.Errorf("Hold 之后调用 %d 次，结果 %v、%v", calls, errs, err)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if _, err := run(ctx, func(context.Context, []*Task) ([]error, error) { return nil, Hold(errors.New("连不上")) }); !IsHold(err) {
		t.Errorf("停止时应马上返回 Hold，err = %v", err)
	}
}

func TestHandleBatchRegistry(t *testing.T) {
	ok := func(_ context.Context, ts []*Task) ([]error, error) { return make([]error, len(ts)), nil }
	r := NewRegistry()
	r.HandleBatch(QueueConfig{Name: kindBatch.Queue}, ok, kindBatch)
	if q := r.Queues()[0]; q.Batch != DefaultBatch || q.BatchWait != DefaultBatchWait || q.Concurrency != 1 {
		t.Errorf("默认值不对：%+v", q)
	}
	for name, f := range map[string]func(){
		"同一队列再登记单个任务": func() { r.Handle(Kind{Name: "x", Queue: kindBatch.Queue}, increment) },
		"队列对不上":       func() { r.HandleBatch(QueueConfig{Name: "other"}, ok, kindBatch) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s：应 panic", name)
				}
			}()
			f()
		}()
	}
}

// 对着真实的 RabbitMQ：成批取到，失败的单独重试，不可重试的进死信，全部确认。
func TestConsumerBatch(t *testing.T) {
	e := newEnv(t, kindBatch.Queue)
	const n = 250
	var mu sync.Mutex
	done := map[int]int{}
	largest := 0
	var held atomic.Bool
	reg := NewRegistry()
	reg.HandleBatch(QueueConfig{Name: kindBatch.Queue, Batch: 100, BatchWait: 300 * time.Millisecond}, func(_ context.Context, ts []*Task) ([]error, error) {
		if !held.Swap(true) {
			return nil, Hold(errors.New("第一批先不可用"))
		}
		mu.Lock()
		defer mu.Unlock()
		largest = max(largest, len(ts))
		errs := make([]error, len(ts))
		for i, x := range ts {
			v, _ := strconv.Atoi(string(x.Payload))
			switch {
			case v == 7:
				errs[i] = Permanent(errors.New("坏任务"))
			case v == 8 && x.Attempts == 0:
				errs[i] = errors.New("再试一次")
			default:
				done[v]++
			}
		}
		return errs, nil
	}, kindBatch)
	for i := range n {
		e.enqueue(t, kindBatch, i)
	}
	e.publishAll(t)
	startWorker(t, NewWorker(e.db, e.conn, e.topo, reg, nil))
	waitFor(t, 20*time.Second, "除了坏任务都做完", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(done) == n-1
	})
	waitFor(t, 10*time.Second, "坏任务进死信表", func() bool { return e.count(t, "SELECT COUNT(*) FROM dead_tasks") == 1 })
	ch := e.channel(t)
	waitFor(t, 10*time.Second, "队列清空", func() bool { return messages(t, ch, e.topo.Queue(kindBatch.Queue)) == 0 })
	mu.Lock()
	defer mu.Unlock()
	if largest != 100 || done[7] != 0 {
		t.Errorf("最大的一批 %d 个，应为 100；坏任务做了 %d 次", largest, done[7])
	}
	for v, c := range done {
		if c != 1 {
			t.Errorf("任务 %d 做了 %d 次", v, c)
		}
	}
}

// 停止时手里还没处理成的一批退回队列，不丢。
func TestConsumerBatchStopRequeues(t *testing.T) {
	e := newEnv(t, kindBatch.Queue)
	reg := NewRegistry()
	called := make(chan struct{}, 100)
	reg.HandleBatch(QueueConfig{Name: kindBatch.Queue, BatchWait: 100 * time.Millisecond}, func(context.Context, []*Task) ([]error, error) {
		called <- struct{}{}
		return nil, Hold(errors.New("不可用"))
	}, kindBatch)
	for i := range 5 {
		e.enqueue(t, kindBatch, i)
	}
	e.publishAll(t)
	stop := startWorker(t, NewWorker(e.db, e.conn, e.topo, reg, nil))
	<-called
	stop()
	ch := e.channel(t)
	var got []string
	for range 5 {
		got = append(got, string(get(t, ch, e.topo.Queue(kindBatch.Queue), 5*time.Second).Body))
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"0", "1", "2", "3", "4"}) {
		t.Errorf("退回的任务 = %v", got)
	}
}
