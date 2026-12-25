package monitor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/health"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

type fakeGateway []gateway.Identity

func (g fakeGateway) OnlineDevices() []gateway.Identity { return g }

type fakeVersions struct{}

func (fakeVersions) Outdated(_, version string) bool { return version == "1.0.0" }

type fakeRedis struct {
	err    error
	keys   map[string]string
	frozen bool
}

// wait 在 Redis 不回应时等到 ctx 结束。
func (r fakeRedis) wait(ctx context.Context) error {
	if r.frozen {
		<-ctx.Done()
		return ctx.Err()
	}
	return r.err
}

func (r fakeRedis) Memory(ctx context.Context) (int64, int64, error) { return 10, 100, r.wait(ctx) }

func (r fakeRedis) Get(ctx context.Context, key string) (string, bool, error) {
	if err := r.wait(ctx); err != nil {
		return "", false, err
	}
	v, ok := r.keys[key]
	return v, ok, nil
}

func (r fakeRedis) SetNX(ctx context.Context, key, v string, ttl time.Duration) (bool, error) {
	if err := r.wait(ctx); err != nil {
		return false, err
	}
	if _, ok := r.keys[key]; ok {
		return false, nil
	}
	return true, r.Set(ctx, key, v, ttl)
}

func (r fakeRedis) Set(_ context.Context, key, v string, _ time.Duration) error {
	r.keys[key] = v
	return nil
}

// 概览的各项数字；依赖停着时对应的一项留空，其余照常；刚启动时等第一次采集完。
func TestOverview(t *testing.T) {
	e := newEnv(t)
	now := time.Date(2027, 1, 11, 0, 3, 0, 0, time.Local) // 刚过 0 点
	e.svc.Now = func() time.Time { return now }
	redis := error(nil)
	e.svc.Health = health.New(health.Check{Name: health.MySQL, Probe: func(context.Context) error { return nil }},
		health.Check{Name: health.Redis, Probe: func(context.Context) error { return redis }})
	e.svc.Gateway = fakeGateway{{UserID: 9, DeviceID: "d1", Platform: "windows"}, {UserID: 9, DeviceID: "d2", Platform: "web"}, {UserID: 10, DeviceID: "d3", Platform: "windows"}}
	e.svc.Versions, e.svc.Redis, e.svc.HostName = fakeVersions{}, fakeRedis{keys: map[string]string{}}, "server-a"
	e.svc.Certs = func(time.Time) []protocol.MonitorCert { return []protocol.MonitorCert{{Name: "https"}} }
	e.index.st = protocol.MonitorSearch{Health: "green", DocCount: 5}

	user := func(id int, source, status string, login, locked any) {
		e.exec(t, "INSERT INTO users (id, username, display_name, source, password_hash, status, last_login_at, locked_until, created_at, updated_at) VALUES (?, ?, '某人', ?, '', ?, ?, ?, ?, ?)",
			id, fmt.Sprint("u", id), source, status, login, locked, t0, t0)
	}
	user(10, "import", "active", t0, nil)
	user(11, "import", "active", nil, nil)
	user(12, "import", "active", nil, now.UTC().Add(time.Minute)) // 锁定的不算待激活
	user(13, "import", "active", t0, now.UTC().Add(-time.Minute))
	user(14, "import", "disabled", nil, nil)
	for i, v := range []string{"1.0.0", "1.0.1", "1.0.0"} {
		e.exec(t, "INSERT INTO devices (id, user_id, platform, client_version, created_at, updated_at) VALUES (?, 9, 'windows', ?, ?, ?)", fmt.Sprint("d", i+1), v, t0, t0)
	}
	for i, ago := range []time.Duration{time.Minute, 4 * time.Minute, 4 * time.Minute, 10 * time.Minute} {
		kind := "text"
		if i == 2 {
			kind = "system"
		}
		e.exec(t, "INSERT INTO messages (conv_id, seq, id, sender_kind, kind, content, content_text, hlc, created_at) VALUES (1, ?, UUID_TO_BIN(UUID()), 'user', ?, '{}', '', 0, ?)", i+1, kind, now.UTC().Add(-ago))
	}
	id := task.NewID()
	e.exec(t, "INSERT INTO outbox (task_id, queue, kind, payload, created_at) VALUES (?, 'job', 'x', '{}', ?)", id[:], now.UTC().Add(-90*time.Second))
	e.meter.stats = []task.QueueStat{{MonitorQueue: protocol.MonitorQueue{Name: "im.job", Label: "定时任务", Ready: 4}}}
	e.dead(t, 1, "im.job", t0)
	e.dead(t, 2, "im.job", t0)
	e.dead(t, 3, "im.gone", t0) // 已经不用的队列也要看得到

	early, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := e.svc.Overview(early); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("还没采集过 = %v", err)
	}
	e.svc.refresh(context.Background())
	var v protocol.MonitorOverview
	if code := e.call(t, "GET", "/monitor/overview", "", &v); code != 200 || !v.GeneratedAt.Equal(now) {
		t.Fatalf("= %d %+v", code, v)
	}
	for _, c := range []struct {
		name      string
		got, want any
	}{
		{"账号", v.Accounts, protocol.MonitorAccounts{Total: 5, BySource: []protocol.MonitorCount{{Key: "import", Count: 4}, {Key: "manual", Count: 1}}, NotActivated: 2, Disabled: 1}},
		{"在线", v.Online, protocol.MonitorOnline{Users: 2, Devices: 3, ByPlatform: []protocol.MonitorCount{{Key: "windows", Count: 2}, {Key: "web", Count: 1}}, PeakUsersToday: 2}},
		{"消息", v.Messages, protocol.MonitorMessages{Today: 1, PerMinute: 0.4}},
		{"Redis", v.Redis, protocol.MonitorStore{Status: "ok", UsedBytes: 10, MaxBytes: 100}},
		{"搜索", v.Search, protocol.MonitorSearch{Health: "green", DocCount: 5}},
		{"outbox", v.Outbox, protocol.MonitorOutbox{Pending: 1, OldestSeconds: 90}},
		{"队列", v.Queues, []protocol.MonitorQueue{{Name: "im.job", Label: "定时任务", Ready: 4, Dead: 2}, {Name: "im.gone", Label: "im.gone", Dead: 1}}},
		{"待处理", v.Todos, protocol.MonitorTodos{LockedUsers: 1, OutdatedDevices: 2, DeadTasks: 3}},
		{"主机", v.Host.Name, "server-a"},
	} {
		if fmt.Sprintf("%+v", c.got) != fmt.Sprintf("%+v", c.want) {
			t.Errorf("%s = %+v，应为 %+v", c.name, c.got, c.want)
		}
	}
	if v.MySQL.Status != "ok" || v.MySQL.UsedBytes <= 0 || len(v.Certs) != 1 || v.LastBackup != nil || v.Cluster.Reported || len(v.Cluster.Commands) != 3 || v.Alerts == nil {
		t.Errorf("其他 = %+v", v)
	}

	redis, e.svc.Redis = errors.New("停着"), fakeRedis{err: errors.New("停着")}
	e.meter.stats, e.meter.err = nil, errors.New("停着")
	e.svc.Health = health.New(health.Check{Name: health.Redis, Probe: func(context.Context) error { return redis }})
	e.svc.refresh(context.Background())
	if e.call(t, "GET", "/monitor/overview", "", &v); v.Redis.Status != "down" || v.Accounts.Total != 5 || len(v.Queues) != 2 || v.Queues[0].Name != "im.job" || v.Queues[0].Ready != 0 || v.Queues[0].Dead != 2 || v.Outbox.Pending != 1 {
		t.Errorf("依赖停着 = %+v", v)
	}
	if len(e.audit.got) != 0 {
		t.Errorf("概览会自动刷新，读它不写操作日志：%+v", e.audit.got)
	}
}

// Elasticsearch、RabbitMQ 和 Redis 都连着但不回应时，采集照样按时做完：别的各项照常，告警照常写表，就绪检查不受影响。
func TestRefreshWhileFrozen(t *testing.T) {
	e := newEnv(t)
	ok := func(context.Context) error { return nil }
	e.svc.Health = health.New(health.Check{Name: health.MySQL, Required: true, Probe: ok}, health.Check{Name: health.Redis, Required: true, Probe: ok})
	e.svc.Gateway, e.svc.Versions, e.svc.Redis, e.svc.partTimeout = fakeGateway{}, fakeVersions{}, fakeRedis{frozen: true}, 100*time.Millisecond
	e.index.frozen, e.meter.frozen = true, true
	e.dead(t, 1, "im.job", t0)
	id := task.NewID()
	e.exec(t, "INSERT INTO outbox (task_id, queue, kind, payload, created_at) VALUES (?, 'job', 'x', '{}', ?)", id[:], t0.Add(-11*time.Minute))
	start := time.Now()
	for range 2 {
		e.svc.refresh(context.Background())
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("用了 %v", d)
	}
	v, _ := e.svc.Overview(context.Background())
	got := map[string]bool{}
	for _, a := range v.Alerts {
		got[a.Kind+" "+a.Subject] = true
	}
	for _, want := range []string{"dead_letters im.job", "queue_backlog outbox", "search_not_green "} {
		if !got[want] {
			t.Errorf("没有告警 %s：%v", want, got)
		}
	}
	if v.Accounts.Total != 1 || !e.svc.Health.Check(context.Background()).Ready {
		t.Errorf("别的各项 = %+v", v)
	}
	for k := range got {
		if strings.HasPrefix(k, protocol.MonitorAlertHealthCheckFailed) {
			t.Errorf("误报 %s", k)
		}
	}
}

// 每 5 分钟记一次在线人数，按小时取峰值；今天的峰值从 0 点算；没有记录的小时是 0。
func TestOnlineHistory(t *testing.T) {
	e := newEnv(t)
	e.svc.Redis = fakeRedis{keys: map[string]string{}}
	at := func(day, hour, minute int) time.Time { return time.Date(2027, 1, day, hour, minute, 0, 0, time.Local) }
	var now time.Time
	e.svc.Now = func() time.Time { return now }
	look := func(at time.Time, users, peak int64) {
		t.Helper()
		now = at
		v := &protocol.MonitorOverview{Online: protocol.MonitorOnline{Users: users, Devices: users + 1}}
		if err := e.svc.sample(context.Background(), v, at); err != nil || v.Online.PeakUsersToday != peak {
			t.Errorf("%v 今天的峰值 = %d %v，应为 %d", at, v.Online.PeakUsersToday, err, peak)
		}
	}
	look(at(10, 23, 50), 90, 90)
	look(at(11, 0, 0), 3, 3) // 昨天的不算
	look(at(11, 9, 0), 50, 50)
	look(at(11, 9, 1), 70, 70) // 同一个 5 分钟里不再记
	look(at(11, 9, 5), 60, 60)
	look(at(11, 11, 0), 20, 60)
	for i, m := range []time.Time{at(11, 9, 59), at(11, 10, 0), at(11, 11, 0), at(11, 11, 0), at(9, 0, 0)} {
		kind := "text"
		if i == 3 {
			kind = "system"
		}
		e.exec(t, "INSERT INTO messages (conv_id, seq, id, sender_kind, kind, content, content_text, hlc, created_at) VALUES (1, ?, UUID_TO_BIN(UUID()), 'user', ?, '{}', '', 0, ?)", i+1, kind, m.UTC())
	}
	var r protocol.MonitorOnlineHistoryResponse
	if code := e.call(t, "GET", "/monitor/online-history?hours=3", "", &r); code != 200 || len(r.Items) != 3 {
		t.Fatalf("= %d %+v", code, r)
	}
	for i, want := range []protocol.MonitorOnlinePoint{{At: at(11, 9, 0), PeakUsers: 60, PeakDevices: 61, Messages: 1}, {At: at(11, 10, 0), Messages: 1}, {At: at(11, 11, 0), PeakUsers: 20, PeakDevices: 21, Messages: 1}} {
		if want.At = want.At.UTC(); r.Items[i] != want {
			t.Errorf("第 %d 项 = %+v，应为 %+v", i+1, r.Items[i], want)
		}
	}
	if e.call(t, "GET", "/monitor/online-history", "", &r); len(r.Items) != 24 || r.Items[12].PeakUsers != 3 || r.Items[11].PeakUsers != 90 {
		t.Errorf("默认 24 小时 = %+v", r.Items)
	}
	e.svc.Redis = fakeRedis{err: errors.New("停着")}
	if code := e.call(t, "GET", "/monitor/online-history?hours=48", "", &r); code != 200 || len(r.Items) != 48 || r.Items[47].Messages != 1 || r.Items[47].PeakUsers != 0 {
		t.Errorf("Redis 停着 = %d %+v", code, r.Items)
	}
}

// 最近事件：定时任务的结束，从新到旧。
func TestEvents(t *testing.T) {
	e := newEnv(t)
	for i, status := range []string{"succeeded", "failed", "partial", "running"} {
		at := t0.Add(-time.Duration(i) * 24 * time.Hour)
		done := nullTime(at)
		if status == "running" {
			done.Valid = false
		}
		e.exec(t, "INSERT INTO job_runs (kind, `trigger`, status, started_at, finished_at, summary, stats, error) VALUES ('blob_gc', 'schedule', ?, ?, ?, '做了一些', '{}', ?)", status, at, done, map[bool]string{true: "磁盘满了"}[status == "failed"])
	}
	var r protocol.MonitorEventListResponse
	if code := e.call(t, "GET", "/monitor/events", "", &r); code != 200 || len(r.Items) != 3 {
		t.Fatalf("= %d %+v", code, r)
	}
	for i, want := range []protocol.MonitorEvent{{At: t0, Source: "job", Tone: "ok", Title: "回收没有引用的文件完成", Detail: "做了一些"},
		{At: t0.AddDate(0, 0, -1), Source: "job", Tone: "bad", Title: "回收没有引用的文件失败", Detail: "做了一些；磁盘满了"}, {At: t0.AddDate(0, 0, -2), Source: "job", Tone: "warn", Title: "回收没有引用的文件没有全部完成", Detail: "做了一些"}} {
		if r.Items[i] != want {
			t.Errorf("第 %d 条 = %+v，应为 %+v", i+1, r.Items[i], want)
		}
	}
	if e.call(t, "GET", "/monitor/events?days=1&limit=1", "", &r); len(r.Items) != 1 {
		t.Errorf("最多一条 = %+v", r.Items)
	}
}
