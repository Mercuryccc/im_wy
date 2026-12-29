package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

const bodySnippets = 2 // 文件正文最多几个片段

// Service 是搜索接口的业务逻辑（docs/api/http/search.md）。权限以 MySQL 为准：查询时带上本人所在的会话，
// 结果返回前再复核一遍，所以索引晚了或错了也不会越权。
type Service struct {
	q      *db.Queries
	x      *Index // nil 表示没有设置 Elasticsearch
	store  *im.Store
	spaces Spaces // nil 表示没接上文件库
	log    *slog.Logger

	scans    scans
	scanTime time.Duration // 一次扫描最多这么久

	mu    sync.Mutex
	up    bool // 最近一次查消息索引时能不能用
	sawAt time.Time
}

// NewService 返回 Service；x 为 nil 时搜索一律按服务不可用处理。
func NewService(conn *sql.DB, x *Index, store *im.Store, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{q: db.New(conn), x: x, store: store, log: log, scanTime: scanTime, scans: scans{busy: map[int64]bool{}, left: make(chan struct{})}}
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

func tooBroad(suggest []string) *Error {
	return fail(http.StatusUnprocessableEntity, protocol.CodeSearchTooBroad, "结果过多，请缩小范围", map[string]any{"suggest": suggest})
}

// query 查一页，把查询的失败转成业务错误；suggest 是结果过多时可以加的筛选。
func (s *Service) query(ctx context.Context, r request, suggest ...string) (page, error) {
	var p page
	err := es.ErrUnavailable
	if s.x != nil {
		if p, err = s.x.search(ctx, r); r.family == messages { // 别的索引好不好，说明不了消息索引
			s.saw(err)
		}
	}
	switch {
	case errors.Is(err, errTooBroad), errors.Is(err, errNoReply):
		return p, fmt.Errorf("%w：%w", tooBroad(suggest), err)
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
	r := request{condition: c, family: messages, must: []obj{matchText(c.q, messages.fields...)},
		filter: []obj{{"term": obj{"recalled": false}}, convFilter(scope)}, scope: []int64{convID, senderID}}
	if senderID != 0 {
		r.filter = append(r.filter, senderFilter(senderID)...)
	} else {
		suggest = append([]string{"sender_id"}, suggest...)
	}
	if convID == 0 {
		suggest = append([]string{"conv_id"}, suggest...)
	}
	one := obj{"fragment_size": snippetLen, "number_of_fragments": 1}
	r.highlight = obj{"text": one, "text.ngram": one}

	cur, err := decodeCursor(c.cursor, r.digest())
	if err != nil {
		return nil, invalidFields(map[string]string{"cursor": "invalid"})
	}
	if convID != 0 && cur.Seq != 0 { // 上一页是 MySQL 给的，后面的页也从 MySQL 取，才接得上；Elasticsearch 已经恢复时从首页重来
		if s.alive(ctx, r) {
			return nil, invalidFields(map[string]string{"cursor": "invalid"})
		}
		return s.fallback(ctx, userID, convID, scope[convID], senderID, cur.Seq, c, r.digest(), suggest)
	}
	p, err := s.query(ctx, r, suggest...)
	if convID != 0 && (errors.Is(err, es.ErrUnavailable) || errors.Is(err, errNoReply)) {
		before, ok, rerr := s.resume(ctx, convID, c, cur)
		if rerr != nil {
			return nil, rerr
		}
		if ok {
			return s.fallback(ctx, userID, convID, scope[convID], senderID, before, c, r.digest(), suggest)
		}
	}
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
	var found []im.Message
	for _, h := range p.hits {
		id, _ := im.ParseMsgID(h.ID)
		m, ok := msgs[id]
		if !ok { // 索引还没跟上：刚撤回、刚退群或已被清理
			continue
		}
		var item protocol.SearchMessageHit
		if fs := h.fragments("text", c.q); len(fs) > 0 {
			item.Highlight = fs[0]
		} else {
			item.Highlight = snippet(m.ContentText, c.q)
		}
		found = append(found, m)
		resp.Items = append(resp.Items, item)
	}
	return resp, s.show(ctx, resp.Items, found)
}

// show 把 items 的消息填成 msgs，两个一一对应。文字给全文，别的只给显示摘要要用的：一条可以有几百 KB。
func (s *Service) show(ctx context.Context, items []protocol.SearchMessageHit, msgs []im.Message) error {
	views, err := s.store.Views(ctx, msgs...)
	for i, v := range views {
		if v.Kind != protocol.MsgKindText {
			v = *protocol.LastMsgOf(v)
		}
		items[i].Message = v
	}
	return err
}

// Files 搜本人能看到的聊天文件：文件名或正文里有关键词；多个词可以分别出现在文件名和正文里。没有 MySQL 退路。
func (s *Service) Files(ctx context.Context, userID, convID, senderID int64, c condition) (*protocol.SearchFilesResponse, error) {
	resp := &protocol.SearchFilesResponse{Items: []protocol.SearchFileHit{}}
	scope, err := s.scope(ctx, userID, convID)
	if err != nil || len(scope) == 0 {
		return resp, err
	}
	r := request{condition: c, family: files, scope: []int64{convID, senderID},
		filter: []obj{{"term": obj{"scope": protocol.SearchFileScopeChat}}, {"term": obj{"recalled": false}}, convFilter(scope)}}
	for _, w := range strings.Fields(c.q) {
		r.must = append(r.must, matchText(w, files.fields...))
	}
	suggest := []string{"time"}
	if senderID != 0 {
		r.filter = append(r.filter, senderFilter(senderID)...)
	} else {
		suggest = append([]string{"sender_id"}, suggest...)
	}
	if convID == 0 {
		suggest = append([]string{"conv_id"}, suggest...)
	}
	r.highlight = highlight("name", "text")

	p, err := s.query(ctx, r, suggest...)
	if err != nil {
		return nil, err
	}
	resp.NextCursor, resp.Total, resp.TotalCapped = p.next, p.total, p.more
	if len(p.hits) == 0 {
		return resp, nil
	}
	ids := hitIDs(p.hits)
	rows, err := s.q.SearchableFiles(ctx, db.SearchableFilesParams{UserID: userID, Ids: ids})
	if err != nil {
		return nil, err
	}
	found := make(map[int64]db.SearchableFilesRow, len(rows))
	for _, f := range rows {
		found[f.ID] = f
	}
	for i, h := range p.hits {
		f, ok := found[ids[i]]
		if !ok {
			continue
		}
		at := f.CreatedAt.UTC()
		item := protocol.SearchFileHit{File: protocol.FileRef{ID: f.ID, Name: f.Name, Size: f.Size, Mime: f.Mime}, NameHighlight: clean(f.Name),
			ContentHighlights: h.fragments("text", c.q), ConvID: f.ConvID, MsgID: msgID(f.MsgID), Seq: f.Seq, SenderKind: f.SenderKind,
			SenderID: f.SenderID, SentAt: &at}
		if fs := h.fragments("name", c.q); len(fs) > 0 {
			item.NameHighlight = fs[0]
		}
		resp.Items = append(resp.Items, item)
	}
	return resp, nil
}

// highlight 是名称和正文的高亮设置：名称整个返回，正文取几个片段。
func highlight(name, body string) obj {
	whole, part := obj{"number_of_fragments": 0}, obj{"fragment_size": snippetLen, "number_of_fragments": bodySnippets}
	return obj{name: whole, name + ".ngram": whole, body: part, body + ".ngram": part}
}

// hitIDs 是命中的数字 ID，和 hits 一一对应；不是数字的为 0，查不到，会被略过。
func hitIDs(hits []hit) []int64 {
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i], _ = strconv.ParseInt(h.ID, 10, 64)
	}
	return ids
}

func senderFilter(userID int64) []obj {
	return []obj{{"term": obj{"sender_kind": protocol.SenderUser}}, {"term": obj{"sender_id": userID}}}
}
