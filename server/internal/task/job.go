package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

// 定时任务（docs/api/http/monitor.md「定时任务」）。每次运行先写一条运行记录（job_runs，状态 running），
// 同一事务里投递一个 task.job 任务；im-worker 取到后执行登记的 Job.Run，把结果写回运行记录。
// 定时（Scheduler）、后台手动和 imctl 触发（TriggerJob）都走这条路。
//
// Job.Run 中途失败不重试（运行记录为 failed 或 partial，等下一次）；im-worker 被杀时任务重新投递，Run 会再执行一次，
// 所以 Run 要做到重复执行无害（各任务按截止时间等幂等）。im-worker 停止时 Run 只是在等的，返回 ErrStopped，也这样重新执行。

// Job 是一种定时任务。
type Job struct {
	// Kind 是任务类型，如 retention；运行记录里的 kind。
	Kind string
	// Label 是中文名，如“保留期清理”。
	Label string
	// At 是每天运行的时间（服务器本地时间，"01:00"）；为空表示不定时，只由手动或 imctl 触发。
	At string
	// Enabled 返回定在 due 的这一次要不要运行（例如保留期没开启时不运行）；为空表示总是运行。只影响定时触发。
	// 错过的定时会补跑，所以 due 可能是几小时以前。
	Enabled func(ctx context.Context, due time.Time) (bool, error)
	// Run 执行一次。返回错误时运行记录为 failed；Result.Partial 为 true 时为 partial。
	Run func(ctx context.Context, r *JobRun) (Result, error)
}

// Result 是一次运行的结果。
type Result struct {
	Summary string         // 一句话结果，如“删除消息 12,031 条、文件 418 个”
	Stats   map[string]any // 各项数字，键见 monitor.md「定时任务」
	Partial bool           // 有对象处理失败，下次继续
}

// JobRun 是交给 Job.Run 的一次运行。
type JobRun struct {
	ID           int64
	Kind         string
	Trigger      string    // protocol.MonitorTriggerSchedule、Manual、Imctl
	OperatorID   int64     // 手动触发的人，其他为 0
	ScheduledFor time.Time // 定时触发对应的日期（UTC 0 点表示的本地日期），其他为零值
	// Stats 是上一次执行用 Save 存下的 JSON：im-worker 中途停了、任务重新执行时接着数。第一次执行时为 {}。
	Stats []byte

	db *sql.DB
}

// NewJobRun 返回运行记录 id 对应的一次运行。平时由 task.job 的处理函数建，别的模块只在测试自己的 Job.Run 时用。
func NewJobRun(sqlDB *sql.DB, id int64) *JobRun { return &JobRun{ID: id, db: sqlDB} }

// SetProgress 记下进度百分比（0–100），后台的运行记录里显示。
func (r *JobRun) SetProgress(ctx context.Context, pct int) error {
	pct = min(max(pct, 0), 100)
	return db.New(r.db).SetJobRunProgress(ctx, db.SetJobRunProgressParams{
		Progress: sql.NullInt32{Int32: int32(pct), Valid: true}, //nolint:gosec // 已限制在 0–100
		ID:       r.ID,
	})
}

// Save 在 q 的事务里存下到这时为止的各项数字。删数据的任务每批都存：中途停了重新执行时，已经删掉的才不会漏记。
func (r *JobRun) Save(ctx context.Context, q *db.Queries, stats map[string]any) error {
	b, err := json.Marshal(stats)
	if err != nil {
		return err
	}
	return q.SetJobRunStats(ctx, db.SetJobRunStatsParams{Stats: b, ID: r.ID})
}

// JobKind 是执行定时任务的任务类型，队列 job。
var JobKind = Kind{
	Name:    "task.job",
	Queue:   "job",
	Summary: func(p []byte) string { return "运行记录 " + string(p) },
}

// JobTimeout 是一次定时任务最长的运行时间；超过算失败，下次再运行。
const JobTimeout = 6 * time.Hour

type jobPayload struct {
	RunID int64 `json:"run_id"`
}

// ErrUnknownJob 是没有登记的定时任务类型。
var ErrUnknownJob = errors.New("没有登记的定时任务")

// AddJob 登记一种定时任务；第一次登记时一并登记 job 队列（并发 1，一次只跑一个定时任务）。
func (r *Registry) AddJob(j Job) {
	if j.Kind == "" || j.Run == nil {
		panic(fmt.Sprintf("task: 定时任务不完整：%+v", j))
	}
	if j.At != "" {
		if _, _, err := parseClock(j.At); err != nil {
			panic("task: 定时任务 " + j.Kind + " 的时间不对：" + j.At)
		}
	}
	if r.jobs == nil {
		r.jobs = map[string]Job{}
		// 队列的超时比 JobTimeout 长，Run 超时后还来得及写回运行记录。
		r.AddQueue(QueueConfig{Name: JobKind.Queue, Label: "定时任务", Concurrency: 1, Timeout: JobTimeout + 10*time.Minute})
		r.Handle(JobKind, r.runJob)
	}
	if _, ok := r.jobs[j.Kind]; ok {
		panic("task: 定时任务重复登记：" + j.Kind)
	}
	r.jobs[j.Kind] = j
	r.jobOrder = append(r.jobOrder, j.Kind)
}

// Jobs 返回登记的定时任务，按登记顺序。
func (r *Registry) Jobs() []Job {
	out := make([]Job, 0, len(r.jobOrder))
	for _, k := range r.jobOrder {
		out = append(out, r.jobs[k])
	}
	return out
}

// TriggerJob 立即运行一次定时任务（后台手动或 imctl），返回运行记录 ID。提交后调 Publisher.Kick 可以马上投递。
func TriggerJob(ctx context.Context, sqlDB *sql.DB, reg *Registry, kind, trigger string, operatorID int64, now time.Time) (int64, error) {
	if _, ok := reg.jobs[kind]; !ok {
		return 0, fmt.Errorf("%w：%s", ErrUnknownJob, kind)
	}
	id, _, err := startJob(ctx, sqlDB, kind, trigger, operatorID, time.Time{}, now)
	return id, err
}

// startJob 在一个事务里写运行记录并投递任务。定时触发（scheduledFor 非零）时同一天已投递过则返回 ok=false。
func startJob(ctx context.Context, sqlDB *sql.DB, kind, trigger string, operatorID int64, scheduledFor, now time.Time) (id int64, ok bool, err error) {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()
	id, err = db.New(tx).InsertJobRun(ctx, db.InsertJobRunParams{
		Kind:         kind,
		Trigger:      trigger,
		OperatorID:   sql.NullInt64{Int64: operatorID, Valid: operatorID != 0},
		ScheduledFor: sql.NullTime{Time: scheduledFor, Valid: !scheduledFor.IsZero()},
		StartedAt:    now.UTC(),
	})
	if err != nil {
		if mysql.IsDuplicateKey(err) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("写运行记录：%w", err)
	}
	if _, err := Enqueue(ctx, tx, JobKind, jobPayload{RunID: id}, now); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// runJob 是 task.job 的处理函数。
func (r *Registry) runJob(ctx context.Context, t *Task) error {
	var p jobPayload
	if err := t.Decode(&p); err != nil {
		return err
	}
	q := db.New(t.db)
	row, err := q.GetJobRun(ctx, p.RunID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // 运行记录已被清理
	} else if err != nil {
		return err
	}
	if row.Status != protocol.MonitorRunRunning {
		return nil // 已经运行完
	}
	now := time.Now().UTC()
	if err := q.StartJobRun(ctx, db.StartJobRunParams{StartedAt: now, ID: row.ID}); err != nil {
		return err
	}

	status, res, errText := protocol.MonitorRunSucceeded, Result{}, ""
	job, ok := r.jobs[row.Kind]
	if !ok {
		status, errText = protocol.MonitorRunFailed, ErrUnknownJob.Error()
	} else {
		run := &JobRun{ID: row.ID, Kind: row.Kind, Trigger: row.Trigger, OperatorID: row.OperatorID.Int64, Stats: row.Stats, db: t.db}
		if row.ScheduledFor.Valid {
			run.ScheduledFor = row.ScheduledFor.Time
		}
		jctx, cancel := context.WithTimeout(ctx, JobTimeout)
		res, err = callJob(jctx, job, run)
		cancel()
		switch {
		case errors.Is(err, ErrStopped):
			return err
		case err != nil:
			status, errText = protocol.MonitorRunFailed, truncate(err.Error(), 1000)
		case res.Partial:
			status = protocol.MonitorRunPartial
		}
	}
	stats := res.Stats
	if stats == nil {
		stats = map[string]any{}
	}
	b, err := json.Marshal(stats)
	if err != nil {
		b, errText = []byte("{}"), truncate("统计结果不能序列化："+err.Error(), 1000)
	}
	tx, err := t.Tx(ctx)
	if err != nil {
		return err
	}
	return db.New(tx).FinishJobRun(ctx, db.FinishJobRunParams{
		Status:     status,
		FinishedAt: sql.NullTime{Time: time.Now().UTC(), Valid: true},
		Summary:    truncate(res.Summary, 500),
		Stats:      b,
		Error:      errText,
		ID:         row.ID,
	})
}

// callJob 运行 Job.Run，把 panic 变成错误。
func callJob(ctx context.Context, j Job, r *JobRun) (res Result, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("运行时 panic：%v", p)
		}
	}()
	return j.Run(ctx, r)
}
