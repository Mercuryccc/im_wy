package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// 调度设置。
const (
	scheduleTick   = 30 * time.Second // 多久检查一次
	scheduleLock   = 25 * time.Second // 调度锁的有效期，短于检查间隔，持有者退出后下一次检查别人能拿到
	catchUpWindow  = 6 * time.Hour    // 错过的定时（im-worker 停着、主备切换）在多久内补跑（待确认）
	cleanupAt      = "05:00"          // 每天清理任务数据的时间，避开 01:00 保留期清理和 02:00 备份
	taskDoneKeep   = 30 * 24 * time.Hour
	deadTasksKeep  = 30 * 24 * time.Hour
	jobRunsKeep    = 180 * 24 * time.Hour
	cleanupKeyTTL  = 36 * time.Hour
	cleanupBatches = 100 // 每张表每天最多删的批数（每批 5000 行），删不完的次日继续
)

// Cleanup 是每天顺带执行的清理（docs/api/http/monitor.md：告警表、死信表、运行记录表的清理由 task 模块每天顺带执行），
// 返回删除的行数。不写运行记录和操作日志。
type Cleanup func(ctx context.Context, now time.Time) (int64, error)

// Scheduler 按时投递定时任务，并每天清理任务数据。im-worker 里运行。
//
// 只在主机上运行一份：每次检查先抢 Redis 锁；即使锁丢了（Redis 重启），job_runs 的 (kind, scheduled_for)
// 唯一键也保证同一天只投递一次。主备切换后新主机上的调度器接着检查，错过不超过 6 小时的会补跑。
type Scheduler struct {
	db       *sql.DB
	kv       *kv.Client
	reg      *Registry
	kick     func()
	log      *slog.Logger
	loc      *time.Location
	now      func() time.Time
	owner    string
	cleanups map[string]Cleanup
	order    []string
}

// NewScheduler 返回调度器，用 Run 启动。kick 在投递了任务后调用（一般是 Publisher.Kick），可空。
// 时间按服务器本地时区（容器的 TZ）计算。
func NewScheduler(sqlDB *sql.DB, kvc *kv.Client, reg *Registry, kick func(), log *slog.Logger) *Scheduler {
	if log == nil {
		log = slog.Default()
	}
	if kick == nil {
		kick = func() {}
	}
	host, _ := os.Hostname()
	s := &Scheduler{
		db: sqlDB, kv: kvc, reg: reg, kick: kick, log: log, loc: time.Local, now: time.Now,
		owner: host + ":" + NewID().String(), cleanups: map[string]Cleanup{},
	}
	s.AddCleanup("task_done", func(ctx context.Context, now time.Time) (int64, error) {
		return db.New(sqlDB).DeleteTaskDoneBefore(ctx, now.Add(-taskDoneKeep))
	})
	s.AddCleanup("dead_tasks", func(ctx context.Context, now time.Time) (int64, error) {
		return db.New(sqlDB).DeleteHandledDeadTasksBefore(ctx, sql.NullTime{Time: now.Add(-deadTasksKeep), Valid: true})
	})
	s.AddCleanup("job_runs", func(ctx context.Context, now time.Time) (int64, error) {
		return db.New(sqlDB).DeleteJobRunsBefore(ctx, now.Add(-jobRunsKeep))
	})
	return s
}

// AddCleanup 登记一项每天的清理，例如告警表（「保留期清理、后台任务与监控告警」）。f 每次删一批，返回删除的行数；
// 删到 0 为止，每天最多 100 批。
func (s *Scheduler) AddCleanup(name string, f Cleanup) {
	if _, ok := s.cleanups[name]; !ok {
		s.order = append(s.order, name)
	}
	s.cleanups[name] = f
}

// Run 每 30 秒检查一次，直到 ctx 结束。
func (s *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(scheduleTick)
	defer t.Stop()
	for {
		if err := s.tick(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("定时任务调度失败，下次再试", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// tick 检查一次：抢到锁的才投递到点的定时任务和执行清理。
func (s *Scheduler) tick(ctx context.Context) error {
	ok, err := s.kv.SetNX(ctx, "task:scheduler", s.owner, scheduleLock)
	if err != nil {
		return fmt.Errorf("抢调度锁：%w", err)
	}
	if !ok {
		return nil
	}
	now := s.now()
	var errs []error
	for _, j := range s.reg.Jobs() {
		if err := s.schedule(ctx, j, now); err != nil {
			errs = append(errs, fmt.Errorf("%s：%w", j.Kind, err))
		}
	}
	if err := s.cleanup(ctx, now); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// schedule 在 j 到点（且没超过补跑时限）时投递当天的运行。
func (s *Scheduler) schedule(ctx context.Context, j Job, now time.Time) error {
	if j.At == "" {
		return nil
	}
	due, ok := s.lastDue(j.At, now)
	if !ok {
		return nil
	}
	if j.Enabled != nil {
		on, err := j.Enabled(ctx, due)
		if err != nil || !on {
			return err
		}
	}
	day := time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, time.UTC)
	id, started, err := startJob(ctx, s.db, j.Kind, protocol.MonitorTriggerSchedule, 0, day, now)
	if err != nil || !started {
		return err
	}
	s.log.Info("投递定时任务", "kind", j.Kind, "run_id", id, "scheduled_for", day.Format(time.DateOnly))
	s.kick()
	return nil
}

// lastDue 返回最近一个已到的定时时刻（本地时间）；超过补跑时限时 ok 为 false。
func (s *Scheduler) lastDue(at string, now time.Time) (time.Time, bool) {
	h, m, err := parseClock(at)
	if err != nil {
		return time.Time{}, false
	}
	local := now.In(s.loc)
	due := time.Date(local.Year(), local.Month(), local.Day(), h, m, 0, 0, s.loc)
	if local.Before(due) {
		due = time.Date(local.Year(), local.Month(), local.Day()-1, h, m, 0, 0, s.loc)
	}
	return due, now.Sub(due) < catchUpWindow
}

// cleanup 每天 05:00 之后执行一次登记的清理。用 Redis 记当天已执行；记录丢了会再执行一次，删除重复执行无害。
func (s *Scheduler) cleanup(ctx context.Context, now time.Time) error {
	due, ok := s.lastDue(cleanupAt, now)
	if !ok {
		return nil
	}
	first, err := s.kv.SetNX(ctx, "task:cleanup:"+due.Format(time.DateOnly), s.owner, cleanupKeyTTL)
	if err != nil || !first {
		return err
	}
	var errs []error
	for _, name := range s.order {
		var total int64
		for range cleanupBatches {
			n, err := s.cleanups[name](ctx, now.UTC())
			if err != nil {
				errs = append(errs, fmt.Errorf("清理 %s：%w", name, err))
				break
			}
			total += n
			if n == 0 {
				break
			}
		}
		if total > 0 {
			s.log.Info("清理任务数据", "table", name, "deleted", total)
		}
	}
	return errors.Join(errs...)
}

// parseClock 解析 "HH:MM"。
func parseClock(s string) (h, m int, err error) {
	hs, ms, ok := strings.Cut(s, ":")
	if ok && len(hs) == 2 && len(ms) == 2 {
		h, err1 := strconv.Atoi(hs)
		m, err2 := strconv.Atoi(ms)
		if err1 == nil && err2 == nil && h >= 0 && h < 24 && m >= 0 && m < 60 {
			return h, m, nil
		}
	}
	return 0, 0, fmt.Errorf("时间应为 HH:MM：%q", s)
}

// NextRun 返回定时任务在 now 之后的下一次运行时间（服务器本地时间）；不定时的 ok 为 false。
func NextRun(j Job, now time.Time) (time.Time, bool) { return nextRun(j, now.In(time.Local)) }

func nextRun(j Job, now time.Time) (time.Time, bool) {
	h, m, err := parseClock(j.At)
	if err != nil {
		return time.Time{}, false
	}
	next := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !next.After(now) {
		next = time.Date(now.Year(), now.Month(), now.Day()+1, h, m, 0, 0, now.Location())
	}
	return next, true
}
