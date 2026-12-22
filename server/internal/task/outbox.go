package task

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"im/server/internal/db"
)

// Enqueue 在调用方的事务 tx 里写一条待投递的任务，返回任务 ID。事务提交后调 Publisher.Kick 尽快投递；
// 不调也会在 1 秒内投递。payload 序列化成 JSON，只放对象 ID 等，不放消息正文和文件名
// （进了死信会在后台显示，docs/api/http/monitor.md「死信」）。
func Enqueue(ctx context.Context, tx db.DBTX, kind Kind, payload any, now time.Time) (ID, error) {
	return EnqueueTo(ctx, db.New(tx), kind, payload, now)
}

// EnqueueTo 同 Enqueue，用调用方已经绑定了事务的 q。
func EnqueueTo(ctx context.Context, q *db.Queries, kind Kind, payload any, now time.Time) (ID, error) {
	id := NewID()
	return id, enqueueWith(ctx, q, id, kind, payload, now)
}

func enqueueID(ctx context.Context, tx db.DBTX, id ID, kind Kind, payload any, now time.Time) error {
	return enqueueWith(ctx, db.New(tx), id, kind, payload, now)
}

func enqueueWith(ctx context.Context, q *db.Queries, id ID, kind Kind, payload any, now time.Time) error {
	if kind.Name == "" || kind.Queue == "" {
		return fmt.Errorf("任务类型不完整：%+v", kind)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("任务 %s 的内容不能序列化：%w", kind.Name, err)
	}
	return q.InsertOutbox(ctx, db.InsertOutboxParams{
		TaskID: id[:], Queue: kind.Queue, Kind: kind.Name, Payload: body, CreatedAt: now.UTC(),
	})
}
