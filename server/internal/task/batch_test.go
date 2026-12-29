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

	"im/server/internal/db"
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

type acks struct{ n atomic.Int32 }

func (a *acks) Ack(uint64, bool) error        { a.n.Add(1); return nil }
func (a *acks) Nack(uint64, bool, bool) error { return nil }
func (a *acks) Reject(uint64, bool) error     { return nil }

// 前一批卡着时，后面已经取到手上的也算在进度里：没开始的单独记着等了多久。
func TestBatchProgress(t *testing.T) {
	t0 := time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC)
	started, release := make(chan int, 2), make(chan struct{})
	reg := NewRegistry()
	reg.HandleBatch(QueueConfig{Name: kindBatch.Queue, Batch: 3, BatchWait: 10 * time.Millisecond}, func(_ context.Context, ts []*Task) ([]error, error) {
		started <- len(ts)
		<-release
		return make([]error, len(ts)), nil
	}, kindBatch)
	w, q := NewWorker(nil, nil, testTopology("im."), reg, nil), reg.Queues()[0]
	in, ack := make(chan amqp.Delivery, 10), &acks{}
	send := func(at time.Duration) {
		in <- amqp.Delivery{Acknowledger: ack, MessageId: NewID().String(), Type: kindBatch.Name, Body: []byte("1"), Timestamp: t0.Add(at)}
	}
	for i := range 3 {
		send(time.Duration(i) * time.Second)
	}
	var stopping atomic.Bool
	hands, done := w.received(q, in, 10), make(chan struct{})
	go func() { defer close(done); w.batches(context.Background(), nil, q, hands, &stopping) }()
	if n := <-started; n != 3 {
		t.Fatalf("第一批 %d 个", n)
	}
	send(time.Minute)
	send(2 * time.Minute)
	name := w.topo.Queue(q.Name)
	waitFor(t, 5*time.Second, "后两个也记上", func() bool { return w.progress.reports(t0)[name].Unacked == 5 })
	if n := w.inHand("other", q.Name); n != 5 {
		t.Errorf("手上有 %d 个", n)
	}
	if r := w.progress.reports(t0)[name]; r.Since != t0.UnixMilli() || r.Waiting != t0.Add(time.Minute).UnixMilli() || r.Picked != t0.Add(2*time.Minute).UnixMilli() {
		t.Errorf("进度 = %+v", r)
	}
	close(release)
	close(in)
	<-done
	if n := w.inHand(q.Name); n != 0 {
		t.Errorf("做完以后手上还有 %d 个", n)
	}
	if r := w.progress.reports(t0)[name]; r.Unacked != 0 || r.Since != 0 || r.Waiting != 0 || ack.n.Load() != 5 {
		t.Errorf("做完以后 = %+v，确认了 %d 个", r, ack.n.Load())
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

// 做完一段再把剩下的排进来的任务：直到最后一段做完，积压一直不是 0。
func TestWorkerBacklog(t *testing.T) {
	e := newEnv(t, kindBatch.Queue)
	reg := NewRegistry()
	var last atomic.Bool
	reg.HandleBatch(QueueConfig{Name: kindBatch.Queue, BatchWait: 10 * time.Millisecond}, func(ctx context.Context, ts []*Task) ([]error, error) {
		time.Sleep(200 * time.Millisecond)
		left, _ := strconv.Atoi(string(ts[0].Payload))
		if left == 0 {
			last.Store(true)
			return make([]error, len(ts)), nil
		}
		_, err := EnqueueTo(ctx, db.New(e.db), kindBatch, left-1, time.Now())
		return make([]error, len(ts)), err
	}, kindBatch)
	e.enqueue(t, kindBatch, 5)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	pub := NewPublisher(e.db, e.conn, e.topo, nil)
	go func() { defer close(stopped); pub.Run(ctx) }()
	defer func() { cancel(); <-stopped }()
	w := NewWorker(e.db, e.conn, e.topo, reg, nil)
	startWorker(t, w)
	waitFor(t, 30*time.Second, "都做完", func() bool {
		n, err := w.Backlog(ctx, kindBatch.Queue)
		if err != nil {
			t.Fatal(err)
		}
		done := last.Load()
		if n == 0 && !done {
			t.Fatal("还没做完，积压却是 0")
		}
		return n == 0 && done
	})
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
