package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// 查询的种类。每种都从真实写进去的内容里取词，保证有命中的可能。
var kinds = []string{"高频词", "单字", "人名", "两个词", "长短语", "编号", "罕见词", "会话内", "文件正文"}

var codePattern = regexp.MustCompile(`[A-Z]{2}-\d{4}`)

var singles = []rune("我好会车水电门网图章机修假")

// randomQuery 给出用户 user 的一个查询词。
func randomQuery(r *rand.Rand, w *World, user int, kind string) string {
	switch kind {
	case "高频词":
		return []string{"我们", "今天", "已经", "可以", "大家", "需要", "会议", "项目"}[r.IntN(8)]
	case "单字":
		return string(singles[r.IntN(len(singles))])
	case "人名":
		return w.Names[1+r.IntN(numUsers)]
	case "两个词":
		return pick(r, commonWords[1:3]) + " " + pickCommon(r, workWords)
	case "长短语":
		// 取一条真实消息里连续的 8 个字
		t := []rune(w.Message(r.Int64N(w.Total)).Text)
		i := r.IntN(max(1, len(t)-8))
		return strings.TrimSpace(string(t[i:min(len(t), i+8)]))
	case "编号":
		// 从这个人自己看得到的消息里找一个：编号几乎不重复，随便取一个他多半没有权限看，量到的只是搜不到时的用时。
		// 造的数据很少时可能找不到，试够次数就用任意一个。
		code := ""
		for range 20_000 {
			d := w.Message(r.Int64N(w.Total))
			c := codePattern.FindString(d.Text)
			if c == "" {
				continue
			}
			if code = c; !d.Recalled && w.visible(user, d.ConvID, d.Seq) {
				break
			}
		}
		return code
	case "罕见词":
		return randomRare(r)
	default:
		return pickCommon(r, workWords)
	}
}

// permission 是权限过滤（技术设计「性能与限制」）：建会话时就在的会话用 terms，中途加入的另加“序号大于入群时的序号”。
// only 不为 0 时只搜这一个会话。
func (w *World) permission(user, only int) obj {
	full := []int{}
	var should []obj
	for _, m := range w.convsOf[user] {
		switch {
		case only != 0 && m.conv != only:
		case m.joined == 0:
			full = append(full, m.conv)
		default:
			should = append(should, obj{"bool": obj{"filter": []obj{
				{"term": obj{"conv_id": m.conv}}, {"range": obj{"seq": obj{"gt": m.joined}}}}}})
		}
	}
	should = append(should, obj{"terms": obj{"conv_id": full}})
	return obj{"bool": obj{"should": should, "minimum_should_match": 1}}
}

// searchBody 是技术设计「消息检索」的示意查询。extra 是附加的过滤条件，after 是上一页最后一条的排序值。
func searchBody(q string, filter []obj, after []any) obj {
	body := obj{
		"size": 50, "timeout": "2s", "_source": []string{"id", "conv_id", "seq"},
		"query": obj{"bool": obj{
			"must":   obj{"multi_match": obj{"query": q, "operator": "and", "fields": []string{"text", "text.ngram^0.5"}}},
			"filter": append([]obj{{"term": obj{"recalled": false}}}, filter...),
		}},
		"sort":      []obj{{"created_at": "desc"}, {"id": "desc"}},
		"highlight": obj{"fields": obj{"text": obj{"fragment_size": 100, "number_of_fragments": 1}}},
	}
	if after != nil {
		body["search_after"] = after
	}
	return body
}

type searchResult struct {
	TimedOut bool `json:"timed_out"`
	Hits     struct {
		Total struct{ Value int }
		Hits  []struct {
			Source struct {
				ID     string
				ConvID int `json:"conv_id"`
				Seq    int64
			} `json:"_source"`
			Sort []any
		}
	}
}

func (e *ES) search(ctx context.Context, index string, body obj) (searchResult, time.Duration, error) {
	var res searchResult
	start := time.Now()
	// request_cache=false：同样的请求也真正执行；生产里每人的过滤条件不同，本来就很难命中缓存
	err := e.do(ctx, "POST", "/"+index+"/_search?request_cache=false", body, &res)
	return res, time.Since(start), err
}

// visible 检查一条结果是不是这个人看得到的。
func (w *World) visible(user, conv int, seq int64) bool {
	return slices.ContainsFunc(w.convsOf[user], func(m membership) bool { return m.conv == conv && seq > m.joined })
}

type sample struct {
	kind    string
	took    time.Duration
	hits    int
	timeout bool
}

// queries 用 workers 个协程发 n 次搜索（编号从 first 起），每次随机换人、换词；两成接着翻第二页。返回每次的用时。
func queries(ctx context.Context, e *ES, w *World, first, n, workers int) ([]sample, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var mu sync.Mutex
	var out []sample
	var wg sync.WaitGroup
	jobs := make(chan int)
	for range workers {
		wg.Go(func() {
			for i := range jobs {
				s, err := oneQuery(ctx, e, w, i)
				if err != nil {
					cancel(err)
					return
				}
				mu.Lock()
				out = append(out, s...)
				mu.Unlock()
			}
		})
	}
	for i := first; i < first+n; i++ {
		select {
		case jobs <- i:
			continue
		case <-ctx.Done():
		}
		break
	}
	close(jobs)
	wg.Wait()
	return out, context.Cause(ctx)
}

func oneQuery(ctx context.Context, e *ES, w *World, i int) ([]sample, error) {
	r := rng(saltQuery, uint64(i))
	kind := kinds[i%len(kinds)]
	user := 1 + r.IntN(numUsers)
	only, index := 0, messagesAlias
	switch kind {
	case "会话内":
		only = w.convsOf[user][r.IntN(len(w.convsOf[user]))].conv
	case "文件正文":
		index = filesIndex
	}
	q := randomQuery(r, w, user, kind)
	filter := []obj{w.permission(user, only)}
	var out []sample
	var after []any
	for page := range 2 {
		res, took, err := e.search(ctx, index, searchBody(q, filter, after))
		if err != nil {
			return nil, err
		}
		for _, h := range res.Hits.Hits {
			if !w.visible(user, h.Source.ConvID, h.Source.Seq) || (only != 0 && h.Source.ConvID != only) {
				return nil, fmt.Errorf("用户 %d 搜到了看不到的消息：会话 %d 序号 %d", user, h.Source.ConvID, h.Source.Seq)
			}
		}
		out = append(out, sample{kind, took, res.Hits.Total.Value, res.TimedOut})
		if page == 1 || len(res.Hits.Hits) < 50 || r.IntN(5) > 0 {
			break
		}
		after = res.Hits.Hits[49].Sort
	}
	return out, nil
}

func quantile(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := slices.Clone(d)
	slices.Sort(s)
	return s[min(len(s)-1, int(p*float64(len(s))))]
}

func verdict(ok bool) string {
	if ok {
		return "达标"
	}
	return "**不达标**"
}

// printSamples 按种类打印用时，最后一行是全部；返回每一种的 P95 是否都在 1 秒内。
func printSamples(samples []sample) bool {
	ok := true
	fmt.Println("| 查询 | 次数 | 命中（中位数） | P50 | P95 | P99 | 最长 | 2 秒超时 |\n| --- | --- | --- | --- | --- | --- | --- | --- |")
	for _, kind := range append(slices.Clone(kinds), "全部") {
		var took []time.Duration
		var hits []int
		timeouts := 0
		for _, s := range samples {
			if kind != "全部" && s.kind != kind {
				continue
			}
			took = append(took, s.took)
			hits = append(hits, s.hits)
			if s.timeout {
				timeouts++
			}
		}
		if len(took) == 0 {
			continue
		}
		sort.Ints(hits)
		ok = ok && quantile(took, .95) < time.Second
		ms := func(p float64) string { return fmt.Sprintf("%d 毫秒", quantile(took, p).Milliseconds()) }
		fmt.Printf("| %s | %d | %d | %s | %s | %s | %s | %d |\n", kind, len(took), hits[len(hits)/2], ms(.5), ms(.95), ms(.99), ms(1), timeouts)
	}
	fmt.Printf("\n每一种查询 P95 < 1 秒：%s\n", verdict(ok))
	return ok
}

// recall 检查“消息里确实有的字，搜得到吗”：从写进去的消息里截一段作查询词，限定只在这条消息里搜。
func recall(ctx context.Context, e *ES, w *World, n int) error {
	fmt.Println("| 从原文里截取 | 条数 | 搜到 | 没搜到的例子 |\n| --- | --- | --- | --- |")
	for _, size := range []int{1, 2, 3, 4, 8} {
		r := rng(saltQuery, uint64(1000+size))
		found, tried := 0, 0
		var missed []string
		for tried < n {
			d := w.Message(r.Int64N(w.Total))
			t := []rune(d.Text)
			if len(t) < size || d.Recalled { // 已撤回的本来就搜不到
				continue
			}
			i := r.IntN(len(t) - size + 1)
			q := string(t[i : i+size])
			if strings.ContainsAny(q, "，。！？ -") || utf8.RuneCountInString(q) != size {
				continue
			}
			tried++
			body := searchBody(q, []obj{{"term": obj{"id": d.ID}}}, nil)
			res, _, err := e.search(ctx, messageIndex(d), body)
			if err != nil {
				return err
			}
			if res.Hits.Total.Value > 0 {
				found++
			} else if len(missed) < 5 {
				missed = append(missed, q)
			}
		}
		fmt.Printf("| %d 个字 | %d | %.1f%% | %s |\n", size, tried, float64(found)*100/float64(tried), strings.Join(missed, "、"))
	}
	return nil
}
