package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

const verifyBatch = 2000 // 校验时每批读多少条

// Chain 校验操作日志的哈希链，每天把最新一条锚定到服务日志和 anchors.log。
type Chain struct {
	db      *sql.DB
	q       *db.Queries
	audit   auth.Auditor
	anchors anchorFile
	log     *slog.Logger
	clock   func() time.Time
	// 校验每批读、清理每批删多少条
	batch, pruneBatch int32
}

// NewChain 返回 Chain；dataDir 是数据目录，锚点文件在它的 audit/ 下，im-server、im-worker 和 imctl 用同一个。
func NewChain(sqlDB *sql.DB, auditor auth.Auditor, dataDir string, log *slog.Logger) *Chain {
	if log == nil {
		log = slog.Default()
	}
	return &Chain{db: sqlDB, q: db.New(sqlDB), audit: auditor, anchors: anchorsIn(dataDir), log: log, clock: time.Now, batch: verifyBatch, pruneBatch: pruneBatch}
}

// now 是当前时间：UTC、精确到毫秒，与库里 DATETIME(3) 一致。
func (c *Chain) now() time.Time { return c.clock().UTC().Truncate(time.Millisecond) }

// Result 是一次校验的结果。
type Result struct {
	FromID   int64  `json:"from_id"` // 校验的范围；一条日志都没有时为 0
	ToID     int64  `json:"to_id"`
	Checked  int64  `json:"checked"`                 // 已校验条数，遇到断裂就停
	BrokenAt int64  `json:"broken_at_id,omitempty"`  // 第一处断裂的日志 ID，没有断裂为 0
	Reason   string `json:"broken_reason,omitempty"` // 断裂原因，protocol.AuditBreak 开头的常量

	latest db.LastAuditLogRow // 开始校验时的最新一条
}

// Status 是 protocol.AuditChainOK 或 AuditChainBroken。
func (r *Result) Status() string {
	if r.Reason != "" {
		return protocol.AuditChainBroken
	}
	return protocol.AuditChainOK
}

// Msg 是结果的中文说明。
func (r *Result) Msg() string { return BreakMsg(r.Reason, r.BrokenAt, r.Checked) }

// BreakMsg 是断裂原因的中文说明；reason 为空表示完整，checked 是已校验条数。
func BreakMsg(reason string, id, checked int64) string {
	switch reason {
	case protocol.AuditBreakHashMismatch:
		return fmt.Sprintf("第 %d 条的内容与哈希不符，可能被修改", id)
	case protocol.AuditBreakIDGap:
		return fmt.Sprintf("第 %d 条之前的 ID 不连续，可能有记录被删除", id)
	case protocol.AuditBreakPrevMismatch:
		return fmt.Sprintf("第 %d 条与上一条的哈希接不上，中间可能有记录被删除或插入", id)
	case protocol.AuditBreakAnchorMismatch:
		return fmt.Sprintf("第 %d 条与每日锚定的哈希不符，可能整段被重写", id)
	}
	return fmt.Sprintf("哈希链完整，共校验 %d 条", checked)
}

// Verify 从保留期清理后的第一条校验到当前最新一条，遇到第一处断裂就停。progress 收到进度百分比，可空。
func (c *Chain) Verify(ctx context.Context, progress func(pct int)) (*Result, error) {
	for {
		all, err := c.anchors.load() // 先读锚点再取最新一条：锚定的日志此时一定已经在库里
		if err != nil {
			return nil, err
		}
		pruned, anchors := split(all)
		r, err := c.verify(ctx, pruned, anchors, progress)
		if err != nil || r.Reason == "" {
			return r, err
		}
		if all, err = c.anchors.load(); err != nil {
			return nil, err
		}
		if now, _ := split(all); now.LogID == pruned.LogID {
			return r, nil
		}
		// 校验途中正好在清理，读到一半的日志被删了，不是断裂：从新的起点重来
	}
}

func (c *Chain) verify(ctx context.Context, pruned anchor, anchors []anchor, progress func(pct int)) (r *Result, err error) {
	want := map[int64]string{}
	for _, a := range anchors {
		// 同一条锚定过两次时以最早的为准：后来的可能是整段重写以后锚定的
		if _, ok := want[a.LogID]; !ok {
			want[a.LogID] = a.Hash
		}
	}
	r = &Result{}
	if r.latest, err = c.q.LastAuditLog(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	prev, prevHash := pruned.LogID, zeroHash
	if pruned.LogID != 0 {
		prevHash = pruned.Hash
	}
	if r.latest.ID > prev {
		r.FromID, r.ToID = prev+1, r.latest.ID
	}
	broken := func(id int64, reason string) (*Result, error) {
		r.BrokenAt, r.Reason = id, reason
		return r, nil
	}
	if id, reason, err := c.leftover(ctx, pruned); err != nil {
		return nil, err
	} else if reason != "" {
		return broken(id, reason)
	}
	for prev < r.ToID {
		rows, err := c.q.AuditLogBatch(ctx, db.AuditLogBatchParams{AfterID: prev, ToID: r.ToID, Limit: c.batch})
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 { // 校验途中最新一条被删了
			return broken(r.ToID, protocol.AuditBreakIDGap)
		}
		for _, row := range rows {
			r.Checked++
			h, err := chainHash(db.InsertAuditLogParams(row))
			switch {
			case err != nil || h != row.Hash: // detail 被改得不是 JSON 时算不出哈希，也是内容被改
				return broken(row.ID, protocol.AuditBreakHashMismatch)
			case row.ID != prev+1:
				return broken(row.ID, protocol.AuditBreakIDGap)
			case row.PrevHash != prevHash:
				return broken(row.ID, protocol.AuditBreakPrevMismatch)
			}
			if a, ok := want[row.ID]; ok && a != row.Hash {
				return broken(row.ID, protocol.AuditBreakAnchorMismatch)
			}
			prev, prevHash = row.ID, row.Hash
		}
		if progress != nil {
			progress(int(r.Checked * 100 / (r.ToID - r.FromID + 1)))
		}
	}
	for _, a := range anchors { // 锚定过的日志不在了：链尾被截掉
		if a.LogID > prev {
			return broken(a.LogID, protocol.AuditBreakAnchorMismatch)
		}
	}
	return r, nil
}

// leftover 检查清理位置和它之前还在的日志，返回第一条不对的和原因。清理从最旧的删起，没删完时剩下的应当一条接一条、
// 以 pruned 收尾；没清理过时 pruned 是零值，第 1 条之前不该有记录。其余的都是绕开校验插进来的：校验从清理位置之后开始，
// 查询却会把它们当成正常日志列出来。从新往旧读，正好有清理在进行时也不会误报。
func (c *Chain) leftover(ctx context.Context, pruned anchor) (id int64, reason string, err error) {
	next, hash := pruned.LogID, pruned.Hash
	for {
		rows, err := c.q.AuditLogsUpTo(ctx, db.AuditLogsUpToParams{ID: next, Limit: c.batch})
		if err != nil || len(rows) == 0 {
			return 0, "", err
		}
		for _, row := range rows {
			if row.ID < 1 || row.ID != next || row.Hash != hash {
				return row.ID, protocol.AuditBreakPrevMismatch, nil
			}
			if h, err := chainHash(db.InsertAuditLogParams(row)); err != nil || h != row.Hash {
				return row.ID, protocol.AuditBreakHashMismatch, nil
			}
			next, hash = row.ID-1, row.PrevHash
		}
	}
}

// RegisterTasks 登记每天 04:30 的校验和锚定；后台手动校验也走这个任务。
func (c *Chain) RegisterTasks(reg *task.Registry) {
	reg.AddJob(task.Job{Kind: protocol.MonitorJobAuditVerify, Label: "操作日志哈希链校验", At: "04:30", Run: c.run})
}

func (c *Chain) run(ctx context.Context, r *task.JobRun) (task.Result, error) {
	last := -1
	res, err := c.Verify(ctx, func(pct int) {
		if pct != last {
			last = pct
			_ = r.SetProgress(ctx, pct)
		}
	})
	if err != nil {
		return task.Result{}, err
	}
	c.report(ctx, res)
	detail, summary := Details(res), "校验哈希链："+res.Msg()
	out := task.Result{Summary: res.Msg(), Stats: Details(res)}
	var failed error
	if r.Trigger == protocol.MonitorTriggerSchedule && res.latest.ID != 0 {
		a := anchor{At: c.now(), LogID: res.latest.ID, Hash: res.latest.Hash}
		if failed = c.anchors.add(a); failed != nil { // 校验结果照样写日志，运行记录记失败
			summary += "；锚点没有写进文件"
		} else {
			c.log.InfoContext(ctx, "操作日志每日锚定", "event", "audit_anchor", "log_id", a.LogID, "hash", a.Hash)
			detail["anchor"] = a
		}
	}
	detail["verify_id"], detail["trigger"], detail["status"] = r.ID, r.Trigger, res.Status()
	c.audit.Record(ctx, auth.AuditEntry{Action: "audit.chain.verify", Role: protocol.AuditActorSystem, Summary: summary, Detail: detail})
	return out, failed
}

// report 把断裂写进服务日志；「保留期清理、后台任务与监控告警」据校验记录触发 audit_chain_broken 告警。
func (c *Chain) report(ctx context.Context, r *Result) {
	if r.Reason != "" {
		c.log.ErrorContext(ctx, "操作日志的哈希链断裂："+r.Msg(), "event", "audit_chain_broken", "log_id", r.BrokenAt, "reason", r.Reason)
	}
}

// VerifyNow 当场校验一次，给 imctl audit verify 用：不经任务队列，服务停着也能跑。
// 结束后写一条运行记录（trigger 为 imctl）和一条操作日志；记不下来时连同结果返回错误。
func (c *Chain) VerifyNow(ctx context.Context, osUser, host string, progress func(pct int)) (*Result, error) {
	start := c.now()
	res, err := c.Verify(ctx, progress)
	if err != nil {
		return nil, err
	}
	c.report(ctx, res)
	stats, err := json.Marshal(Details(res))
	if err != nil {
		return res, err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()
	q := c.q.WithTx(tx)
	id, err := q.InsertJobRun(ctx, db.InsertJobRunParams{Kind: protocol.MonitorJobAuditVerify, Trigger: protocol.MonitorTriggerImctl, StartedAt: start})
	if err != nil {
		return res, err
	}
	if err := q.FinishJobRun(ctx, db.FinishJobRunParams{ID: id, Status: protocol.MonitorRunSucceeded, Summary: res.Msg(), Stats: stats,
		FinishedAt: sql.NullTime{Time: c.now(), Valid: true}}); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	detail := Details(res)
	detail["verify_id"], detail["trigger"], detail["status"] = id, protocol.MonitorTriggerImctl, res.Status()
	detail["os_user"], detail["host"] = osUser, host
	c.audit.Record(ctx, auth.AuditEntry{Action: "audit.chain.verify", Role: protocol.AuditActorOps, Summary: "校验哈希链：" + res.Msg(), Detail: detail})
	return res, nil
}

// Details 按 JSON 的字段把 v 换成 map。
func Details(v any) map[string]any {
	out := map[string]any{}
	raw, _ := json.Marshal(v)
	_ = json.Unmarshal(raw, &out)
	return out
}
