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
	"slices"
	"strconv"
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
	esAt         []time.Time     // es 里每一次是什么时候开始的
}

const slot = 5 * time.Second // 每 5 秒看一次等 Elasticsearch 的用时

func (t *timings) add(to *[]time.Duration, began time.Time, d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	*to = append(*to, d)
	if to == &t.es {
		t.esAt = append(t.esAt, began)
	}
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
		t.add(to, began, time.Since(began))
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
		t.add(&t.own, time.Time{}, time.Duration(*body.Took)*time.Millisecond)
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
	if slow := t.bySlot(); len(slow) > 0 {
		fmt.Fprintf(w, "\n等 Elasticsearch 的 P95，从第一次搜索算起每 %.0f 秒一个（刚重建完有没有特别慢）：%s 毫秒\n", slot.Seconds(), strings.Join(slow, "、"))
	}
}

// bySlot 是每一段时间里等 Elasticsearch 的 P95，按查询开始的时刻分段；没有查询的一段是“-”。
func (t *timings) bySlot() []string {
	if len(t.esAt) == 0 {
		return nil
	}
	first := slices.MinFunc(t.esAt, time.Time.Compare)
	var slots [][]time.Duration
	for i, at := range t.esAt {
		n := int(at.Sub(first) / slot)
		for len(slots) <= n {
			slots = append(slots, nil)
		}
		slots[n] = append(slots[n], t.es[i])
	}
	out := make([]string, len(slots))
	for i, d := range slots {
		out[i] = "-"
		if len(d) > 0 {
			out[i] = strconv.FormatInt(quantile(d, 0.95).Milliseconds(), 10)
		}
	}
	return out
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
