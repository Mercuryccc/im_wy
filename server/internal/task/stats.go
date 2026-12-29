package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/mq"
	"im/server/internal/protocol"
)

// statsTimeout 是看一遍各队列最多用多久。
const statsTimeout = 5 * time.Second

// Backlog 返回这几个队列一共还有多少任务没做：没投递的（outbox 不分队列，全算上）、等待的和等着重试的，不含正在处理的（见 Worker.Backlog）。
func Backlog(ctx context.Context, conn *mq.Conn, sqlDB *sql.DB, topo Topology, queues ...string) (int64, error) {
	// 先数 outbox 再看队列：中间投递过去的最多多算，不会漏
	n, err := db.New(sqlDB).CountOutbox(ctx)
	if err != nil {
		return 0, err
	}
	list := make([]QueueConfig, len(queues))
	for i, q := range queues {
		list[i].Name = q
	}
	stats, err := QueueStats(ctx, conn, sqlDB, topo, list)
	for _, q := range stats {
		n += q.Ready + q.Retrying
	}
	return n, err
}

// Backlog 同上，再算上本进程手上的，包括凑批的和正在处理的。做完一段再把剩下的排进来的任务，两段之间也不会数成 0。
func (w *Worker) Backlog(ctx context.Context, queues ...string) (int64, error) {
	// 前后各数一次手上的：任务回到队列又被取走时，总有一次数得到
	n := w.inHand(queues...)
	waiting, err := Backlog(ctx, w.conn, w.db, w.topo, queues...)
	return n + waiting + w.inHand(queues...), err
}

// QueueStats 返回登记的各队列的积压和死信数（docs/api/http/monitor.md 运行概览的 queues），按登记顺序。
//
//   - ready、consumers：工作队列里等待的任务数和消费者数；
//   - retrying：各级延迟重试队列里的任务数之和；
//   - dead：dead_tasks 里本队列还没处理的条数。
//
// unacked、oldest_seconds 这里给 0：AMQP 协议拿不到，由 Meter 从 im-worker 的进度推算。
// 队列还没建（没投递过任务）时各项为 0。RabbitMQ 连着但不回应时（容器被冻结、因内存或磁盘不足停读这条连接）最多等 statsTimeout。
func QueueStats(ctx context.Context, conn *mq.Conn, sqlDB *sql.DB, topo Topology, queues []QueueConfig) ([]protocol.MonitorQueue, error) {
	ctx, cancel := context.WithTimeout(ctx, statsTimeout)
	defer cancel()
	dead, err := DeadCounts(ctx, sqlDB)
	if err != nil {
		return nil, err
	}
	type result struct {
		list []protocol.MonitorQueue
		err  error
	}
	done := make(chan result, 1) // 客户端库的调用不理会 ctx：等不到时先返回，连接断开（心跳超时）后它自己结束
	go func() {
		list, err := inspectQueues(ctx, conn, topo, queues, dead)
		done <- result{list, err}
	}()
	select {
	case r := <-done:
		return r.list, r.err
	case <-ctx.Done():
		return nil, fmt.Errorf("RabbitMQ 没有回应：%w", ctx.Err())
	}
}

func inspectQueues(ctx context.Context, conn *mq.Conn, topo Topology, queues []QueueConfig, dead map[string]int64) ([]protocol.MonitorQueue, error) {
	var ch *amqp.Channel
	defer func() {
		if ch != nil {
			_ = ch.Close()
		}
	}()
	// inspect 被动声明队列；队列不存在时 RabbitMQ 会关掉通道，下次重开。
	inspect := func(name string) (amqp.Queue, error) {
		if ch == nil || ch.IsClosed() {
			c, err := conn.Channel(ctx)
			if err != nil {
				return amqp.Queue{}, err
			}
			ch = c
		}
		q, err := ch.QueueDeclarePassive(name, true, false, false, false, nil)
		if err != nil {
			var ae *amqp.Error
			if errors.As(err, &ae) && ae.Code == amqp.NotFound {
				return amqp.Queue{}, nil
			}
			return amqp.Queue{}, err
		}
		return q, nil
	}

	out := make([]protocol.MonitorQueue, 0, len(queues))
	for _, cfg := range queues {
		name := topo.Queue(cfg.Name)
		s := protocol.MonitorQueue{Name: name, Label: cfg.Label, Dead: dead[name]}
		q, err := inspect(name)
		if err != nil {
			return nil, fmt.Errorf("查看队列 %s：%w", name, err)
		}
		s.Ready, s.Consumers = int64(q.Messages), q.Consumers
		for level := range topo.Delays {
			rq, err := inspect(topo.RetryQueue(cfg.Name, level))
			if err != nil {
				return nil, fmt.Errorf("查看队列 %s：%w", topo.RetryQueue(cfg.Name, level), err)
			}
			s.Retrying += int64(rq.Messages)
		}
		out = append(out, s)
	}
	return out, nil
}

// DeadCounts 返回各队列还没处理的死信数，键是完整队列名；不在登记的队列里的也有。只查 MySQL。
func DeadCounts(ctx context.Context, sqlDB *sql.DB) (map[string]int64, error) {
	rows, err := db.New(sqlDB).CountPendingDeadByQueue(ctx)
	if err != nil {
		return nil, fmt.Errorf("统计死信：%w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.Queue] = r.N
	}
	return out, nil
}
