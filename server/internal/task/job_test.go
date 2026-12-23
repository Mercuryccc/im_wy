package task

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/kv/kvtest"
	"im/server/internal/protocol"
)

var cst = time.FixedZone("CST", 8*3600)

func at(day, hh, mm, ss int) time.Time { return time.Date(2026, 12, day, hh, mm, ss, 0, cst) }

func TestParseClockAndNextRun(t *testing.T) {
	for _, bad := range []string{"", "1:00", "24:00", "01:60", "ab:cd", "0100"} {
		if _, _, err := parseClock(bad); err == nil {
			t.Errorf("parseClock(%q) 应报错", bad)
		}
	}
	s := &Scheduler{loc: cst}
	j := Job{At: "01:00"}
	if next, ok := s.NextRun(j, at(21, 0, 30, 0)); !ok || !next.Equal(at(21, 1, 0, 0)) {
		t.Errorf("01:00 前 = %v", next)
	}
	if next, _ := s.NextRun(j, at(21, 1, 0, 0)); !next.Equal(at(22, 1, 0, 0)) {
		t.Errorf("01:00 整 = %v", next)
	}
	if _, ok := s.NextRun(Job{}, at(21, 0, 0, 0)); ok {
		t.Error("不定时的任务没有下一次")
	}
	if due, ok := s.lastDue("01:00", at(21, 0, 30, 0)); ok || !due.Equal(at(20, 1, 0, 0)) {
		t.Errorf("超过补跑时限 = %v %v", due, ok)
	}
	if due, ok := s.lastDue("23:00", at(21, 4, 0, 0)); !ok || !due.Equal(at(20, 23, 0, 0)) {
		t.Errorf("跨天补跑 = %v %v", due, ok)
	}
}

type jobEnv struct {
	*env
	reg    *Registry
	sched  *Scheduler
	clock  time.Time
	unlock func()
}

func newJobEnv(t *testing.T, reg *Registry) *jobEnv {
	t.Helper()
	e := newEnv(t, JobKind.Queue)
	kvc, rdb := kvtest.New(t)
	je := &jobEnv{env: e, reg: reg}
	je.sched = NewScheduler(e.db, kvc, reg, nil, nil)
	je.sched.loc = cst
	je.sched.now = func() time.Time { return je.clock }
	// 测试里连着检查，不等调度锁过期。
	je.unlock = func() { _ = rdb.Del(context.Background(), kvc.Key("task:scheduler")).Err() }
	return je
}

func (je *jobEnv) tickAt(t *testing.T, now time.Time) {
	t.Helper()
	je.unlock()
	je.clock = now
	if err := je.sched.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (je *jobEnv) runs(t *testing.T, kind string) []db.JobRun {
	t.Helper()
	rows, err := je.db.Query("SELECT id FROM job_runs WHERE kind = ? ORDER BY id", kind)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []db.JobRun
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		r, err := db.New(je.db).GetJobRun(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// 定时任务到点投递一次、同一天不重复、错过超过时限的不补；im-worker 执行后写回运行记录。
func TestScheduledJobs(t *testing.T) {
	var daily, fail atomic.Int32
	reg := NewRegistry()
	reg.AddJob(Job{Kind: "t_daily", Label: "每日", At: "01:00", Run: func(ctx context.Context, r *JobRun) (Result, error) {
		daily.Add(1)
		if r.Trigger != protocol.MonitorTriggerSchedule || r.ScheduledFor.IsZero() {
			return Result{}, errors.New("运行信息不对")
		}
		if err := r.SetProgress(ctx, 150); err != nil {
			return Result{}, err
		}
		return Result{Summary: "完成", Stats: map[string]any{"n": 3}}, nil
	}})
	reg.AddJob(Job{Kind: "t_off", At: "01:00", Enabled: func(context.Context, time.Time) (bool, error) { return false, nil },
		Run: func(context.Context, *JobRun) (Result, error) { return Result{}, nil }})
	reg.AddJob(Job{Kind: "t_fail", At: "02:00", Run: func(context.Context, *JobRun) (Result, error) {
		fail.Add(1)
		return Result{Summary: "删了一半"}, errors.New("磁盘满了")
	}})
	reg.AddJob(Job{Kind: "t_manual", Run: func(_ context.Context, r *JobRun) (Result, error) {
		return Result{Summary: "部分完成", Partial: true}, nil
	}})
	if qs := reg.Queues(); len(qs) != 1 || qs[0].Name != JobKind.Queue || qs[0].Concurrency != 1 {
		t.Fatalf("job 队列 = %+v", qs)
	}
	je := newJobEnv(t, reg)

	je.tickAt(t, at(21, 0, 59, 50))
	if n := je.count(t, "SELECT COUNT(*) FROM job_runs"); n != 0 {
		t.Fatalf("没到点就投递了 %d 个", n)
	}
	je.tickAt(t, at(21, 1, 0, 5))
	je.tickAt(t, at(21, 1, 0, 35))
	// 另一个调度器（例如主备切换后）在锁丢了时也不会重复投递。
	other := NewScheduler(je.db, je.sched.kv, reg, nil, nil)
	other.loc, other.now = cst, func() time.Time { return at(21, 1, 5, 0) }
	je.unlock()
	if err := other.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if runs := je.runs(t, "t_daily"); len(runs) != 1 || runs[0].ScheduledFor.Time.Format(time.DateOnly) != "2026-12-21" ||
		runs[0].Status != protocol.MonitorRunRunning || runs[0].Trigger != protocol.MonitorTriggerSchedule {
		t.Fatalf("t_daily 的运行记录 = %+v", runs)
	}
	if n := je.count(t, "SELECT COUNT(*) FROM job_runs WHERE kind = 't_off'"); n != 0 {
		t.Error("没开启的任务不应投递")
	}
	// 锁被别人拿着时不动。
	je.unlock()
	if ok, _ := je.sched.kv.SetNX(context.Background(), "task:scheduler", "someone", time.Minute); !ok {
		t.Fatal("抢锁失败")
	}
	je.clock = at(21, 2, 0, 1)
	if err := je.sched.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := je.count(t, "SELECT COUNT(*) FROM job_runs WHERE kind = 't_fail'"); n != 0 {
		t.Error("没抢到锁也投递了")
	}
	je.tickAt(t, at(21, 2, 0, 31))
	// 次日 07:30：01:00 的已超过 6 小时不补，02:00 的还在时限内补跑。
	je.tickAt(t, at(22, 7, 30, 0))
	if n := len(je.runs(t, "t_daily")); n != 1 {
		t.Errorf("超过补跑时限的又投递了：%d 次", n)
	}
	if n := len(je.runs(t, "t_fail")); n != 2 {
		t.Errorf("t_fail 应投递 2 次（当天和次日补跑），实际 %d 次", n)
	}

	// 手动触发。
	ctx := context.Background()
	if _, err := TriggerJob(ctx, je.db, reg, "nope", protocol.MonitorTriggerManual, 9, time.Now()); !errors.Is(err, ErrUnknownJob) {
		t.Errorf("没登记的任务 = %v", err)
	}
	manualID, err := TriggerJob(ctx, je.db, reg, "t_manual", protocol.MonitorTriggerManual, 9, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	je.publishAll(t)
	startWorker(t, NewWorker(je.db, je.conn, je.topo, reg, nil))
	waitFor(t, 20*time.Second, "运行记录都结束", func() bool {
		return je.count(t, "SELECT COUNT(*) FROM job_runs WHERE status = 'running'") == 0
	})
	if daily.Load() != 1 || fail.Load() != 2 {
		t.Errorf("执行次数：t_daily %d、t_fail %d", daily.Load(), fail.Load())
	}
	d := je.runs(t, "t_daily")[0]
	if d.Status != protocol.MonitorRunSucceeded || d.Summary != "完成" || string(d.Stats) != `{"n": 3}` || !d.FinishedAt.Valid || d.Progress.Valid || d.Error != "" {
		t.Errorf("t_daily = %+v（stats %s）", d, d.Stats)
	}
	f := je.runs(t, "t_fail")[0]
	if f.Status != protocol.MonitorRunFailed || f.Error != "磁盘满了" || f.Summary != "删了一半" || string(f.Stats) != "{}" {
		t.Errorf("t_fail = %+v", f)
	}
	m, err := db.New(je.db).GetJobRun(ctx, manualID)
	if err != nil || m.Status != protocol.MonitorRunPartial || m.Trigger != protocol.MonitorTriggerManual || m.OperatorID.Int64 != 9 || m.ScheduledFor.Valid {
		t.Errorf("手动触发 = %+v %v", m, err)
	}
	// 失败的定时任务不重试，也不进死信。
	if n := je.count(t, "SELECT COUNT(*) FROM dead_tasks"); n != 0 {
		t.Errorf("死信 %d 条", n)
	}
}

// 每天 05:00 后清理一次任务数据：30 天前的 task_done、30 天前处理的死信、180 天前的运行记录。
func TestDailyCleanup(t *testing.T) {
	je := newJobEnv(t, NewRegistry())
	ctx := context.Background()
	now := at(21, 5, 0, 10).UTC()
	old := func(d int) time.Time { return now.Add(-time.Duration(d) * 24 * time.Hour) }
	q := db.New(je.db)
	for i, ts := range []time.Time{old(31), old(29)} {
		id := NewID()
		if err := q.InsertTaskDone(ctx, db.InsertTaskDoneParams{TaskID: id[:], Kind: "k", DoneAt: ts}); err != nil {
			t.Fatal(i, err)
		}
	}
	for i, r := range []struct {
		status  string
		handled time.Time
	}{{"discarded", old(31)}, {"requeued", old(29)}, {"pending", time.Time{}}} {
		id := NewID()
		if err := q.InsertDeadTask(ctx, db.InsertDeadTaskParams{Queue: "q", TaskKind: "k", TaskID: id[:], Payload: []byte("{}"),
			Attempts: 5, FirstFailedAt: old(60), DeadAt: old(60)}); err != nil {
			t.Fatal(i, err)
		}
		if r.status != "pending" {
			if _, err := je.db.Exec("UPDATE dead_tasks SET status = ?, handled_at = ? WHERE task_id = ?", r.status, r.handled, id[:]); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, r := range []struct {
		status  string
		started time.Time
	}{{"succeeded", old(181)}, {"failed", old(179)}, {"running", old(200)}} {
		if _, err := je.db.Exec("INSERT INTO job_runs (kind, `trigger`, status, started_at, stats) VALUES ('k', 'schedule', ?, ?, JSON_OBJECT())", r.status, r.started); err != nil {
			t.Fatal(err)
		}
	}
	var extra atomic.Int32
	je.sched.AddCleanup("extra", func(context.Context, time.Time) (int64, error) { extra.Add(1); return 0, nil })

	je.tickAt(t, at(21, 4, 59, 0))
	if n := je.count(t, "SELECT COUNT(*) FROM task_done"); n != 2 {
		t.Fatalf("05:00 前不清理：task_done %d", n)
	}
	je.tickAt(t, at(21, 5, 0, 10))
	if a, b, c := je.count(t, "SELECT COUNT(*) FROM task_done"), je.count(t, "SELECT COUNT(*) FROM dead_tasks"), je.count(t, "SELECT COUNT(*) FROM job_runs"); a != 1 || b != 2 || c != 2 {
		t.Errorf("清理后：task_done %d（应 1）、dead_tasks %d（应 2）、job_runs %d（应 2）", a, b, c)
	}
	if extra.Load() != 1 {
		t.Errorf("登记的清理调用 %d 次", extra.Load())
	}
	// 当天只清理一次。
	je.tickAt(t, at(21, 9, 0, 0))
	if extra.Load() != 1 {
		t.Errorf("当天又清理了：%d 次", extra.Load())
	}
	var running sql.NullString
	_ = je.db.QueryRow("SELECT status FROM job_runs WHERE status = 'running'").Scan(&running)
	if running.String != "running" {
		t.Error("运行中的记录不应清理")
	}
}
