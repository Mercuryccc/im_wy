package monitor

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/health"
	"im/server/internal/protocol"
	"im/server/internal/search"
	"im/server/internal/version"
)

const (
	refreshEvery   = 30 * time.Second
	refreshTimeout = 20 * time.Second
)

// Gateway 给出在线终端，由 gateway.Server 实现。
type Gateway interface{ OnlineDevices() []gateway.Identity }

// Versions 判断客户端是不是旧版本，由 client.Release 实现。
type Versions interface {
	Outdated(platform, version string) bool
}

// Redis 是概览用到的 Redis 操作，由 kv.Client 实现。
type Redis interface {
	Memory(ctx context.Context) (used, limit int64, err error)
	Get(ctx context.Context, key string) (value string, ok bool, err error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
}

// clusterCommands 是集群页上的命令提示，只读展示。
var clusterCommands = []protocol.MonitorCommandHint{
	{Label: "查看集群状态", Command: "imctl status"},
	{Label: "计划内主备切换", Command: "imctl switchover", Note: "服务中断约 1–2 分钟，客户端自动重连"},
	{Label: "解锁重启后的服务器", Command: "imctl unlock"},
}

// Run 每 30 秒采集一次，直到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(refreshEvery)
	defer t.Stop()
	for {
		s.refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Overview 返回最近一次采集的结果；刚启动、第一次还没采完时等它。
func (s *Service) Overview(ctx context.Context) (*protocol.MonitorOverview, error) {
	select {
	case <-s.ready:
		return s.latest.Load(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	now := s.Now()
	v := s.collect(ctx, now)
	s.note(ctx, "告警", s.alert(ctx, v, now))
	s.latest.Store(v)
	s.once.Do(func() { close(s.ready) })
}

// note 记下采集 what 的结果：开始失败和恢复时各写一条日志，免得每 30 秒重复。
func (s *Service) note(ctx context.Context, what string, err error) {
	if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return // 正在退出
	}
	switch failing := s.failing[what]; {
	case err != nil && !failing:
		s.Log.WarnContext(ctx, "采集运行指标失败，恢复前不再重复记录", "what", what, "err", err)
	case err == nil && failing:
		s.Log.InfoContext(ctx, "采集运行指标恢复了", "what", what)
	}
	s.failing[what] = err != nil
}

// collect 采集一次。哪一项失败就留空，其余照常。
func (s *Service) collect(ctx context.Context, now time.Time) *protocol.MonitorOverview {
	v := &protocol.MonitorOverview{GeneratedAt: now.UTC(), Version: version.Version, Certs: []protocol.MonitorCert{}, Alerts: []protocol.MonitorAlert{},
		MySQL: protocol.MonitorStore{Status: protocol.MonitorComponentOK}, Redis: protocol.MonitorStore{Status: protocol.MonitorComponentOK},
		Cluster: protocol.MonitorCluster{Nodes: []protocol.MonitorClusterNode{}, Issues: []string{}, Commands: clusterCommands}}
	for _, r := range s.Health.Check(ctx).Results {
		switch {
		case r.Err == nil:
		case r.Name == health.MySQL:
			v.MySQL.Status = protocol.MonitorComponentDown
		case r.Name == health.Redis:
			v.Redis.Status = protocol.MonitorComponentDown
		}
	}
	s.note(ctx, "账号", s.accounts(ctx, v, now))
	s.note(ctx, "在线", s.online(ctx, v))
	s.note(ctx, "在线曲线", s.sample(ctx, v, now))
	s.note(ctx, "消息", s.messages(ctx, v, now))
	var err error
	v.Host, err = s.host.read(now)
	v.Host.Name = s.HostName
	s.note(ctx, "主机", err)
	// 大小取 MySQL 的统计信息，默认每天更新一次
	s.note(ctx, "数据库大小", s.DB.QueryRowContext(ctx,
		"SELECT CAST(COALESCE(SUM(data_length + index_length), 0) AS SIGNED) FROM information_schema.tables WHERE table_schema = DATABASE()").Scan(&v.MySQL.UsedBytes))
	v.Redis.UsedBytes, v.Redis.MaxBytes, err = s.Redis.Memory(ctx)
	s.note(ctx, "Redis 内存", err)
	v.Search, _, err = s.searchStatus(ctx)
	s.note(ctx, "搜索", err)
	s.note(ctx, "任务队列", s.queues(ctx, v, now))
	if s.Certs != nil {
		v.Certs = s.Certs(now)
	}
	return v
}

func (s *Service) accounts(ctx context.Context, v *protocol.MonitorOverview, now time.Time) error {
	v.Accounts.BySource = []protocol.MonitorCount{}
	rows, err := s.q.AccountCounts(ctx, db.AccountCountsParams{Now: nullTime(now.UTC())})
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Status == protocol.AdminUserStateDisabled {
			v.Accounts.Disabled += r.N
			continue
		}
		v.Accounts.Total += r.N
		v.Accounts.NotActivated += r.Never
		v.Todos.LockedUsers += r.Locked
		v.Accounts.BySource = append(v.Accounts.BySource, protocol.MonitorCount{Key: r.Source, Count: r.N})
	}
	v.Todos.PendingRegistrations, err = s.q.CountPendingRegs(ctx)
	return err
}

func (s *Service) online(ctx context.Context, v *protocol.MonitorOverview) error {
	v.Online.ByPlatform = []protocol.MonitorCount{}
	devices := s.Gateway.OnlineDevices()
	users, platforms, ids := map[int64]bool{}, map[string]int64{}, make([]string, 0, len(devices))
	for _, d := range devices {
		users[d.UserID] = true
		platforms[d.Platform]++
		ids = append(ids, d.DeviceID)
	}
	v.Online.Users, v.Online.Devices = int64(len(users)), int64(len(devices))
	for _, p := range []string{protocol.PlatformWindows, protocol.PlatformWeb, protocol.PlatformAndroid, protocol.PlatformHarmony} {
		if platforms[p] > 0 {
			v.Online.ByPlatform = append(v.Online.ByPlatform, protocol.MonitorCount{Key: p, Count: platforms[p]})
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.q.DeviceVersions(ctx, ids)
	for _, r := range rows {
		if s.Versions.Outdated(r.Platform, r.ClientVersion) {
			v.Todos.OutdatedDevices++
		}
	}
	return err
}

func (s *Service) messages(ctx context.Context, v *protocol.MonitorOverview, now time.Time) error {
	const minutes = 5
	today, recent := midnight(now).UTC(), now.Add(-minutes*time.Minute).UTC()
	since := today
	if recent.Before(since) { // 刚过 0 点
		since = recent
	}
	r, err := s.q.MessageCounts(ctx, db.MessageCountsParams{Today: today, Recent: recent, Since: since})
	v.Messages.Today, v.Messages.PerMinute = r.Today, float64(r.Recent)/minutes
	return err
}

// midnight 是 now 那一天的 0 点（服务器本地时间）。
func midnight(now time.Time) time.Time {
	y, m, d := now.In(time.Local).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.Local)
}

// queues 采集 outbox 和各任务队列。
func (s *Service) queues(ctx context.Context, v *protocol.MonitorOverview, now time.Time) error {
	v.Queues = []protocol.MonitorQueue{}
	for _, q := range s.Registry.Queues() { // 统计不了时也列出来
		v.Queues = append(v.Queues, protocol.MonitorQueue{Name: s.Topology.Queue(q.Name), Label: q.Label})
	}
	n, err := s.q.CountOutbox(ctx)
	if err != nil {
		return err
	}
	if v.Outbox.Pending = n; n > 0 {
		switch at, err := s.q.OldestOutbox(ctx); {
		case err == nil:
			v.Outbox.OldestSeconds = int64(max(now.Sub(at), 0) / time.Second)
		case !errors.Is(err, sql.ErrNoRows): // 刚好投递完了
			return err
		}
	}
	stats, err := s.Meter.Queues(ctx, s.Registry.Queues(), now)
	for i, q := range stats {
		v.Queues[i] = q.MonitorQueue
		v.Todos.DeadTasks += q.Dead
		if q.Name == s.Topology.Queue(search.QueueIndex) {
			v.Search.LagSeconds = int64(q.Unfinished / time.Second)
		}
	}
	return err
}
