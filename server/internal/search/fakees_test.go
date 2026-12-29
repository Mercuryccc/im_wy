package search

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/es"
)

// fakeES 是内存里的 Elasticsearch，只懂建索引、别名和批量写入：没有装 Elasticsearch 的电脑上也能测写入和重建。搜索一律没有结果。
type fakeES struct {
	*httptest.Server
	mu      sync.Mutex
	down    bool
	refuse  string                     // 这个地址返回 503
	slow    int                        // 新索引的分片接下来几次都等不到就绪
	waiting func(index string)         // 等索引就绪时先做的事
	reject  string                     // 含有这段文字的文档写不进去
	once    []int                      // 接下来几份文档的结果，用完照常
	during  func()                     // 第一次批量写入时发生的事
	aliases map[string]map[string]obj  // 索引 → 别名
	docs    map[string]map[string]fdoc // 索引 → 文档 ID → 文档
	writes  map[string]int             // 每份文档写了几次
	lag     time.Duration              // 每次批量写入要这么久
	fresh   map[string]int             // 刷新时知识库每天有几份文档，比较时看到的是这个
	limit   int                        // 批量写入的请求超过这么多字节时返回 413
	batches []int                      // 收下的每次批量写入有几项
	refused int                        // 返回了几次 413
}

type fdoc struct {
	version int64
	body    json.RawMessage // 空的是删掉了
}

func newFakeES(t *testing.T) (*fakeES, *Index) {
	f := &fakeES{aliases: map[string]map[string]obj{}, docs: map[string]map[string]fdoc{}, writes: map[string]int{}}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f, NewIndex(es.New(f.URL, "", ""), "")
}

func (f *fakeES) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if index, ok := strings.CutPrefix(r.URL.Path, "/_cluster/health/"); ok && f.waiting != nil {
		f.waiting(index)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down || f.refuse != "" && r.URL.Path == f.refuse {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	var out any = obj{}
	name := strings.TrimPrefix(r.URL.Path, "/")
	switch {
	case name == "_bulk":
		body, _ := io.ReadAll(r.Body)
		if f.limit > 0 && len(body) > f.limit {
			f.refused++
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		items := f.bulk(body)
		f.batches = append(f.batches, len(items))
		out = obj{"items": items}
	case name == "_aliases":
		var req struct {
			Actions []map[string]struct{ Index, Alias string }
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, a := range req.Actions {
			if v, ok := a["add"]; ok {
				f.aliases[v.Index][v.Alias] = obj{}
			} else if v := a["remove"]; true {
				delete(f.aliases[v.Index], v.Alias)
			}
		}
	case strings.HasSuffix(name, "-*/_alias"):
		list := obj{}
		for index, as := range f.aliases {
			if strings.HasPrefix(index, strings.TrimSuffix(name, "*/_alias")) {
				list[index] = obj{"aliases": as}
			}
		}
		out = list
	case name == "im-kb/_refresh":
		f.fresh = map[string]int{}
		for _, d := range f.docs["im-kb-all"] {
			var v struct{ At int64 }
			if json.Unmarshal(d.body, &v) == nil {
				f.fresh[time.UnixMilli(v.At).UTC().Format(time.DateOnly)]++
			}
		}
	case name == "im-kb-all/_search":
		days := []obj{}
		for day, n := range f.fresh {
			days = append(days, obj{"key_as_string": day, "doc_count": n})
		}
		out = obj{"aggregations": obj{"days": obj{"buckets": days}}}
	case strings.HasPrefix(name, "_cluster/health/") && f.slow > 0:
		f.slow--
		w.WriteHeader(http.StatusRequestTimeout)
	case strings.Contains(name, "/"): // 模板、设置、刷新、搜索
	case r.Method == http.MethodPut && f.docs[name] != nil:
		w.WriteHeader(http.StatusBadRequest)
		out = obj{"error": obj{"type": "resource_already_exists_exception"}}
	case r.Method == http.MethodPut:
		f.aliases[name], f.docs[name] = map[string]obj{}, map[string]fdoc{}
	case r.Method == http.MethodDelete:
		delete(f.aliases, name)
		delete(f.docs, name)
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeES) bulk(body []byte) (items []obj) {
	if f.during != nil {
		f.during()
		f.during = nil
	}
	time.Sleep(f.lag)
	in := bufio.NewScanner(bytes.NewReader(body))
	in.Buffer(nil, 64<<20)
	for in.Scan() {
		var meta map[string]struct {
			Index   string `json:"_index"`
			ID      string `json:"_id"`
			Version int64  `json:"version"`
		}
		_ = json.Unmarshal(in.Bytes(), &meta)
		for action, m := range meta {
			d, status := fdoc{version: m.Version}, http.StatusOK
			f.writes[m.ID]++
			if action == "index" {
				in.Scan()
				d.body = append(d.body, in.Bytes()...)
			}
			switch {
			case len(f.once) > 0:
				status, f.once = f.once[0], f.once[1:]
			case f.docs[m.Index] == nil:
				status = http.StatusNotFound
			case f.docs[m.Index][m.ID].version > m.Version:
				status = http.StatusConflict
			case f.reject != "" && strings.Contains(string(d.body), f.reject):
				status = http.StatusBadRequest
			default:
				f.docs[m.Index][m.ID] = d
			}
			items = append(items, obj{action: obj{"status": status}})
		}
	}
	return items
}

// live 是查询用的别名下的全部文档，删掉了的不算。
func (f *fakeES) live(alias string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for index, as := range f.aliases {
		if _, ok := as[alias]; !ok {
			continue
		}
		for id, d := range f.docs[index] {
			if d.body != nil {
				out[id] = string(d.body)
			}
		}
	}
	return out
}
