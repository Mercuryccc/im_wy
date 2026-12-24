package monitor

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// report 是一份正常的集群状态，change 改动它。
func report(change func(r *protocol.MonitorClusterReport)) protocol.MonitorClusterReport {
	r := protocol.MonitorClusterReport{Reporter: "server-a", VIP: "192.0.2.10",
		Nodes: []protocol.MonitorClusterNode{{Name: "server-a", Role: "primary", Status: "running", ContainersUp: 7, ContainersTotal: 7},
			{Name: "server-b", Role: "standby", Status: "running", ContainersTotal: 7}},
		DRBD:   protocol.MonitorDRBD{Connection: "Connected", LocalDisk: "UpToDate", PeerDisk: "UpToDate"},
		Quorum: protocol.MonitorQuorum{Name: "qdevice", Reachable: true},
		Backup: protocol.MonitorBackupPolicy{Times: []string{"02:00"}, Keep: 7, Target: "备份主机"}, CollectedAt: t0}
	if change != nil {
		change(&r)
	}
	return r
}

// 集群状态：没收到过、正常、失去冗余的各种原因、过期；状态有变化时记最近事件，没变化不记。
func TestCluster(t *testing.T) {
	e := newEnv(t)
	now := t0
	e.svc.Now = func() time.Time { return now }
	get := func() (v protocol.MonitorCluster) {
		t.Helper()
		if code := e.call(t, "GET", "/cluster", "", &v); code != 200 {
			t.Fatalf("GET /cluster = %d", code)
		}
		return v
	}
	put := func(change func(r *protocol.MonitorClusterReport)) protocol.MonitorCluster {
		t.Helper()
		if err := e.svc.ReportCluster(t.Context(), report(change)); err != nil {
			t.Fatal(err)
		}
		return get()
	}
	if v := get(); v.Reported || v.Redundant || v.Stale || v.Nodes == nil || v.Issues == nil || len(v.Commands) != 3 {
		t.Errorf("没收到过上报 = %+v", v)
	}
	var o protocol.MonitorOverview
	if err := e.svc.cluster(t.Context(), &o, now); err != nil || o.Cluster.Reported || o.Host.Name != "" {
		t.Errorf("概览里没收到过上报 = %+v %v", o.Cluster, err)
	}
	if v := put(nil); !v.Reported || !v.Redundant || !v.SwitchoverReady || len(v.Issues) != 0 || v.VIP != "192.0.2.10" || !v.CollectedAt.Equal(t0) {
		t.Errorf("正常 = %+v", v)
	}
	if err := e.svc.cluster(t.Context(), &o, now); err != nil || !o.Cluster.Redundant || o.Host.Name != "server-a" {
		t.Errorf("概览 = %+v %v", o, err)
	}
	for want, change := range map[string]func(r *protocol.MonitorClusterReport){
		"备机 server-b 等待解锁":                               func(r *protocol.MonitorClusterReport) { r.Nodes[1].Status = "locked" },
		"集群里只有一台服务器":                                     func(r *protocol.MonitorClusterReport) { r.Nodes = r.Nodes[:1] },
		"两台服务器的数据同步没有连上（DRBD Connecting）":                func(r *protocol.MonitorClusterReport) { r.DRBD.Connection = "Connecting" },
		"两台服务器的数据还不一致（DRBD 本机 UpToDate，对端 Inconsistent）": func(r *protocol.MonitorClusterReport) { r.DRBD.PeerDisk = "Inconsistent" },
		"仲裁机 qdevice 连不上":                                func(r *protocol.MonitorClusterReport) { r.Quorum.Reachable = false },
	} {
		if v := put(change); v.Redundant || v.SwitchoverReady || !slices.Equal(v.Issues, []string{want}) {
			t.Errorf("%s = %+v", want, v)
		}
	}
	if now = now.Add(3 * time.Minute); get().Stale {
		t.Error("正好 3 分钟就算过期了")
	}
	if now = now.Add(time.Second); !get().Stale {
		t.Error("超过 3 分钟没有算过期")
	}

	put(nil)
	e.exec(t, "DELETE FROM monitor_events")
	put(nil)
	now = now.Add(time.Minute)
	put(func(r *protocol.MonitorClusterReport) {
		r.Nodes[0].Role, r.Nodes[0].Status = "unknown", "offline"
		r.Nodes[1].Role = "primary"
	})
	var list protocol.MonitorEventListResponse
	e.call(t, "GET", "/monitor/events", "", &list)
	var got []string
	for _, ev := range list.Items {
		got = append(got, fmt.Sprint(ev.Source, " ", ev.Tone, " ", ev.Title))
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"cluster bad 服务器 server-a 离线", "cluster ok server-b 成为主机，运行中"}) {
		t.Errorf("最近事件 = %q", got)
	}
	if n, err := CleanupEvents(e.conn)(t.Context(), now.Add(eventsKeep+time.Second)); n != 2 || err != nil {
		t.Errorf("清理到期的事件 = %d %v", n, err)
	}
}

// 上报里没有备份时间时，备份策略里是空的列表，不是 null。
func TestClusterNoBackupTimes(t *testing.T) {
	e := newEnv(t)
	for _, body := range []string{`"backup":{"times":null},`, ""} {
		raw := `{"reporter":"server-a","nodes":[{"name":"server-a","role":"primary","status":"running"}],` + body + `"collected_at":"2027-01-11T01:20:00Z"}`
		if code := e.opsCall(t, "PUT", "/cluster", raw, nil); code != 204 {
			t.Fatalf("上报 = %d", code)
		}
		var v protocol.MonitorBackupListResponse
		if e.call(t, "GET", "/backups", "", &v); v.Policy == nil || v.Policy.Times == nil || len(v.Policy.Times) != 0 || v.NextRunAt != nil {
			t.Errorf("备份策略 = %+v", v.Policy)
		}
	}
}

// 读不出集群状态时主机名不变：CPU 告警按主机名区分，名字一变，还在持续的会被当成已经恢复。
func TestHostNameKept(t *testing.T) {
	e := newEnv(t)
	e.svc.HostName = "server-a.example.local"
	name := func() string {
		var v protocol.MonitorOverview
		_ = e.svc.cluster(t.Context(), &v, t0)
		return v.Host.Name
	}
	if got := name(); got != "server-a.example.local" {
		t.Errorf("没有上报 = %q", got)
	}
	if err := e.svc.ReportCluster(t.Context(), report(nil)); err != nil {
		t.Fatal(err)
	}
	if got := name(); got != "server-a" {
		t.Errorf("上报以后 = %q", got)
	}
	e.exec(t, "DROP TABLE cluster_status")
	if got := name(); got != "server-a" {
		t.Errorf("读不出来 = %q", got)
	}
}

// 内容不对的上报返回 400，不覆盖上一份。
func TestClusterInvalid(t *testing.T) {
	e := newEnv(t)
	if err := e.svc.ReportCluster(t.Context(), report(nil)); err != nil {
		t.Fatal(err)
	}
	for field, change := range map[string]func(r *protocol.MonitorClusterReport){
		"reporter":     func(r *protocol.MonitorClusterReport) { r.Reporter = "" },
		"vip":          func(r *protocol.MonitorClusterReport) { r.VIP = strings.Repeat("1", 65) },
		"nodes":        func(r *protocol.MonitorClusterReport) { r.Nodes[1].Name = "server-a" },
		"nodes.role":   func(r *protocol.MonitorClusterReport) { r.Nodes[1].Role = "master" },
		"nodes.status": func(r *protocol.MonitorClusterReport) { r.Nodes[1].Status = "" },
		"backup.times": func(r *protocol.MonitorClusterReport) { r.Backup.Times = []string{"2:00"} },
		"collected_at": func(r *protocol.MonitorClusterReport) { r.CollectedAt = time.Time{} },
	} {
		var bad *Error
		if err := e.svc.ReportCluster(t.Context(), report(change)); !errors.As(err, &bad) || bad.Status != 400 || !strings.Contains(fmt.Sprint(bad.Body.Details), field+":") {
			t.Errorf("%s = %v %+v", field, err, bad)
		}
	}
	if row, err := e.svc.loadCluster(t.Context()); err != nil || row.report.VIP != "192.0.2.10" || len(row.report.Nodes) != 2 {
		t.Errorf("上一份被改了：%+v %v", row, err)
	}
}
