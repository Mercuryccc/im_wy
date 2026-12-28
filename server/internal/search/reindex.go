package search

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 全量重建（技术设计「索引与一致性」）：从 MySQL 和已抽取的正文建一套新索引，建好、预热后切换别名，再删旧的。
// 期间查询仍用旧索引，新写入同时进新旧两边（Index.write），所以搜索不中断，切换后也不缺。改了映射或分词也走这里。

const (
	reindexWorkers = 4    // 同时写几批
	reindexPage    = 1000 // 一批消息的条数；文件是 filePage
)

// tooMany 报告 n 是不是超过 total 的 1%：重建时失败这么多不切换，对账时差这么多不修、只提示重建。
func tooMany(n, total int64) bool { return n*100 > total }

// reindex 是定时任务 search_reindex：不定时，由 imctl search reindex 触发。中途被杀后重新投递，从头再来。
func (s *Indexer) reindex(ctx context.Context, r *task.JobRun) (task.Result, error) {
	p := &progress{set: func(pct int) { _ = r.SetProgress(ctx, pct) }}
	total, err := s.q.CountMessages(ctx)
	if err != nil {
		return task.Result{}, err
	}
	p.total = total
	quiet := &progress{set: func(int) {}}
	var names []string
	var indexed, failed int64
	for _, f := range families {
		step := quiet
		if f == messages {
			step = p
		}
		b, n, bad, err := s.rebuild(ctx, f, step)
		if errors.Is(err, task.ErrStopped) {
			return task.Result{}, err
		}
		if err != nil {
			s.Auditor.Record(ctx, auth.AuditEntry{Action: "search.reindex.run", Role: protocol.AuditActorOps, Summary: "重建失败",
				Detail: map[string]any{"run_id": r.ID, "result": protocol.MonitorRunFailed}})
			return task.Result{}, fmt.Errorf("重建 %s：%w", f.name, err)
		}
		names = append(names, b.pattern())
		indexed, failed = indexed+n, failed+bad
	}
	res := task.Result{Summary: fmt.Sprintf("重建了 %d 份文档", indexed), Partial: failed > 0,
		Stats: map[string]any{"new_index": strings.Join(names, ","), "docs_indexed": indexed}}
	if failed > 0 {
		res.Summary += fmt.Sprintf("，另有 %d 份没写进去，原因见 im-worker 的日志", failed)
	}
	s.Auditor.Record(ctx, auth.AuditEntry{Action: "search.reindex.run", Role: protocol.AuditActorOps, Summary: res.Summary,
		Detail: map[string]any{"run_id": r.ID, "new_index": res.Stats["new_index"], "docs_indexed": indexed, "failed": failed, "result": protocol.MonitorRunSucceeded}})
	return res, nil
}

// rebuildKB 是定时任务 ai_kb_rebuild：不定时，由后台发起，只重建知识库。
func (s *Indexer) rebuildKB(ctx context.Context, r *task.JobRun) (task.Result, error) {
	total, err := s.q.KBFileCount(ctx)
	if err != nil {
		return task.Result{}, err
	}
	b, indexed, failed, err := s.rebuild(ctx, kb, &progress{total: total, set: func(pct int) { _ = r.SetProgress(ctx, pct) }})
	if err != nil {
		return task.Result{}, err
	}
	res := task.Result{Summary: fmt.Sprintf("重建了 %d 个文件", indexed), Partial: failed > 0, Stats: map[string]any{"new_index": b.pattern(), "docs_indexed": indexed}}
	if failed > 0 {
		res.Summary += fmt.Sprintf("，另有 %d 个没写进去，原因见 im-worker 的日志", failed)
	}
	return res, nil
}

// progress 按读过的条数算进度：重建全部索引时只数消息，文件、公告比它少得多；只重建知识库时数文件。
type progress struct {
	set         func(pct int)
	total, done int64
	last        int
}

func (p *progress) add(n int) {
	p.done += int64(n)
	if pct := int(min(99, p.done*100/max(p.total, 1))); pct > p.last {
		p.last = pct
		p.set(pct)
	}
}

// rebuild 重建一类索引，返回写进去的和失败的文档数。出错时丢掉建了一半的新索引，旧的不受影响；im-worker 要停时先留着，下次从头建时再删。
func (s *Indexer) rebuild(ctx context.Context, f *family, p *progress) (b *builder, indexed, failed int64, err error) {
	b = &builder{x: s.x, f: f}
	defer func() {
		if err == nil || errors.Is(err, task.ErrStopped) {
			return
		}
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if derr := b.discard(dctx); derr != nil {
			s.log.WarnContext(ctx, "没删掉建了一半的索引，下次重建时再删", "err", derr)
		}
	}()
	if err := retry(ctx, func() error { return b.start(ctx) }); err != nil {
		return b, 0, 0, err
	}
	var jobs []*db.SaveIndexJobParams // 知识库各文件的状态，换上新索引以后再记
	next := s.allMessages(p)
	switch f {
	case files:
		next = chain(s.allFiles(), s.allEntries())
	case notices:
		next = s.allNotices()
	case people:
		next = s.allPeople()
	case kb:
		next = s.allKB(p, &jobs)
	}
	indexed, failed, err = s.fill(ctx, b, next)
	if err != nil {
		return b, indexed, failed, err
	}
	if tooMany(failed, indexed+failed) {
		return b, indexed, failed, fmt.Errorf("%d 份文档里有 %d 份没写进去，超过 1%%，没有切换", indexed+failed, failed)
	}
	if err := retry(ctx, func() error { return b.open(ctx) }); err != nil {
		return b, indexed, failed, err
	}
	b.warm(ctx)
	if err := retry(ctx, func() error { return b.swap(ctx) }); err != nil {
		return b, indexed, failed, err
	}
	for _, j := range jobs {
		if err := s.q.SaveIndexJob(ctx, *j); err != nil {
			return b, indexed, failed, err
		}
	}
	if f == kb {
		if err := s.dropGoneJobs(ctx); err != nil {
			return b, indexed, failed, err
		}
	}
	select { // 等正在用旧索引的查询做完
	case <-time.After(s.x.grace):
	case <-ctx.Done():
	}
	if err := s.x.drop(ctx, b.old); err != nil { // 已经切换好了，不算重建失败
		s.log.WarnContext(ctx, "没删掉换下来的旧索引，下次重建时再删", "err", err)
	}
	return b, indexed, failed, nil
}

// dropGoneJobs 删掉已经不在文件库里的文件的状态：重建途中删除、进回收站的，状态是按之前读到的样子记的。
func (s *Indexer) dropGoneJobs(ctx context.Context) error {
	ids, err := s.q.GoneIndexJobs(ctx)
	if err != nil {
		return err
	}
	for part := range slices.Chunk(ids, reindexPage) {
		if err := s.q.DeleteIndexJobs(ctx, part); err != nil {
			return err
		}
	}
	return nil
}

// fill 把 next 一批批给出的文档写进新索引，直到它给出空的。
func (s *Indexer) fill(ctx context.Context, b *builder, next func(context.Context) ([]document, bool, error)) (indexed, failed int64, err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	batches := make(chan []document)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for range reindexWorkers {
		wg.Go(func() {
			for docs := range batches {
				var errs []error
				err := retry(ctx, func() (err error) {
					if errs, err = s.x.bulk(ctx, docs, b.target); err == nil {
						err = unavailableOnly(errs)
					}
					return err
				})
				if err != nil {
					cancel(err)
					continue // 把剩下的取完，免得读的一方卡住
				}
				mu.Lock()
				for i, err := range errs {
					if err != nil {
						failed++
						s.log.WarnContext(ctx, "重建时没写进去", "index", b.f.name, "id", docs[i].id, "err", err)
						continue
					}
					indexed++
				}
				mu.Unlock()
			}
		})
	}
	for {
		docs, more, err := next(ctx)
		if err != nil {
			cancel(err)
		}
		if err != nil || !more {
			break
		}
		if len(docs) == 0 {
			continue
		}
		select {
		case batches <- docs:
			continue
		case <-ctx.Done():
		}
		break
	}
	close(batches)
	wg.Wait()
	return indexed, failed, context.Cause(ctx)
}

// unavailableOnly 在 errs 里有“太忙、不可用”时返回它，整批重试；别的失败逐份记。
func unavailableOnly(errs []error) error {
	for _, err := range errs {
		if errors.Is(err, es.ErrUnavailable) {
			return err
		}
	}
	return nil
}

func (s *Indexer) allMessages(p *progress) func(context.Context) ([]document, bool, error) {
	var conv, seq int64
	return func(ctx context.Context) ([]document, bool, error) {
		rows, err := s.q.MessagesToReindex(ctx, db.MessagesToReindexParams{AfterConv: conv, AfterSeq: seq, Limit: reindexPage})
		if err != nil || len(rows) == 0 {
			return nil, false, err
		}
		conv, seq = rows[len(rows)-1].ConvID, rows[len(rows)-1].Seq
		p.add(len(rows))
		var docs []document
		for _, r := range rows {
			if indexable(r.Kind, r.ContentText) {
				docs = append(docs, messageDocument(db.MessagesToIndexRow(r)))
			}
		}
		return docs, true, nil
	}
}

// chain 先读完 a，再读 b。
func chain(a, b func(context.Context) ([]document, bool, error)) func(context.Context) ([]document, bool, error) {
	return func(ctx context.Context) ([]document, bool, error) {
		if a != nil {
			docs, more, err := a(ctx)
			if more || err != nil {
				return docs, more, err
			}
			a = nil
		}
		return b(ctx)
	}
}

func (s *Indexer) allFiles() func(context.Context) ([]document, bool, error) {
	var after int64
	return func(ctx context.Context) ([]document, bool, error) {
		rows, err := s.q.FilesToReindex(ctx, db.FilesToReindexParams{AfterID: after, Limit: filePage})
		if err != nil || len(rows) == 0 {
			return nil, false, err
		}
		after = rows[len(rows)-1].ID
		texts := &textCache{texts: s.texts} // 每批一个，各批在不同的协程里读
		docs := make([]document, len(rows))
		for i, r := range rows {
			docs[i] = fileDocument(db.FilesToIndexByBlobRow(r), texts)
		}
		return docs, true, nil
	}
}
