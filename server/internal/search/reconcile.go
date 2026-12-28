package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 每日对账（docs/api/http/monitor.md「全文搜索状态」）：逐个索引比较 MySQL 应有的和索引里的。先按天比数量，
// 数量不同的那几天才逐条比；缺的、旧的补写，多的删除。差得太多（超过 100 条并且超过 1%）时不动它，只提示重建。
// 知识库还要核对各文件的状态：任务丢了、被放弃了的，没有文字的文件会一直停在“解析中”，索引里却看不出来。
// 比库里最早一条消息还早的先一起删掉：保留期清理当时没能从索引里删（Elasticsearch 停着），之后清理又关掉了的，只有这里能补。

const (
	reconcileAt   = "04:00"
	reconcileLag  = 10 * time.Minute // 只看这么久以前的：更新的可能还在队列里
	repairedBatch = 200
	// repairAlways 条以内的差异总是直接补：月初或刚部署时一个月只有几十条，差 1 条就超过 1%，不值得重建。
	repairAlways = 100

	drainMax = 20 * time.Minute // 等建索引队列做完，最多等这么久

	// Elasticsearch 连得上但不回应时，这一次就算没做成，不能占着定时任务队列到任务期限，让后面的哈希链校验一直等。
	probeMax = time.Minute     // 开始前先看它回不回应
	stepMax  = 5 * time.Minute // 之后每一步（比一个索引的数量、比一天、写一批）
)

// probe 看 Elasticsearch 回不回应。
func (s *Indexer) probe(ctx context.Context) (layout, error) {
	if err := s.x.ensureTemplates(ctx); err != nil { // 建好以后不再发请求，所以还要看一次索引
		return layout{}, err
	}
	return s.x.layout(ctx, messages)
}

// within 给一步限时。
func within[T any](ctx context.Context, d time.Duration, fn func(ctx context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	return fn(ctx)
}

// deleteVersion 比文档的任何版本都大，删除多余的文档用；删掉的 ID 不会再用。
const deleteVersion = 1 << 62

// needsReindex 报告差 gap 条（两边较多的一边有 total 条）是不是该重建，而不是逐条补。
func needsReindex(gap, total int64) bool { return gap > repairAlways && tooMany(gap, total) }

// drained 等建索引队列里的任务做完，做完了返回 true，等了 drainMax 还没做完返回 false。平时队列是空的；Elasticsearch
// 停过以后可能积压很久以前的消息，它们会自己补上，不能算成缺失；分段做的大目录，正在写的和剩下的也都算没做完。every 是隔多久看一次。im-worker 要停时不等了，下次启动后再对。
func (s *Indexer) drained(ctx context.Context, every time.Duration) (bool, error) {
	if s.Backlog == nil {
		return true, nil
	}
	for start, waited := time.Now(), false; ; waited = true {
		n, err := s.Backlog(ctx)
		if err != nil {
			return false, fmt.Errorf("查看建索引队列：%w", err)
		}
		if n == 0 && !waited {
			return true, nil
		}
		if time.Since(start) > drainMax {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-task.Stopping(ctx):
			return false, task.ErrStopped
		case <-time.After(every): // 等到空了以后也多等一次，让最后取走的一批写完
		}
		if n == 0 {
			return true, nil
		}
	}
}

// reconcile 是定时任务 search_reconcile。
func (s *Indexer) reconcile(ctx context.Context, _ *task.JobRun) (task.Result, error) {
	cutoff := time.Now().Add(-reconcileLag).UTC().Truncate(time.Millisecond) // 在等队列之前取：等的时候新来的不用管
	if ok, err := s.drained(ctx, 10*time.Second); err != nil {
		return task.Result{}, err
	} else if !ok {
		return task.Result{Partial: true, Summary: "建索引的任务积压太多，这次没有对账，做完后下次再对",
			Stats: map[string]any{"indices_checked": 0, "missing": 0, "extra": 0, "repaired": 0, "reindex_needed": 0, "items": []protocol.MonitorReconcileItem{}}}, nil
	}
	if _, err := within(ctx, s.probeMax, s.probe); err != nil {
		return task.Result{}, err
	}
	left, err := within(ctx, PurgeTimeout, s.purgeLeft)
	if err != nil {
		return task.Result{}, err
	}
	var items []protocol.MonitorReconcileItem
	missing, extra, repaired, failed := int64(0), left, left, int64(0)
	reindex := 0
	for _, f := range []*family{messages, files, notices, kb} { // 人员索引每天整份重写，不用对
		if f == kb { // 比较以前先核对各文件的状态：刚补上的不能又算成差得太多，要人去重建。轮到它才做，出错时别的已经对完
			fixed, bad, err := s.reconcileKB(ctx, cutoff)
			if err != nil {
				return task.Result{}, fmt.Errorf("核对知识库各文件的状态：%w", err)
			}
			repaired, failed = repaired+fixed, failed+bad
		}
		l, err := within(ctx, s.stepMax, func(ctx context.Context) (layout, error) { return s.x.layout(ctx, f) })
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
		s.Auditor.Record(ctx, auth.AuditEntry{Action: "search.reconcile.run", Role: protocol.AuditActorSystem, Summary: res.Summary,
			Detail: map[string]any{"repaired": repaired, "reindex_needed": reindex}})
	}
	return res, nil
}

// purgeLeft 删掉比库里最早一条消息还早的，返回删了几份文档。库里一条消息都没有时不动。
func (s *Indexer) purgeLeft(ctx context.Context) (int64, error) {
	oldest, err := s.q.OldestMessageTime(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	docs, _, err := s.x.Purge(ctx, oldest)
	return docs, err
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
		if got, err = within(ctx, s.stepMax, func(ctx context.Context) (map[string]tally, error) { return s.x.days(ctx, f, name, to) }); err != nil {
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
	if needsReindex(gap, max(it.MySQLCount, it.ESCount)) {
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
	got := map[string]state{}
	if name != "" { // 还没有这个索引时，补写会把它建出来
		if got, err = within(ctx, s.stepMax, func(ctx context.Context) (map[string]state, error) { return s.x.states(ctx, f, name, from, to) }); err != nil {
			return 0, 0, 0, 0, err
		}
	}
	b := &batch{}
	var keys [][]byte
	byKey := map[string][]int{}
	flush := func() error {
		if err := s.loadBroken(ctx, f, b, byKey, keys); err != nil {
			return err
		}
		errs, err := within(ctx, s.stepMax, func(ctx context.Context) ([]error, error) { return s.x.write(ctx, b.docs) })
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
		b, keys, byKey = &batch{}, nil, map[string][]int{}
		return nil
	}
	fix := func(key string) error {
		if byKey[key] == nil { // 一条消息的几个文件一起补
			byKey[key] = []int{0}
			keys = append(keys, []byte(key))
		}
		if len(keys) < repairedBatch {
			return nil
		}
		return flush()
	}
	for id, g := range got {
		if _, in := want[id]; in {
			continue
		}
		extra++
		if strings.HasPrefix(id, entryPrefix) { // 文件库的文件改过以后换了一天，还在的不能删，按现在的样子写
			if err := fix(id); err != nil {
				return missing, extra, ok, failed, err
			}
			continue
		}
		b.add(document{family: f, at: g.at, id: id, version: deleteVersion}, 0)
	}
	for id, w := range want {
		g, in := got[id]
		if in && g.version == w.version {
			continue
		}
		if !in {
			missing++
		}
		if err := fix(string(w.key)); err != nil {
			return missing, extra, ok, failed, err
		}
	}
	return missing, extra, ok, failed, flush()
}

// reconcileKB 把状态没跟上的文件按现在的样子再写一次，返回改好的和没写进去的个数；确实还在等正文的不算。写过的刷新出来，后面好比较。
func (s *Indexer) reconcileKB(ctx context.Context, cutoff time.Time) (repaired, failed int64, err error) {
	for after := int64(0); ; {
		ids, err := s.q.StaleIndexJobs(ctx, db.StaleIndexJobsParams{Before: cutoff, AfterID: after, Limit: filePage})
		if err != nil {
			return repaired, failed, err
		}
		if len(ids) == 0 {
			if after > 0 {
				_, err = within(ctx, s.stepMax, func(ctx context.Context) (any, error) {
					return nil, s.x.es.Do(ctx, http.MethodPost, "/"+s.x.alias(kb)+"/_refresh?ignore_unavailable=true", nil, nil)
				})
			}
			return repaired, failed, err
		}
		after = ids[len(ids)-1]
		b := &batch{}
		if err := s.repairEntries(ctx, b, ids, s.kbEntries(ctx, b)); err != nil {
			return repaired, failed, err
		}
		errs, err := within(ctx, s.stepMax, func(ctx context.Context) ([]error, error) { return s.x.write(ctx, b.docs) })
		if err != nil {
			return repaired, failed, err
		}
		bad := map[string]bool{}
		for i, err := range errs {
			if err != nil {
				bad[b.docs[i].id] = true
				s.log.WarnContext(ctx, "对账时没修好", "index", kb.name, "id", b.docs[i].id, "err", err)
			}
		}
		rows, err := s.q.IndexStates(ctx, ids)
		if err != nil {
			return repaired, failed, err
		}
		for _, r := range rows {
			if r.Status != protocol.AIKBPending && !bad[entryKey(r.EntryID)] {
				repaired++
			}
		}
		failed += int64(len(bad))
	}
}

func (s *Indexer) loadBroken(ctx context.Context, f *family, b *batch, byKey map[string][]int, keys [][]byte) error {
	switch f {
	case kb:
		_, entries := splitKeys(keys)
		return s.repairEntries(ctx, b, entries, s.kbEntries(ctx, b))
	case files:
		msgs, entries := splitKeys(keys)
		texts := &textCache{texts: s.texts}
		if err := s.msgFiles(ctx, b, byKey, msgs, texts); err != nil || len(entries) == 0 {
			return err
		}
		return s.repairEntries(ctx, b, entries, fileEntries(b, texts))
	case notices:
		ids := make([]int64, len(keys))
		for i, k := range keys {
			ids[i], _ = strconv.ParseInt(string(k), 10, 64) // wantStates 里写的就是数字
		}
		return s.loadNotices(ctx, b, byKey, ids)
	}
	return s.loadMessages(ctx, b, byKey, keys)
}
