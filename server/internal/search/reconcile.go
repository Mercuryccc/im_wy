package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"im/server/internal/auth"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 每日对账（docs/api/http/monitor.md「全文搜索状态」）：逐个索引比较 MySQL 应有的和索引里的。先按天比数量，
// 数量不同的那几天才逐条比；缺的、旧的补写，多的删除。差得太多（超过 1%）时不动它，只提示重建。

const (
	reconcileAt   = "04:00"
	reconcileLag  = 10 * time.Minute // 只看这么久以前的：更新的可能还在队列里
	repairedBatch = 200
)

// deleteVersion 比文档的任何版本都大，删除多余的文档用。
const deleteVersion = 1000

// reconcile 是定时任务 search_reconcile。
func (s *Indexer) reconcile(ctx context.Context, _ *task.JobRun) (task.Result, error) {
	cutoff := time.Now().Add(-reconcileLag).UTC().Truncate(time.Millisecond)
	if err := s.x.ensureTemplates(ctx); err != nil {
		return task.Result{}, err
	}
	var items []protocol.MonitorReconcileItem
	var missing, extra, repaired, failed int64
	reindex := 0
	for _, f := range []*family{messages, files} { // 人员索引每天整份重写，不用对
		l, err := s.x.layout(ctx, f)
		if err != nil {
			return task.Result{}, err
		}
		periods, err := s.periods(ctx, f, l, cutoff)
		if err != nil {
			return task.Result{}, err
		}
		for _, p := range periods {
			it, fixed, bad, err := s.reconcileIndex(ctx, f, l.live[p], p, cutoff)
			if err != nil {
				return task.Result{}, fmt.Errorf("对账 %s：%w", it.Index, err)
			}
			items = append(items, it)
			missing, extra, repaired, failed = missing+it.Missing, extra+it.Extra, repaired+fixed, failed+bad
			if it.Action == protocol.MonitorReconcileReindex {
				reindex++
			}
		}
	}
	res := task.Result{Partial: failed > 0, Stats: map[string]any{"indices_checked": len(items), "missing": missing, "extra": extra,
		"repaired": repaired, "reindex_needed": reindex, "items": items},
		Summary: fmt.Sprintf("检查 %d 个索引，缺 %d 条、多 %d 条，修复 %d 条", len(items), missing, extra, repaired)}
	if reindex > 0 {
		res.Summary += fmt.Sprintf("；%d 个索引差得太多，请在服务器上执行 imctl search reindex", reindex)
	}
	if repaired > 0 || reindex > 0 {
		s.audit.Record(ctx, auth.AuditEntry{Action: "search.reconcile.run", Detail: map[string]any{"repaired": repaired, "reindex_needed": reindex}})
	}
	return res, nil
}

// periods 是要对账的月份：最早一条消息到现在，加上索引里有的（可能多出来）。
func (s *Indexer) periods(ctx context.Context, f *family, l layout, cutoff time.Time) ([]string, error) {
	if !f.monthly {
		return []string{allPeriod}, nil
	}
	set := map[string]bool{}
	for p := range l.live {
		set[p] = true
	}
	oldest, err := s.q.OldestMessageTime(ctx)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil {
		for m := monthStart(oldest); m.Before(cutoff); m = m.AddDate(0, 1, 0) {
			set[f.period(m)] = true
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	slices.Sort(out)
	return out, nil
}

// reconcileIndex 对一个索引，返回结果、修复的条数和没修好的条数。name 为空表示还没有这个索引。
func (s *Indexer) reconcileIndex(ctx context.Context, f *family, name, period string, cutoff time.Time) (it protocol.MonitorReconcileItem, repaired, failed int64, err error) {
	it = protocol.MonitorReconcileItem{Index: name, Action: protocol.MonitorReconcileOK}
	if name == "" {
		it.Index = s.x.indexName(f, period, 0)
	}
	from, to := span(period, cutoff)
	want, err := s.wantDays(ctx, f, from, to)
	if err != nil {
		return it, 0, 0, err
	}
	got := map[string]tally{}
	if name != "" {
		if got, err = s.x.days(ctx, f, name, to); err != nil {
			return it, 0, 0, err
		}
	}
	var off []string
	var gap int64
	for day := range union(want, got) {
		w, g := want[day], got[day]
		it.MySQLCount += w.total
		it.ESCount += g.total
		if n := w.diff(g); n > 0 {
			off, gap = append(off, day), gap+n
			it.Missing += max(0, w.total-g.total)
			it.Extra += max(0, g.total-w.total)
		}
	}
	if gap == 0 {
		return it, 0, 0, nil
	}
	if tooMany(gap, max(it.MySQLCount, it.ESCount)) {
		it.Action = protocol.MonitorReconcileReindex
		return it, 0, 0, nil
	}
	it.Action, it.Missing, it.Extra = protocol.MonitorReconcileRepaired, 0, 0
	slices.Sort(off)
	for _, day := range off {
		start, _ := time.Parse(time.DateOnly, day) // 两边都是这个格式
		end := start.AddDate(0, 0, 1)
		if end.After(to) {
			end = to
		}
		missing, extra, ok, bad, err := s.repairDay(ctx, f, name, start, end)
		if err != nil {
			return it, repaired, failed, err
		}
		it.Missing, it.Extra, repaired, failed = it.Missing+missing, it.Extra+extra, repaired+ok, failed+bad
	}
	return it, repaired, failed, nil
}

func union(a, b map[string]tally) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// repairDay 逐条比一天的，缺的和版本旧的按 MySQL 现在的内容补写，多的删除。
func (s *Indexer) repairDay(ctx context.Context, f *family, name string, from, to time.Time) (missing, extra, ok, failed int64, err error) {
	want, err := s.wantStates(ctx, f, from, to)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	got, err := s.x.states(ctx, f, name, from, to)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	b := &batch{}
	var msgs [][]byte
	byMsg := map[string][]int{}
	flush := func() error {
		if err := s.loadBroken(ctx, f, b, byMsg, msgs); err != nil {
			return err
		}
		errs, err := s.x.write(ctx, b.docs)
		if err != nil {
			return err
		}
		for i, err := range errs {
			if err != nil {
				failed++
				s.log.WarnContext(ctx, "对账时没修好", "index", name, "id", b.docs[i].id, "err", err)
				continue
			}
			ok++
		}
		b, msgs, byMsg = &batch{}, nil, map[string][]int{}
		return nil
	}
	for id, g := range got {
		if _, in := want[id]; !in {
			extra++
			b.add(0, document{family: f, at: g.at, id: id, version: deleteVersion})
		}
	}
	for id, w := range want {
		g, in := got[id]
		if in && g.version == w.version {
			continue
		}
		if !in {
			missing++
		}
		if key := string(w.msg); byMsg[key] == nil { // 一条消息的几个文件一起补
			byMsg[key] = []int{0}
			msgs = append(msgs, w.msg)
		}
		if len(msgs) == repairedBatch {
			if err := flush(); err != nil {
				return missing, extra, ok, failed, err
			}
		}
	}
	return missing, extra, ok, failed, flush()
}

func (s *Indexer) loadBroken(ctx context.Context, f *family, b *batch, byMsg map[string][]int, msgs [][]byte) error {
	if f == files {
		return s.loadFiles(ctx, b, byMsg, msgs)
	}
	return s.loadMessages(ctx, b, byMsg, msgs)
}
