package search

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"im/server/internal/org"
)

func TestDict(t *testing.T) {
	src := testOrg()
	src.d.Users = append(src.d.Users, org.User{ID: 14, DisplayName: "张晓春"}, org.User{ID: 15, DisplayName: "John Smith"}, org.User{ID: 16, DisplayName: "丁"})
	d := Dict{Org: src}
	get := func(method, path, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		w := httptest.NewRecorder()
		d.ServeHTTP(w, r)
		return w
	}
	w := get(http.MethodGet, DictPath, "")
	const want = "信息技术部\n张晓春\n总部\n李娜\n欧阳春晓\n财务部\n运维组\n"
	if w.Code != 200 || w.Body.String() != want || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("词典 = %d %q %v", w.Code, w.Body, w.Header())
	}
	etag := w.Header().Get("ETag")
	if h := get(http.MethodHead, DictPath, ""); h.Code != 200 || h.Body.Len() != 0 || h.Header().Get("ETag") != etag || etag == "" {
		t.Errorf("HEAD = %d %q %v", h.Code, h.Body, h.Header())
	}
	if n := get(http.MethodHead, DictPath, etag); n.Code != http.StatusNotModified {
		t.Errorf("没变时 = %d", n.Code)
	}
	src.d.State.Seq++
	src.d.Users[2].DisplayName = "李小娜"
	if n := get(http.MethodGet, DictPath, etag); n.Code != 200 || n.Header().Get("ETag") == etag {
		t.Errorf("改名后 = %d %s", n.Code, n.Header().Get("ETag"))
	}
	if n := get(http.MethodGet, "/", ""); n.Code != 404 {
		t.Errorf("别的地址 = %d", n.Code)
	}
	if n := get(http.MethodPost, DictPath, ""); n.Code != 404 {
		t.Errorf("POST = %d", n.Code)
	}
	d.Org = brokenOrg{}
	if n := get(http.MethodGet, DictPath, ""); n.Code != 503 {
		t.Errorf("读不到组织数据 = %d", n.Code)
	}
}

type brokenOrg struct{}

func (brokenOrg) Snapshot(context.Context) (*org.Snapshot, error) {
	return nil, errors.New("读不了")
}

// 验收：词典热更新，不重启 Elasticsearch。IK 每分钟看一次，所以要等一两分钟。
// 环境变量 IM_TEST_IK_DICT_ADDR 是监听地址，Elasticsearch 镜像里的 IK_DICT_URL 要指到这里。
func TestDictHotReload(t *testing.T) {
	addr := os.Getenv("IM_TEST_IK_DICT_ADDR")
	if addr == "" {
		t.Skip("没有设置 IM_TEST_IK_DICT_ADDR，跳过词典热更新测试")
	}
	t.Parallel()
	x := newIndex(t)
	src := testOrg()
	src.d.Users[0].DisplayName = "尉迟溪禾" // 自带词典里没有的名字
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: Dict{Org: src}, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	tokens := func(text string) (out []string) {
		t.Helper()
		var res struct{ Tokens []struct{ Token string } }
		if err := x.es.Do(context.Background(), http.MethodPost, "/_analyze", obj{"analyzer": "ik_smart", "text": text}, &res); err != nil {
			t.Fatal(err)
		}
		for _, k := range res.Tokens {
			out = append(out, k.Token)
		}
		return out
	}
	waitWord := func(word string) {
		t.Helper()
		start := time.Now()
		for ; ; time.Sleep(2 * time.Second) {
			got := tokens(word)
			if len(got) == 1 && got[0] == word {
				t.Logf("%s 用了 %s 生效", word, time.Since(start).Round(time.Second))
				return
			}
			if time.Since(start) > 3*time.Minute {
				t.Fatalf("3 分钟后 %s 仍被切成 %v", word, got)
			}
		}
	}
	waitWord("尉迟溪禾")
	src.mu.Lock()
	src.d.State.Seq++
	src.d.Users[0].DisplayName = "尉迟溪苗"
	src.mu.Unlock()
	waitWord("尉迟溪苗")
}
