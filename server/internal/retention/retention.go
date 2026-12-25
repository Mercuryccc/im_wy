// Package retention 是保留期清理（docs/api/http/monitor.md「保留期清理」）：每天 01:00 删除到期的消息和聊天文件，
// 搜索索引里的一起删，写操作日志。文件库的文件、公告附件、头像和收藏的表情不归它管。
package retention

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/search"
	"im/server/internal/settings"
	"im/server/internal/task"
)

const (
	runAt     = "01:00"
	batchSize = 5000 // 每批的行数，一批一个事务
	logBatch  = 500  // AI 公网留存一行就可能有几十万字
	timeStyle = "2006-01-02T15:04:05.000Z"
)

// 运行记录 stats 和操作日志 detail 里的键。
const (
	statMessagesBefore = "messages_before"
	statFilesBefore    = "files_before"
	statUnfinished     = "unfinished"
	// 历次清理里最晚的截止时间，到这里为止服务端都已经删掉；保留期调长以后会比这一次的截止时间晚。
	statMessagesCleared = "messages_cleared_before"
	statFilesCleared    = "files_cleared_before"

	// unfinished 里的值
	unfinishedMessages = "messages"
	unfinishedFiles    = "files"
	unfinishedSearch   = "search"
)

// Settings 提供保留期限，由 settings.Service 实现。
type Settings interface {
	settings.Messages
	MessagesUpdated(ctx context.Context) (time.Time, error)
}

// Index 删除搜索索引里到期的内容，由 search.Index 实现。
type Index interface {
	// Purge 删除 before 以前的消息和其中的聊天文件，返回删掉的文档数，以及其中整月过期、直接删掉的索引个数。
	Purge(ctx context.Context, before time.Time) (docs, indices int64, err error)
}

// Config 是 Cleaner 的依赖；没有接搜索时 Index、FilesGone 为空。
type Config struct {
	DB       *sql.DB
	Settings Settings
	Index    Index
	// FilesGone 在删文件记录的事务里安排把它们从搜索索引里删掉。
	FilesGone func(ctx context.Context, q *db.Queries, ids []int64) error
	Auditor   auth.Auditor
	Log       *slog.Logger
}

// Cleaner 执行保留期清理（im-worker 里运行）。
type Cleaner struct {
	Config
	q     *db.Queries
	now   func() time.Time
	batch int

	purgeTimeout time.Duration
}

// New 返回 Cleaner。
func New(cfg Config) *Cleaner {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Auditor == nil {
		cfg.Auditor = auth.LogAuditor{Log: cfg.Log}
	}
	return &Cleaner{Config: cfg, q: db.New(cfg.DB), now: time.Now, batch: batchSize, purgeTimeout: search.PurgeTimeout}
}

// RegisterTasks 登记定时任务。
func (c *Cleaner) RegisterTasks(reg *task.Registry) {
	reg.AddJob(task.Job{Kind: protocol.MonitorJobRetention, Label: "保留期清理", At: runAt, Enabled: c.enabled, Run: c.run})
}

// Cleanup 是每天顺带的清理：过期的转发结果，里面有转发的消息。
func (c *Cleaner) Cleanup(ctx context.Context, now time.Time) (int64, error) {
	return c.q.DeleteForwardsBefore(ctx, now.Add(-24*time.Hour))
}

// plan 是一次清理要做的：两类的截止时间，零值是不清理；updated 是读到的设置是什么时候保存的。
type plan struct {
	messages, files, updated time.Time

	left    []string // 还没做完的类别，写进每一批存的 stats：中途进了死信时，后面看得出清到哪里不能算数
	stopped bool     // 删了一部分以后设置又改了，剩下的不再删
	run     *task.JobRun
	step    func(n int64) // 每删一批后调用，更新进度
}

func (p plan) empty() bool { return p.messages.IsZero() && p.files.IsZero() }

// plan 按现在的设置算出定在 due 的那次清理要删哪些。设置在 due 之后又保存过的，这次什么都不删：设置页上写的是
// “下一次清理是第二天 01:00”，而错过的定时会补跑，前面的任务也可能让它排队，不能让刚保存的设置当天就生效。
func (c *Cleaner) plan(ctx context.Context, due time.Time) (plan, error) {
	st, err := c.Settings.MessageSettings(ctx)
	if err != nil {
		return plan{}, err
	}
	p := plan{}
	if p.updated, err = c.Settings.MessagesUpdated(ctx); err != nil || p.updated.After(due) {
		return plan{updated: p.updated}, err
	}
	if r := st.MessageRetention; r.Enabled && r.KeepYears > 0 {
		p.messages = settings.RetentionCutoff(due, r.KeepYears).UTC()
	}
	if r := st.FileRetention; r.Enabled && r.KeepYears > 0 {
		p.files = settings.RetentionCutoff(due, r.KeepYears).UTC()
	}
	return p, nil
}

func (c *Cleaner) enabled(ctx context.Context, due time.Time) (bool, error) {
	p, err := c.plan(ctx, due)
	return !p.empty(), err
}

// errChanged 是清理途中有人改了设置：剩下的不再删，第二天按新的设置来。
var errChanged = errors.New("清理途中消息与文件设置有改动")

// tally 是一次清理删掉的数量。
type tally struct {
	Messages int64 `json:"messages_deleted"`
	Files    int64 `json:"files_deleted"`
	AIUsage  int64 `json:"ai_usage_deleted"`
	AILogs   int64 `json:"ai_logs_deleted"`
	Docs     int64 `json:"search_docs_deleted"`
	Indices  int64 `json:"indices_dropped"`
}

// record 是从运行记录的 stats 读出来的。
type record struct {
	tally
	MessagesBefore  time.Time `json:"messages_before"`
	FilesBefore     time.Time `json:"files_before"`
	MessagesCleared time.Time `json:"messages_cleared_before"`
	FilesCleared    time.Time `json:"files_cleared_before"`
	Unfinished      []string  `json:"unfinished"`
}

// cleared 返回最近结束的一次清理的编号，和两类各清到了哪里：取最近几次里最晚的，没有为零值。
func cleared(ctx context.Context, q *db.Queries) (id int64, messages, files time.Time, err error) {
	rows, err := q.RecentRetentions(ctx, 30)
	for _, row := range rows {
		var r record
		if err := json.Unmarshal(row.Stats, &r); err != nil {
			return 0, messages, files, fmt.Errorf("运行记录 %d 的 stats：%w", row.ID, err)
		}
		if !slices.Contains(r.Unfinished, unfinishedMessages) {
			messages = later(messages, r.MessagesBefore)
		}
		if !slices.Contains(r.Unfinished, unfinishedFiles) {
			files = later(files, r.FilesBefore)
		}
		id, messages, files = max(id, row.ID), later(messages, r.MessagesCleared), later(files, r.FilesCleared)
	}
	return id, messages, files, err
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// stats 是存进运行记录的各项数字。
func (p plan) stats(sum tally) map[string]any {
	out := map[string]any{"messages_deleted": sum.Messages, "files_deleted": sum.Files, "ai_usage_deleted": sum.AIUsage, "ai_logs_deleted": sum.AILogs, "search_docs_deleted": sum.Docs, "indices_dropped": sum.Indices}
	setTime(out, statMessagesBefore, p.messages)
	setTime(out, statFilesBefore, p.files)
	if len(p.left) > 0 {
		out[statUnfinished] = p.left
	}
	return out
}

func setTime(stats map[string]any, key string, at time.Time) {
	if !at.IsZero() {
		stats[key] = at.UTC().Format(timeStyle)
	}
}

func (c *Cleaner) run(ctx context.Context, r *task.JobRun) (task.Result, error) {
	due := c.now()
	if d := r.ScheduledFor; !d.IsZero() { // 记的是本地日期
		due = time.Date(d.Year(), d.Month(), d.Day(), 1, 0, 0, 0, time.Local)
	}
	_, messagesCleared, filesCleared, err := cleared(ctx, c.q)
	if err != nil {
		return task.Result{}, err
	}
	p, err := c.plan(ctx, due)
	if err != nil {
		return task.Result{}, err
	}
	var prev record // 上一次执行到一半 im-worker 停了，这次接着数
	if len(r.Stats) > 0 {
		if err := json.Unmarshal(r.Stats, &prev); err != nil {
			return task.Result{}, err
		}
	}
	if p.empty() {
		if prev.Messages+prev.Files+prev.AILogs+prev.AIUsage == 0 {
			return task.Result{Summary: "没有开启，或者设置刚改过，这次没有清理"}, nil
		}
		p.messages, p.files, p.stopped = prev.MessagesBefore, prev.FilesBefore, true
	}
	p.run, p.step = r, c.progress(ctx, r, p)
	sum := prev.tally
	var res task.Result
	var errs []error
	finish := func(what string) {
		p.left = slices.DeleteFunc(slices.Clone(p.left), func(s string) bool { return s == what })
	}
	if !p.messages.IsZero() {
		p.left = append(p.left, unfinishedMessages)
	}
	if !p.files.IsZero() {
		p.left = append(p.left, unfinishedFiles)
	}
	if !p.messages.IsZero() {
		err := c.messages(ctx, p, &sum)
		if err == nil {
			err = c.ai(ctx, p, &sum)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("删除到期的消息：%w", err))
		} else {
			messagesCleared = later(messagesCleared, p.messages)
			finish(unfinishedMessages)
		}
	}
	if !p.files.IsZero() {
		if err := c.files(ctx, p, &sum); err != nil {
			errs = append(errs, fmt.Errorf("删除到期的聊天文件：%w", err))
		} else {
			filesCleared = later(filesCleared, p.files)
			finish(unfinishedFiles)
		}
	}
	unfinished := p.left
	if !p.messages.IsZero() { // 放在最后：Elasticsearch 不回应时，聊天文件已经删完了
		if err := c.purge(ctx, p, &sum, !slices.Contains(p.left, unfinishedMessages)); err != nil { // 数据库里已经删掉，搜不到了；索引里剩下的由对账或下一次清理删
			c.Log.WarnContext(ctx, "清理搜索索引失败，稍后继续", "err", err)
			res.Partial, unfinished = true, append(unfinished, unfinishedSearch)
		}
	}
	res.Stats = p.stats(sum)
	setTime(res.Stats, statMessagesCleared, messagesCleared)
	setTime(res.Stats, statFilesCleared, filesCleared)
	res.Summary = fmt.Sprintf("删除消息 %d 条、聊天文件 %d 个", sum.Messages, sum.Files)
	err = errors.Join(errs...)
	if len(unfinished) > 0 {
		res.Stats[statUnfinished] = unfinished
		if len(errs) > 0 && onlyChanged(errs) {
			res.Partial, err = true, nil
			res.Summary += "；途中改了设置，剩下的没有删"
		} else {
			res.Summary += "；没有做完，下次继续"
		}
	}
	c.Auditor.Record(ctx, auth.AuditEntry{Action: "admin.retention.run", Role: protocol.AuditActorSystem, Summary: res.Summary, Detail: res.Stats})
	return res, err
}

// purge 把数据库里已经删掉的消息从搜索索引里删掉。消息没删完时（done 为 false）只清到库里还在的最早一条：是从最早的删起的。
func (c *Cleaner) purge(ctx context.Context, p plan, sum *tally, done bool) error {
	if c.Index == nil {
		return nil
	}
	before := p.messages
	if !done {
		oldest, err := c.q.OldestMessageTime(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && oldest.Before(before) {
			before = oldest
		}
	}
	ctx, cancel := context.WithTimeout(ctx, c.purgeTimeout)
	defer cancel()
	docs, indices, err := c.Index.Purge(ctx, before)
	sum.Docs, sum.Indices = sum.Docs+docs, sum.Indices+indices
	return err
}

func onlyChanged(errs []error) bool {
	for _, err := range errs {
		if !errors.Is(err, errChanged) {
			return false
		}
	}
	return true
}

// progress 返回每删一批后调用的函数，按开始时的总数更新运行记录里的进度。
func (c *Cleaner) progress(ctx context.Context, r *task.JobRun, p plan) func(n int64) {
	var total, done int64
	if !p.messages.IsZero() {
		n, _ := c.q.CountMessagesBefore(ctx, p.messages) // 数不出来就不显示进度
		total += n
	}
	if !p.files.IsZero() {
		row, _ := c.q.CountChatFilesBefore(ctx, p.files)
		total += row.Files
	}
	return func(n int64) {
		if done += n; total > 0 {
			_ = r.SetProgress(ctx, int(min(done*100/total, 99)))
		}
	}
}

// unchanged 在每批之前确认设置没有改过：开错了马上改回来的，剩下的就不删了。
func (c *Cleaner) unchanged(ctx context.Context, p plan) error {
	if p.stopped {
		return errChanged
	}
	at, err := c.Settings.MessagesUpdated(ctx)
	if err == nil && !at.Equal(p.updated) {
		return errChanged
	}
	return err
}

// messages 分批删除到期的消息，连同其中的聊天文件记录和补传时存的原始字节。
func (c *Cleaner) messages(ctx context.Context, p plan, sum *tally) error {
	for {
		ids, err := c.q.ExpiredMessages(ctx, db.ExpiredMessagesParams{CreatedAt: p.messages, Limit: int32(c.batch)}) //nolint:gosec // 批大小是常量
		if err != nil || len(ids) == 0 {
			return err
		}
		if err := c.unchanged(ctx, p); err != nil {
			return err
		}
		refs := make([]sql.NullString, len(ids))
		for i, id := range ids {
			refs[i] = sql.NullString{String: string(id), Valid: true}
		}
		var msgs int64
		now := *sum
		err = c.inTx(ctx, func(q *db.Queries) (err error) {
			files, err := q.DeleteMessageFiles(ctx, refs)
			if err != nil {
				return err
			}
			if err = errors.Join(q.DeleteExpiredFilesOf(ctx, ids), q.DeleteMessageSources(ctx, ids)); err != nil {
				return err
			}
			if msgs, err = q.DeleteMessages(ctx, ids); err != nil {
				return err
			}
			now.Messages, now.Files = now.Messages+msgs, now.Files+files
			return p.run.Save(ctx, q, p.stats(now))
		})
		if err != nil {
			return err
		}
		*sum = now
		if p.step(msgs); len(ids) < c.batch {
			return nil
		}
	}
}

// ai 分批删除发往公网模型的留存和 AI 的调用记录，期限和消息一样。
func (c *Cleaner) ai(ctx context.Context, p plan, sum *tally) error {
	if err := c.aiRows(ctx, p, sum, min(c.batch, logBatch), c.q.HasExpiredAIPublicLogs, func(q *db.Queries, limit int32, now *tally) (int64, error) {
		n, err := q.DeleteAIPublicLogs(ctx, db.DeleteAIPublicLogsParams{CreatedAt: p.messages, Limit: limit})
		now.AILogs += n
		return n, err
	}); err != nil {
		return fmt.Errorf("AI 公网留存：%w", err)
	}
	if err := c.aiRows(ctx, p, sum, c.batch, c.q.HasExpiredAIUsage, func(q *db.Queries, limit int32, now *tally) (int64, error) {
		n, err := q.DeleteAIUsage(ctx, db.DeleteAIUsageParams{CreatedAt: p.messages, Limit: limit})
		now.AIUsage += n
		return n, err
	}); err != nil {
		return fmt.Errorf("AI 调用记录：%w", err)
	}
	return nil
}

// aiRows 每次用 del 删 size 行，直到 due 说没有到期的了。
func (c *Cleaner) aiRows(ctx context.Context, p plan, sum *tally, size int, due func(context.Context, time.Time) (bool, error),
	del func(q *db.Queries, limit int32, now *tally) (int64, error)) error {
	for {
		if found, err := due(ctx, p.messages); err != nil || !found { // 没有要删的就不管设置改没改：消息已经删完了
			return err
		}
		if err := c.unchanged(ctx, p); err != nil {
			return err
		}
		now, n := *sum, int64(0)
		err := c.inTx(ctx, func(q *db.Queries) (err error) {
			if n, err = del(q, int32(size), &now); err != nil { //nolint:gosec // 批大小是常量
				return err
			}
			return p.run.Save(ctx, q, p.stats(now))
		})
		if err != nil {
			return err
		}
		if *sum = now; n < int64(size) {
			return nil
		}
	}
}

// files 分批删除到期的聊天文件记录；消息还在，留下编号，再打开时说明已过保留期。
func (c *Cleaner) files(ctx context.Context, p plan, sum *tally) error {
	for after := int64(0); ; {
		ids, err := c.q.ExpiredChatFiles(ctx, db.ExpiredChatFilesParams{AfterID: after, Before: p.files, Limit: int32(c.batch)}) //nolint:gosec // 批大小是常量
		if err != nil || len(ids) == 0 {
			return err
		}
		if err := c.unchanged(ctx, p); err != nil {
			return err
		}
		now := *sum
		err = c.inTx(ctx, func(q *db.Queries) error {
			if err := q.KeepExpiredFiles(ctx, db.KeepExpiredFilesParams{Now: c.now().UTC(), Ids: ids}); err != nil {
				return err
			}
			n, err := q.DeleteFiles(ctx, ids)
			if err != nil {
				return err
			}
			if now.Files += n; c.FilesGone != nil {
				now.Docs += n
				if err := c.FilesGone(ctx, q, ids); err != nil {
					return err
				}
			}
			return p.run.Save(ctx, q, p.stats(now))
		})
		if err != nil {
			return err
		}
		n := now.Files - sum.Files
		*sum = now
		if p.step(n); len(ids) < c.batch {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

func (c *Cleaner) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(c.q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}
