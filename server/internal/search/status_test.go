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

// 只列本系统的索引，合计文档数和大小；连不上时是 unavailable，不报错。
func TestStatusFake(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_cluster/health") {
			_, _ = w.Write([]byte(`{"status":"yellow"}`))
			return
		}
		_, _ = w.Write([]byte(`[{"index":"im-msg-2027.02","health":"green","docs.count":"3","store.size":"30"},{"index":"im-file-all","health":"yellow","docs.count":"2","store.size":"5"},
			{"index":"im-msg-2027.01-r1","health":"green","docs.count":null,"store.size":null},{"index":"im-other","health":"red","docs.count":"9","store.size":"9"}]`))
	}))
	x := NewIndex(es.New(srv.URL, "", ""), "")
	st, list, err := x.Status(context.Background())
	if err != nil || st != (protocol.MonitorSearch{Health: "yellow", DocCount: 5, IndexBytes: 35}) || len(list) != 3 ||
		list[0] != (protocol.MonitorSearchIndex{Name: "im-file-all", Alias: "im-file", Health: "yellow", DocCount: 2, Bytes: 5}) || list[1].Name != "im-msg-2027.01-r1" {
		t.Errorf("= %+v %+v %v", st, list, err)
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
}
