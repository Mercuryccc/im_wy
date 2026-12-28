package search

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"im/server/internal/es"
)

func TestCursor(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	base := request{condition: condition{q: "评审", sort: "time", limit: 50}, family: messages, scope: []int64{1, 0}}
	c := cursor{Digest: base.digest(), After: []json.RawMessage{json.RawMessage("1736563332345"), json.RawMessage(`"0193"`)}}.encode()
	same := base
	same.limit, same.cursor = 10, c
	if cur, err := decodeCursor(c, same.digest()); err != nil || len(cur.After) != 2 || string(cur.After[0]) != "1736563332345" {
		t.Errorf("游标 = %+v，%v", cur, err)
	}
	for name, change := range map[string]func(*request){
		"关键词": func(r *request) { r.q = "复核" }, "时间": func(r *request) { r.from = &now }, "排序": func(r *request) { r.sort = "relevance" },
		"会话": func(r *request) { r.scope = []int64{2, 0} }, "另一种搜索": func(r *request) { r.family = files },
	} {
		r := base
		change(&r)
		if _, err := decodeCursor(c, r.digest()); !errors.Is(err, errBadCursor) {
			t.Errorf("换了%s还能用旧游标：%v", name, err)
		}
	}
	for _, bad := range []string{"!", "e30", c[:len(c)-5]} {
		if _, err := decodeCursor(bad, base.digest()); !errors.Is(err, errBadCursor) {
			t.Errorf("游标 %q 没被拒绝：%v", bad, err)
		}
	}
}

// 不连 Elasticsearch：用一个假服务看各种失败怎么归类。
func TestSearchFailures(t *testing.T) {
	var reply func(w http.ResponseWriter, r *http.Request)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reply(w, r) }))
	defer srv.Close()
	x := NewIndex(es.New(srv.URL, "", ""), "")
	r := request{condition: condition{q: "a", limit: 1}, family: messages}
	say := func(status int, body string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); _, _ = w.Write([]byte(body)) }
	}
	withCursor := r
	withCursor.cursor = cursor{Digest: r.digest(), After: []json.RawMessage{json.RawMessage(`"x"`)}}.encode()
	for _, c := range []struct {
		name  string
		req   request
		reply func(http.ResponseWriter, *http.Request)
		want  error
	}{
		{"超时", r, say(200, `{"timed_out":true,"hits":{"hits":[]}}`), errTooBroad},
		{"超时，也有分片没查成", r, say(200, `{"timed_out":true,"_shards":{"failed":1},"hits":{"hits":[]}}`), errTooBroad},
		{"有分片失败", r, say(200, `{"_shards":{"failed":1},"hits":{"hits":[]}}`), es.ErrUnavailable},
		{"太忙", r, say(429, `{}`), es.ErrUnavailable},
		{"游标里的排序值不对", withCursor, say(400, `{"error":{"type":"parse_exception"}}`), errBadCursor},
	} {
		reply = c.reply
		if _, err := x.search(context.Background(), c.req); !errors.Is(err, c.want) {
			t.Errorf("%s = %v，应为 %v", c.name, err, c.want)
		}
	}
	reply = say(400, `{"error":{"type":"parse_exception"}}`)
	if _, err := x.search(context.Background(), r); err == nil || errors.Is(err, errBadCursor) {
		t.Errorf("没带游标时的 400 = %v，不能说成游标不对", err)
	}
	reply = say(200, `{"hits":{"total":{"value":10000,"relation":"gte"},"hits":[{"_id":"1","sort":[5,"1"]},{"_id":"2","sort":[4,"2"]}]}}`)
	p, err := x.search(context.Background(), r)
	if err != nil || len(p.hits) != 1 || p.next == "" || !p.more {
		t.Errorf("一页 = %+v，%v", p, err)
	}
	if cur, err := decodeCursor(p.next, r.digest()); err != nil || len(cur.After) != 2 || string(cur.After[0]) != "5" {
		t.Errorf("下一页从 %+v 开始，%v；应从这一页最后一条之后", cur, err)
	}
}

// 索引刚建好、分片还没就绪：整个失败、只缺新索引的分片，都隔一会儿再查；一直不好就报不可用。停着、太忙的不等。
func TestShardsStarting(t *testing.T) {
	const starting = `{"error":{"type":"search_phase_execution_exception","root_cause":[{"type":"no_shard_available_action_exception"}]}}`
	const some, all = `{"_shards":{"failed":1},"hits":{"total":{"value":1},"hits":[{"_id":"1"}]}}`, `{"_shards":{"failed":0},"hits":{"total":{"value":1},"hits":[{"_id":"2"}]}}`
	type reply struct {
		status int
		body   string
	}
	for _, c := range []struct {
		name  string
		reply []reply // 用完后一直是最后一个
		tries int     // 0 表示一直查到时限
		want  string
	}{
		{"整个失败两次", []reply{{503, starting}, {503, `{"error":{"type":"search_phase_execution_exception","root_cause":[]}}`}, {200, all}}, 3, "2"},
		{"缺一个分片", []reply{{200, some}, {200, all}}, 2, "2"},
		{"一直缺", []reply{{200, some}}, 0, "不可用"},
		{"一直失败", []reply{{503, starting}}, 0, "不可用"},
		{"停着", []reply{{503, ""}}, 1, "不可用"},
		{"太忙", []reply{{429, `{"error":{"type":"search_phase_execution_exception"}}`}}, 1, "不可用"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var tries atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				r := c.reply[min(int(tries.Add(1)), len(c.reply))-1]
				w.WriteHeader(r.status)
				_, _ = io.WriteString(w, r.body)
			}))
			defer srv.Close()
			x := NewIndex(es.New(srv.URL, "", ""), "")
			start := time.Now()
			p, err := x.search(t.Context(), request{condition: condition{q: "a", limit: 5}, family: messages})
			got := ""
			for _, h := range p.hits {
				got += h.ID
			}
			if errors.Is(err, es.ErrUnavailable) {
				got += "不可用"
			}
			took := time.Since(start)
			if got != c.want || c.tries != 0 && int(tries.Load()) != c.tries {
				t.Errorf("得到 %q（%v），查了 %d 次；应为 %q，%d 次", got, err, tries.Load(), c.want, c.tries)
			}
			if c.tries == 0 && (took < shardMax-2*shardWait || took > queryTimeout+time.Second) {
				t.Errorf("等了 %v 才放弃，应在 %v 左右", took, shardMax)
			}
		})
	}
}
