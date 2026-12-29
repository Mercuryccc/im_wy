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
	Since   int64 `json:"since"`   // 手上的任务里最早的（见函数 Since），不算重试的
	Waiting int64 `json:"waiting"` // 手上还没开始处理的里最早的，不算重试的
	Unacked int   `json:"unacked"` // 手上还没做完的任务数，包括还没开始的
}

// progress 是 im-worker 各队列的进度。
type progress struct {
	mu     sync.Mutex
	queues map[string]*queueProgress
}

type queueProgress struct {
	picked time.Time
	hands  map[*hand]bool // 值是有没有开始处理
}

// hand 是取到手上的一个任务。
type hand struct {
	amqp.Delivery
	q     *queueProgress
	since time.Time
}

// take 记下从队列 queue 取到的一个任务。成批处理的队列会先取到很多，等着凑批或等前一批做完，这时还没有 start。
func (p *progress) take(queue string, d amqp.Delivery) *hand {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.queues == nil {
		p.queues = map[string]*queueProgress{}
	}
	q := p.queues[queue]
	if q == nil {
		q = &queueProgress{hands: map[*hand]bool{}}
		p.queues[queue] = q
	}
	if d.Timestamp.After(q.picked) {
		q.picked = d.Timestamp
	}
	h := &hand{Delivery: d, q: q, since: Since(d.Body, d.Timestamp)}
	q.hands[h] = false
	return h
}

// start 记下开始处理这些任务。
func (p *progress) start(hs ...*hand) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, h := range hs {
		h.q.hands[h] = true
	}
}

// done 记下这些任务不在手上了，无论成功、重试还是退回。
func (p *progress) done(hs ...*hand) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, h := range hs {
		delete(h.q.hands, h)
	}
}

// inHand 是这些队列一共有几个任务在手上。
func (w *Worker) inHand(queues ...string) (n int64) {
	p := &w.progress
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, name := range queues {
		if q := p.queues[w.topo.Queue(name)]; q != nil {
			n += int64(len(q.hands))
		}
	}
	return n
}

// reports 是各队列现在的记录。
func (p *progress) reports(now time.Time) map[string]report {
	p.mu.Lock()
	defer p.mu.Unlock()
	earliest := func(at *int64, ms int64) {
		if *at == 0 || ms < *at {
			*at = ms
		}
	}
	out := make(map[string]report, len(p.queues))
	for name, q := range p.queues {
		r := report{At: now.UnixMilli(), Picked: q.picked.UnixMilli(), Unacked: len(q.hands)}
		for h, started := range q.hands {
			if attempts(h.Headers) > 0 {
				continue
			}
			earliest(&r.Since, h.since.UnixMilli())
			if !started {
				earliest(&r.Waiting, h.since.UnixMilli())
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

// Queues 返回各队列的统计，按 queues 的顺序。RabbitMQ 或 Redis 用不了时仍返回其余数字（没投递出去的等了多久只看 MySQL），同时返回错误。
func (m *Meter) Queues(ctx context.Context, queues []QueueConfig, now time.Time) ([]QueueStat, error) {
	rows, err := db.New(m.DB).OldestOutboxByQueue(ctx)
	if err != nil {
		return nil, err
	}
	outbox := map[string]time.Time{}
	for _, r := range rows {
		outbox[m.Topo.Queue(r.Queue)] = r.CreatedAt
	}
	list, err := QueueStats(ctx, m.Conn, m.DB, m.Topo, queues)
	if err != nil {
		for _, q := range queues {
			list = append(list, protocol.MonitorQueue{Name: m.Topo.Queue(q.Name), Label: q.Label})
		}
		return unpublished(list, outbox, now), err
	}
	return m.ages(ctx, list, outbox, now)
}

// unpublished 只按还没投递的任务算各队列的 Unfinished。outbox 是各队列最早一条的产生时间。
func unpublished(list []protocol.MonitorQueue, outbox map[string]time.Time, now time.Time) []QueueStat {
	out := make([]QueueStat, len(list))
	for i, q := range list {
		out[i].MonitorQueue = q
		if t, ok := outbox[q.Name]; ok {
			out[i].Unfinished = max(now.Sub(t), 0)
		}
	}
	return out
}

// ages 给 list 补上等待时间。
func (m *Meter) ages(ctx context.Context, list []protocol.MonitorQueue, outbox map[string]time.Time, now time.Time) ([]QueueStat, error) {
	since := func(t time.Time) time.Duration { return max(now.Sub(t), 0) }
	out := unpublished(list, outbox, now)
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
			if q.Unacked = int64(r.Unacked); q.Consumers == 0 {
				// 一个任务做了 30 分钟以上，RabbitMQ 会断开通道，把它退回队列；做完才会重新连上。退回的就是手上这几个，不算在等
				q.Ready = max(q.Ready-q.Unacked, 0)
			}
			if r.Waiting > 0 {
				q.OldestSeconds = int64(since(time.UnixMilli(r.Waiting)) / time.Second)
			}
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
		q.OldestSeconds = max(q.OldestSeconds, int64(wait/time.Second))
		q.Unfinished = max(q.Unfinished, wait)
	}
	return out, nil
}
