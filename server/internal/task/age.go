package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/mq"
	"im/server/internal/protocol"
)

// 队列里最早的任务等了多久（docs/api/http/monitor.md 的 oldest_seconds、queue_backlog、search_lag）。
//
// RabbitMQ 不告诉队首消息的时间，这里从两边推算：im-worker 每 5 秒在 Redis 里记下各队列最近取走的任务是什么时候产生的；
// 看队列的一方每次记下“这时队列是空的”。队列先进先出，所以还在等的任务一定比最近取走的新，也比上次看到队列空着的时候新，
// 两个时间里较晚的那个就是最早可能的时间，误差不超过两次查看的间隔。

const (
	reportEvery = 5 * time.Second
	reportFresh = 30 * time.Second     // 这么久没有新的记录，就当 im-worker 停了，手上没有任务
	ageKeep     = 90 * 24 * time.Hour  // 队列卡住时不能先过期，否则会被当成刚开始等
	ageIdle     = "task:queue:idle:"   // 上次看到队列空着的时间
	ageProgress = "task:queue:worker:" // im-worker 的记录，见 report
)

// KV 是 Redis 里的键值，由 kv.Client 实现。
type KV interface {
	Get(ctx context.Context, key string) (value string, ok bool, err error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
}

// report 是 im-worker 对一个队列的记录，时间是毫秒，没有时为 0。
type report struct {
	At      int64 `json:"at"`
	Picked  int64 `json:"picked"`  // 取走过的任务里最晚产生的
	Since   int64 `json:"since"`   // 手上的任务里最早产生的，不算重试的
	Unacked int   `json:"unacked"` // 手上还没做完的任务数
}

// progress 是 im-worker 各队列的进度。
type progress struct {
	mu     sync.Mutex
	queues map[string]*queueProgress
}

type queueProgress struct {
	picked time.Time
	hands  map[int]hand
	next   int
}

// hand 是正在处理的一个或一批任务。
type hand struct {
	n     int
	since time.Time
}

// begin 记下开始处理队列 queue 的这些任务；处理完（无论成功、重试还是退回）调用返回的函数。
func (p *progress) begin(queue string, ds ...amqp.Delivery) (done func()) {
	h := hand{n: len(ds)}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.queues == nil {
		p.queues = map[string]*queueProgress{}
	}
	q := p.queues[queue]
	if q == nil {
		q = &queueProgress{hands: map[int]hand{}}
		p.queues[queue] = q
	}
	for _, d := range ds {
		if d.Timestamp.After(q.picked) {
			q.picked = d.Timestamp
		}
		if attempts(d.Headers) == 0 && (h.since.IsZero() || d.Timestamp.Before(h.since)) {
			h.since = d.Timestamp
		}
	}
	id := q.next
	q.next++
	q.hands[id] = h
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(q.hands, id)
	}
}

// reports 是各队列现在的记录。
func (p *progress) reports(now time.Time) map[string]report {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]report, len(p.queues))
	for name, q := range p.queues {
		r := report{At: now.UnixMilli(), Picked: q.picked.UnixMilli()}
		for _, h := range q.hands {
			r.Unacked += h.n
			if ms := h.since.UnixMilli(); !h.since.IsZero() && (r.Since == 0 || ms < r.Since) {
				r.Since = ms
			}
		}
		out[name] = r
	}
	return out
}

// Report 每 5 秒把各队列的进度记到 Redis，直到 ctx 结束。im-worker 里和 Run 一起运行。
func (w *Worker) Report(ctx context.Context, kv KV) {
	for sleep(ctx, reportEvery) {
		for name, r := range w.progress.reports(w.now()) {
			raw, err := json.Marshal(r)
			if err == nil {
				err = kv.Set(ctx, ageProgress+name, string(raw), ageKeep)
			}
			if err != nil && ctx.Err() == nil {
				w.log.Warn("记录队列进度失败", "queue", name, "err", err)
				break
			}
		}
	}
}

// QueueStat 是一个队列的统计。
type QueueStat struct {
	protocol.MonitorQueue
	// Unfinished 是最早一个还没做完的任务已经过了多久：还没投递的、等待的和正在处理的都算，不算等着重试的；没有为 0。
	Unfinished time.Duration
}

// Meter 统计各队列。
type Meter struct {
	DB   *sql.DB
	Conn *mq.Conn
	KV   KV
	Topo Topology
}

// Queues 返回各队列的统计，按 queues 的顺序。Redis 读不了时仍返回其余数字，同时返回错误。
func (m *Meter) Queues(ctx context.Context, queues []QueueConfig, now time.Time) ([]QueueStat, error) {
	list, err := QueueStats(ctx, m.Conn, m.DB, m.Topo, queues)
	if err != nil {
		return nil, err
	}
	rows, err := db.New(m.DB).OldestOutboxByQueue(ctx)
	if err != nil {
		return nil, err
	}
	outbox := map[string]time.Time{}
	for _, r := range rows {
		outbox[m.Topo.Queue(r.Queue)] = r.CreatedAt
	}
	return m.ages(ctx, list, outbox, now)
}

// ages 给 list 补上等待时间。outbox 是各队列最早一条还没投递的任务的产生时间。
func (m *Meter) ages(ctx context.Context, list []protocol.MonitorQueue, outbox map[string]time.Time, now time.Time) ([]QueueStat, error) {
	since := func(t time.Time) time.Duration { return max(now.Sub(t), 0) }
	out := make([]QueueStat, len(list))
	for i, q := range list {
		out[i].MonitorQueue = q
		if t, ok := outbox[q.Name]; ok {
			out[i].Unfinished = since(t)
		}
	}
	for i := range out {
		q := &out[i]
		var r report
		if raw, ok, err := m.KV.Get(ctx, ageProgress+q.Name); err != nil {
			return out, fmt.Errorf("读队列 %s 的进度：%w", q.Name, err)
		} else if ok {
			if err := json.Unmarshal([]byte(raw), &r); err != nil {
				return out, fmt.Errorf("队列 %s 的进度：%w", q.Name, err)
			}
		}
		if since(time.UnixMilli(r.At)) < reportFresh {
			q.Unacked = int64(r.Unacked)
			if r.Since > 0 {
				q.Unfinished = max(q.Unfinished, since(time.UnixMilli(r.Since)))
			}
		}
		idle, known, err := m.KV.Get(ctx, ageIdle+q.Name)
		if err != nil {
			return out, fmt.Errorf("读队列 %s 空着的时间：%w", q.Name, err)
		}
		if q.Ready == 0 || !known { // 第一次看就有任务在等：不知道等了多久，从现在算起
			if err := m.KV.Set(ctx, ageIdle+q.Name, strconv.FormatInt(now.UnixMilli(), 10), ageKeep); err != nil {
				return out, fmt.Errorf("记下队列 %s 空着的时间：%w", q.Name, err)
			}
			continue
		}
		ms, _ := strconv.ParseInt(idle, 10, 64)
		wait := since(time.UnixMilli(max(ms, r.Picked)))
		q.OldestSeconds = int64(wait / time.Second)
		q.Unfinished = max(q.Unfinished, wait)
	}
	return out, nil
}
