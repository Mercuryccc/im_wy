package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/mq"
	"im/server/internal/mysql"
)

// Worker 消费登记的各队列，并把死信队列转存到 MySQL（im-worker 里运行）。
type Worker struct {
	db   *sql.DB
	conn *mq.Conn
	topo Topology
	reg  *Registry
	log  *slog.Logger
	now  func() time.Time

	progress progress

	// afterCommit 只给测试用：任务的事务提交后、确认消息前调用，用来模拟这时进程被杀。
	afterCommit func(t *Task)
}

// NewWorker 返回消费者，用 Run 启动。
func NewWorker(sqlDB *sql.DB, conn *mq.Conn, topo Topology, reg *Registry, log *slog.Logger) *Worker {
	if log == nil {
		log = slog.Default()
	}
	return &Worker{db: sqlDB, conn: conn, topo: topo, reg: reg, log: log, now: time.Now}
}

// Run 消费全部登记的队列和死信队列，直到 ctx 结束。ctx 结束后不再取新任务，正在处理的任务做完（或到各自的超时）
// 再返回；已取到但还没开始的任务退回队列，只是在等的见 Stopping。RabbitMQ 断开时自动重连。
func (w *Worker) Run(ctx context.Context) {
	ctx = WithStop(ctx, ctx.Done())
	var wg sync.WaitGroup
	for _, q := range w.reg.Queues() {
		wg.Go(func() { w.loop(ctx, "队列 "+w.topo.Queue(q.Name), func() error { return w.consume(ctx, q) }) })
	}
	wg.Go(func() { w.loop(ctx, "死信队列", func() error { return w.consumeDead(ctx) }) })
	wg.Wait()
}

// loop 反复运行 run，出错后退避重连，直到 ctx 结束。
func (w *Worker) loop(ctx context.Context, what string, run func() error) {
	backoff := time.Second
	for {
		start := time.Now()
		err := run()
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		w.log.Warn("消费中断，稍后重连", "what", what, "err", err, "retry_in", backoff.String())
		if !sleep(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

// consume 在一个通道上消费队列 q，直到 ctx 结束（返回 nil）或通道断开（返回错误）。
func (w *Worker) consume(ctx context.Context, q QueueConfig) error {
	ch, err := w.conn.Channel(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()
	if err := w.topo.DeclareQueue(ch, q.Name); err != nil {
		return err
	}
	prefetch := q.Concurrency
	if q.batch != nil {
		prefetch *= q.Batch
	}
	if err := ch.Qos(prefetch, 0, false); err != nil {
		return fmt.Errorf("设置预取数：%w", err)
	}
	// 同一通道发布重试和死信，确认模式下等 RabbitMQ 确认后再确认原消息。
	if err := ch.Confirm(false); err != nil {
		return fmt.Errorf("打开发布确认：%w", err)
	}
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))
	tag := "im-" + NewID().String()
	deliveries, err := ch.Consume(w.topo.Queue(q.Name), tag, false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("开始消费 %s：%w", w.topo.Queue(q.Name), err)
	}

	var stopping atomic.Bool
	var wg sync.WaitGroup
	var hands <-chan *hand
	if q.batch != nil {
		hands = w.received(q, deliveries, prefetch)
	}
	for range q.Concurrency {
		wg.Go(func() {
			if q.batch != nil {
				w.batches(ctx, ch, q, hands, &stopping)
				return
			}
			for d := range deliveries {
				if stopping.Load() {
					_ = d.Nack(false, true) // 还没开始的退回队列
					continue
				}
				h := w.progress.take(w.topo.Queue(q.Name), d)
				w.progress.start(h)
				w.process(ctx, ch, q, d)
				w.progress.done(h)
			}
		})
	}
	select {
	case <-ctx.Done():
		stopping.Store(true)
		_ = ch.Cancel(tag, false) // 不再取新任务；已缓冲的随 deliveries 关闭而退回
		wg.Wait()
		return nil
	case e := <-closed:
		wg.Wait() // 通道断开后 deliveries 会关闭；正在处理的做完，确认会失败，消息由 RabbitMQ 重新投递
		if e == nil {
			return errors.New("通道已关闭")
		}
		return e
	}
}

// process 处理一条消息，并确认、重试或转进死信。
func (w *Worker) process(ctx context.Context, ch *amqp.Channel, q QueueConfig, d amqp.Delivery) {
	id, err := ParseID(d.MessageId)
	if err != nil {
		w.fail(ctx, ch, q, d, Permanent(err))
		return
	}
	t := &Task{ID: id, Kind: d.Type, Payload: d.Body, Attempts: int(attempts(d.Headers)), Since: Since(d.Body, d.Timestamp), db: w.db}
	hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), q.Timeout)
	defer cancel()
	err = w.run(hctx, t)
	if errors.Is(err, ErrStopped) && ctx.Err() != nil {
		w.log.Info("im-worker 正在停止，没做完的任务退回队列", "queue", w.topo.Queue(q.Name), "kind", d.Type, "task_id", d.MessageId)
		_ = d.Nack(false, true)
		return
	}
	if err != nil {
		w.fail(ctx, ch, q, d, err)
		return
	}
	if w.afterCommit != nil {
		w.afterCommit(t)
	}
	if err := d.Ack(false); err != nil {
		w.log.Warn("确认任务失败，RabbitMQ 会重新投递（按任务 ID 去重）", "queue", w.topo.Queue(q.Name), "task_id", id.String(), "err", err)
	}
}

// run 跑处理函数，并在同一事务里记下任务已完成。已经完成过的任务直接返回 nil。
func (w *Worker) run(ctx context.Context, t *Task) (err error) {
	q := db.New(w.db)
	n, err := q.TaskDone(ctx, t.ID[:])
	if err != nil {
		return fmt.Errorf("查询任务是否已完成：%w", err)
	}
	if n > 0 {
		return nil
	}
	h := w.reg.handler(t.Kind)
	if h == nil {
		return errNoHandler(t.Kind)
	}
	defer func() {
		if t.tx != nil {
			_ = t.tx.Rollback() // 已提交时什么都不做
		}
	}()
	if err := call(ctx, h, t); err != nil {
		return err
	}
	tx, err := t.Tx(ctx)
	if err != nil {
		return err
	}
	if err := db.New(tx).InsertTaskDone(ctx, db.InsertTaskDoneParams{TaskID: t.ID[:], Kind: t.Kind, DoneAt: w.now().UTC()}); err != nil {
		if mysql.IsDuplicateKey(err) {
			return nil // 另一个消费者同时做完了同一任务；本次的改动随回滚撤销
		}
		return fmt.Errorf("记录任务已完成：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交任务的事务：%w", err)
	}
	return nil
}

func errNoHandler(kind string) error { return fmt.Errorf("没有登记的任务类型：%s", kind) }

// call 调用处理函数，把 panic 变成错误。
func call(ctx context.Context, h Handler, t *Task) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("处理时 panic：%v", r)
		}
	}()
	return h(ctx, t)
}

// fail 把失败的任务发到下一级重试队列，重试用尽或不可重试时发到死信队列；发布确认后再确认原消息。
func (w *Worker) fail(ctx context.Context, ch *amqp.Channel, q QueueConfig, d amqp.Delivery, cause error) {
	now := w.now()
	n := attempts(d.Headers)
	first, ok := headerTime(d.Headers, headerFirstFailed)
	if !ok {
		first = now
	}
	msg := truncate(cause.Error(), 500)
	headers := amqp.Table{
		headerAttempts:    n + 1,
		headerFirstFailed: formatTime(first),
		headerLastError:   msg,
	}
	target := w.topo.DeadQueue()
	if int(n) < len(w.topo.Delays) && !isPermanent(cause) {
		target = w.topo.RetryQueue(q.Name, int(n))
	} else {
		headers[headerQueue] = w.topo.Queue(q.Name)
		headers[headerDeadAt] = formatTime(now)
	}
	w.log.Warn("任务失败", "queue", w.topo.Queue(q.Name), "kind", d.Type, "task_id", d.MessageId, "attempt", n+1, "to", target, "err", msg)

	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), confirmTimeout)
	defer cancel()
	dc, err := ch.PublishWithDeferredConfirmWithContext(pctx, "", target, false, false, amqp.Publishing{
		MessageId:    d.MessageId,
		Type:         d.Type,
		ContentType:  d.ContentType,
		DeliveryMode: amqp.Persistent,
		Timestamp:    d.Timestamp,
		Headers:      headers,
		Body:         d.Body,
	})
	if err == nil {
		var acked bool
		acked, err = dc.WaitContext(pctx)
		if err == nil && !acked {
			err = errors.New("RabbitMQ 拒绝了消息")
		}
	}
	if err != nil {
		// 没发出去：退回原队列稍后再处理（不计失败次数）。先等一会儿，免得空转。
		w.log.Error("转发失败的任务没成功，退回原队列", "to", target, "err", err)
		sleep(ctx, time.Second)
		_ = d.Nack(false, true)
		return
	}
	_ = d.Ack(false)
}
