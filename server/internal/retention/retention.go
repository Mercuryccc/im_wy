// Package retention 是保留期清理（docs/api/http/monitor.md「保留期清理」）：每天 01:00 删除到期的消息和聊天文件，
// 搜索索引里的一起删，写操作日志。文件库的文件、公告附件、头像和收藏的表情不归它管。
package retention

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/settings"
	"im/server/internal/task"
)

const (
	runAt     = "01:00"
	batchSize = 5000 // 每批的行数，一批一个事务
	timeStyle = "2006-01-02T15:04:05.000Z"
)

// 运行记录 stats 和操作日志 detail 里的键。
const (
	statMessagesBefore = "messages_before"
	statFilesBefore    = "files_before"
	statUnfinished     = "unfinished"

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
}

// New 返回 Cleaner。
func New(cfg Config) *Cleaner {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Auditor == nil {
		cfg.Auditor = auth.LogAuditor{Log: cfg.Log}
	}
	return &Cleaner{Config: cfg, q: db.New(cfg.DB), now: time.Now, batch: batchSize}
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
	messages, files, docs, indices int64
}

func (c *Cleaner) run(ctx context.Context, r *task.JobRun) (task.Result, error) {
	due := c.now()
	if d := r.ScheduledFor; !d.IsZero() { // 记的是本地日期
		due = time.Date(d.Year(), d.Month(), d.Day(), 1, 0, 0, 0, time.Local)
	}
	p, err := c.plan(ctx, due)
	if err != nil {
		return task.Result{}, err
	}
	if p.empty() {
		return task.Result{Summary: "没有开启，或者设置刚改过，这次没有清理"}, nil
	}
	stats, sum := map[string]any{}, tally{}
	var unfinished []string
	var errs []error
	step := c.progress(ctx, r, p)
	if !p.messages.IsZero() {
		stats[statMessagesBefore] = p.messages.Format(timeStyle)
		if err := c.messages(ctx, p, &sum, step); err != nil {
			unfinished, errs = append(unfinished, unfinishedMessages), append(errs, fmt.Errorf("删除到期的消息：%w", err))
		}
	}
	if !p.files.IsZero() {
		stats[statFilesBefore] = p.files.Format(timeStyle)
		if err := c.files(ctx, p, &sum, step); err != nil {
			unfinished, errs = append(unfinished, unfinishedFiles), append(errs, fmt.Errorf("删除到期的聊天文件：%w", err))
		}
	}
	res := task.Result{Stats: stats}
	if c.Index != nil && !p.messages.IsZero() && len(unfinished) == 0 {
		docs, indices, err := c.Index.Purge(ctx, p.messages)
		sum.docs, sum.indices = sum.docs+docs, indices
		if err != nil { // 数据库里已经删掉，搜不到了；索引里剩下的下一次一起删
			c.Log.WarnContext(ctx, "清理搜索索引失败，下次继续", "err", err)
			res.Partial, unfinished = true, append(unfinished, unfinishedSearch)
		}
	}
	stats["messages_deleted"], stats["files_deleted"] = sum.messages, sum.files
	stats["search_docs_deleted"], stats["indices_dropped"] = sum.docs, sum.indices
	res.Summary = fmt.Sprintf("删除消息 %d 条、聊天文件 %d 个", sum.messages, sum.files)
	err = errors.Join(errs...)
	if len(unfinished) > 0 {
		stats[statUnfinished] = unfinished
		if len(errs) > 0 && onlyChanged(errs) {
			res.Partial, err = true, nil
			res.Summary += "；途中改了设置，剩下的没有删"
		} else {
			res.Summary += "；没有做完，下次继续"
		}
	}
	c.Auditor.Record(ctx, auth.AuditEntry{Action: "admin.retention.run", Role: protocol.AuditActorSystem, Summary: res.Summary, Detail: stats})
	return res, err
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
	at, err := c.Settings.MessagesUpdated(ctx)
	if err == nil && !at.Equal(p.updated) {
		return errChanged
	}
	return err
}

// messages 分批删除到期的消息，连同其中的聊天文件记录和补传时存的原始字节。
func (c *Cleaner) messages(ctx context.Context, p plan, sum *tally, step func(int64)) error {
	for {
		if err := c.unchanged(ctx, p); err != nil {
			return err
		}
		ids, err := c.q.ExpiredMessages(ctx, db.ExpiredMessagesParams{CreatedAt: p.messages, Limit: int32(c.batch)}) //nolint:gosec // 批大小是常量
		if err != nil || len(ids) == 0 {
			return err
		}
		refs := make([]sql.NullString, len(ids))
		for i, id := range ids {
			refs[i] = sql.NullString{String: string(id), Valid: true}
		}
		var msgs, files int64
		err = c.inTx(ctx, func(q *db.Queries) (err error) {
			if files, err = q.DeleteMessageFiles(ctx, refs); err != nil {
				return err
			}
			if err = errors.Join(q.DeleteExpiredFilesOf(ctx, ids), q.DeleteMessageSources(ctx, ids)); err != nil {
				return err
			}
			msgs, err = q.DeleteMessages(ctx, ids)
			return err
		})
		if err != nil {
			return err
		}
		sum.messages, sum.files = sum.messages+msgs, sum.files+files
		if step(msgs); len(ids) < c.batch {
			return nil
		}
	}
}

// files 分批删除到期的聊天文件记录；消息还在，留下编号，再打开时说明已过保留期。
func (c *Cleaner) files(ctx context.Context, p plan, sum *tally, step func(int64)) error {
	for after := int64(0); ; {
		if err := c.unchanged(ctx, p); err != nil {
			return err
		}
		ids, err := c.q.ExpiredChatFiles(ctx, db.ExpiredChatFilesParams{AfterID: after, Before: p.files, Limit: int32(c.batch)}) //nolint:gosec // 批大小是常量
		if err != nil || len(ids) == 0 {
			return err
		}
		var n int64
		err = c.inTx(ctx, func(q *db.Queries) (err error) {
			if err = q.KeepExpiredFiles(ctx, db.KeepExpiredFilesParams{Now: c.now().UTC(), Ids: ids}); err != nil {
				return err
			}
			if n, err = q.DeleteFiles(ctx, ids); err != nil || c.FilesGone == nil {
				return err
			}
			return c.FilesGone(ctx, q, ids)
		})
		if err != nil {
			return err
		}
		if sum.files += n; c.FilesGone != nil {
			sum.docs += n
		}
		if step(n); len(ids) < c.batch {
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
