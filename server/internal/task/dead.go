package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// consumeDead 把死信队列里的任务转存到 dead_tasks 表，直到 ctx 结束（返回 nil）或通道断开（返回错误）。
func (w *Worker) consumeDead(ctx context.Context) error {
	ch, err := w.conn.Channel(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = ch.Close() }()
	if err := w.topo.DeclareDead(ch); err != nil {
		return err
	}
	if err := ch.Qos(10, 0, false); err != nil {
		return fmt.Errorf("设置预取数：%w", err)
	}
	deliveries, err := ch.Consume(w.topo.DeadQueue(), "", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("开始消费 %s：%w", w.topo.DeadQueue(), err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-deliveries:
			if !ok {
				return errors.New("死信队列的通道已关闭")
			}
			if err := w.storeDead(ctx, d); err != nil {
				w.log.Error("转存死信失败，稍后重试", "task_id", d.MessageId, "err", err)
				sleep(ctx, time.Second)
				_ = d.Nack(false, true)
				continue
			}
			_ = d.Ack(false)
		}
	}
}

// storeDead 写一条死信记录；同一条死信消息重复送达时按 (task_id, dead_at) 忽略。定时任务的运行记录同时改为失败：
// 留着“正在运行”的话，再也发起不了同一种任务。
func (w *Worker) storeDead(ctx context.Context, d amqp.Delivery) error {
	now := w.now().UTC()
	id, err := ParseID(d.MessageId)
	if err != nil {
		id = ID{} // 不合法的任务 ID 记成全 0，仍转存，免得死信队列堵住
	}
	queue, _ := d.Headers[headerQueue].(string)
	lastError, _ := d.Headers[headerLastError].(string)
	deadAt, ok := headerTime(d.Headers, headerDeadAt)
	if !ok {
		// 不是消费者转来的：RabbitMQ 因投递次数超限把它从工作队列转了过来。
		q, at := lastDeath(d.Headers)
		queue, deadAt = w.topo.WorkQueue(q), at
		if deadAt.IsZero() {
			deadAt = now
		}
		lastError = fmt.Sprintf("消息被取走 %d 次都没有处理完（消费者中途退出）", DeliveryLimit)
	}
	first, ok := headerTime(d.Headers, headerFirstFailed)
	if !ok {
		first = deadAt
	}
	payload := json.RawMessage(d.Body)
	if !json.Valid(payload) {
		payload, _ = json.Marshal(string(d.Body))
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	dbq := db.New(tx)
	n, err := dbq.InsertDeadTask(ctx, db.InsertDeadTaskParams{
		Queue:         queue,
		TaskKind:      truncate(d.Type, 64),
		TaskID:        id[:],
		Payload:       payload,
		Summary:       w.reg.summary(d.Type, d.Body),
		Attempts:      max(attempts(d.Headers), 1),
		LastError:     truncate(lastError, 500),
		FirstFailedAt: first,
		DeadAt:        deadAt,
	})
	if err != nil {
		return err
	}
	if run, ok := jobRunOf(d.Type, payload); ok && n > 0 {
		if err := dbq.FailJobRun(ctx, db.FailJobRunParams{FinishedAt: sql.NullTime{Time: deadAt, Valid: true}, Error: truncate(lastError, 1000), ID: run}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// jobRunOf 返回 task.job 任务的运行记录 ID；别的任务为 false。
func jobRunOf(kind string, payload []byte) (int64, bool) {
	var p jobPayload
	if kind != JobKind.Name || json.Unmarshal(payload, &p) != nil {
		return 0, false
	}
	return p.RunID, true
}

// lastDeath 读 RabbitMQ 转进死信时加的 x-death 头：因投递次数超限从哪个队列转来的，和时间（秒）。
// 不能用 x-first-death-queue：先失败过、在重试队列里过期回来的任务，那里记的是重试队列。
func lastDeath(h amqp.Table) (queue string, at time.Time) {
	deaths, _ := h["x-death"].([]any)
	for i, v := range deaths { // 最近的在前
		t, _ := v.(amqp.Table)
		reason, _ := t["reason"].(string)
		if i > 0 && reason != "delivery_limit" {
			continue
		}
		queue, _ = t["queue"].(string)
		at, _ = t["time"].(time.Time)
		if reason == "delivery_limit" {
			break
		}
	}
	if queue == "" {
		queue, _ = h["x-last-death-queue"].(string)
	}
	return queue, at.UTC()
}

// DeadAction 选出要处理的死信：IDs 和 Queue 二选一（docs/api/http/monitor.md「POST /api/v1/admin/dead-tasks/requeue」）。
type DeadAction struct {
	IDs   []int64
	Queue string // 完整队列名，如 im.search.index：该队列全部待处理的
}

// MaxDeadAction 是一次最多处理的死信数。
const MaxDeadAction = 500

// ErrInvalidDeadAction 是 IDs 和 Queue 都给了或都没给，或 IDs 超过 MaxDeadAction 个。
var ErrInvalidDeadAction = errors.New("ids 和 queue 必须二选一，ids 最多 500 个")

// Requeue 把选中的待处理死信按原任务 ID 重新投递到原队列，重试次数清零，标记为已重新投递；不是待处理的、原队列没有在 reg 登记的跳过。
// 在一个事务里完成；返回处理和跳过的条数。提交后调 Publisher.Kick 可以马上投递。
func Requeue(ctx context.Context, sqlDB *sql.DB, topo Topology, reg *Registry, a DeadAction, operatorID int64, now time.Time) (done, skipped int, err error) {
	return handleDead(ctx, sqlDB, a, protocol.MonitorDeadRequeued, operatorID, now, func(tx *sql.Tx, r deadRow) (bool, error) {
		queue, ok := strings.CutPrefix(topo.WorkQueue(r.Queue), topo.Prefix)
		if !ok || !slices.ContainsFunc(reg.Queues(), func(q QueueConfig) bool { return q.Name == queue }) {
			return false, nil
		}
		id, err := idFromBytes(r.TaskID)
		if err != nil {
			return false, err
		}
		if run, ok := jobRunOf(r.TaskKind, r.Payload); ok {
			q := db.New(tx)
			n, err := q.ReopenJobRun(ctx, run)
			if err == nil && n > 0 { // 队列里还有一份同样的任务、已经当成做完时，也要真的再运行一次，否则一直“正在运行”
				err = q.DeleteTaskDone(ctx, r.TaskID)
			}
			if err != nil {
				return false, err
			}
		}
		return true, enqueueID(ctx, tx, id, Kind{Name: r.TaskKind, Queue: queue}, withoutSince(r.Payload), now)
	})
}

// withoutSince 去掉任务内容里的 since（见 Since）：重新投递的从现在算起，不然一投递就按几天前的告警。
func withoutSince(payload json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(payload, &m) != nil || m["since"] == nil {
		return payload
	}
	delete(m, "since")
	out, _ := json.Marshal(m) // 都是读出来的 JSON，不会失败
	return out
}

// Discard 把选中的待处理死信标记为已放弃，不再处理；不是待处理的跳过。
func Discard(ctx context.Context, sqlDB *sql.DB, a DeadAction, operatorID int64, now time.Time) (done, skipped int, err error) {
	return handleDead(ctx, sqlDB, a, protocol.MonitorDeadDiscarded, operatorID, now, nil)
}

type deadRow struct {
	ID       int64
	Queue    string
	TaskKind string
	TaskID   []byte
	Payload  json.RawMessage
	Status   string
}

// handleDead 在一个事务里处理选中的死信：each 处理一条，返回 false 是跳过它；为空时只标记。
func handleDead(ctx context.Context, sqlDB *sql.DB, a DeadAction, status string, operatorID int64, now time.Time,
	each func(tx *sql.Tx, r deadRow) (bool, error)) (done, skipped int, err error) {
	if (len(a.IDs) == 0) == (a.Queue == "") || len(a.IDs) > MaxDeadAction {
		return 0, 0, ErrInvalidDeadAction
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)
	var rows []deadRow
	if len(a.IDs) > 0 {
		got, err := q.LockDeadTasksByID(ctx, a.IDs)
		if err != nil {
			return 0, 0, err
		}
		for _, r := range got {
			rows = append(rows, deadRow(r))
		}
		skipped = len(uniq(a.IDs)) - len(got) // 不存在的也算跳过
	} else {
		got, err := q.LockPendingDeadTasksByQueue(ctx, db.LockPendingDeadTasksByQueueParams{Queue: a.Queue, Limit: MaxDeadAction})
		if err != nil {
			return 0, 0, err
		}
		for _, r := range got {
			rows = append(rows, deadRow(r))
		}
	}
	var ids []int64
	for _, r := range rows {
		if r.Status != protocol.MonitorDeadPending {
			skipped++
			continue
		}
		if each != nil {
			if ok, err := each(tx, r); err != nil {
				return 0, 0, err
			} else if !ok {
				skipped++
				continue
			}
		}
		ids = append(ids, r.ID)
	}
	if len(ids) > 0 {
		err := q.MarkDeadTasks(ctx, db.MarkDeadTasksParams{
			Status:    status,
			HandledBy: sql.NullInt64{Int64: operatorID, Valid: operatorID != 0},
			HandledAt: sql.NullTime{Time: now.UTC(), Valid: true},
			Ids:       ids,
		})
		if err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return len(ids), skipped, nil
}

func uniq(ids []int64) map[int64]bool {
	m := make(map[int64]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}
