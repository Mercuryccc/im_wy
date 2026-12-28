package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// 新消息多久能搜到：查询的同时按 im-worker 的写法写新消息（每满 200 条或每隔 1 秒写一批），
// 从消息产生算起，到用搜索查得到为止。不含 MySQL 提交到 worker 收到任务这一段，那一段在异步任务的测试里量。

const (
	flushEvery = time.Second
	flushDocs  = 200
)

// probe 是抽查的一条新消息。
type probe struct {
	id string
	at time.Time
}

// follow 逐条等到在 index 里搜得到，返回各条从产生算起用了多久。一条查到了才查下一条：查询慢的时候，后面的也跟着晚。
func follow(ctx context.Context, e *ES, index string, probes <-chan probe) ([]time.Duration, error) {
	var delays []time.Duration
	for p := range probes {
		for {
			r, _, err := e.search(ctx, index, obj{"size": 0, "query": obj{"term": obj{"id": p.id}}})
			if err != nil {
				return delays, err
			}
			if r.Hits.Total.Value > 0 {
				delays = append(delays, time.Since(p.at))
				break
			}
			if time.Since(p.at) > 30*time.Second {
				return delays, fmt.Errorf("新消息 30 秒后在 %s 里还搜不到", index)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	return delays, nil
}

// fresh 是抽查的消息从产生到搜得到的时间：all 和真实的搜索一样查全部索引，own 只查新消息自己的索引。
// own 不受别的索引大小影响，是写入和刷新要的时间；两个差得多，说明慢在查询。
type fresh struct{ all, own []time.Duration }

// live 每秒产生 rate 条新消息，直到 stop 关闭。
func live(ctx context.Context, e *ES, w *World, rate int, stop <-chan struct{}) (fresh, error) {
	var out fresh
	if err := e.do(ctx, "PUT", "/"+liveIndex, obj{"settings": obj{"index": obj{"refresh_interval": "1s"}}}, nil); err != nil {
		return out, err
	}
	defer func() { _ = e.do(context.WithoutCancel(ctx), "DELETE", "/"+liveIndex, nil, nil) }()
	tick := time.NewTicker(time.Second / time.Duration(rate))
	defer tick.Stop()
	flush := time.NewTicker(flushEvery)
	defer flush.Stop()

	all, own := make(chan probe, 1000), make(chan probe, 1000)
	var allErr, ownErr error
	var wg sync.WaitGroup
	wg.Go(func() { out.all, allErr = follow(ctx, e, messagesAlias, all) })
	wg.Go(func() { out.own, ownErr = follow(ctx, e, liveIndex, own) })

	var buf bytes.Buffer
	var first probe // 各批的抽查对象都是批里最早的一条，它等得最久
	n := 0
	write := func() error {
		if n == 0 {
			return nil
		}
		err := e.bulk(ctx, buf.Bytes())
		buf.Reset()
		n = 0
		if err == nil {
			for _, probes := range []chan<- probe{all, own} {
				select {
				case probes <- first:
				default: // 抽查跟不上时少抽几条
				}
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
	close(all)
	close(own)
	wg.Wait()
	return out, errors.Join(err, allErr, ownErr)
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
	var f fresh
	var liveErr error
	var wg sync.WaitGroup
	wg.Go(func() { f, liveErr = live(ctx, e, w, rate, stop) })
	proc := os.DirFS("/proc")
	ok := true
	for round := range 2 {
		if round == 1 {
			fmt.Print("\n第二轮（换一批人和词）：\n\n")
		}
		before, usageErr := readUsage(ctx, e, proc)
		samples, err := queries(ctx, e, w, round*n, n, workers)
		if err != nil {
			close(stop)
			wg.Wait()
			return err
		}
		after, err := readUsage(ctx, e, proc)
		ok = printSamples(samples) && ok
		if err = errors.Join(usageErr, err); err != nil { // 不因为它中断压测
			fmt.Println("\n- 这一轮的磁盘和合并用时没有取到：", err)
		} else {
			fmt.Print("\n", after.since(before))
		}
	}
	close(stop)
	wg.Wait()
	if liveErr != nil {
		return liveErr
	}
	fmt.Print("\n| 新消息从产生到能搜到 | 抽查 | P50 | P95 | 最长 |\n| --- | --- | --- | --- | --- |\n")
	for _, x := range []struct {
		label  string
		delays []time.Duration
	}{{"查全部索引，和真实的搜索一样", f.all}, {"只查新消息自己的索引", f.own}} {
		fmt.Printf("| %s | %d 条 | %.1f 秒 | %.1f 秒 | %.1f 秒 |\n", x.label, len(x.delays),
			quantile(x.delays, .5).Seconds(), quantile(x.delays, .95).Seconds(), quantile(x.delays, 1).Seconds())
	}
	freshOK := len(f.all) > 0 && quantile(f.all, 1) < 5*time.Second
	fmt.Printf("\n新消息 5 秒内搜到（按查全部索引算；抽查是一条接一条的，查询慢时后面的也跟着晚）：%s\n\n", verdict(freshOK))
	if err := recall(ctx, e, w, 300); err != nil {
		return err
	}
	if !ok || !freshOK {
		return fmt.Errorf("实测没有达标")
	}
	return nil
}
