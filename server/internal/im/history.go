package im

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// 按序号补齐和向上翻历史（docs/api/ws.md「sync.msgs」，docs/api/http/convs.md「GET /api/v1/convs/{conv_id}/messages」）。
// 都只返回本人可见范围 (joined_seq, left_seq] 里的消息；已撤回的不带内容，引用它的不带摘要。

const (
	syncPageMax    = 200     // sync.msgs 每页最多 200 条
	historyDefault = 50      // 历史每页默认 50 条
	historyMax     = 200     // 历史每页最多 200 条
	historyIDsMax  = 50      // 按 ID 取最多 50 个
	pageBytes      = 1 << 20 // 一页编码后最多约 1 MB，超过的留到下一页；单独一条再大也返回
	pageBatch      = 50      // 从库里一次取这么多条，够 pageBytes 就不再取
)

// 对账和补齐的限频，同一账号的全部终端合计。正常的客户端一次补一个会话的一页，到不了；
// 能一口气拉 2000 页是留给第一次登录、离线很久以后逐个会话补齐的。
var (
	limitSyncMsgs  = kv.Limit{Count: 2000, Per: time.Minute}
	limitSyncConvs = kv.Limit{Count: 120, Per: time.Minute}
	limitHistory   = kv.Limit{Count: 600, Per: time.Minute} // 翻历史和按 ID 取，两种合计
)

// fitPage 返回 n 条里从头数起编码后合计不超过 pageBytes 的条数，至少 1 条；at 取第 i 条。
func fitPage(n int, at func(i int) protocol.Message) (int, error) {
	total := 0
	for i := range n {
		b, err := json.Marshal(at(i))
		if err != nil {
			return 0, err
		}
		if total += len(b); total > pageBytes && i > 0 {
			return i, nil
		}
	}
	return n, nil
}

// readPage 分批取最多 n 条，内容合计够 pageBytes 就停；more 表示后面还有。next 取 last（第一批是 nil）之后的最多 n 条。
func readPage(n int, next func(last *Message, n int) ([]Message, error)) (out []Message, more bool, err error) {
	var last *Message
	for size := 0; len(out) <= n && size < pageBytes; { // 多取一条，看后面还有没有
		want := min(pageBatch, n+1-len(out))
		batch, err := next(last, want)
		if err != nil {
			return nil, false, err
		}
		out = append(out, batch...)
		if len(batch) < want {
			return out, false, nil
		}
		for _, m := range batch {
			size += len(m.Content)
		}
		last = &out[len(out)-1]
	}
	return out[:len(out)-1], true, nil
}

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

// SyncMsgs 返回 after_seq 之后、本人能看到的消息，按序号升序，每页最多 200 条、约 pageBytes 字节。
func (s *Service) SyncMsgs(ctx context.Context, userID int64, req protocol.SyncMsgsRequest) (*protocol.SyncMsgsResponse, error) {
	switch {
	case req.ConvID <= 0:
		return nil, invalid("conv_id", "required")
	case req.AfterSeq < 0:
		return nil, invalid("after_seq", "invalid")
	case req.Limit < 0 || req.Limit > syncPageMax:
		return nil, invalid("limit", "invalid")
	}
	if err := s.rateLimit(ctx, "sync.msgs", strconv.FormatInt(userID, 10), limitSyncMsgs, "请求得太快了，请稍后再试"); err != nil {
		return nil, err
	}
	conv, me, err := s.membership(ctx, req.ConvID, userID)
	if err != nil {
		return nil, err
	}
	n := req.Limit
	if n == 0 {
		n = syncPageMax
	}
	after := max(req.AfterSeq, me.JoinedSeq)
	msgs, more, err := readPage(n, func(last *Message, n int) ([]Message, error) {
		if last != nil {
			after = last.Seq
		}
		return s.store.MessagesAfter(ctx, conv.ID, after, visibleMax(conv, me), n)
	})
	if err != nil {
		return nil, err
	}
	views, err := s.store.Views(ctx, msgs...)
	if err != nil {
		return nil, err
	}
	fit, err := fitPage(len(views), func(i int) protocol.Message { return views[i] })
	return &protocol.SyncMsgsResponse{Items: views[:fit], HasMore: more || fit < len(views)}, err
}

// History 返回 before 之前、本人能看到的最近 limit 条（最多约 pageBytes 字节），按序号升序；before 为 0 时从最新一条开始。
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
	msgs, more, err := readPage(limit, func(last *Message, n int) ([]Message, error) { // 从最新的取起
		if last != nil {
			before = last.Seq
		}
		batch, err := s.store.MessagesBefore(ctx, conv.ID, me.JoinedSeq, before, n)
		slices.Reverse(batch)
		return batch, err
	})
	if err != nil {
		return nil, err
	}
	slices.Reverse(msgs)
	views, err := s.store.Views(ctx, msgs...)
	if err != nil {
		return nil, err
	}
	n := len(views)
	fit, err := fitPage(n, func(i int) protocol.Message { return views[n-1-i] }) // 从最新的数起
	return &protocol.ConvHistoryResponse{Items: views[n-fit:], HasMore: more || fit < n}, err
}

// MessagesByID 按 ID 取本会话里本人能看到的消息，按序号升序，最多约 pageBytes 字节，没给全时 has_more 为 true；不在本会话或看不到的略过。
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
	views, err := s.store.Views(ctx, msgs...)
	if err != nil {
		return nil, err
	}
	fit, err := fitPage(len(views), func(i int) protocol.Message { return views[i] })
	return &protocol.ConvHistoryResponse{Items: views[:fit], HasMore: fit < len(views)}, err
}
