package task

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// BatchHandler 一次处理一批任务（写搜索索引这类攒在一起才快的）。返回和 tasks 一一对应的结果，失败的那几个按 Handler
// 的规则各自重试；第二个返回值是整批没处理成，全部任务都算失败。用 Hold 包装的整批错误不算失败，见 Hold。
//
// 和 Handler 不同，框架不记“任务已完成”：同一任务可能处理多次，也可能和别的消费者同时处理，处理函数要做到重复、
// 乱序执行都无害。Task.Tx 在这里不能用。
type BatchHandler func(ctx context.Context, tasks []*Task) ([]error, error)

type holdError struct{ err error }

func (e holdError) Error() string { return e.err.Error() }
func (e holdError) Unwrap() error { return e.err }

// Hold 标记“依赖的服务暂不可用”：BatchHandler 返回它时整批留在手里，隔一会儿原样再试，不计失败次数、不进死信，
// 队列里后面的任务也先等着。
func Hold(err error) error { return holdError{err} }

// IsHold 报告 err 是不是 Hold。
func IsHold(err error) bool {
	var h holdError
	return errors.As(err, &h)
}

// 默认的批次大小和凑批的时间。
const (
	DefaultBatch     = 200
	DefaultBatchWait = time.Second
)

// holdMax 是一批最多留多久。RabbitMQ 默认 30 分钟收不到确认就断开通道、重新投递，所以要在那之前自己退回队列；
// 退回一次计一次投递，达到 DeliveryLimit 才进死信。
const holdMax = 25 * time.Minute

// HandleBatch 登记队列 q 和它的各种任务，都交给 h 成批处理：每满 q.Batch 个，或第一个任务到了 q.BatchWait 之后，
// 处理一批。q.Concurrency 是同时处理的批数。同一队列不能再用 Handle 登记。
func (r *Registry) HandleBatch(q QueueConfig, h BatchHandler, kinds ...Kind) {
	if h == nil || len(kinds) == 0 {
		panic("task: 成批处理的队列不完整：" + q.Name)
	}
	if q.Batch <= 0 {
		q.Batch = DefaultBatch
	}
	if q.BatchWait <= 0 {
		q.BatchWait = DefaultBatchWait
	}
	q.batch = h
	r.AddQueue(q)
	for _, k := range kinds {
		if k.Queue != q.Name {
			panic(fmt.Sprintf("task: 任务 %s 的队列是 %s，不是 %s", k.Name, k.Queue, q.Name))
		}
		r.register(k, nil)
	}
}

// received 把取到的任务都记进进度再交出去。缓冲放得下 prefetch 个，RabbitMQ 不会送来更多，所以不会堵住。
func (w *Worker) received(q QueueConfig, deliveries <-chan amqp.Delivery, prefetch int) <-chan *hand {
	out := make(chan *hand, prefetch)
	go func() {
		defer close(out)
		for d := range deliveries {
			out <- w.progress.take(w.topo.Queue(q.Name), d)
		}
	}()
	return out
}

// batches 从 hands 凑批并处理，直到它关闭。
func (w *Worker) batches(ctx context.Context, ch *amqp.Channel, q QueueConfig, hands <-chan *hand, stopping *atomic.Bool) {
	for first := range hands {
		got := collect(ctx, first, hands, q)
		batch := make([]amqp.Delivery, len(got))
		for i, h := range got {
			batch[i] = h.Delivery
		}
		if stopping.Load() || ctx.Err() != nil {
			requeue(batch)
		} else {
			w.progress.start(got...)
			w.processBatch(ctx, ch, q, batch)
		}
		w.progress.done(got...)
	}
}

// collect 从 first 起凑一批：满 q.Batch 个、等了 q.BatchWait、in 关闭或 ctx 结束时返回。
func collect[T any](ctx context.Context, first T, in <-chan T, q QueueConfig) []T {
	batch := append(make([]T, 0, q.Batch), first)
	timer := time.NewTimer(q.BatchWait)
	defer timer.Stop()
	for len(batch) < q.Batch {
		select {
		case d, ok := <-in:
			if !ok {
				return batch
			}
			batch = append(batch, d)
		case <-timer.C:
			return batch
		case <-ctx.Done():
			return batch
		}
	}
	return batch
}

func requeue(batch []amqp.Delivery) {
	for _, d := range batch {
		_ = d.Nack(false, true)
	}
}

// processBatch 处理一批，各自确认、重试或转进死信。
func (w *Worker) processBatch(ctx context.Context, ch *amqp.Channel, q QueueConfig, batch []amqp.Delivery) {
	tasks := make([]*Task, 0, len(batch))
	from := make([]amqp.Delivery, 0, len(batch)) // 和 tasks 一一对应
	for _, d := range batch {
		id, err := ParseID(d.MessageId)
		if err != nil {
			w.fail(ctx, ch, q, d, Permanent(err))
			continue
		}
		if _, ok := w.reg.kinds[d.Type]; !ok {
			w.fail(ctx, ch, q, d, errNoHandler(d.Type))
			continue
		}
		tasks = append(tasks, &Task{ID: id, Kind: d.Type, Payload: d.Body, Attempts: int(attempts(d.Headers)), Since: Since(d.Body, d.Timestamp)})
		from = append(from, d)
	}
	if len(tasks) == 0 {
		return
	}
	errs, err := w.runBatch(ctx, q, tasks)
	if IsHold(err) { // 停止了，或一直不可用：退回队列，不计失败次数
		requeue(from)
		return
	}
	for i, d := range from {
		e := err
		if e == nil {
			e = errs[i]
		}
		if e != nil {
			w.fail(ctx, ch, q, d, e)
			continue
		}
		if err := d.Ack(false); err != nil {
			w.log.Warn("确认任务失败，RabbitMQ 会重新投递", "queue", w.topo.Queue(q.Name), "task_id", d.MessageId, "err", err)
		}
	}
}

// runBatch 调用处理函数；返回 Hold 时隔 1 秒、2 秒……最多 30 秒再试，直到成功、ctx 结束或过了 holdMax。
func (w *Worker) runBatch(ctx context.Context, q QueueConfig, tasks []*Task) ([]error, error) {
	start, wait := time.Now(), time.Second
	for {
		errs, err := w.callBatch(ctx, q, tasks)
		if !IsHold(err) {
			return errs, err
		}
		if wait == time.Second { // 一次中断只记一条
			w.log.Warn("依赖的服务不可用，任务先留着", "queue", w.topo.Queue(q.Name), "tasks", len(tasks), "err", err)
		}
		if time.Since(start) > holdMax || !sleep(ctx, wait) {
			return nil, err
		}
		wait = min(wait*2, maxBackoff)
	}
}

func (w *Worker) callBatch(ctx context.Context, q QueueConfig, tasks []*Task) (errs []error, err error) {
	hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), q.Timeout)
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("处理时 panic：%v", r)
		}
	}()
	errs, err = q.batch(hctx, tasks)
	if err == nil && len(errs) != len(tasks) {
		err = fmt.Errorf("处理函数返回 %d 个结果，应为 %d 个", len(errs), len(tasks))
	}
	return errs, err
}
