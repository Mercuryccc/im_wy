package main

import (
	"bytes"
	"context"
	"fmt"
	"time"
)

// 新消息多久能搜到：查询的同时按 im-worker 的写法写新消息（每满 200 条或每隔 1 秒写一批），
// 从消息产生算起，到用搜索查得到为止。不含 MySQL 提交到 worker 收到任务这一段，那一段在异步任务的测试里量。

const (
	flushEvery = time.Second
	flushDocs  = 200
)

// live 每秒产生 rate 条新消息，直到 stop 关闭；返回抽查的消息从产生到搜得到的时间。
func live(ctx context.Context, e *ES, w *World, rate int, stop <-chan struct{}) ([]time.Duration, error) {
	if err := e.do(ctx, "PUT", "/"+liveIndex, obj{"settings": obj{"index": obj{"refresh_interval": "1s"}}}, nil); err != nil {
		return nil, err
	}
	defer func() { _ = e.do(context.WithoutCancel(ctx), "DELETE", "/"+liveIndex, nil, nil) }()
	tick := time.NewTicker(time.Second / time.Duration(rate))
	defer tick.Stop()
	flush := time.NewTicker(flushEvery)
	defer flush.Stop()

	type probe struct {
		id string
		at time.Time
	}
	probes := make(chan probe, 1000)
	type result struct {
		delays []time.Duration
		err    error
	}
	done := make(chan result, 1)
	go func() { // 逐条等到搜得到；各批的抽查对象都是批里最早的一条，它等得最久
		var res result
		for p := range probes {
			for res.err == nil {
				r, _, err := e.search(ctx, messagesAlias, obj{"size": 0, "query": obj{"term": obj{"id": p.id}}})
				if err != nil {
					res.err = err
				} else if r.Hits.Total.Value > 0 {
					res.delays = append(res.delays, time.Since(p.at))
					break
				} else if time.Since(p.at) > 30*time.Second {
					res.err = fmt.Errorf("新消息 30 秒后还搜不到")
				} else {
					time.Sleep(50 * time.Millisecond)
				}
			}
		}
		done <- res
	}()

	var buf bytes.Buffer
	var first probe
	n := 0
	write := func() error {
		if n == 0 {
			return nil
		}
		err := e.bulk(ctx, buf.Bytes())
		buf.Reset()
		n = 0
		if err == nil {
			select {
			case probes <- first:
			default: // 抽查跟不上时少抽几条
			}
		}
		return err
	}
	var err error
	seq := w.Total
	for running := true; running && err == nil; {
		select {
		case <-stop:
			err = write()
			running = false
		case <-ctx.Done():
			err = context.Cause(ctx)
		case <-flush.C:
			err = write()
		case <-tick.C:
			d := w.Message(seq % w.Total)
			d.Seq, d.CreatedAt = seq+1, time.Now().UnixMilli()
			d.ID = fmt.Sprintf("live-%d", seq)
			seq++
			if n == 0 {
				first = probe{d.ID, time.Now()}
			}
			appendDoc(&buf, liveIndex, d)
			if n++; n >= flushDocs {
				err = write()
			}
		}
	}
	close(probes)
	res := <-done
	if err == nil {
		err = res.err
	}
	return res.delays, err
}

// search 边写新消息边查询，打印各种查询的用时和新消息可搜到的延迟。没达标时全部打印完再返回错误。
func search(ctx context.Context, e *ES, n, workers, rate int) error {
	s, found, err := e.loadState(ctx)
	if err != nil {
		return err
	}
	if !found || !s.Finished {
		return fmt.Errorf("数据还没造好，先运行 load")
	}
	w := NewWorld(s.Messages)
	fmt.Printf("%d 个并发，各种查询轮流；同时每秒写入 %d 条新消息。第一轮（刚造完，未预热）：\n\n", workers, rate)
	stop := make(chan struct{})
	type liveResult struct {
		delays []time.Duration
		err    error
	}
	fresh := make(chan liveResult, 1)
	go func() {
		d, err := live(ctx, e, w, rate, stop)
		fresh <- liveResult{d, err}
	}()
	ok := true
	for round := range 2 {
		if round == 1 {
			fmt.Print("\n第二轮（换一批人和词）：\n\n")
		}
		samples, err := queries(ctx, e, w, round*n, n, workers)
		if err != nil {
			close(stop)
			<-fresh
			return err
		}
		ok = printSamples(samples) && ok
	}
	close(stop)
	f := <-fresh
	if f.err != nil {
		return f.err
	}
	freshOK := len(f.delays) > 0 && quantile(f.delays, 1) < 5*time.Second
	fmt.Printf("\n新消息从产生到能搜到（抽查 %d 条）：P50 %.1f 秒，P95 %.1f 秒，最长 %.1f 秒（5 秒内：%s）\n\n", len(f.delays),
		quantile(f.delays, .5).Seconds(), quantile(f.delays, .95).Seconds(), quantile(f.delays, 1).Seconds(), verdict(freshOK))
	if err := recall(ctx, e, w, 300); err != nil {
		return err
	}
	if !ok || !freshOK {
		return fmt.Errorf("实测没有达标")
	}
	return nil
}
