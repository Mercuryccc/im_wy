package search

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"im/server/internal/es"
	"im/server/internal/protocol"
)

// Status 返回 Elasticsearch 的健康状态和本系统的全部索引，按名称排列。连不上、没有按时响应时健康状态是 unavailable，不算错误。
// LagSeconds 不在这里算（task.Meter）。
func (x *Index) Status(ctx context.Context) (protocol.MonitorSearch, []protocol.MonitorSearchIndex, error) {
	ctx, cancel := context.WithTimeout(ctx, replyTimeout)
	defer cancel()
	st, list := protocol.MonitorSearch{Health: protocol.MonitorESUnavailable}, []protocol.MonitorSearchIndex{}
	var health struct {
		Status string `json:"status"`
	}
	err := x.es.Do(ctx, http.MethodGet, "/_cluster/health?filter_path=status", nil, &health)
	if errors.Is(err, es.ErrUnavailable) {
		return st, list, nil
	} else if err != nil {
		return st, list, err
	}
	var rows []struct { // _cat 的数字也是字符串；刚建好还没有统计的是 null
		Index, Health string
		Docs          string `json:"docs.count"`
		Bytes         string `json:"store.size"`
	}
	err = x.es.Do(ctx, http.MethodGet, "/_cat/indices/"+x.prefix+"im-*?format=json&bytes=b&h=index,health,docs.count,store.size", nil, &rows)
	if errors.Is(err, es.ErrUnavailable) {
		return st, list, nil
	} else if err != nil {
		return st, list, err
	}
	st.Health = health.Status
	for _, r := range rows {
		for _, f := range families {
			if _, _, ok := x.parseName(f, r.Index); !ok {
				continue
			}
			it := protocol.MonitorSearchIndex{Name: r.Index, Alias: x.alias(f), Health: r.Health}
			it.DocCount, _ = strconv.ParseInt(r.Docs, 10, 64)
			it.Bytes, _ = strconv.ParseInt(r.Bytes, 10, 64)
			if f == kb { // 上面的数把片段也算成了文档，要的是文件数
				it.DocCount, err = x.size(ctx, r.Index)
				if errors.Is(err, es.ErrUnavailable) {
					return protocol.MonitorSearch{Health: protocol.MonitorESUnavailable}, []protocol.MonitorSearchIndex{}, nil
				} else if err != nil {
					return st, list, err
				}
			}
			st.DocCount, st.IndexBytes = st.DocCount+it.DocCount, st.IndexBytes+it.Bytes
			list = append(list, it)
		}
	}
	slices.SortFunc(list, func(a, b protocol.MonitorSearchIndex) int { return cmp.Compare(a.Name, b.Name) })
	return st, list, nil
}
