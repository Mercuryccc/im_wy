package monitor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/health"
	"im/server/internal/protocol"
)

// 各条规则的界限、严重程度和没法判断的情形。
func TestEvaluate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.svc.Health = health.New(health.Check{Name: health.MySQL, Probe: func(context.Context) error { return nil }},
		health.Check{Name: health.RabbitMQ, Probe: func(context.Context) error { return errors.New("停着") }})
	eval := func(v *protocol.MonitorOverview, failing map[string]bool) (got []string) {
		r := e.svc.evaluate(ctx, v, failing, t0)
		for _, c := range r.checks {
			if c.tone != "" && !r.skipped(alertKey{c.kind, c.subject}) {
				got = append(got, c.kind+" "+c.subject+" "+c.tone)
			}
		}
		slices.Sort(got)
		return got
	}
	cert := func(name string, left time.Duration) protocol.MonitorCert {
		return protocol.MonitorCert{Name: name, NotAfter: t0.Add(left)}
	}
	const day = 24 * time.Hour
	good := func() *protocol.MonitorOverview {
		return &protocol.MonitorOverview{Host: protocol.MonitorHost{Name: "server-a", CPUCores: 2, CPUPercent: 85, Disks: []protocol.MonitorDisk{{Mount: "/data", UsedPercent: 80}}},
			Certs: []protocol.MonitorCert{cert("https", 30*day-time.Hour), cert("root_ca", 30*day)}, Search: protocol.MonitorSearch{Health: "green", LagSeconds: 300},
			Queues: []protocol.MonitorQueue{{Name: "im.job", OldestSeconds: 600}}, Outbox: protocol.MonitorOutbox{OldestSeconds: 600}}
	}
	if got := eval(good(), nil); !slices.Equal(got, []string{"health_check_failed rabbitmq bad"}) {
		t.Errorf("刚好在界限上 = %v", got)
	}
	v := good()
	v.Host.CPUPercent, v.Host.Disks = 85.1, []protocol.MonitorDisk{{Mount: "/data", UsedPercent: 80.1}, {Mount: "/backup", UsedPercent: 90.1}}
	v.Certs = []protocol.MonitorCert{cert("https", 30*day-3*time.Hour), cert("root_ca", 30*day-time.Hour), cert("device_ca", 6*day)}
	v.Search = protocol.MonitorSearch{Health: "yellow", LagSeconds: 301}
	v.Queues[0].OldestSeconds, v.Queues[0].Dead, v.Outbox.OldestSeconds = 601, 1, 601
	e.exec(t, "INSERT INTO job_runs (kind, `trigger`, status, started_at, finished_at, stats) VALUES ('audit_verify', 'schedule', 'succeeded', ?, ?, '{}'), ('audit_verify', 'schedule', 'failed', ?, ?, '{\"broken_at_id\": 7}'), ('audit_verify', 'schedule', 'failed', ?, ?, '{}')", t0, t0, t0, t0, t0, t0) // 最近一次没校验成，再前一次查出断裂、锚点没写进去
	all := []string{"audit_chain_broken  bad", "cert_expiring device_ca bad", "cert_expiring https warn", "cert_expiring root_ca warn", "cpu_high server-a warn",
		"dead_letters im.job warn", "disk_usage /backup bad", "disk_usage /data warn", "health_check_failed rabbitmq bad", "queue_backlog im.job warn", "queue_backlog outbox warn",
		"search_lag  warn", "search_not_green  warn"}
	if got := eval(v, nil); !slices.Equal(got, all) {
		t.Errorf("都超过 = %v", got)
	}
	v.Host, v.Search.Health = protocol.MonitorHost{}, "unavailable"
	if got := eval(v, map[string]bool{"任务队列": true}); !slices.Equal(got, []string{all[0], all[1], all[2], all[3], all[5], all[8], all[10], all[11], "search_not_green  bad"}) {
		t.Errorf("主机和队列没采集到 = %v", got)
	}
	if got := eval(v, map[string]bool{"任务队列": true, "outbox": true, "死信": true, "搜索": true}); !slices.Equal(got, []string{all[0], all[1], all[2], all[3], all[8], all[11]}) {
		t.Errorf("都没采集到 = %v", got)
	}
	v.Search.LagSeconds = 0
	if r := e.svc.evaluate(ctx, v, map[string]bool{"任务队列": true}, t0); !r.skipped(alertKey{kind: "search_lag"}) || !r.skipped(alertKey{"queue_backlog", "im.job"}) || r.skipped(alertKey{"queue_backlog", "outbox"}) {
		t.Errorf("不知道的要保持原样 = %+v", r.skip)
	}
	e.svc.Index = nil
	if got := eval(v, map[string]bool{"任务队列": true}); slices.Contains(got, "search_not_green  bad") {
		t.Errorf("没有配置 Elasticsearch = %v", got)
	}
}

// 查出断裂以后，没做成的校验不管有多少次都不算恢复，下一次校验通过才算；从来没有结论的不告警。
func TestChainBroken(t *testing.T) {
	e := newEnv(t)
	add := func(n int, status, stats string) {
		for range n {
			e.exec(t, "INSERT INTO job_runs (kind, `trigger`, status, started_at, stats) VALUES ('audit_verify', 'manual', ?, ?, ?)", status, t0, stats)
		}
	}
	want := func(name string, id int64, known bool) {
		t.Helper()
		if got, ok, err := e.svc.chainBroken(t.Context()); got != id || ok != known || err != nil {
			t.Errorf("%s = %d %v %v", name, got, ok, err)
		}
	}
	want("没有校验过", 0, false)
	add(1, "succeeded", `{"broken_at_id": 7}`)
	add(45, "failed", `{}`)
	add(1, "running", `{}`)
	want("断裂以后都没做成", 7, true)
	add(1, "succeeded", `{}`)
	want("校验通过", 0, true)
}

// 积压的说明里，数量算上 im-worker 手上还没做完的。
func TestBacklogText(t *testing.T) {
	r := round{skip: map[alertKey]bool{}}
	(&Service{}).queueChecks(&r, &protocol.MonitorOverview{Queues: []protocol.MonitorQueue{{Name: "im.search.index", Label: "搜索索引", Unacked: 153, OldestSeconds: 720}}}, nil)
	if c := r.checks[0]; c.tone != "warn" || c.title != "“搜索索引”积压 12 分钟" || !strings.HasPrefix(c.detail, "还有 153 个任务没有做完") {
		t.Errorf("= %+v", c)
	}
}

// 正在告警的出现在概览里；另一个 im-server 拿着租约时本进程不判断；Redis 停着时照样判断。
func TestAlertInOverview(t *testing.T) {
	e := newEnv(t)
	e.svc.Health = health.New()
	keys := map[string]string{leaseKey: "别的进程"}
	e.svc.Redis = fakeRedis{keys: keys}
	e.index.st.Health = "green"
	look := func() []protocol.MonitorAlert {
		v := &protocol.MonitorOverview{Queues: []protocol.MonitorQueue{{Name: "im.file", Label: "文件", Dead: 3}}, Search: protocol.MonitorSearch{Health: "green"}}
		if err := e.svc.alert(context.Background(), v, t0); err != nil {
			t.Fatal(err)
		}
		return v.Alerts
	}
	if got := look(); len(got) != 0 {
		t.Errorf("别的进程在做 = %+v", got)
	}
	delete(keys, leaseKey)
	for range 2 { // 第二次续租约
		if got := look(); len(got) != 1 || got[0].Kind != "dead_letters" || got[0].Subject != "im.file" || got[0].Title != "“文件”有 3 个任务失败" || !got[0].FiredAt.Equal(t0) || got[0].ResolvedAt != nil {
			t.Errorf("= %+v", got)
		}
	}
	keys[leaseKey] = "别的进程"
	e.svc.Redis = fakeRedis{keys: keys, err: errors.New("停着")}
	if !e.svc.leading(context.Background()) {
		t.Error("Redis 停着时应当照样判断")
	}
}
