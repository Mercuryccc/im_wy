package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/mq"
)

const (
	publishBatch   = 100              // 每批最多投递的条数
	publishPoll    = time.Second      // 没人 Kick 时多久查一次 outbox
	confirmTimeout = 10 * time.Second // 等发布确认的最长时间
	maxBackoff     = 30 * time.Second // RabbitMQ 或 MySQL 不可用时重试间隔的上限
	refusedRetry   = time.Minute      // 建不了的队列隔多久再试
)

// Publisher 是投递协程：把 outbox 里的任务发布到 RabbitMQ，收到发布确认后删除。im-server 和 im-worker 各跑一个，
// 用 SKIP LOCKED 分开各自取的行。投递和删除之间进程退出时，任务会再投递一次，由消费者按任务 ID 去重。
type Publisher struct {
	db   *sql.DB
	conn *mq.Conn
	topo Topology
	log  *slog.Logger
	kick chan struct{}

	// 下面只在 Run（或测试直接调的 publishPending）所在的协程里用。
	ch       *amqp.Channel
	returns  chan amqp.Return
	declared map[string]bool
	refused  map[string]time.Time // 建不了的队列，到这个时间再试；之前跳过它的任务
}

// NewPublisher 返回投递协程，用 Run 启动。
func NewPublisher(sqlDB *sql.DB, conn *mq.Conn, topo Topology, log *slog.Logger) *Publisher {
	if log == nil {
		log = slog.Default()
	}
	return &Publisher{db: sqlDB, conn: conn, topo: topo, log: log, kick: make(chan struct{}, 1), refused: map[string]time.Time{}}
}

// Kick 让投递协程马上查一次 outbox；业务事务提交后调用。不阻塞。
func (p *Publisher) Kick() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// Run 一直投递，直到 ctx 结束。
func (p *Publisher) Run(ctx context.Context) {
	defer p.closeChannel()
	tick := time.NewTicker(publishPoll)
	defer tick.Stop()
	backoff := time.Second
	for {
		n, err := p.publishPending(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			p.log.Warn("投递异步任务失败，稍后重试", "err", err, "retry_in", backoff.String())
			if !sleep(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}
		backoff = time.Second
		if n == publishBatch {
			continue // 可能还有，接着投
		}
		select {
		case <-ctx.Done():
			return
		case <-p.kick:
		case <-tick.C:
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// channel 返回处于确认模式的通道；断开过就重开。
func (p *Publisher) channel(ctx context.Context) (*amqp.Channel, error) {
	if p.ch != nil && !p.ch.IsClosed() {
		return p.ch, nil
	}
	p.closeChannel()
	ch, err := p.conn.Channel(ctx)
	if err != nil {
		return nil, err
	}
	if err := ch.Confirm(false); err != nil {
		_ = ch.Close()
		return nil, fmt.Errorf("打开发布确认：%w", err)
	}
	// 队列不存在时消息会被退回（mandatory）；缓冲要大于一批的条数，免得阻塞连接的读协程。
	p.returns = ch.NotifyReturn(make(chan amqp.Return, 2*publishBatch))
	p.ch = ch
	p.declared = map[string]bool{}
	return ch, nil
}

func (p *Publisher) closeChannel() {
	if p.ch != nil {
		_ = p.ch.Close()
		p.ch = nil
	}
}

// skip 是现在要跳过的队列，至少有一项（见 LockOutboxBatch）。
func (p *Publisher) skip(now time.Time) []string {
	out := []string{""}
	for q, until := range p.refused {
		if now.Before(until) {
			out = append(out, q)
		} else {
			delete(p.refused, q)
		}
	}
	return out
}

// declareRefused 报告 err 是不是 RabbitMQ 不让建这个队列（例如已有同名队列、参数不同），而不是连接出了问题。
func declareRefused(err error) bool {
	var e *amqp.Error
	return errors.As(err, &e) && (e.Code == amqp.PreconditionFailed || e.Code == amqp.ResourceLocked || e.Code == amqp.AccessRefused)
}

// publishPending 投递一批，返回投递成功（已确认并删除）的条数。
func (p *Publisher) publishPending(ctx context.Context) (int, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)
	rows, err := q.LockOutboxBatch(ctx, db.LockOutboxBatchParams{Skip: p.skip(time.Now()), Limit: publishBatch})
	if err != nil {
		return 0, fmt.Errorf("读 outbox：%w", err)
	}
	if len(rows) == 0 {
		return 0, tx.Commit()
	}
	ch, err := p.channel(ctx)
	if err != nil {
		return 0, err
	}
	for _, r := range rows { // 都建好再发布：建不了时 RabbitMQ 会关掉通道，已经发布的就等不到确认了
		if p.declared[r.Queue] {
			continue
		}
		if err := p.topo.DeclareQueue(ch, r.Queue); err != nil {
			p.closeChannel()
			if !declareRefused(err) {
				return 0, err
			}
			// 只跳过这个队列的任务，别的照常投递
			p.log.Error("建不了队列，先跳过它的任务", "queue", p.topo.Queue(r.Queue), "err", err, "retry_in", refusedRetry.String())
			p.refused[r.Queue] = time.Now().Add(refusedRetry)
			p.Kick()
			return 0, nil
		}
		p.declared[r.Queue] = true
	}
	confirms := make([]*amqp.DeferredConfirmation, len(rows))
	for i, r := range rows {
		id, err := idFromBytes(r.TaskID)
		if err != nil {
			return 0, fmt.Errorf("outbox %d：%w", r.ID, err)
		}
		dc, err := ch.PublishWithDeferredConfirmWithContext(ctx, "", p.topo.Queue(r.Queue), true, false, amqp.Publishing{
			MessageId:    id.String(),
			Type:         r.Kind,
			ContentType:  "application/json",
			DeliveryMode: amqp.Persistent,
			Timestamp:    r.CreatedAt,
			Headers:      amqp.Table{headerAttempts: int32(0)},
			Body:         r.Payload,
		})
		if err != nil {
			p.closeChannel()
			return 0, fmt.Errorf("发布任务：%w", err)
		}
		confirms[i] = dc
	}
	waitCtx, cancel := context.WithTimeout(ctx, confirmTimeout)
	defer cancel()
	acked := make([]bool, len(rows))
	for i, dc := range confirms {
		ok, err := dc.WaitContext(waitCtx)
		if err != nil {
			// 没等到确认：这一批都不删，下次再投（可能重复，消费者去重）。
			p.closeChannel()
			return 0, fmt.Errorf("等待发布确认：%w", err)
		}
		acked[i] = ok
	}
	// 退回的消息先于它的确认到达，确认都收到后退回的也都在通道里了。
	returned := map[string]bool{}
	for drained := false; !drained; {
		select {
		case r := <-p.returns:
			returned[r.MessageId] = true
		default:
			drained = true
		}
	}
	var done []int64
	for i, r := range rows {
		id, _ := idFromBytes(r.TaskID)
		switch {
		case returned[id.String()]:
			p.log.Error("任务被 RabbitMQ 退回（队列不存在），稍后重投", "queue", p.topo.Queue(r.Queue), "kind", r.Kind)
			delete(p.declared, r.Queue)
		case !acked[i]:
			p.log.Warn("RabbitMQ 拒绝了任务，稍后重投", "queue", p.topo.Queue(r.Queue), "kind", r.Kind)
		default:
			done = append(done, r.ID)
		}
	}
	if len(done) > 0 {
		if err := q.DeleteOutbox(ctx, done); err != nil {
			return 0, fmt.Errorf("删除已投递的 outbox：%w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(done), nil
}

// OutboxStats 是还没投递的任务数和最早一条等了多久（docs/api/http/monitor.md 概览的 outbox）。
type OutboxStats struct {
	Pending       int64
	OldestSeconds int64
}

// Outbox 返回 outbox 的积压情况。
func Outbox(ctx context.Context, sqlDB *sql.DB, now time.Time) (OutboxStats, error) {
	q := db.New(sqlDB)
	n, err := q.CountOutbox(ctx)
	if err != nil || n == 0 {
		return OutboxStats{Pending: n}, err
	}
	oldest, err := q.OldestOutbox(ctx)
	if errors.Is(err, sql.ErrNoRows) { // 刚好投递完
		return OutboxStats{}, nil
	} else if err != nil {
		return OutboxStats{}, err
	}
	return OutboxStats{Pending: n, OldestSeconds: max(0, int64(now.Sub(oldest)/time.Second))}, nil
}
