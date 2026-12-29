// Package task 是异步任务框架（技术设计「关键取舍」后台任务走消息队列、「服务端模块」task）：
//
//   - 业务代码在自己的事务里用 Enqueue 写一条 outbox 记录；事务提交后，投递协程（Publisher）把它发布到
//     RabbitMQ，收到发布确认后删除记录。所以已提交的任务不会丢，没提交的任务不会发出去。
//   - 队列都是持久化的仲裁队列；失败的任务按 10 秒、1 分钟、5 分钟、30 分钟分级延迟重试，仍失败进死信队列，
//     再转存到 MySQL 的 dead_tasks 表，可在后台重新投递或放弃（docs/api/http/monitor.md「死信」）。
//   - 消费者按任务 ID 幂等：同一任务重复投递（发布后没来得及删 outbox、消费到一半进程被杀）只生效一次。
//   - 消费者运行在 im-worker（imserver worker）；每日定时任务也由本包调度，只在主机上运行一份。
//
// 具体的业务任务（缩略图、建索引、Office 转换、清理）在各自的交付项里用本包登记。
package task

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// ID 是任务 ID，16 字节随机数；数据库里存 BINARY(16)，消息里是 32 位十六进制（AMQP 的 message-id）。
type ID [16]byte

// NewID 返回一个新的任务 ID。
func NewID() ID {
	var id ID
	_, _ = rand.Read(id[:]) // crypto/rand.Read 不会返回错误
	return id
}

func (id ID) String() string { return hex.EncodeToString(id[:]) }

// ParseID 解析 32 位十六进制的任务 ID。
func ParseID(s string) (ID, error) {
	var id ID
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(id) {
		return id, fmt.Errorf("任务 ID 格式不对：%q", s)
	}
	copy(id[:], b)
	return id, nil
}

func idFromBytes(b []byte) (ID, error) {
	var id ID
	if len(b) != len(id) {
		return id, errors.New("任务 ID 应为 16 字节")
	}
	copy(id[:], b)
	return id, nil
}

// Kind 是一种任务。
type Kind struct {
	// Name 是任务类型，如 search.index_message、file.preview；出现在死信记录的 task_kind 里。
	Name string
	// Queue 是队列短名，如 search.index；实际的队列名加上 Topology.Prefix（生产为 im.search.index）。
	// 同一队列可以有多种任务，消费者按 Name 分派。
	Queue string
	// Summary 从任务内容得出死信记录里的任务对象说明，只含 ID，如“消息 2048:5531”，不含正文和文件名；可空。
	Summary func(payload []byte) string
}

// 消息头（AMQP headers）。
const (
	headerAttempts    = "x-im-attempts"     // 已失败的次数，第一次投递为 0
	headerFirstFailed = "x-im-first-failed" // 第一次失败的时间（RFC 3339，毫秒）
	headerLastError   = "x-im-last-error"   // 最后一次失败的原因
	headerQueue       = "x-im-queue"        // 原队列短名（进死信队列时带上）
	headerDeadAt      = "x-im-dead-at"      // 进死信队列的时间（RFC 3339，毫秒）
)

const timeLayout = "2006-01-02T15:04:05.000Z07:00"

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

// headerTime 读消息头里的时间；没有或格式不对时 ok 为 false。
func headerTime(h amqp.Table, key string) (time.Time, bool) {
	s, ok := h[key].(string)
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(timeLayout, s)
	return t.UTC(), err == nil
}

// Since 是一个任务最早什么时候排的。做了一段、剩下的重新排成新任务的，在内容里用 since（毫秒）带着最早那次的时间，
// 别的就是产生的时间 at。outbox 的 created_at 仍是当时的，那是用来看投递有没有积压的。
func Since(payload []byte, at time.Time) time.Time {
	var p struct {
		Since int64 `json:"since"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Since <= 0 || p.Since >= at.UnixMilli() {
		return at
	}
	return time.UnixMilli(p.Since).UTC()
}

// attempts 读消息头里的失败次数；没有或格式不对时为 0。
func attempts(h amqp.Table) int32 {
	var n int64
	switch v := h[headerAttempts].(type) {
	case int32:
		n = int64(v)
	case int64:
		n = v
	case int:
		n = int64(v)
	case int16:
		n = int64(v)
	case int8:
		n = int64(v)
	case uint8:
		n = int64(v)
	}
	if n < 0 || n > 1<<20 {
		return 0
	}
	return int32(n)
}
