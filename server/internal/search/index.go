// Package search 是服务端搜索（docs/api/http/search.md，技术设计「全文搜索」）：Elasticsearch 里的消息、文件等索引，
// 写入、查询、重建和对账。权威数据在 MySQL，索引随时可以重建。
package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"im/server/internal/es"
)

// Index 是 Elasticsearch 里的各类索引。可并发使用。
type Index struct {
	es     *es.Client
	prefix string        // 索引名前缀，只给测试隔离用
	grace  time.Duration // 重建切换后，过这么久再删旧索引

	mu    sync.Mutex
	ready bool // 模板已经建好
}

// NewIndex 返回 Index；不在这里连接 Elasticsearch，模板在第一次写入时建。
func NewIndex(c *es.Client, prefix string) *Index {
	return &Index{es: c, prefix: prefix, grace: swapGrace}
}

func (x *Index) alias(f *family) string { return x.prefix + f.name }

// building 是重建中的新索引的别名：只用来让写入同时写进新索引，不用来查询。
func (x *Index) building(f *family) string { return x.alias(f) + "-building" }

// allPeriod 是不按月分的索引名里代替月份的部分。
const allPeriod = "all"

// period 是时间 t 的文档所在的那个索引：消息按 UTC 月份，如 2027.01。
func (f *family) period(t time.Time) string {
	if !f.monthly {
		return allPeriod
	}
	return t.UTC().Format("2006.01")
}

// indexName 是索引名：im-msg-2027.01；重建过 rev 次的带后缀，如 im-msg-2027.01-r1。
func (x *Index) indexName(f *family, period string, rev int) string {
	name := x.alias(f) + "-" + period
	if rev > 0 {
		name += "-r" + strconv.Itoa(rev)
	}
	return name
}

var indexSuffix = regexp.MustCompile(`^-(\d{4}\.\d{2}|all)(?:-r(\d+))?$`)

// parseName 从索引名取出月份和重建次数；不是这一类的索引名时 ok 为 false。
func (x *Index) parseName(f *family, name string) (period string, rev int, ok bool) {
	base := x.alias(f)
	if len(name) <= len(base) || name[:len(base)] != base {
		return "", 0, false
	}
	m := indexSuffix.FindStringSubmatch(name[len(base):])
	if m == nil {
		return "", 0, false
	}
	rev, _ = strconv.Atoi(m[2])
	return m[1], rev, true
}

// layout 是一类索引现在的样子：月份 → 索引名。
type layout struct {
	live     map[string]string // 在查询用的别名里
	building map[string]string // 重建中，还不能查
	buildRev int               // 重建中的索引的 rev，没有在重建时为 0
	maxRev   int
	orphans  []string // 用不到的。哪个别名都不在：换下来的、中断的重建留下的，或刚建、分片还没就绪的；也有以前的重建留在“重建中”的
}

func (x *Index) layout(ctx context.Context, f *family) (layout, error) {
	l := layout{live: map[string]string{}, building: map[string]string{}}
	var res map[string]struct {
		Aliases map[string]struct{} `json:"aliases"`
	}
	if err := x.es.Do(ctx, http.MethodGet, "/"+x.alias(f)+"-*/_alias", nil, &res); err != nil {
		return l, err
	}
	for name, v := range res {
		period, rev, ok := x.parseName(f, name)
		if !ok {
			continue
		}
		l.maxRev = max(l.maxRev, rev)
		if _, ok := v.Aliases[x.alias(f)]; ok {
			l.live[period] = name
		} else if _, ok := v.Aliases[x.building(f)]; ok {
			l.buildRev = max(l.buildRev, rev)
			if prev := l.building[period]; prev != "" { // 一个月有两个时，次数小的是以前留下的
				if _, old, _ := x.parseName(f, prev); old > rev {
					prev, name = name, prev
				}
				l.orphans = append(l.orphans, prev)
			}
			l.building[period] = name
		} else {
			l.orphans = append(l.orphans, name)
		}
	}
	return l, nil
}

// ensureTemplates 建好或更新索引模板，每个进程成功一次就不再做。
func (x *Index) ensureTemplates(ctx context.Context) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.ready {
		return nil
	}
	for _, f := range families {
		if err := x.es.Do(ctx, http.MethodPut, "/_index_template/"+x.alias(f), f.template(x.prefix), nil); err != nil {
			return fmt.Errorf("建索引模板 %s：%w", f.name, err)
		}
	}
	x.ready = true
	return nil
}

// create 建一个索引，等分片能查了再放进别名：先进别名的话，那一小会儿里搜索会缺分片，报“暂不可用”。
// 别的进程同时在建也算成功；上次建好、没来得及放进别名的，这次放进去。body 是模板之外的设置。
func (x *Index) create(ctx context.Context, name, alias string, body obj) error {
	if body == nil {
		body = obj{}
	}
	err := x.es.Do(ctx, http.MethodPut, "/"+name, body, nil)
	var se *es.StatusError
	if errors.As(err, &se) && se.Type == "resource_already_exists_exception" {
		err = nil
	}
	if err == nil {
		// 不等 yellow：主分片还在初始化的新索引就算 yellow 了，这时还不能查。等不到时返回 408
		err = x.es.Do(ctx, http.MethodGet, "/_cluster/health/"+name+"?wait_for_active_shards=1&timeout=30s", nil, nil)
		if es.IsStatus(err, http.StatusRequestTimeout) {
			err = fmt.Errorf("%w：分片一直没有就绪", es.ErrUnavailable)
		}
	}
	if err == nil {
		err = x.es.Do(ctx, http.MethodPost, "/_aliases", obj{"actions": []obj{{"add": obj{"index": name, "alias": alias}}}}, nil)
	}
	if err != nil {
		return fmt.Errorf("建索引 %s：%w", name, err)
	}
	return nil
}

// document 是要写进索引的一份文档。
type document struct {
	family  *family
	at      time.Time // 决定写进哪个月的索引
	id      string
	version int64
	body    any // nil 表示删除
	// load 在写之前才调用，返回要补进 body（此时是 obj）的内容，写完就不再占着内存；可空。
	load func() (obj, error)
	// bare 表示文件有正文，但这次没带，写好以后要补（见 batch.fillBare）。
	bare bool
	// after 在写完以后调用，err 是写这份文档的结果；它返回的错误也算这份文档的。可空。
	after func(ctx context.Context, err error) error
}

// write 批量写入，返回和 docs 一一对应的结果。重建期间同时写进新索引；还没有的月份在这里建索引。
//
// 先看清要写哪些索引再写，和重建配合时不会漏：任务对应的数据早已提交，看的时候还没有新索引，说明重建还没开始读 MySQL，
// 重建自己会读到。
func (x *Index) write(ctx context.Context, docs []document) ([]error, error) {
	if err := x.ensureTemplates(ctx); err != nil {
		return nil, err
	}
	layouts := map[*family]layout{}
	return x.bulk(ctx, docs, func(ctx context.Context, d document) ([]string, error) {
		l, ok := layouts[d.family]
		if !ok {
			var err error
			if l, err = x.layout(ctx, d.family); err != nil {
				return nil, err
			}
			layouts[d.family] = l
		}
		return x.targets(ctx, d.family, l, d.family.period(d.at))
	})
}

// bulk 批量写入，每份文档写到 targets 给出的索引；返回和 docs 一一对应的结果。
func (x *Index) bulk(ctx context.Context, docs []document, targets func(context.Context, document) ([]string, error)) ([]error, error) {
	errs := make([]error, len(docs))
	var ops []es.Op
	var owner []int // ops[i] 属于第几份文档
	var size int    // ops 编码后的字节数
	done := func(i int, err error) {
		if errs[i] = err; docs[i].after != nil {
			errs[i] = errors.Join(err, docs[i].after(ctx, err))
		}
	}
	flush := func() error {
		res, err := x.send(ctx, ops, owner)
		for i := 0; i < len(res); { // 同一份文档写进几个索引的，是挨着的
			n := i + 1
			for n < len(res) && owner[n] == owner[i] {
				n++
			}
			done(owner[i], errors.Join(res[i:n]...))
			i = n
		}
		ops, owner, size = nil, nil, 0
		return err
	}
	for i, d := range docs {
		names, err := targets(ctx, d)
		if err != nil {
			return nil, err
		}
		var body any // 先编码好：同样长的文字，编码后可以差到 6 倍
		if d.body != nil {
			raw, err := d.encode()
			if err != nil {
				done(i, err)
				continue
			}
			body, size = raw, size+len(raw)*len(names)
		}
		for _, name := range names {
			ops = append(ops, es.Op{Index: name, ID: d.id, Version: d.version, Doc: body})
			owner = append(owner, i)
		}
		if size >= bulkBytes || len(ops) >= bulkDocs {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	return errs, flush()
}

// encode 是写给 Elasticsearch 的 JSON。
func (d document) encode() (json.RawMessage, error) {
	body := d.body
	if d.load != nil {
		more, err := d.load()
		if err != nil {
			return nil, err
		}
		full := maps.Clone(d.body.(obj))
		maps.Copy(full, more)
		body = full
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(body)
	return bytes.TrimSpace(buf.Bytes()), err
}

// send 写一批，owner[i] 是 ops[i] 属于第几份文档，从小到大。Elasticsearch 嫌请求太大时对半拆开再写，同一份文档写进几个索引的不拆开；
// 只有一份仍然太大的，只算这一份失败。
func (x *Index) send(ctx context.Context, ops []es.Op, owner []int) ([]error, error) {
	res, err := x.es.Bulk(ctx, ops)
	if !es.IsStatus(err, http.StatusRequestEntityTooLarge) {
		return res, err
	}
	first, last := owner[0], owner[len(owner)-1]
	if first == last {
		return slices.Repeat([]error{fmt.Errorf("文档 %s 太大：%w", ops[0].ID, err)}, len(ops)), nil
	}
	mid, _ := slices.BinarySearch(owner, max(owner[len(owner)/2], first+1))
	a, err := x.send(ctx, ops[:mid], owner[:mid])
	if err != nil {
		return nil, err
	}
	b, err := x.send(ctx, ops[mid:], owner[mid:])
	return append(a, b...), err
}

// targets 返回这个月份要写的索引，没有的现在建。
func (x *Index) targets(ctx context.Context, f *family, l layout, period string) ([]string, error) {
	if l.live[period] == "" {
		name := x.indexName(f, period, 0)
		if err := x.create(ctx, name, x.alias(f), nil); err != nil {
			return nil, err
		}
		l.live[period] = name
	}
	names := []string{l.live[period]}
	// 名字和在用的一样，说明这个月已经换好、“重建中”是上次留下来的：再放进去的话，下次重建会把它当成新的换回来，再连同真正的新索引一起删掉
	if name := x.indexName(f, period, l.buildRev); l.buildRev > 0 && name != l.live[period] {
		if l.building[period] == "" { // 重建期间跨了月
			if err := x.create(ctx, name, x.building(f), nil); err != nil {
				return nil, err
			}
			l.building[period] = name
		}
		names = append(names, l.building[period])
	}
	return names, nil
}
