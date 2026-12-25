package search

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/es"
	"im/server/internal/protocol"
)

// 只列本系统的索引，合计文档数和大小，知识库按文件数算；连不上时是 unavailable，不报错。
func TestStatusFake(t *testing.T) {
	health, count := "yellow", http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_cluster/health") {
			_, _ = w.Write([]byte(`{"status":"` + health + `"}`))
			return
		}
		if r.URL.Path == "/im-kb-all/_count" {
			w.WriteHeader(count)
			_, _ = w.Write([]byte(`{"count":2}`))
			return
		}
		_, _ = w.Write([]byte(`[{"index":"im-kb-all","health":"green","docs.count":"70","store.size":"1"},{"index":"im-msg-2027.02","health":"green","docs.count":"3","store.size":"30"},{"index":"im-file-all","health":"yellow","docs.count":"2","store.size":"5"},
			{"index":"im-msg-2027.01-r1","health":"green","docs.count":null,"store.size":null},{"index":"im-other","health":"red","docs.count":"9","store.size":"9"}]`))
	}))
	x := NewIndex(es.New(srv.URL, "", ""), "")
	st, list, err := x.Status(context.Background())
	if err != nil || st != (protocol.MonitorSearch{Health: "yellow", DocCount: 7, IndexBytes: 36}) || len(list) != 4 ||
		list[0] != (protocol.MonitorSearchIndex{Name: "im-file-all", Alias: "im-file", Health: "yellow", DocCount: 2, Bytes: 5}) || list[1].DocCount != 2 || list[2].Name != "im-msg-2027.01-r1" {
		t.Errorf("= %+v %+v %v", st, list, err)
	}
	// 只有知识库的索引坏了，或者刚好在重建后换掉：数不出文件数，别的照常
	health = "red"
	for _, count = range []int{http.StatusServiceUnavailable, http.StatusNotFound} {
		if st, list, err = x.Status(context.Background()); err != nil || st != (protocol.MonitorSearch{Health: "red", DocCount: 5, IndexBytes: 36}) || len(list) != 4 || list[1].Name != "im-kb-all" || list[1].DocCount != 0 {
			t.Errorf("数不出来 %d = %+v %+v %v", count, st, list, err)
		}
	}
	srv.Close()
	if st, list, err = x.Status(context.Background()); err != nil || st.Health != protocol.MonitorESUnavailable || len(list) != 0 {
		t.Errorf("连不上 = %+v %+v %v", st, list, err)
	}
}

// 连得上但一直不响应时，几秒后按 unavailable 返回。
func TestStatusNoReply(t *testing.T) {
	t.Parallel()
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	defer srv.Close()
	defer close(stop)
	start := time.Now()
	st, _, err := NewIndex(es.New(srv.URL, "", ""), "").Status(t.Context())
	if d := time.Since(start); err != nil || st.Health != protocol.MonitorESUnavailable || d > replyTimeout+2*time.Second {
		t.Errorf("= %+v %v，等了 %v", st, err, d)
	}
}

// 真的 Elasticsearch：写过的索引都列出来。
func TestStatus(t *testing.T) {
	x := newIndex(t)
	x.mustWrite(t, msgDoc("1", time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC), "第一条"))
	x.refresh(t, messages)
	st, list, err := x.Status(context.Background())
	if err != nil || st.Health == protocol.MonitorESUnavailable || st.DocCount != 1 || len(list) != 1 || list[0].Name != x.indexName(messages, "2027.01", 0) || list[0].Health == "" {
		t.Errorf("= %+v %+v %v", st, list, err)
	}
	at := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	x.mustWrite(t, document{family: kb, id: entryKey(1), version: 2, at: at, body: obj{"entry_id": 1, "file_id": 1, "space_id": 1, "at": at.UnixMilli(), "name": "a.pdf",
		"chunks": []chunk{{1, "一"}, {2, "二"}, {3, "三"}}}})
	x.refresh(t, kb)
	if st, list, err = x.Status(context.Background()); err != nil || st.DocCount != 2 || len(list) != 2 || list[0].Name != x.indexName(kb, allPeriod, 0) || list[0].DocCount != 1 {
		t.Errorf("知识库按文件数算 = %+v %+v %v", st, list, err)
	}
}
