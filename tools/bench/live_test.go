package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 查全部索引慢的时候，只有 all 跟着慢；own 只查新消息自己的索引，不受影响。
func TestLive(t *testing.T) {
	const slow = 300 * time.Millisecond
	f := &fakeES{docs: map[string]map[string]bool{}}
	deleted := false
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/"+liveIndex:
			deleted = r.Method == http.MethodDelete
		case strings.HasSuffix(r.URL.Path, "/_search"):
			if r.URL.Path == "/"+messagesAlias+"/_search" {
				time.Sleep(slow)
			} else if r.URL.Path != "/"+liveIndex+"/_search" {
				t.Errorf("查了 %s", r.URL.Path)
			}
			body, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			defer f.mu.Unlock()
			for id := range f.docs[liveIndex] {
				if strings.Contains(string(body), `"`+id+`"`) {
					_, _ = io.WriteString(w, `{"hits":{"total":{"value":1}}}`)
					return
				}
			}
			_, _ = io.WriteString(w, `{"hits":{"total":{"value":0}}}`)
		default:
			f.ServeHTTP(w, r)
		}
	}))
	defer hs.Close()
	t.Setenv("IM_BENCH_ES_URL", hs.URL)
	stop := make(chan struct{})
	time.AfterFunc(2500*time.Millisecond, func() { close(stop) })
	got, err := live(context.Background(), newES(), NewWorld(1000), 20, stop)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.own) != 3 || len(got.all) != 3 { // 每秒一批，停下时把剩下的写完
		t.Fatalf("抽查了 %d、%d 条，应各为 3 条", len(got.own), len(got.all))
	}
	for i := range got.own {
		if d := got.all[i] - got.own[i]; d < slow*2/3 {
			t.Errorf("第 %d 条：查全部索引只多花 %v", i, d)
		}
	}
	if !deleted {
		t.Error("没有删掉新消息的索引")
	}
}
