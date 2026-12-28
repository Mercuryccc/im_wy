package search

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"im/server/internal/es"
	"im/server/internal/es/estest"
)

func TestIndexNames(t *testing.T) {
	x := NewIndex(nil, "")
	jan := time.Date(2027, 2, 1, 7, 59, 0, 0, time.FixedZone("", 8*3600)) // UTC 还是 1 月
	for _, c := range []struct {
		f      *family
		rev    int
		name   string
		period string
	}{{messages, 0, "im-msg-2027.01", "2027.01"}, {messages, 12, "im-msg-2027.01-r12", "2027.01"}, {files, 0, "im-file-all", "all"}, {files, 1, "im-file-all-r1", "all"}} {
		if got := x.indexName(c.f, c.f.period(jan), c.rev); got != c.name {
			t.Errorf("索引名 = %s，应为 %s", got, c.name)
		}
		if p, rev, ok := x.parseName(c.f, c.name); !ok || p != c.period || rev != c.rev {
			t.Errorf("解析 %s = %s %d %v", c.name, p, rev, ok)
		}
	}
	for _, bad := range []string{"im-msg", "im-msg-", "im-msg-2027.1", "im-msg-2027.01-x", "im-msgs-2027.01", "im-file-all"} {
		if _, _, ok := x.parseName(messages, bad); ok {
			t.Errorf("%s 不该算消息索引", bad)
		}
	}
}

func TestClean(t *testing.T) {
	if got := clean("a\uE000b\uE001c"); got != "abc" {
		t.Errorf("clean = %q", got)
	}
}

// 新索引的分片能查了才放进别名；一直没就绪时算搜索服务不可用，任务留着，下次接着放进去。
func TestCreateWaits(t *testing.T) {
	f, x := newFakeES(t)
	f.slow = 1
	docs := []document{msgDoc("1", time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC), "第一条")}
	if _, err := x.write(t.Context(), docs); !errors.Is(err, es.ErrUnavailable) {
		t.Errorf("分片没就绪时 = %v", err)
	}
	if l, err := x.layout(t.Context(), messages); err != nil || len(l.live) != 0 || len(l.orphans) != 1 {
		t.Errorf("分片没就绪时的索引 = %+v %v，不该在别名里", l, err)
	}
	x.mustWrite(t, docs...)
	if got := f.live("im-msg"); len(got) != 1 {
		t.Errorf("就绪以后搜得到 %v", got)
	}
}

// 一个月同时有两个“重建中”的索引时，用次数大的，另一个当作没用的。
func TestLayoutTwoBuilding(t *testing.T) {
	_, x := newFakeES(t)
	for _, rev := range []int{2, 10, 1} {
		if err := x.create(t.Context(), x.indexName(messages, "2027.01", rev), x.building(messages), nil); err != nil {
			t.Fatal(err)
		}
	}
	for range 20 { // 每次读到的先后不定
		l, err := x.layout(t.Context(), messages)
		slices.Sort(l.orphans)
		if err != nil || l.building["2027.01"] != "im-msg-2027.01-r10" || l.buildRev != 10 || !slices.Equal(l.orphans, []string{"im-msg-2027.01-r1", "im-msg-2027.01-r2"}) {
			t.Fatalf("索引 = %+v %v", l, err)
		}
	}
}

// 下面对着真实的 Elasticsearch。

// 分片等不到就绪时 Elasticsearch 返回 408，create 靠它判断；升级以后改成别的，这里会发现。
func TestHealthTimeoutStatus(t *testing.T) {
	x := newIndex(t)
	err := x.es.Do(t.Context(), http.MethodGet, "/_cluster/health/"+x.prefix+"missing?wait_for_active_shards=1&timeout=1s", nil, nil)
	if !es.IsStatus(err, http.StatusRequestTimeout) {
		t.Errorf("等不存在的索引 = %v，应为 408", err)
	}
}

func newIndex(t *testing.T) *Index {
	t.Helper()
	c, prefix := estest.New(t)
	return NewIndex(c, prefix)
}

func (x *Index) mustWrite(t *testing.T, docs ...document) {
	t.Helper()
	errs, err := x.write(context.Background(), docs)
	if err := errors.Join(append(errs, err)...); err != nil {
		t.Fatal(err)
	}
}

func (x *Index) refresh(t *testing.T, f *family) {
	t.Helper()
	if err := x.es.Do(context.Background(), http.MethodPost, "/"+x.alias(f)+"-*/_refresh", nil, nil); err != nil {
		t.Fatal(err)
	}
}

// count 是用 q 在 index 里按技术设计的示意查询搜到的条数。
func (x *Index) count(t *testing.T, index, q string) int {
	t.Helper()
	var res struct{ Count int }
	if err := x.es.Do(context.Background(), http.MethodPost, "/"+url.PathEscape(index)+"/_count", obj{"query": obj{"multi_match": obj{
		"query": q, "operator": "and", "fields": []string{"text", "text.ngram^0.5"}}}}, &res); err != nil {
		t.Fatal(err)
	}
	return res.Count
}

func msgDoc(id string, at time.Time, text string) document {
	return document{family: messages, at: at, id: id, version: 1, body: obj{"id": id, "conv_id": 1, "seq": 1, "sender_kind": "user", "sender_id": 1, "created_at": at,
		"recalled": false, "text": text}}
}

// 按月分到各自的索引，用一个别名查；单字、人名、编号都搜得到，特殊字符按字面处理。
func TestWriteAndMatch(t *testing.T) {
	x := newIndex(t)
	jan, feb := time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC), time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	x.mustWrite(t, msgDoc("1", jan, "三楼会议室的投影仪坏了，请欧阳春晓维修"), msgDoc("2", feb, "工单 WX-2048 已经关闭，C++ 组件 AND 脚本"))
	x.refresh(t, messages)
	l, err := x.layout(context.Background(), messages)
	if err != nil || len(l.live) != 2 || l.live["2027.01"] != x.prefix+"im-msg-2027.01" || l.buildRev != 0 {
		t.Fatalf("索引 = %+v，%v", l, err)
	}
	for q, want := range map[string]int{"修": 1, "仪": 1, "春晓": 1, "欧阳春晓": 1, "投影仪": 1, "wx-2048": 1, "已经 关闭": 1, "会议室 关闭": 0,
		"C++": 1, "已经*": 1, `"关闭" AND (脚本)`: 1, "***": 0, "没有的词": 0} {
		if got := x.count(t, x.alias(messages), q); got != want {
			t.Errorf("搜 %q 有 %d 条，应为 %d 条", q, got, want)
		}
	}
	// 刷新间隔是明写的，不会因为没人搜而停止刷新
	var st map[string]struct {
		Settings struct {
			Index struct {
				Refresh string `json:"refresh_interval"`
			} `json:"index"`
		} `json:"settings"`
	}
	if err := x.es.Do(context.Background(), http.MethodGet, "/"+l.live["2027.01"]+"/_settings", nil, &st); err != nil ||
		st[l.live["2027.01"]].Settings.Index.Refresh != "1s" {
		t.Errorf("设置 = %+v，%v", st, err)
	}
}

// 一边建新月份的索引一边搜：不会因为新索引的分片还没就绪而报“暂不可用”，已有的月份照样搜得到。
func TestSearchWhileCreating(t *testing.T) {
	x := newIndex(t)
	jan := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	x.mustWrite(t, msgDoc("1", jan, "第一条"))
	x.refresh(t, messages)
	r := request{condition: condition{q: "第一条", limit: 5}, family: messages, must: []obj{matchText("第一条", "text")}, highlight: obj{"text": obj{}}}
	for i := 1; i <= 6; i++ { // 每次只新建一个月的，和实际一样；上一个建好、搜完再建下一个
		done := make(chan error, 1)
		go func() {
			errs, err := x.write(context.Background(), []document{msgDoc(fmt.Sprint("new", i), jan.AddDate(0, i, 0), "别的月份")})
			done <- errors.Join(append(errs, err)...)
		}()
		for n, busy := 1, true; busy; n++ {
			start := time.Now()
			if p, err := x.search(context.Background(), r); err != nil || len(p.hits) != 1 {
				took := time.Since(start)
				t.Fatalf("建第 %d 个时第 %d 次用 %v 搜到 %d 条，%v；写入的结果 %v", i, n, took, len(p.hits), err, <-done) // 等它写完再停
			}
			select {
			case err := <-done:
				if busy = false; err != nil {
					t.Error(err)
				}
			default:
			}
		}
	}
}

// 有重建中的索引时两边都写，查询只看得到旧的；跨月时两边都建新索引；索引刚被删掉时报错，不会自动建出来。
func TestWriteWhileBuilding(t *testing.T) {
	x := newIndex(t)
	ctx := context.Background()
	jan, feb := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC), time.Date(2027, 2, 5, 0, 0, 0, 0, time.UTC)
	x.mustWrite(t, msgDoc("1", jan, "第一条"))
	if err := x.create(ctx, x.indexName(messages, "2027.01", 3), x.building(messages), nil); err != nil {
		t.Fatal(err)
	}
	x.mustWrite(t, msgDoc("2", jan, "第二条"), msgDoc("3", feb, "第三条"))
	x.refresh(t, messages)
	for index, want := range map[string]int{x.alias(messages): 3, x.building(messages): 2} {
		if got := x.count(t, index, "条"); got != want {
			t.Errorf("%s 有 %d 条，应为 %d 条", index, got, want)
		}
	}
	l, err := x.layout(ctx, messages)
	if err != nil || l.buildRev != 3 || l.building["2027.02"] != x.prefix+"im-msg-2027.02-r3" {
		t.Errorf("索引 = %+v，%v", l, err)
	}
	gone := x.indexName(messages, "2026.12", 0)
	errs, err := x.es.Bulk(ctx, []es.Op{{Index: gone, ID: "1", Version: 1, Doc: obj{"id": "1"}}})
	if err != nil || errs[0] == nil {
		t.Errorf("写不存在的索引 = %v，%v；应报错", errs, err)
	}
}
