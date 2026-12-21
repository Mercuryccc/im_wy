package im

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

// 按序号补齐和向上翻历史（docs/api/ws.md「sync.msgs」，docs/api/http/convs.md「GET /api/v1/convs/{conv_id}/messages」）。
// 都只返回本人可见范围 (joined_seq, left_seq] 里的消息；已撤回的不带内容。

const (
	syncPageMax    = 200 // sync.msgs 每页最多 200 条
	historyDefault = 50  // 历史每页默认 50 条
	historyMax     = 200 // 历史每页最多 200 条
	historyIDsMax  = 50  // 按 ID 取最多 50 个
)

func (s *Service) handleSyncMsgs(ctx context.Context, c *gateway.Conn, d json.RawMessage) (any, error) {
	var req protocol.SyncMsgsRequest
	if json.Unmarshal(d, &req) != nil {
		return nil, invalid("d", "invalid")
	}
	return s.SyncMsgs(ctx, c.Identity().UserID, req)
}

// membership 返回会话和本人的成员记录（含已离开的）；会话不存在或本人从没加入过时返回 not_found。
func (s *Service) membership(ctx context.Context, convID, userID int64) (Conv, Member, error) {
	conv, err := s.store.Conv(ctx, convID)
	if err == nil {
		var me Member
		me, err = s.store.Member(ctx, convID, userID)
		if err == nil {
			return conv, me, nil
		}
	}
	if errors.Is(err, ErrNotFound) {
		return Conv{}, Member{}, errConvNotFound()
	}
	return Conv{}, Member{}, err
}

// visibleMax 是成员能看到的最大序号：在会话中时是会话的最大序号，离开了是 left_seq。
func visibleMax(c Conv, m Member) int64 {
	return ConvItem{Conv: c, Member: m}.VisibleMax()
}

// SyncMsgs 返回 after_seq 之后、本人能看到的消息，按序号升序，每页最多 200 条。
func (s *Service) SyncMsgs(ctx context.Context, userID int64, req protocol.SyncMsgsRequest) (*protocol.SyncMsgsResponse, error) {
	switch {
	case req.ConvID <= 0:
		return nil, invalid("conv_id", "required")
	case req.AfterSeq < 0:
		return nil, invalid("after_seq", "invalid")
	case req.Limit < 0 || req.Limit > syncPageMax:
		return nil, invalid("limit", "invalid")
	}
	conv, me, err := s.membership(ctx, req.ConvID, userID)
	if err != nil {
		return nil, err
	}
	n := req.Limit
	if n == 0 {
		n = syncPageMax
	}
	msgs, err := s.store.MessagesAfter(ctx, conv.ID, max(req.AfterSeq, me.JoinedSeq), visibleMax(conv, me), n+1)
	if err != nil {
		return nil, err
	}
	more := len(msgs) > n
	if more {
		msgs = msgs[:n]
	}
	return &protocol.SyncMsgsResponse{Items: messageViews(msgs), HasMore: more}, nil
}

// History 返回 before 之前、本人能看到的最近 limit 条，按序号升序；before 为 0 时从最新一条开始。
func (s *Service) History(ctx context.Context, userID, convID, before int64, limit int) (*protocol.ConvHistoryResponse, error) {
	conv, me, err := s.membership(ctx, convID, userID)
	if err != nil {
		return nil, err
	}
	if limit == 0 {
		limit = historyDefault
	}
	upper := visibleMax(conv, me) + 1
	if before == 0 || before > upper {
		before = upper
	}
	msgs, err := s.store.MessagesBefore(ctx, conv.ID, me.JoinedSeq, before, limit+1)
	if err != nil {
		return nil, err
	}
	more := len(msgs) > limit
	if more {
		msgs = msgs[1:] // 多取的一条是最早的
	}
	return &protocol.ConvHistoryResponse{Items: messageViews(msgs), HasMore: more}, nil
}

// MessagesByID 按 ID 取本会话里本人能看到的消息，按序号升序；不在本会话或看不到的略过。
func (s *Service) MessagesByID(ctx context.Context, userID, convID int64, ids []MsgID) (*protocol.ConvHistoryResponse, error) {
	_, me, err := s.membership(ctx, convID, userID)
	if err != nil {
		return nil, err
	}
	msgs, err := s.store.MessagesByIDs(ctx, convID, ids)
	if err != nil {
		return nil, err
	}
	msgs = slices.DeleteFunc(msgs, func(m Message) bool { return !visible(me, m.Seq) })
	return &protocol.ConvHistoryResponse{Items: messageViews(msgs), HasMore: false}, nil
}

// messageViews 把消息转成消息对象；没有消息时是空数组，不是 null。
func messageViews(msgs []Message) []protocol.Message {
	out := make([]protocol.Message, len(msgs))
	for i, m := range msgs {
		out[i] = messageView(m)
	}
	return out
}
