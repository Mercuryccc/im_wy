package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// DeadTasks 列出死信，从新到旧，默认只列待处理的。
func (s *Service) DeadTasks(ctx context.Context, q protocol.MonitorDeadTaskListRequest) (*protocol.MonitorDeadTaskListResponse, error) {
	if q.Status == "" {
		q.Status = protocol.MonitorDeadPending
	}
	if !slices.Contains([]string{protocol.MonitorDeadPending, protocol.MonitorDeadRequeued, protocol.MonitorDeadDiscarded}, q.Status) {
		return nil, invalid("status", "invalid")
	}
	from, limit, err := window(q.Cursor, q.Limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.PageDeadTasks(ctx, db.PageDeadTasksParams{Status: q.Status, Queue: q.Queue, CursorAt: from.time(), CursorID: from.ID, Limit: int32(limit) + 1}) //nolint:gosec // 不超过 pageMax
	if err != nil {
		return nil, err
	}
	pending, err := s.q.CountPendingDeadByQueue(ctx)
	if err != nil {
		return nil, err
	}
	resp := &protocol.MonitorDeadTaskListResponse{Items: []protocol.MonitorDeadTask{}, PendingByQueue: []protocol.MonitorCount{}}
	rows, resp.NextCursor = cut(rows, limit, func(r db.PageDeadTasksRow) position { return after(r.DeadAt, r.ID) })
	for _, r := range rows {
		it := protocol.MonitorDeadTask{ID: r.ID, Queue: r.Queue, TaskKind: r.TaskKind, Summary: r.Summary, Attempts: int(r.Attempts), LastError: r.LastError,
			FirstFailedAt: r.FirstFailedAt, DeadAt: r.DeadAt, Status: r.Status, HandledAt: timePtr(r.HandledAt)}
		if r.HandledBy.Valid {
			it.HandledBy = &protocol.UserRef{ID: r.HandledBy.Int64, DisplayName: r.Handler}
		}
		resp.Items = append(resp.Items, it)
	}
	for _, p := range pending {
		resp.PendingByQueue = append(resp.PendingByQueue, protocol.MonitorCount{Key: p.Queue, Count: p.N})
	}
	slices.SortFunc(resp.PendingByQueue, func(a, b protocol.MonitorCount) int {
		if a.Key < b.Key {
			return -1
		}
		return 1
	})
	return resp, nil
}

// Requeue 把死信按原来的任务重新投递。
func (s *Service) Requeue(ctx context.Context, a Actor, req protocol.MonitorDeadTaskActionRequest) (any, error) {
	return s.handleDead(ctx, a, req, "admin.dead_task.requeue", "重新投递失败的后台任务", func(act task.DeadAction) (int, int, error) {
		return task.Requeue(ctx, s.DB, s.Topology, s.Registry, act, a.UserID, s.Now())
	})
}

// Discard 放弃死信，只标记，不再处理。
func (s *Service) Discard(ctx context.Context, a Actor, req protocol.MonitorDeadTaskActionRequest) (any, error) {
	return s.handleDead(ctx, a, req, "admin.dead_task.discard", "放弃失败的后台任务", func(act task.DeadAction) (int, int, error) {
		return task.Discard(ctx, s.DB, act, a.UserID, s.Now())
	})
}

func (s *Service) handleDead(ctx context.Context, a Actor, req protocol.MonitorDeadTaskActionRequest, action, what string,
	run func(task.DeadAction) (done, skipped int, err error)) (any, error) {
	rounds := 1
	detail := map[string]any{"ids": req.IDs}
	if req.Queue != "" { // 一次最多 500 条；按开始时的条数算要几次，刚投递出去又失败的不会来回处理
		detail = map[string]any{"queue": req.Queue}
		pending, err := s.q.CountPendingDeadByQueue(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range pending {
			if p.Queue == req.Queue {
				rounds = int(p.N+task.MaxDeadAction-1) / task.MaxDeadAction
			}
		}
	}
	var resp protocol.MonitorDeadTaskActionResponse
	var failed error
	for range rounds {
		done, skipped, err := run(task.DeadAction{IDs: req.IDs, Queue: req.Queue})
		if errors.Is(err, task.ErrInvalidDeadAction) {
			return nil, invalid("ids", "ids_or_queue")
		} else if err != nil {
			failed = err
			break
		}
		if resp.Done, resp.Skipped = resp.Done+done, resp.Skipped+skipped; done == 0 {
			break // 剩下的都处理不了，再来也一样
		}
	}
	if resp.Done > 0 || failed == nil { // 中途出错时，前面几批已经生效，照样记日志
		detail["done"], detail["skipped"] = resp.Done, resp.Skipped
		s.Auditor.Record(ctx, auth.AuditEntry{Action: action, ActorID: a.UserID, Role: protocol.AuditActorSysadmin, IP: a.IP,
			Summary: fmt.Sprintf("%s %d 个", what, resp.Done), Detail: detail})
		s.Kick()
	}
	if failed != nil {
		return nil, failed
	}
	return resp, nil
}

// Jobs 列出定时任务的运行记录，从新到旧。
func (s *Service) Jobs(ctx context.Context, q protocol.MonitorJobListRequest) (*protocol.MonitorJobListResponse, error) {
	if !slices.Contains([]string{"", protocol.MonitorRunRunning, protocol.MonitorRunSucceeded, protocol.MonitorRunPartial, protocol.MonitorRunFailed}, q.Status) {
		return nil, invalid("status", "invalid")
	}
	from, limit, err := window(q.Cursor, q.Limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.PageJobRuns(ctx, db.PageJobRunsParams{Kind: q.Kind, Status: q.Status, CursorAt: from.time(), CursorID: from.ID, Limit: int32(limit) + 1}) //nolint:gosec // 不超过 pageMax
	if err != nil {
		return nil, err
	}
	resp := &protocol.MonitorJobListResponse{Items: []protocol.MonitorJobRun{}}
	rows, resp.NextCursor = cut(rows, limit, func(r db.JobRun) position { return after(r.StartedAt, r.ID) })
	for _, r := range rows {
		it, err := s.run(r)
		if err != nil {
			return nil, err
		}
		resp.Items = append(resp.Items, *it)
	}
	return resp, nil
}

// label 是定时任务的中文名，没有登记的就用类型本身。
func (s *Service) label(kind string) string {
	for _, j := range s.Registry.Jobs() {
		if j.Kind == kind {
			return j.Label
		}
	}
	return kind
}

// run 把一条运行记录换成接口里的样子。
func (s *Service) run(r db.JobRun) (*protocol.MonitorJobRun, error) {
	v := &protocol.MonitorJobRun{ID: r.ID, Kind: r.Kind, Label: s.label(r.Kind), Trigger: r.Trigger, Status: r.Status, StartedAt: r.StartedAt,
		FinishedAt: timePtr(r.FinishedAt), Summary: r.Summary, Error: r.Error}
	if r.Progress.Valid {
		n := int(r.Progress.Int32)
		v.Progress = &n
	}
	if err := json.Unmarshal(r.Stats, &v.Stats); err != nil {
		return nil, fmt.Errorf("运行记录 %d 的 stats：%w", r.ID, err)
	}
	return v, nil
}

// lastRuns 是每种定时任务最近的一次运行。
func (s *Service) lastRuns(ctx context.Context) (map[string]*protocol.MonitorJobRun, error) {
	rows, err := s.q.LastJobRuns(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]*protocol.MonitorJobRun{}
	for _, r := range rows {
		if out[r.Kind], err = s.run(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Schedules 列出全部定时任务的计划和最近一次运行。
func (s *Service) Schedules(ctx context.Context) (*protocol.MonitorJobScheduleListResponse, error) {
	last, err := s.lastRuns(ctx)
	if err != nil {
		return nil, err
	}
	resp := &protocol.MonitorJobScheduleListResponse{Items: []protocol.MonitorJobSchedule{}}
	for _, j := range s.Registry.Jobs() {
		it := protocol.MonitorJobSchedule{Kind: j.Kind, Label: j.Label, Schedule: "每天 " + j.At, Enabled: true, LastRun: last[j.Kind]}
		next, daily := task.NextRun(j, s.Now())
		if !daily {
			it.Schedule = "不定时，在服务器上用 imctl 触发"
		} else if j.Enabled != nil {
			if it.Enabled, err = j.Enabled(ctx, next); err != nil {
				return nil, fmt.Errorf("定时任务 %s：%w", j.Kind, err)
			}
		}
		if daily && it.Enabled {
			at := next.UTC()
			it.NextRunAt = &at
		}
		resp.Items = append(resp.Items, it)
	}
	return resp, nil
}
