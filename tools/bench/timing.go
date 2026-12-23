package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// 量一次搜索在服务端各处用了多久：k6 看到的用时里有它自己抢不到 CPU 的部分，只看它分不清是谁慢。
// 所以在 k6 和 imserver、imserver 和 Elasticsearch 之间各放一个转发，只记搜索请求的用时，其余原样转发（含 WebSocket）。
// 转发也在同一台机器上，整机排队时它量到的一样会变长，要和 server.sh 记的 CPU 占用一起看。

type timings struct {
	mu           sync.Mutex
	api, es, own []time.Duration // imserver 处理一次；等 Elasticsearch 一次；Elasticsearch 自己报的 took
}

func (t *timings) add(to *[]time.Duration, d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	*to = append(*to, d)
}

// forward 转发到 target；path 以 suffix 结尾的请求把用时记进 to。
func (t *timings) forward(target *url.URL, suffix string, to *[]time.Duration, modify func(*http.Response) error) http.Handler {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.MaxIdleConnsPerHost = 100
	p := &httputil.ReverseProxy{Transport: tr, ModifyResponse: modify, Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host
		if modify != nil {
			r.Out.Header.Del("Accept-Encoding") // 由 Transport 解压，才读得到 took
		}
	}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, suffix) {
			p.ServeHTTP(w, r)
			return
		}
		began := time.Now()
		p.ServeHTTP(w, r)
		t.add(to, time.Since(began))
	})
}

// readTook 记下 Elasticsearch 的 took，响应原样交回去。
func (t *timings) readTook(resp *http.Response) error {
	if !strings.HasSuffix(resp.Request.URL.Path, "/_search") {
		return nil
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	var body struct {
		Took *int64 `json:"took"`
	}
	if json.Unmarshal(data, &body) == nil && body.Took != nil { // 出错的响应里没有
		t.add(&t.own, time.Duration(*body.Took)*time.Millisecond)
	}
	return nil
}

func (t *timings) print(w io.Writer) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fmt.Fprint(w, "| 服务端（含抽查新消息的查询） | 次数 | P50 | P95 | P99 | 最长 |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, r := range []struct {
		name string
		d    []time.Duration
	}{{"imserver 处理一次搜索", t.api}, {"其中等 Elasticsearch", t.es}, {"Elasticsearch 自己报的用时（took）", t.own}} {
		fmt.Fprintf(w, "| %s | %d |", r.name, len(r.d))
		for _, p := range []float64{0.5, 0.95, 0.99, 1} {
			fmt.Fprintf(w, " %d 毫秒 |", quantile(r.d, p).Milliseconds())
		}
		fmt.Fprintln(w)
	}
}

// timing 转发到收到停止信号为止，然后把用时写到 out。
func timing(ctx context.Context, apiListen, apiURL, esListen, esURL, out string) error {
	t := &timings{}
	api, err := url.Parse(apiURL)
	if err != nil {
		return err
	}
	es, err := url.Parse(esURL)
	if err != nil {
		return err
	}
	servers := []*http.Server{
		{Addr: apiListen, Handler: t.forward(api, "/search/messages", &t.api, nil), ReadHeaderTimeout: 10 * time.Second},
		{Addr: esListen, Handler: t.forward(es, "/_search", &t.es, t.readTook), ReadHeaderTimeout: 10 * time.Second},
	}
	failed := make(chan error, len(servers))
	for _, s := range servers {
		go func() { failed <- s.ListenAndServe() }()
	}
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	for _, s := range servers {
		_ = s.Close()
	}
	if err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	t.print(f)
	return f.Close()
}
