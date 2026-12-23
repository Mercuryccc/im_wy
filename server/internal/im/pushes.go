package im

import (
	"context"
	"errors"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	pushPoll  = time.Second // 多久看一次 message_pushes
	pushBatch = 100
)

// addPush 是 Message.prepare：在写消息的事务里记下这条要推送。
func addPush(ctx context.Context, q *db.Queries, m *Message) error {
	return q.AddMessagePush(ctx, db.AddMessagePushParams{ConvID: m.ConvID, Seq: m.Seq})
}

// RunPushes 在 im-server 里一直运行到 ctx 结束：把 AppSender 写的消息推给会话成员的在线终端。
func (s *Service) RunPushes(ctx context.Context) {
	for {
		n, err := s.pushPending(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.WarnContext(ctx, "推送应用消息失败，稍后再试", "err", err)
		}
		if n == pushBatch {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(pushPoll):
		}
	}
}

// pushPending 推送一批，返回处理了几条。推送后、删除前断开的会再推一次，客户端按序号去重。
func (s *Service) pushPending(ctx context.Context) (int, error) {
	rows, err := s.store.q.NextMessagePushes(ctx, pushBatch)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
		m, err := s.store.Message(ctx, r.ConvID, r.Seq)
		if errors.Is(err, ErrNotFound) { // 已被清理
			continue
		}
		if err != nil {
			return 0, err
		}
		members, err := s.store.ActiveMembers(ctx, r.ConvID)
		if err != nil {
			return 0, err
		}
		s.pusher.Push(members, protocol.FrameMsgPush, messageView(m), nil)
	}
	return len(rows), s.store.q.DeleteMessagePushes(ctx, ids)
}
