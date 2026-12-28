package main

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTiming(t *testing.T) {
	const reply = `{"took":7,"hits":{}}`
	es := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, _, _ := r.BasicAuth(); user != "elastic" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") { // 和 Elasticsearch 一样会压缩
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			_, _ = io.WriteString(z, reply)
			_ = z.Close()
			return
		}
		_, _ = io.WriteString(w, reply)
	}))
	defer es.Close()
	target, err := url.Parse(es.URL)
	if err != nil {
		t.Fatal(err)
	}
	m := &timings{}
	front := httptest.NewServer(m.forward(target, "/_search", &m.es, m.readTook))
	defer front.Close()

	get := func(path, user string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, front.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(user, "x")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		data, _ := io.ReadAll(resp.Body)
		return string(data)
	}
	if got := get("/im-msg/_search?ignore_unavailable=true", "elastic"); got != reply {
		t.Errorf("转发后的响应 = %q", got)
	}
	get("/im-msg/_search", "nobody") // 出错的也算一次，但没有 took
	get("/_bulk", "elastic")         // 不是搜索，不记
	if len(m.es) != 2 || len(m.own) != 1 || m.own[0] != 7*time.Millisecond {
		t.Errorf("记下 %v，took %v", m.es, m.own)
	}
	var b strings.Builder
	m.print(&b)
	if !strings.Contains(b.String(), "| Elasticsearch 自己报的用时（took） | 1 | 7 毫秒 |") || !strings.Contains(b.String(), "| imserver 处理一次搜索 | 0 | 0 毫秒 |") {
		t.Errorf("汇总 =\n%s", b.String())
	}
}

func TestTimingBySlot(t *testing.T) {
	m := &timings{}
	first := time.Now()
	for _, s := range []struct {
		after, took time.Duration
	}{{12 * time.Second, 30}, {0, 1500}, {4900 * time.Millisecond, 900}, {13 * time.Second, 40}} { // 不按先后记下
		m.add(&m.es, first.Add(s.after), s.took*time.Millisecond)
	}
	for i, stat := range []string{"cpu  100 0 0 900 0 0 0 0 0 0\ncpu0 1 2", "cpu  400 0 50 1000 100 25 25 400 0 0\n", "不是 Linux"} {
		if l, ok := parseLoad(stat, first.Add(time.Duration(i)*slot)); ok {
			m.loads = append(m.loads, l)
		}
	}
	var b strings.Builder
	m.print(&b)
	for _, want := range []string{
		"| 第 0 秒起 | 2 | 1500 毫秒 | 1500 毫秒 | 1500 毫秒 | 40% | 40% |\n", // 这一段一共 1000：忙 400，被抢走 400
		"| 第 5 秒起 | 0 | 0 毫秒 | 0 毫秒 | 0 毫秒 | - | - |\n",
		"| 第 10 秒起 | 2 | 40 毫秒 | 40 毫秒 | 40 毫秒 | - | - |\n",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("没有 %q：\n%s", want, b.String())
		}
	}
}
