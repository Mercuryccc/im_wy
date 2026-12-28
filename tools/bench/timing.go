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
	loads        []cpuTime       // 每秒一次
}

const slot = 5 * time.Second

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
	t.printSlots(w)
}

// printSlots 按查询开始的时刻分段：慢的是集中在开头（没热起来）、和机器的忙闲一起变，还是一直都有。
func (t *timings) printSlots(w io.Writer) {
	if len(t.esAt) == 0 {
		return
	}
	first := slices.MinFunc(t.esAt, time.Time.Compare)
	slots := map[int][]time.Duration{}
	last := 0
	for i, at := range t.esAt {
		n := int(at.Sub(first) / slot)
		slots[n], last = append(slots[n], t.es[i]), max(last, n)
	}
	fmt.Fprint(w, "\n| 从第一次搜索算起 | 查了几次 | 等 Elasticsearch 的 P50 | P95 | 最长 | 整机 CPU | 被别的虚拟机抢走 |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for n := range last + 1 {
		d, from := slots[n], first.Add(time.Duration(n)*slot)
		busy, stolen := t.cpu(from, from.Add(slot))
		fmt.Fprintf(w, "| 第 %d 秒起 | %d | %d 毫秒 | %d 毫秒 | %d 毫秒 | %s | %s |\n", n*int(slot.Seconds()), len(d),
			quantile(d, 0.5).Milliseconds(), quantile(d, 0.95).Milliseconds(), quantile(d, 1).Milliseconds(), busy, stolen)
	}
}

// cpuTime 是某一刻 /proc/stat 里累计的 CPU 时间。
type cpuTime struct {
	at                  time.Time
	busy, stolen, total int64
}

func parseLoad(stat string, at time.Time) (cpuTime, bool) {
	var v [8]int64 // user nice system idle iowait irq softirq steal
	if n, _ := fmt.Sscanf(stat, "cpu %d %d %d %d %d %d %d %d", &v[0], &v[1], &v[2], &v[3], &v[4], &v[5], &v[6], &v[7]); n < len(v) {
		return cpuTime{}, false
	}
	l := cpuTime{at: at, busy: v[0] + v[1] + v[2] + v[5] + v[6], stolen: v[7]}
	l.total = l.busy + l.stolen + v[3] + v[4]
	return l, true
}

// cpu 是一段时间里整机忙和被抢走的比例；不是 Linux，或这段时间没有记到，写“-”。
func (t *timings) cpu(from, to time.Time) (busy, stolen string) {
	at := func(x time.Time) (l cpuTime) {
		for _, s := range t.loads {
			if s.at.After(x) {
				break
			}
			l = s
		}
		return l
	}
	a, b := at(from), at(to)
	if a.total == 0 || b.total <= a.total {
		return "-", "-"
	}
	share := func(d int64) string { return fmt.Sprintf("%d%%", d*100/(b.total-a.total)) }
	return share(b.busy - a.busy), share(b.stolen - a.stolen)
}

// watch 每秒记一次 CPU，直到 ctx 结束。
func (t *timings) watch(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if stat, err := os.ReadFile("/proc/stat"); err == nil {
			if l, ok := parseLoad(string(stat), time.Now()); ok {
				t.mu.Lock()
				t.loads = append(t.loads, l)
				t.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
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
	go t.watch(ctx)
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
