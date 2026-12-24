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
	pushRetry = 30 * time.Second // 一直出错时最多隔这么久再试
)

// addPush 是 Message.prepare：在写消息的事务里记下这条要推送。
func addPush(ctx context.Context, q *db.Queries, m *Message) error {
	return q.AddMessagePush(ctx, db.AddMessagePushParams{ConvID: m.ConvID, Seq: m.Seq})
}

// RunPushes 在 im-server 里一直运行到 ctx 结束：把 AppSender 写的消息推给会话成员的在线终端。
func (s *Service) RunPushes(ctx context.Context) {
	pushed, wait := map[int64]bool{}, pushPoll
	for {
		n, err := s.pushPending(ctx, pushed)
		if err == nil {
			if wait = pushPoll; n == pushBatch {
				continue
			}
		} else if ctx.Err() == nil {
			s.log.WarnContext(ctx, "推送应用消息失败，稍后再试", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if err != nil {
			wait = min(wait*2, pushRetry)
		}
	}
}

// pushPending 推送一批，返回处理了几条。pushed 是推过、还没从表里删掉的：删除失败时下一轮只重试删除，不再推一次。
// 推送后、删除前进程停了的会再推一次，客户端按序号去重。
func (s *Service) pushPending(ctx context.Context, pushed map[int64]bool) (int, error) {
	rows, err := s.store.q.NextMessagePushes(ctx, pushBatch)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		if ids[i] = r.ID; pushed[r.ID] {
			continue
		}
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
		pushed[r.ID] = true
	}
	if err := s.store.q.DeleteMessagePushes(ctx, ids); err != nil {
		return 0, err
	}
	for _, id := range ids {
		delete(pushed, id)
	}
	return len(rows), nil
}
