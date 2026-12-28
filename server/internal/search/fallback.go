package search

import (
	"cmp"
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

// 会话内搜索在 Elasticsearch 不可用时退回 MySQL（docs/api/http/search.md「退回 MySQL（会话内搜索）」）。

const (
	scanMax   = 10000 // 只看最近这么多条
	scanBatch = 200   // 一次读几条，免得长消息多时占很多内存
	scanSlots = 4     // 全部人同时最多几个扫描，每人最多一个
	scanWait  = 2 * time.Second
	scanTime  = 5 * time.Second
	aliveFor  = 5 * time.Second // Elasticsearch 能不能用，按这段时间里最近一次查询的结果
)

// scans 是正在进行的扫描。
type scans struct {
	mu   sync.Mutex
	busy map[int64]bool // 用户 ID
	left chan struct{}  // 有一个扫描结束时关闭，再换一个新的
}

// enter 等着轮到 uid，最多等 wait；轮到时返回结束时要调的函数，没有轮到返回 nil。
func (s *scans) enter(ctx context.Context, uid int64, wait time.Duration) func() {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		s.mu.Lock()
		if !s.busy[uid] && len(s.busy) < scanSlots {
			s.busy[uid] = true
			s.mu.Unlock()
			return func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				delete(s.busy, uid)
				close(s.left)
				s.left = make(chan struct{})
			}
		}
		left := s.left
		s.mu.Unlock()
		select {
		case <-left:
		case <-ctx.Done():
			return nil
		}
	}
}

// fallback 排队扫描，限制用时；suggest 是太慢时可以加的筛选。
func (s *Service) fallback(ctx context.Context, userID, convID, joined, senderID, before int64, c condition, digest string, suggest []string) (*protocol.SearchMessagesResponse, error) {
	leave := s.scans.enter(ctx, userID, scanWait)
	if leave == nil {
		return nil, cmp.Or(ctx.Err(), error(fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "搜索的人太多，请稍后再试", map[string]any{"retry_after": 2})))
	}
	defer leave()
	limited, cancel := context.WithTimeout(ctx, s.scanTime)
	defer cancel()
	resp, err := s.scan(limited, convID, joined, senderID, before, c, digest)
	if err != nil && limited.Err() != nil && ctx.Err() == nil {
		return nil, tooBroad(suggest)
	}
	return resp, err
}

// scan 在会话最近 1 万条、序号大于 joined 的消息里按字面找，只按时间倒序。before 不为 0 时从这个序号之前接着翻。
func (s *Service) scan(ctx context.Context, convID, joined, senderID, before int64, c condition, digest string) (*protocol.SearchMessagesResponse, error) {
	resp := &protocol.SearchMessagesResponse{Items: []protocol.SearchMessageHit{}, Degraded: true}
	words := strings.Fields(strings.ToLower(c.q))
	match := func(m db.ScanMessagesRow) bool {
		if m.RecalledAt.Valid || !indexable(m.Kind, m.ContentText) || c.from != nil && m.CreatedAt.Before(*c.from) || c.to != nil && !m.CreatedAt.Before(*c.to) ||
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
	more, last := false, int64(0)
	var ids []im.MsgID
	marks := map[im.MsgID]string{}
	for next := int64(math.MaxInt64); resp.Scanned < scanMax; {
		msgs, err := s.q.ScanMessages(ctx, db.ScanMessagesParams{ConvID: convID, FromSeq: joined, BeforeSeq: next, Limit: scanBatch})
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			if !match(m) {
				continue
			}
			resp.Total++
			switch {
			case before != 0 && m.Seq >= before: // 前面几页给过了
			case len(ids) == c.limit:
				more = true
			default:
				id := im.MsgID(m.ID)
				ids, last, marks[id] = append(ids, id), m.Seq, snippet(m.ContentText, c.q)
			}
		}
		resp.Scanned += len(msgs)
		if len(msgs) < scanBatch {
			break
		}
		next = msgs[len(msgs)-1].Seq
	}
	if more {
		resp.NextCursor = cursor{Digest: digest, Seq: last}.encode()
	}
	found, err := s.store.MessagesByIDs(ctx, convID, ids)
	if err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(found, func(m im.Message) bool { return m.RecalledAt != nil }) // 刚撤回的
	slices.Reverse(found)
	for _, m := range found {
		resp.Items = append(resp.Items, protocol.SearchMessageHit{Highlight: marks[m.ID]})
	}
	return resp, s.show(ctx, resp.Items, found)
}

// saw 记下一次查询以后 Elasticsearch 能不能用；别的错误（对方断开、游标不对）看不出来。
func (s *Service) saw(err error) {
	down := errors.Is(err, es.ErrUnavailable) || errors.Is(err, errNoReply)
	if err != nil && !down && !errors.Is(err, errTooBroad) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.up, s.sawAt = !down, time.Now()
}

// alive 判断 Elasticsearch 现在能不能用，最近没有查过时查一次 r 的首页。
func (s *Service) alive(ctx context.Context, r request) bool {
	s.mu.Lock()
	up, at := s.up, s.sawAt
	s.mu.Unlock()
	if s.x == nil || time.Since(at) < aliveFor {
		return s.x != nil && up
	}
	r.cursor, r.limit = "", 1
	_, err := s.query(ctx, r)
	return !errors.Is(err, es.ErrUnavailable) && !errors.Is(err, errNoReply)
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
