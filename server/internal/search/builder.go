package search

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"im/server/internal/es"
	"im/server/internal/task"
)

const swapGrace = replyTimeout + 2*time.Second // 切换后过这么久再删旧索引

// retry 在 Elasticsearch 不可用时隔一会儿再试，一共约 5 分钟；别的错误直接返回。im-worker 要停时不再等。
func retry(ctx context.Context, fn func() error) error {
	wait := time.Second
	for {
		err := fn()
		if err == nil || !errors.Is(err, es.ErrUnavailable) || wait > 2*time.Minute {
			return err
		}
		select {
		case <-time.After(wait):
			wait *= 2
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-task.Stopping(ctx):
			return task.ErrStopped
		}
	}
}

// builder 建一类索引的一套新索引。
type builder struct {
	x     *Index
	f     *family
	rev   int
	mu    sync.Mutex
	names map[string]string // 月份 → 已经建好的新索引
	old   []string          // 换下来的旧索引
}

// pattern 是这套新索引的名字，如 im-msg-*-r1。
func (b *builder) pattern() string {
	period := allPeriod
	if b.f.monthly {
		period = "*"
	}
	return b.x.indexName(b.f, period, b.rev)
}

// start 清掉上次没做完的，再给每个已有的月份和本月各建一个新索引。做完以后，新写入就同时进新索引，可以开始读 MySQL。
func (b *builder) start(ctx context.Context) error {
	if err := b.x.ensureTemplates(ctx); err != nil {
		return err
	}
	l, err := b.x.layout(ctx, b.f)
	if err != nil {
		return err
	}
	if err := b.x.drop(ctx, append(slices.Collect(maps.Values(l.building)), l.orphans...)); err != nil {
		return err
	}
	b.rev, b.names = l.maxRev+1, map[string]string{}
	l.live[b.f.period(time.Now())] = ""
	for p := range l.live {
		if _, err := b.index(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// target 是重建时 d 要写进的索引，给 Index.bulk 用。
func (b *builder) target(ctx context.Context, d document) ([]string, error) {
	name, err := b.index(ctx, b.f.period(d.at))
	return []string{name}, err
}

// index 返回月份 period 的新索引，没有就建；写的时候不刷新，写完再改回来，快一些。
func (b *builder) index(ctx context.Context, period string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if name := b.names[period]; name != "" {
		return name, nil
	}
	name := b.x.indexName(b.f, period, b.rev)
	err := b.x.create(ctx, name, b.x.building(b.f), obj{"settings": obj{"index": obj{"refresh_interval": "-1"}}})
	if err == nil {
		b.names[period] = name
	}
	return name, err
}

// open 让写好的内容可以搜，并恢复自动刷新。
func (b *builder) open(ctx context.Context) error {
	building := "/" + b.x.building(b.f)
	if err := b.x.es.Do(ctx, http.MethodPut, building+"/_settings", obj{"index": obj{"refresh_interval": refreshInterval}}, nil); err != nil {
		return err
	}
	return b.x.es.Do(ctx, http.MethodPost, building+"/_refresh", nil, nil)
}

// warmWords 是预热用的词：常用字和常用词，把倒排表和排序字段读进系统缓存。
var warmWords = strings.Fields("的 我 是 不 好 在 有 了 会 修 我们 今天 已经 可以 大家 需要 会议 项目 工单 设备")

// warm 逐个索引查一遍常用词；刚建完的索引头一批查询会慢（docs/verification「搜索、异步任务与并发」）。失败不影响切换。
func (b *builder) warm(ctx context.Context) {
	if b.f.timeField == "" || len(b.f.fields) == 0 {
		return
	}
	for _, name := range slices.Sorted(maps.Values(b.names)) {
		for _, w := range warmWords {
			q := obj{"size": pageMax, "timeout": "5s", "_source": false, "sort": []obj{{b.f.timeField: "desc"}, {b.f.tieField: "desc"}},
				"query": obj{"bool": obj{"must": matchText(w, b.f.fields...), "filter": obj{"term": obj{"recalled": false}}}}}
			if err := b.x.es.Do(ctx, http.MethodPost, "/"+name+"/_search", q, nil); err != nil {
				return
			}
		}
	}
}

// swap 把新索引换到查询用的别名上，每次一个请求、全部同时生效。换的时候正好跨月、又多出一个新索引时再换一次。
// 只换这一次建的：以前的重建留下来的也可能还挂着“重建中”的别名，换过去会盖掉新的。
func (b *builder) swap(ctx context.Context) error {
	for {
		l, err := b.x.layout(ctx, b.f)
		if err != nil {
			return err
		}
		var actions []obj
		for period, name := range l.building {
			if _, rev, _ := b.x.parseName(b.f, name); rev != b.rev {
				continue
			}
			actions = append(actions, obj{"add": obj{"index": name, "alias": b.x.alias(b.f)}},
				obj{"remove": obj{"index": name, "alias": b.x.building(b.f)}})
			if prev := l.live[period]; prev != "" {
				actions = append(actions, obj{"remove": obj{"index": prev, "alias": b.x.alias(b.f)}})
				b.old = append(b.old, prev)
			}
		}
		if len(actions) == 0 {
			return nil
		}
		if err := b.x.es.Do(ctx, http.MethodPost, "/_aliases", obj{"actions": actions}, nil); err != nil {
			return err
		}
	}
}

// discard 删掉建了一半的新索引；已经切换过去的不动。
func (b *builder) discard(ctx context.Context) error {
	l, err := b.x.layout(ctx, b.f)
	if err != nil {
		return err
	}
	return b.x.drop(ctx, slices.Collect(maps.Values(l.building)))
}

// drop 按名字删索引；已经没有的不算错。
func (x *Index) drop(ctx context.Context, names []string) error {
	for _, name := range names {
		if err := x.es.Do(ctx, http.MethodDelete, "/"+name, nil, nil); err != nil && !es.IsStatus(err, http.StatusNotFound) {
			return fmt.Errorf("删索引 %s：%w", name, err)
		}
	}
	return nil
}
