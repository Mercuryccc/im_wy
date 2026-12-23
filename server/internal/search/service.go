package search

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"im/server/internal/es"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

// Service 是搜索接口的业务逻辑（docs/api/http/search.md）。权限以 MySQL 为准：查询时带上本人所在的会话，
// 结果返回前再复核一遍，所以索引晚了或错了也不会越权。
type Service struct {
	x     *Index // nil 表示没有设置 Elasticsearch
	store *im.Store
	log   *slog.Logger
}

// NewService 返回 Service；x 为 nil 时搜索一律按服务不可用处理。
func NewService(x *Index, store *im.Store, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{x: x, store: store, log: log}
}

// Error 是业务错误：HTTP 状态和错误体。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string { return "search: " + e.Body.Code }

func fail(status int, code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalidFields(fields map[string]string) *Error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

// query 查一页，把查询的失败转成业务错误；suggest 是结果过多时可以加的筛选。
func (s *Service) query(ctx context.Context, r request, suggest ...string) (page, error) {
	var p page
	err := es.ErrUnavailable
	if s.x != nil {
		p, err = s.x.search(ctx, r)
	}
	switch {
	case errors.Is(err, errTooBroad):
		return p, fail(http.StatusUnprocessableEntity, protocol.CodeSearchTooBroad, "结果过多，请缩小范围", map[string]any{"suggest": suggest})
	case errors.Is(err, errBadCursor):
		return p, invalidFields(map[string]string{"cursor": "invalid"})
	case errors.Is(err, es.ErrUnavailable):
		s.log.WarnContext(ctx, "搜索服务不可用", "err", err)
		return p, fmt.Errorf("%w：%w", fail(http.StatusServiceUnavailable, protocol.CodeUnavailable, "搜索服务暂不可用", nil), err)
	}
	return p, err
}

// matchText 是技术设计「消息检索」的匹配方式：多个词都要出现，ngram 字段的权重低一些。
// 用 multi_match，不用 query_string：关键词里的 AND、*、引号等都按字面处理。
func matchText(q string, fields ...string) obj {
	var fs []string
	for _, f := range fields {
		fs = append(fs, f, f+".ngram^0.5")
	}
	return obj{"multi_match": obj{"query": q, "operator": "and", "fields": fs}}
}

// convFilter 是会话的权限过滤：建会话时就在的用 terms，中途加入的另加“序号大于入群时的序号”。scope 是会话 ID → joined_seq。
func convFilter(scope map[int64]int64) obj {
	full := []int64{}
	var should []obj
	for conv, joined := range scope {
		if joined == 0 {
			full = append(full, conv)
			continue
		}
		should = append(should, obj{"bool": obj{"filter": []obj{{"term": obj{"conv_id": conv}}, {"range": obj{"seq": obj{"gt": joined}}}}}})
	}
	if len(full) > 0 {
		should = append(should, obj{"terms": obj{"conv_id": full}})
	}
	return obj{"bool": obj{"should": should, "minimum_should_match": 1}}
}

// scope 返回本人能搜的会话；convID 不为 0 时只有它，本人不在里面返回 not_member。
func (s *Service) scope(ctx context.Context, userID, convID int64) (map[int64]int64, error) {
	all, err := s.store.SearchScope(ctx, userID)
	if err != nil || convID == 0 {
		return all, err
	}
	joined, ok := all[convID]
	if !ok {
		return nil, fail(http.StatusForbidden, protocol.CodeNotMember, "你不在这个会话里", nil)
	}
	return map[int64]int64{convID: joined}, nil
}

// Messages 搜本人能看到的消息；convID、senderID 不为 0 时只搜这个会话、这个人发的。
func (s *Service) Messages(ctx context.Context, userID, convID, senderID int64, c condition) (*protocol.SearchMessagesResponse, error) {
	resp := &protocol.SearchMessagesResponse{Items: []protocol.SearchMessageHit{}}
	scope, err := s.scope(ctx, userID, convID)
	if err != nil || len(scope) == 0 {
		return resp, err
	}
	suggest := []string{"time"}
	r := request{condition: c, family: messages, timeField: "created_at", tieField: "id", must: []obj{matchText(c.q, "text")},
		filter: []obj{{"term": obj{"recalled": false}}, convFilter(scope)}, scope: []int64{convID, senderID}}
	if senderID != 0 {
		r.filter = append(r.filter, obj{"term": obj{"sender_kind": protocol.SenderUser}}, obj{"term": obj{"sender_id": senderID}})
	} else {
		suggest = append([]string{"sender_id"}, suggest...)
	}
	if convID == 0 {
		suggest = append([]string{"conv_id"}, suggest...)
	}
	one := obj{"fragment_size": snippetLen, "number_of_fragments": 1}
	r.highlight = obj{"text": one, "text.ngram": one}

	p, err := s.query(ctx, r, suggest...)
	if err != nil {
		return nil, err
	}
	resp.NextCursor, resp.Total, resp.TotalCapped = p.next, p.total, p.more
	ids := make([]im.MsgID, 0, len(p.hits))
	for _, h := range p.hits {
		if id, ok := im.ParseMsgID(h.ID); ok {
			ids = append(ids, id)
		}
	}
	msgs, err := s.store.SearchableMessages(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	for _, h := range p.hits {
		id, _ := im.ParseMsgID(h.ID)
		m, ok := msgs[id]
		if !ok { // 索引还没跟上：刚撤回、刚退群或已被清理
			continue
		}
		item := protocol.SearchMessageHit{Message: m.View()}
		if fs := h.fragments("text", c.q); len(fs) > 0 {
			item.Highlight = fs[0]
		} else {
			item.Highlight = snippet(m.ContentText, c.q)
		}
		resp.Items = append(resp.Items, item)
	}
	return resp, nil
}
