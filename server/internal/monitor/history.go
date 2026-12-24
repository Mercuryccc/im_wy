package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 在线人数曲线：每 5 分钟采样一次，在 Redis 里按天存每小时的峰值，保留 8 天。丢了只影响曲线。

const (
	sampleEvery = 5 * time.Minute
	sampleKeep  = 9 * 24 * time.Hour // 按天存，多留一天
	sampleKey   = "monitor:online:"  // 后面是日期（UTC）
)

// peaks 是一天里每小时的峰值：小时（UTC）→ 在线人数、在线终端数。
type peaks map[int][2]int64

func hourOf(t time.Time) time.Time { return t.UTC().Truncate(time.Hour) }

func (s *Service) loadPeaks(ctx context.Context, day time.Time) (peaks, error) {
	key := sampleKey + day.Format(time.DateOnly)
	raw, ok, err := s.Redis.Get(ctx, key)
	if err != nil || !ok {
		return peaks{}, err
	}
	p := peaks{}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return peaks{}, fmt.Errorf("%s：%w", key, err)
	}
	return p, nil
}

// sample 每 5 分钟记一次在线人数，并算出今天的峰值。
func (s *Service) sample(ctx context.Context, v *protocol.MonitorOverview, now time.Time) error {
	v.Online.PeakUsersToday = v.Online.Users
	hour := hourOf(now)
	if slot := now.Truncate(sampleEvery); !slot.Equal(s.sampled) {
		p, err := s.loadPeaks(ctx, hour)
		if err != nil {
			return err
		}
		old := p[hour.Hour()]
		p[hour.Hour()] = [2]int64{max(old[0], v.Online.Users), max(old[1], v.Online.Devices)}
		raw, err := json.Marshal(p)
		if err == nil {
			err = s.Redis.Set(ctx, sampleKey+hour.Format(time.DateOnly), string(raw), sampleKeep)
		}
		if err != nil {
			return err
		}
		s.sampled = slot
	}
	points, err := s.peaksSince(ctx, hourOf(midnight(now)), hour)
	for _, p := range points {
		v.Online.PeakUsersToday = max(v.Online.PeakUsersToday, p.PeakUsers)
	}
	return err
}

// peaksSince 是从 first 到 last（都是整点，含）每小时的峰值，没有记录的是 0。出错时也返回全部小时，读不到的是 0。
func (s *Service) peaksSince(ctx context.Context, first, last time.Time) ([]protocol.MonitorOnlinePoint, error) {
	out := []protocol.MonitorOnlinePoint{}
	var p peaks
	var day string
	var failed error
	for h := first; !h.After(last); h = h.Add(time.Hour) {
		if d := h.Format(time.DateOnly); d != day && failed == nil { // Redis 停着时不必每天都等一次
			p, failed = s.loadPeaks(ctx, h)
			day = d
		}
		n := p[h.Hour()]
		out = append(out, protocol.MonitorOnlinePoint{At: h, PeakUsers: n[0], PeakDevices: n[1]})
	}
	return out, failed
}

// OnlineHistory 是最近几小时逐小时的在线峰值和消息数，最后一项是现在这一小时。
func (s *Service) OnlineHistory(ctx context.Context, q protocol.MonitorOnlineHistoryRequest) (*protocol.MonitorOnlineHistoryResponse, error) {
	if q.Hours == 0 {
		q.Hours = 24
	}
	if q.Hours < 1 || q.Hours > 168 {
		return nil, invalid("hours", "out_of_range")
	}
	last := hourOf(s.Now())
	first := last.Add(-time.Duration(q.Hours-1) * time.Hour)
	items, err := s.peaksSince(ctx, first, last)
	if err != nil { // Redis 停着：人数按 0 给，消息数照常
		s.Log.WarnContext(ctx, "读在线人数的曲线失败", "err", err)
	}
	rows, err := s.q.MessagesByHour(ctx, db.MessagesByHourParams{Since: first})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.Hour >= 0 && int(r.Hour) < len(items) {
			items[r.Hour].Messages = r.N
		}
	}
	return &protocol.MonitorOnlineHistoryResponse{Items: items}, nil
}

// Events 是最近事件，从新到旧。
func (s *Service) Events(ctx context.Context, q protocol.MonitorEventListRequest) (*protocol.MonitorEventListResponse, error) {
	if q.Days == 0 {
		q.Days = 7
	}
	if q.Days < 1 || q.Days > 30 {
		return nil, invalid("days", "out_of_range")
	}
	_, limit, err := window("", q.Limit)
	if err != nil {
		return nil, err
	}
	since := s.Now().UTC().AddDate(0, 0, -q.Days)
	items, err := s.jobEvents(ctx, since, limit)
	if err != nil {
		return nil, err
	}
	alerts, err := s.alertEvents(ctx, since, limit)
	if err != nil {
		return nil, err
	}
	stored, err := s.storedEvents(ctx, since, limit)
	if err != nil {
		return nil, err
	}
	items = append(append(items, alerts...), stored...)
	slices.SortStableFunc(items, func(a, b protocol.MonitorEvent) int { return b.At.Compare(a.At) })
	return &protocol.MonitorEventListResponse{Items: items[:min(len(items), limit)]}, nil
}

// jobEvents 是定时任务的结束，直接从运行记录里取。
func (s *Service) jobEvents(ctx context.Context, since time.Time, limit int) ([]protocol.MonitorEvent, error) {
	rows, err := s.q.FinishedJobRuns(ctx, db.FinishedJobRunsParams{FinishedAt: nullTime(since), Limit: int32(limit)}) //nolint:gosec // 不超过 pageMax
	if err != nil {
		return nil, err
	}
	out := make([]protocol.MonitorEvent, 0, len(rows))
	for _, r := range rows {
		ev := protocol.MonitorEvent{At: r.FinishedAt.Time, Source: protocol.MonitorEventJob, Tone: "ok", Title: s.label(r.Kind) + "完成", Detail: r.Summary}
		switch r.Status {
		case protocol.MonitorRunPartial:
			ev.Tone, ev.Title = "warn", s.label(r.Kind)+"没有全部完成"
		case protocol.MonitorRunFailed:
			ev.Tone, ev.Title = "bad", s.label(r.Kind)+"失败"
			ev.Detail = strings.Join(slices.DeleteFunc([]string{r.Summary, r.Error}, func(s string) bool { return s == "" }), "；")
		}
		out = append(out, ev)
	}
	return out, nil
}
