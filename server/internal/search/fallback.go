package search

import (
	"context"
	"math"
	"strings"

	"im/server/internal/im"
	"im/server/internal/protocol"
)

// 会话内搜索在 Elasticsearch 不可用时退回 MySQL（docs/api/http/search.md「退回 MySQL（会话内搜索）」）。

const (
	scanMax   = 10000 // 只看最近这么多条
	scanBatch = 1000  // 一次读几条，免得长消息多时占很多内存
)

// scan 在会话最近 1 万条、序号大于 joined 的消息里按字面找，只按时间倒序。before 不为 0 时从这个序号之前接着翻。
func (s *Service) scan(ctx context.Context, convID, joined, senderID, before int64, c condition, digest string) (*protocol.SearchMessagesResponse, error) {
	resp := &protocol.SearchMessagesResponse{Items: []protocol.SearchMessageHit{}, Degraded: true}
	words := strings.Fields(strings.ToLower(c.q))
	match := func(m im.Message) bool {
		if m.RecalledAt != nil || !indexable(m.Kind, m.ContentText) || c.from != nil && m.CreatedAt.Before(*c.from) || c.to != nil && !m.CreatedAt.Before(*c.to) ||
			senderID != 0 && (m.SenderKind != protocol.SenderUser || m.SenderID != senderID) {
			return false
		}
		text := strings.ToLower(m.ContentText)
		for _, w := range words {
			if !strings.Contains(text, w) {
				return false
			}
		}
		return true
	}
	more := false
	var found []im.Message
	for next := int64(math.MaxInt64); resp.Scanned < scanMax; {
		msgs, err := s.store.MessagesBefore(ctx, convID, joined, next, scanBatch)
		if err != nil {
			return nil, err
		}
		for i := len(msgs) - 1; i >= 0; i-- { // msgs 按序号升序
			m := msgs[i]
			if !match(m) {
				continue
			}
			resp.Total++
			switch {
			case before != 0 && m.Seq >= before: // 前面几页给过了
			case len(resp.Items) == c.limit:
				more = true
			default:
				found = append(found, m)
				resp.Items = append(resp.Items, protocol.SearchMessageHit{Highlight: snippet(m.ContentText, c.q)})
			}
		}
		resp.Scanned += len(msgs)
		if len(msgs) < scanBatch {
			break
		}
		next = msgs[0].Seq
	}
	if more {
		resp.NextCursor = cursor{Digest: digest, Seq: found[len(found)-1].Seq}.encode()
	}
	return resp, s.show(ctx, resp.Items, found)
}

// resume 返回退回 MySQL 时从哪个序号之前接着翻，0 是从头。上一页还是 Elasticsearch 给的时，按时间排序的能换算过来；
// 按相关度排序的接不上，返回 false。
func (s *Service) resume(ctx context.Context, convID int64, c condition, cur cursor) (int64, bool, error) {
	if len(cur.After) == 0 {
		return cur.Seq, true, nil
	}
	id, ok := im.ParseMsgID(strings.Trim(string(cur.After[len(cur.After)-1]), `"`))
	if !ok || c.sort != protocol.SearchSortTime {
		return 0, false, nil
	}
	msgs, err := s.store.MessagesByIDs(ctx, convID, []im.MsgID{id})
	if err != nil || len(msgs) == 0 {
		return 0, false, err
	}
	return msgs[0].Seq, true, nil
}
