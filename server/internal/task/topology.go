package task

import (
	"fmt"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Topology 是 RabbitMQ 上的队列布置。每个队列 Q（加前缀后的名字）有：
//
//   - Q：工作队列，仲裁队列，持久化；任务经默认交换机按队列名投递进来。同一条消息被取走又没确认（消费者中途退出）
//     达到 DeliveryLimit 次时，RabbitMQ 把它转进死信队列，免得一条让进程崩溃的任务反复拖垮消费者。
//   - Q.retry.10s、Q.retry.1m、Q.retry.5m、Q.retry.30m：延迟重试队列，没有消费者；消息在里面放满
//     对应的时间后过期，经死信机制回到 Q（at-least-once，不会在途中丢失）。
//
// 另有一个公共的死信队列 {前缀}dead：四级重试后仍失败的任务进这里，由死信消费者转存到 MySQL。
type Topology struct {
	// Prefix 是队列名前缀，生产为 im.；测试用随机前缀隔离。
	Prefix string
	// Delays 是各级重试前等待的时间，生产为 10 秒、1 分钟、5 分钟、30 分钟；测试用很短的时间。
	Delays []time.Duration
}

// DefaultTopology 是生产用的队列布置（技术设计「关键取舍」：按 10 秒、1 分钟、5 分钟、30 分钟分级延迟重试）。
func DefaultTopology() Topology {
	return Topology{
		Prefix: "im.",
		Delays: []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute},
	}
}

// Queue 返回工作队列的完整名字。
func (t Topology) Queue(queue string) string { return t.Prefix + queue }

// RetryQueue 返回第 level 级（从 0 起）延迟重试队列的完整名字。
func (t Topology) RetryQueue(queue string, level int) string {
	return t.Queue(queue) + ".retry." + delayLabel(t.Delays[level])
}

// WorkQueue 返回队列 name（完整名字）所属的工作队列：延迟重试队列换成它的工作队列，其他原样返回。
func (t Topology) WorkQueue(name string) string {
	for _, d := range t.Delays {
		if q, ok := strings.CutSuffix(name, ".retry."+delayLabel(d)); ok {
			return q
		}
	}
	return name
}

// DeadQueue 返回死信队列的完整名字。
func (t Topology) DeadQueue() string { return t.Prefix + "dead" }

func delayLabel(d time.Duration) string {
	switch {
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	default:
		return fmt.Sprintf("%dms", d/time.Millisecond)
	}
}

// DeliveryLimit 是同一条消息最多被取走几次（RabbitMQ 4 仲裁队列的默认值）。
const DeliveryLimit = 20

func quorum() amqp.Table { return amqp.Table{"x-queue-type": "quorum"} }

// deadLetterTo 让队列里过期或超过投递次数的消息转进 target 队列。仲裁队列的死信默认最多一次，
// 改成至少一次（要求队列满时拒绝新消息），途中不丢任务。
func deadLetterTo(args amqp.Table, target string) amqp.Table {
	args["x-dead-letter-exchange"] = ""
	args["x-dead-letter-routing-key"] = target
	args["x-dead-letter-strategy"] = "at-least-once"
	args["x-overflow"] = "reject-publish"
	return args
}

// DeclareQueue 声明死信队列、工作队列和它的各级延迟重试队列（已存在且参数相同时什么都不做）。
func (t Topology) DeclareQueue(ch *amqp.Channel, queue string) error {
	if err := t.DeclareDead(ch); err != nil {
		return err
	}
	args := deadLetterTo(quorum(), t.DeadQueue())
	args["x-delivery-limit"] = DeliveryLimit
	if _, err := ch.QueueDeclare(t.Queue(queue), true, false, false, false, args); err != nil {
		return fmt.Errorf("声明队列 %s：%w", t.Queue(queue), err)
	}
	for level, d := range t.Delays {
		args := deadLetterTo(quorum(), t.Queue(queue))
		args["x-message-ttl"] = d.Milliseconds()
		if _, err := ch.QueueDeclare(t.RetryQueue(queue, level), true, false, false, false, args); err != nil {
			return fmt.Errorf("声明队列 %s：%w", t.RetryQueue(queue, level), err)
		}
	}
	return nil
}

// DeclareDead 声明死信队列。
func (t Topology) DeclareDead(ch *amqp.Channel) error {
	if _, err := ch.QueueDeclare(t.DeadQueue(), true, false, false, false, quorum()); err != nil {
		return fmt.Errorf("声明队列 %s：%w", t.DeadQueue(), err)
	}
	return nil
}

// DeleteQueues 删除工作队列和它的延迟重试队列；只给测试清理用。
func (t Topology) DeleteQueues(ch *amqp.Channel, queue string) error {
	for level := range t.Delays {
		if _, err := ch.QueueDelete(t.RetryQueue(queue, level), false, false, false); err != nil {
			return err
		}
	}
	_, err := ch.QueueDelete(t.Queue(queue), false, false, false)
	return err
}
