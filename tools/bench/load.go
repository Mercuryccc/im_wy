package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	bulkBytes = 5 << 20 // 每批约 5 MB
	blockDocs = 10000   // 每段消息的条数：一段全部写完才算进度
	blockFile = 500
)

// State 是造数进度，存在 Elasticsearch 里（和索引同生共死）。
type State struct {
	Messages     int64   `json:"messages"` // 目标条数
	Files        int64   `json:"files"`
	MinGram      int     `json:"min_gram"`
	MessagesDone int64   `json:"messages_done"` // 这个编号之前的都写完了
	FilesDone    int64   `json:"files_done"`
	MessageSecs  float64 `json:"message_secs"` // 累计用时，不含中断的时间
	FileSecs     float64 `json:"file_secs"`
	Finished     bool    `json:"finished"` // 已刷新，可以查询
}

func (e *ES) loadState(ctx context.Context) (State, bool, error) {
	var res struct {
		Source State `json:"_source"`
	}
	err := e.do(ctx, "GET", "/"+stateIndex+"/_doc/state", nil, &res)
	if isStatus(err, http.StatusNotFound) {
		return State{}, false, nil
	}
	return res.Source, err == nil, err
}

func (e *ES) saveState(ctx context.Context, s State) error {
	return e.do(ctx, "PUT", "/"+stateIndex+"/_doc/state", s, nil)
}

// load 造数并建索引；上次没造完的接着造。
func load(ctx context.Context, e *ES, want State, workers int) error {
	s, found, err := e.loadState(ctx)
	if err != nil {
		return err
	}
	if !found {
		if err := e.createIndexes(ctx, want.MinGram); err != nil {
			return err
		}
		s = want
		if err := e.saveState(ctx, s); err != nil {
			return err
		}
	}
	if s.Messages != want.Messages || s.Files != want.Files || s.MinGram != want.MinGram {
		return fmt.Errorf("已有一份规模不同的数据（消息 %d、文件 %d、min_gram %d），要重新造先运行 reset", s.Messages, s.Files, s.MinGram)
	}
	if s.Finished {
		fmt.Println("数据已经造好，不用再造")
		return nil
	}
	if s.MessagesDone+s.FilesDone > 0 {
		fmt.Printf("从断点接着造：消息 %d/%d，文件 %d/%d\n", s.MessagesDone, s.Messages, s.FilesDone, s.Files)
	}
	w := NewWorld(s.Messages)
	if err := fill(ctx, e, &s, &s.MessagesDone, &s.MessageSecs, s.Messages, blockDocs, workers, "消息",
		func(i int64) (string, Doc) { d := w.Message(i); return messageIndex(d), d }); err != nil {
		return err
	}
	if err := fill(ctx, e, &s, &s.FilesDone, &s.FileSecs, s.Files, blockFile, workers, "文件",
		func(i int64) (string, Doc) { return filesIndex, w.File(i, s.Files) }); err != nil {
		return err
	}
	// 打开自动刷新，刷新一次让数据可搜，落盘后再量大小。
	start := time.Now()
	all := "/" + messagesAlias + "," + filesIndex
	if err := e.do(ctx, "PUT", all+"/_settings", obj{"index": obj{"refresh_interval": "1s"}}, nil); err != nil {
		return err
	}
	for _, op := range []string{"/_refresh", "/_flush"} {
		if err := e.do(ctx, "POST", all+op, nil, nil); err != nil {
			return err
		}
	}
	s.MessageSecs += time.Since(start).Seconds()
	s.Finished = true
	return e.saveState(ctx, s)
}

// fill 用 workers 个协程写第 *done 到 total 条，每写完一段存一次进度。
func fill(ctx context.Context, e *ES, s *State, done *int64, secs *float64, total, block int64, workers int, label string,
	gen func(i int64) (string, Doc)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	start, before, first := time.Now(), *secs, *done
	jobs := make(chan int64)
	finished := make(chan int64, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for from := range jobs {
				if err := writeRange(ctx, e, from, min(from+block, total), gen); err != nil {
					cancel(err)
					return
				}
				select {
				case finished <- from:
				case <-ctx.Done():
					return
				}
			}
		})
	}
	go func() {
		defer func() { close(jobs); wg.Wait(); close(finished) }()
		for from := first; from < total; from += block {
			select {
			case jobs <- from:
			case <-ctx.Done():
				return
			}
		}
	}()
	// 各段先后完成的顺序不定，只有前面全部完成的才算进度。
	ready := map[int64]bool{}
	logged := time.Now()
	for from := range finished {
		ready[from] = true
		moved := false
		for ready[*done] {
			delete(ready, *done)
			*done = min(*done+block, total)
			moved = true
		}
		*secs = before + time.Since(start).Seconds()
		if moved {
			if err := e.saveState(ctx, *s); err != nil {
				cancel(err)
			}
		}
		if time.Since(logged) > 15*time.Second {
			logged = time.Now()
			fmt.Printf("%s %d/%d，%.0f 条/秒\n", label, *done, total, float64(*done-first)/time.Since(start).Seconds())
		}
	}
	return context.Cause(ctx)
}

// writeRange 造第 from 到 to 条并分批写入。
func writeRange(ctx context.Context, e *ES, from, to int64, gen func(i int64) (string, Doc)) error {
	var buf bytes.Buffer
	for i := from; i < to; i++ {
		index, d := gen(i)
		appendDoc(&buf, index, d)
		if buf.Len() >= bulkBytes || i == to-1 {
			if err := e.bulk(ctx, buf.Bytes()); err != nil {
				return err
			}
			buf.Reset()
		}
	}
	return nil
}

// report 打印数据量、磁盘占用和建索引用时。
func report(ctx context.Context, e *ES) error {
	s, found, err := e.loadState(ctx)
	if err != nil {
		return err
	}
	if !found || !s.Finished {
		return fmt.Errorf("数据还没造好，先运行 load")
	}
	size := func(index string) (docs, bytes int64, err error) {
		var res struct {
			All struct {
				Primaries struct {
					Docs  struct{ Count int64 }
					Store struct {
						Size int64 `json:"size_in_bytes"`
					}
				}
			} `json:"_all"`
		}
		err = e.do(ctx, "GET", "/"+index+"/_stats/docs,store", nil, &res)
		return res.All.Primaries.Docs.Count, res.All.Primaries.Store.Size, err
	}
	fmt.Printf("| 数据（min_gram=%d） | 条数 | 建索引用时 | 每秒 | 磁盘 | 每百万条 |\n| --- | --- | --- | --- | --- | --- |\n", s.MinGram)
	for _, x := range []struct {
		label, index string
		want         int64
		secs         float64
	}{{"消息", messagesAlias, s.Messages, s.MessageSecs}, {"文件正文", filesIndex, s.Files, s.FileSecs}} {
		docs, bytes, err := size(x.index)
		if err != nil {
			return err
		}
		if docs != x.want {
			return fmt.Errorf("%s应有 %d 条，索引里是 %d 条", x.label, x.want, docs)
		}
		if docs > 0 {
			fmt.Printf("| %s | %d | %.0f 秒 | %.0f | %.2f GB | %.2f GB |\n", x.label, docs, x.secs, float64(docs)/max(x.secs, 0.001),
				float64(bytes)/1e9, float64(bytes)/float64(docs)/1e3)
		}
	}
	return nil
}
