package monitor

import (
	"context"
	"errors"
	"fmt"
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

type fakeRedis struct{ err error }

func (r fakeRedis) Memory(context.Context) (int64, int64, error) { return 10, 100, r.err }

// 概览的各项数字；依赖停着时对应的一项留空，其余照常；刚启动时等第一次采集完。
func TestOverview(t *testing.T) {
	e := newEnv(t)
	now := time.Date(2027, 1, 11, 0, 3, 0, 0, time.Local) // 刚过 0 点
	e.svc.Now = func() time.Time { return now }
	redis := error(nil)
	e.svc.Health = health.New(health.Check{Name: health.MySQL, Probe: func(context.Context) error { return nil }},
		health.Check{Name: health.Redis, Probe: func(context.Context) error { return redis }})
	e.svc.Gateway = fakeGateway{{UserID: 9, DeviceID: "d1", Platform: "windows"}, {UserID: 9, DeviceID: "d2", Platform: "web"}, {UserID: 10, DeviceID: "d3", Platform: "windows"}}
	e.svc.Versions, e.svc.Redis, e.svc.HostName = fakeVersions{}, fakeRedis{}, "server-a"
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
	e.meter.stats = []task.QueueStat{{MonitorQueue: protocol.MonitorQueue{Name: "im.job", Label: "定时任务", Ready: 4, Dead: 2}}}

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
		{"在线", v.Online, protocol.MonitorOnline{Users: 2, Devices: 3, ByPlatform: []protocol.MonitorCount{{Key: "windows", Count: 2}, {Key: "web", Count: 1}}}},
		{"消息", v.Messages, protocol.MonitorMessages{Today: 1, PerMinute: 0.4}},
		{"Redis", v.Redis, protocol.MonitorStore{Status: "ok", UsedBytes: 10, MaxBytes: 100}},
		{"搜索", v.Search, protocol.MonitorSearch{Health: "green", DocCount: 5}},
		{"outbox", v.Outbox, protocol.MonitorOutbox{Pending: 1, OldestSeconds: 90}},
		{"队列", v.Queues, []protocol.MonitorQueue{e.meter.stats[0].MonitorQueue}},
		{"待处理", v.Todos, protocol.MonitorTodos{LockedUsers: 1, OutdatedDevices: 2, DeadTasks: 2}},
		{"主机", v.Host.Name, "server-a"},
	} {
		if fmt.Sprintf("%+v", c.got) != fmt.Sprintf("%+v", c.want) {
			t.Errorf("%s = %+v，应为 %+v", c.name, c.got, c.want)
		}
	}
	if v.MySQL.Status != "ok" || v.MySQL.UsedBytes <= 0 || len(v.Certs) != 1 || v.LastBackup != nil || v.Cluster.Reported || len(v.Cluster.Commands) != 3 || v.Alerts == nil {
		t.Errorf("其他 = %+v", v)
	}

	redis, e.svc.Redis = errors.New("停着"), fakeRedis{errors.New("停着")}
	e.meter.stats, e.meter.err = nil, errors.New("停着")
	e.svc.Health = health.New(health.Check{Name: health.Redis, Probe: func(context.Context) error { return redis }})
	e.svc.refresh(context.Background())
	if e.call(t, "GET", "/monitor/overview", "", &v); v.Redis.Status != "down" || v.Accounts.Total != 5 || len(v.Queues) != 1 || v.Queues[0].Name != "im.job" || v.Queues[0].Ready != 0 {
		t.Errorf("依赖停着 = %+v", v)
	}
}
