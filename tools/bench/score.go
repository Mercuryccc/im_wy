package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CI 每次分到的机器快慢能差一倍，压测端、服务端和数据库又在同一台上抢 CPU：同样的强度，慢的机器上用时能差四五倍。
// 压测前后各用一段固定的计算给机器打分，分数不够的，快慢不作判定。不看压测时的 CPU 占用：服务端自己变慢，占用也会高。

// scoreRow 是打分用的数据，和服务端平常做的差不多：编解码 JSON、排序、查表、分配内存。
type scoreRow struct {
	ID   int      `json:"id"`
	Name string   `json:"name"`
	Tags []string `json:"tags"`
	Text string   `json:"text"`
}

func scoreRows() []scoreRow {
	r := rand.New(rand.NewPCG(1, 2)) // 每次都一样
	word := func() string { return fmt.Sprintf("%x", r.Uint32()) }
	rows := make([]scoreRow, 500)
	for i := range rows {
		text := make([]string, 40)
		for j := range text {
			text[j] = word()
		}
		rows[i] = scoreRow{i, word(), []string{word(), word()}, strings.Join(text, " ")}
	}
	return rows
}

// scoreWork 做一份，返回数出来的不同的词数，免得被编译器优化掉。
func scoreWork(rows []scoreRow) (int, error) {
	b, err := json.Marshal(rows)
	if err != nil {
		return 0, err
	}
	var back []scoreRow
	if err := json.Unmarshal(b, &back); err != nil {
		return 0, err
	}
	slices.SortFunc(back, func(a, b scoreRow) int { return strings.Compare(a.Text, b.Text) })
	seen := map[string]int{}
	for _, r := range back {
		for w := range strings.FieldsSeq(r.Text) {
			seen[w]++
		}
	}
	return len(seen), nil
}

// score 用上所有的核算 d 这么久，返回平均每秒做完几份。
func score(d time.Duration) (float64, error) {
	rows := scoreRows()
	var done atomic.Int64
	var failed atomic.Value
	var wg sync.WaitGroup
	begin := time.Now()
	for range runtime.NumCPU() {
		wg.Go(func() {
			for time.Since(begin) < d {
				if _, err := scoreWork(rows); err != nil {
					failed.Store(err)
					return
				}
				done.Add(1)
			}
		})
	}
	wg.Wait()
	if err, ok := failed.Load().(error); ok {
		return 0, err
	}
	return float64(done.Load()) / time.Since(begin).Seconds(), nil
}
