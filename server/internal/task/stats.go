package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/mq"
	"im/server/internal/protocol"
)

// Backlog 返回某个队列还有多少任务没做：没投递的（outbox 不分队列，全算上）、等待的和等着重试的，不含正在处理的。
func Backlog(ctx context.Context, conn *mq.Conn, sqlDB *sql.DB, topo Topology, queue string) (int64, error) {
	// 先数 outbox 再看队列：中间投递过去的最多多算，不会漏
	n, err := db.New(sqlDB).CountOutbox(ctx)
	if err != nil {
		return 0, err
	}
	stats, err := QueueStats(ctx, conn, sqlDB, topo, []QueueConfig{{Name: queue}})
	if err != nil {
		return 0, err
	}
	return n + stats[0].Ready + stats[0].Retrying, nil
}

// QueueStats 返回登记的各队列的积压和死信数（docs/api/http/monitor.md 运行概览的 queues），按登记顺序。
//
//   - ready、consumers：工作队列里等待的任务数和消费者数；
//   - retrying：各级延迟重试队列里的任务数之和；
//   - dead：dead_tasks 里本队列还没处理的条数。
//
// unacked、oldest_seconds 这里给 0：AMQP 协议拿不到，要用 RabbitMQ 管理接口，而仲裁队列不提供队首消息的时间（待确认）。
// 队列还没建（没投递过任务）时各项为 0。
func QueueStats(ctx context.Context, conn *mq.Conn, sqlDB *sql.DB, topo Topology, queues []QueueConfig) ([]protocol.MonitorQueue, error) {
	dead := map[string]int64{}
	rows, err := db.New(sqlDB).CountPendingDeadByQueue(ctx)
	if err != nil {
		return nil, fmt.Errorf("统计死信：%w", err)
	}
	for _, r := range rows {
		dead[r.Queue] = r.N
	}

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

// DeadPending 返回还没处理的死信总数（运行概览的 todos.dead_tasks）。
func DeadPending(ctx context.Context, sqlDB *sql.DB) (int64, error) {
	rows, err := db.New(sqlDB).CountPendingDeadByQueue(ctx)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, r := range rows {
		n += r.N
	}
	return n, nil
}
