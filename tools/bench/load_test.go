package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeES 只实现造数用到的几个接口，记下每个索引收到的文档。
type fakeES struct {
	mu     sync.Mutex
	docs   map[string]map[string]bool // 索引 → 文档 ID
	state  json.RawMessage
	writes int // 收到的 bulk 次数
	reject int // 第几次 bulk 起返回 400，0 表示不拒绝
	busy   bool
}

func (f *fakeES) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/_doc/state") && r.Method == "GET":
		if f.state == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `{"_source":`+string(f.state)+`}`)
	case strings.HasSuffix(r.URL.Path, "/_doc/state"):
		f.state, _ = io.ReadAll(r.Body)
	case r.URL.Path == "/_bulk":
		f.writes++
		if f.reject > 0 && f.writes >= f.reject {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.busy { // 第一次说繁忙，客户端应重试
			f.busy = false
			_, _ = io.WriteString(w, `{"errors":true,"items":[{"index":{"status":429,"error":{}}}]}`)
			return
		}
		sc := bufio.NewScanner(r.Body)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var a struct {
				Index struct {
					Index string `json:"_index"`
					ID    string `json:"_id"`
				} `json:"index"`
			}
			_ = json.Unmarshal(sc.Bytes(), &a)
			if f.docs[a.Index.Index] == nil {
				f.docs[a.Index.Index] = map[string]bool{}
			}
			f.docs[a.Index.Index][a.Index.ID] = true
			sc.Scan() // 文档本身
		}
		_, _ = io.WriteString(w, `{"errors":false}`)
	}
}

func (f *fakeES) count() (messages, files int) {
	for name, ids := range f.docs {
		if name == filesIndex {
			files += len(ids)
		} else {
			messages += len(ids)
		}
	}
	return
}

// 写到一半失败，再运行时从断点接着造，最后一条不少。
func TestLoadResumes(t *testing.T) {
	f := &fakeES{docs: map[string]map[string]bool{}, reject: 4, busy: true}
	hs := httptest.NewServer(f)
	defer hs.Close()
	t.Setenv("IM_BENCH_ES_URL", hs.URL)
	want := State{Messages: 5*blockDocs + 10, Files: 3, MinGram: 2}
	ctx := context.Background()
	if err := load(ctx, newES(), want, 1); err == nil {
		t.Fatal("写入被拒绝时应报错")
	}
	var s State
	_ = json.Unmarshal(f.state, &s)
	if s.MessagesDone != 2*blockDocs || s.Finished {
		t.Fatalf("中断时的进度 = %+v", s)
	}
	f.reject = 0
	before := f.writes
	if err := load(ctx, newES(), want, 3); err != nil {
		t.Fatal(err)
	}
	if m, n := f.count(); m != int(want.Messages) || n != 3 {
		t.Errorf("写了消息 %d 条、文件 %d 份", m, n)
	}
	if n := f.writes - before; n != 5 { // 剩下 3 段整的、1 段零头，加文件
		t.Errorf("续造写了 %d 批，应为 5 批", n)
	}
	_ = json.Unmarshal(f.state, &s)
	if !s.Finished {
		t.Error("没有记下已造完")
	}
	want.Messages++
	if err := load(ctx, newES(), want, 1); err == nil {
		t.Error("规模不同时应拒绝接着造")
	}
}
