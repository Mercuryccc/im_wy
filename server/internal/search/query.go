package search

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"im/server/internal/es"
	"im/server/internal/protocol"
)

const (
	totalMax   = 10000 // total 的上限
	snippetLen = 100   // 片段最长约 100 字

	queryTimeout = 2 * time.Second // 超过时提示缩小范围
	// Elasticsearch 只在取文档时检查 queryTimeout，可能晚一点才返回；再等这么久仍没响应就不等了。
	replyTimeout = queryTimeout + time.Second
)

var (
	errTooBroad  = errors.New("search: 查询 2 秒内没完成")
	errNoReply   = errors.New("search: Elasticsearch 没有响应")
	errBadCursor = errors.New("search: 游标不对或与条件不符")
)

// condition 是各搜索接口共用的条件。
type condition struct {
	q      string // 去掉首尾空白，按普通文字匹配
	from   *time.Time
	to     *time.Time
	sort   string
	limit  int
	cursor string
}

// request 是对一类索引的一次查询。
type request struct {
	condition
	family    *family
	timeField string // 时间筛选和排序的字段
	tieField  string // 时间相同时的排序字段，不重复
	must      []obj
	filter    []obj
	highlight obj // 字段 → 设置
	scope     any // 除共用条件外的筛选条件，只用来核对游标
}

type hit struct {
	ID        string              `json:"_id"`
	Highlight map[string][]string `json:"highlight"`
	Sort      []json.RawMessage   `json:"sort"`
}

type page struct {
	hits  []hit
	next  string
	total int64
	more  bool // 命中数超过 totalMax
}

// body 是发给 Elasticsearch 的查询。多取一条用来判断有没有下一页。
func (r *request) body(after []json.RawMessage) obj {
	filter := r.filter
	if r.from != nil || r.to != nil {
		rng := obj{"format": "epoch_millis"}
		if r.from != nil {
			rng["gte"] = r.from.UnixMilli()
		}
		if r.to != nil {
			rng["lt"] = r.to.UnixMilli()
		}
		filter = append(filter[:len(filter):len(filter)], obj{"range": obj{r.timeField: rng}})
	}
	sort := []obj{{r.timeField: "desc"}, {r.tieField: "desc"}}
	if r.sort == protocol.SearchSortRelevance {
		sort = append([]obj{{"_score": "desc"}}, sort...)
	}
	b := obj{
		"size": r.limit + 1, "timeout": fmt.Sprintf("%dms", queryTimeout.Milliseconds()), "_source": false, "track_total_hits": totalMax,
		"query": obj{"bool": obj{"must": r.must, "filter": filter}}, "sort": sort,
		"highlight": obj{"pre_tags": []string{protocol.SearchHighlightStart}, "post_tags": []string{protocol.SearchHighlightEnd}, "fields": r.highlight},
	}
	if after != nil {
		b["search_after"] = after
	}
	return b
}

// search 查一页。超时返回 errTooBroad，一直没响应返回 errNoReply，游标不对返回 errBadCursor，搜索服务不可用返回 es.ErrUnavailable。
func (x *Index) search(ctx context.Context, r request) (page, error) {
	digest := r.digest()
	cur, err := decodeCursor(r.cursor, digest)
	if err == nil && cur.Seq != 0 {
		err = errBadCursor
	}
	if err != nil {
		return page{}, err
	}
	after := cur.After
	var res struct {
		TimedOut bool `json:"timed_out"`
		Shards   struct {
			Failed int `json:"failed"`
		} `json:"_shards"`
		Hits struct {
			Total struct {
				Value    int64  `json:"value"`
				Relation string `json:"relation"`
			} `json:"total"`
			Hits []hit `json:"hits"`
		} `json:"hits"`
	}
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	// ignore_unavailable：一条消息都还没有时没有索引，按没有结果处理
	err = x.es.Do(ctx, http.MethodPost, "/"+x.alias(r.family)+"/_search?ignore_unavailable=true", r.body(after), &res)
	switch {
	case err != nil && ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return page{}, errNoReply
	case after != nil && es.IsStatus(err, http.StatusBadRequest): // 摘要对得上但排序值被改过
		return page{}, errBadCursor
	case err != nil:
		return page{}, err
	case res.TimedOut:
		return page{}, errTooBroad
	case res.Shards.Failed > 0: // 结果不完整，不当作完整的返回
		return page{}, fmt.Errorf("%w：%d 个分片查询失败", es.ErrUnavailable, res.Shards.Failed)
	}
	p := page{hits: res.Hits.Hits, total: res.Hits.Total.Value, more: res.Hits.Total.Relation == "gte"}
	if len(p.hits) > r.limit {
		p.hits = p.hits[:r.limit]
		p.next = cursor{Digest: digest, After: p.hits[r.limit-1].Sort}.encode()
	}
	return p, nil
}

// cursor 是游标的内容：查询条件的摘要，和上一页最后一条的排序值（search_after）或序号（退回 MySQL 时）。权限每次重新判断，不靠游标。
type cursor struct {
	Digest string            `json:"d"`
	After  []json.RawMessage `json:"a,omitempty"`
	Seq    int64             `json:"s,omitempty"`
}

// digest 是查询条件（不含 limit、cursor）的摘要；换了条件再用旧游标时对不上。
func (r *request) digest() string {
	b, _ := json.Marshal([]any{r.family.name, r.q, r.from, r.to, r.sort, r.scope}) // 都是能序列化的类型
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func (c cursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeCursor 解开游标；s 为空时是首页，返回零值。
func decodeCursor(s, digest string) (cursor, error) {
	var c cursor
	if s == "" {
		return c, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &c) != nil || c.Digest != digest || (len(c.After) == 0) == (c.Seq <= 0) {
		return cursor{}, errBadCursor
	}
	return c, nil
}
