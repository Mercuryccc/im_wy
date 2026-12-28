package monitor

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// start 登记一次在 at 开始的备份。
func (e *env) start(t *testing.T, kind string, at time.Time) (b protocol.MonitorBackup) {
	t.Helper()
	if code := e.opsCall(t, "POST", "/backups", fmt.Sprintf(`{"kind":%q,"host":"server-a","started_at":%q}`, kind, at.Format(time.RFC3339Nano)), &b); code != 201 {
		t.Fatalf("登记 = %d", code)
	}
	return b
}

// patch 回写，返回状态码和结果。
func (e *env) patch(t *testing.T, id int64, body string) (b protocol.MonitorBackup, code int) {
	t.Helper()
	code = e.opsCall(t, "PATCH", fmt.Sprintf("/backups/%d", id), body, &b)
	return b, code
}

// events 是最近事件：来源、色调、标题和说明。
func (e *env) events(t *testing.T) (out []string) {
	t.Helper()
	list, err := e.svc.storedEvents(t.Context(), t0.AddDate(-1, 0, 0), 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range list {
		out = append(out, ev.Source+" "+ev.Tone+" "+ev.Title+"："+ev.Detail)
	}
	return out
}

// 一次备份从登记、回写进度到结束，详情、最近事件和操作日志都看得到。
func TestBackup(t *testing.T) {
	e := newEnv(t)
	at := t0.Add(-20 * time.Minute)
	b := e.start(t, "scheduled", at)
	if b.Status != "running" || !b.StartedAt.Equal(at) || !b.CreatedAt.Equal(t0) || b.FinishedAt != nil {
		t.Errorf("登记 = %+v", b)
	}
	if again := e.start(t, "scheduled", at); again.ID != b.ID {
		t.Errorf("没等到响应再登记一次，得到另一条 %d、%d", b.ID, again.ID)
	}
	if got, code := e.patch(t, b.ID, `{"progress":32,"phase":"写入文件"}`); code != 200 || got.Progress != 32 || got.Phase != "写入文件" || got.Status != "running" {
		t.Errorf("进度 = %d %+v", code, got)
	}
	if len(e.events(t))+len(e.audit.got) != 0 {
		t.Errorf("还没结束时：事件 %v，日志 %v", e.events(t), e.audit.got)
	}
	log := strings.Repeat("一行日志\n", 300) + "校验通过\n"
	raw, _ := json.Marshal(map[string]any{"status": "succeeded", "snapshot_id": "a1b2c3d4", "added_bytes": 3 << 30, "total_bytes": 9 << 40, "verified": true, "error": "旧的错误",
		"log_tail": log, "finished_at": t0.Add(-time.Minute)})
	got, code := e.patch(t, b.ID, string(raw))
	if code != 200 || got.Status != "succeeded" || got.Progress != 100 || got.Error != "" || !got.FinishedAt.Equal(t0.Add(-time.Minute)) ||
		strings.Count(got.LogTail, "\n") != logLines-1 || !strings.HasSuffix(got.LogTail, "\n校验通过") {
		t.Errorf("结束 = %d %+v", code, got)
	}
	if list := e.events(t); len(list) != 1 || list[0] != "backup ok 每日自动备份完成：新增 3 GB，已校验" {
		t.Errorf("最近事件 = %v", list)
	}
	if l := e.audit.got; len(l) != 1 || l[0].Action != "ops.backup" || l[0].Role != "ops" || l[0].Target != fmt.Sprintf("backup:%d", b.ID) || l[0].Detail["snapshot_id"] != "a1b2c3d4" || l[0].Detail["host"] != "server-a" {
		t.Errorf("操作日志 = %+v", l)
	}
	if _, code := e.patch(t, b.ID, `{"status":"failed"}`); code != 409 {
		t.Errorf("结束以后再改 = %d", code)
	}
	var detail protocol.MonitorBackup
	if code := e.call(t, "GET", fmt.Sprintf("/backups/%d", b.ID), "", &detail); code != 200 || detail.LogTail != got.LogTail {
		t.Errorf("详情 = %d %+v", code, detail)
	}
	for _, path := range []string{"/backups/99", "/backups/x"} {
		if code := e.call(t, "GET", path, "", &protocol.ErrorBody{}); code != 404 {
			t.Errorf("%s = %d", path, code)
		}
	}
}

// 登记新的一次时，更早的还没结束的改为失败；补登以前的不影响后面正在进行的。
func TestBackupInterrupted(t *testing.T) {
	e := newEnv(t)
	first := e.start(t, "scheduled", t0.Add(-26*time.Hour))
	second := e.start(t, "manual", t0.Add(-time.Hour))
	early := e.start(t, "pre_restore", t0.Add(-48*time.Hour))
	for id, want := range map[int64]string{first.ID: "failed", second.ID: "running", early.ID: "running"} {
		b, err := e.svc.Backup(t.Context(), id)
		if err != nil || b.Status != want || (want == "failed") != (b.Error == "没有收到结果，可能中途被打断" && b.FinishedAt != nil) {
			t.Errorf("%+v %v，应为 %s", b, err, want)
		}
	}
	if list := e.events(t); len(list) != 1 || list[0] != "backup bad 每日自动备份失败：没有收到结果，可能中途被打断" || len(e.audit.got) != 1 {
		t.Errorf("最近事件 = %v，操作日志 = %+v", list, e.audit.got)
	}
}

// 从备份恢复以后，这次备份自己的记录还是“进行中”：先照原来的开始时间补登、回写结果，再登记恢复前备份，它就还是成功的。
func TestBackupAfterRestore(t *testing.T) {
	e := newEnv(t)
	at := t0.Add(-13 * time.Hour)
	used := e.start(t, "scheduled", at)
	again := e.start(t, "scheduled", at)
	if got, code := e.patch(t, again.ID, `{"status":"succeeded","snapshot_id":"a1b2c3d4","finished_at":"`+at.Add(20*time.Minute).Format(time.RFC3339)+`"}`); again.ID != used.ID || code != 200 || got.Status != "succeeded" {
		t.Fatalf("补发 = %d %+v，原来的编号 %d", code, got, used.ID)
	}
	e.start(t, "pre_restore", t0.Add(-time.Hour))
	if b, err := e.svc.Backup(t.Context(), used.ID); err != nil || b.Status != "succeeded" || b.SnapshotID != "a1b2c3d4" || len(e.audit.got) != 1 {
		t.Errorf("= %+v %v，操作日志 %d 条", b, err, len(e.audit.got))
	}
}

// 列表从新到旧翻页，不带日志；备份策略和下一次的时间来自集群上报，没上报过为 null。
func TestBackupList(t *testing.T) {
	e := newEnv(t)
	var ov protocol.MonitorOverview
	if err := e.svc.lastBackup(t.Context(), &ov); err != nil || ov.LastBackup != nil {
		t.Errorf("没有备份过 = %+v %v", ov.LastBackup, err)
	}
	var ids []int64
	for i := range 5 {
		b := e.start(t, "scheduled", t0.AddDate(0, 0, i-5))
		e.patch(t, b.ID, `{"status":"succeeded","log_tail":"日志"}`)
		ids = append([]int64{b.ID}, ids...)
	}
	var got []int64
	for cursor, pages := "", 0; pages < 3; pages++ {
		var l protocol.MonitorBackupListResponse
		if code := e.call(t, "GET", "/backups?limit=2&cursor="+cursor, "", &l); code != 200 || l.Policy != nil || l.NextRunAt != nil || len(l.Commands) != 4 || !strings.Contains(l.RestoreGuide, "复制这条命令") || l.Commands[1].Command != "imctl restore <快照 ID>" {
			t.Fatalf("列表 = %d %+v", code, l)
		}
		for _, b := range l.Items {
			if got = append(got, b.ID); b.LogTail != "" {
				t.Error("列表里不带日志")
			}
		}
		if cursor = l.NextCursor; (cursor == "") != (pages == 2) {
			t.Errorf("第 %d 页的游标 = %q", pages, cursor)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(ids) {
		t.Errorf("顺序 = %v，应为 %v", got, ids)
	}
	e.start(t, "manual", t0) // 正在进行的不算
	if err := e.svc.lastBackup(t.Context(), &ov); err != nil || ov.LastBackup == nil || ov.LastBackup.ID != ids[0] || ov.LastBackup.LogTail != "" {
		t.Errorf("概览 = %+v %v", ov.LastBackup, err)
	}
	if err := e.svc.ReportCluster(t.Context(), report(func(r *protocol.MonitorClusterReport) { r.Backup.Times = []string{"14:00", "02:00"} })); err != nil {
		t.Fatal(err)
	}
	var l protocol.MonitorBackupListResponse
	e.call(t, "GET", "/backups", "", &l)
	if l.Policy == nil || len(l.Policy.Times) != 2 || l.NextRunAt == nil || !l.NextRunAt.After(t0) || l.NextRunAt.Sub(t0) > 12*time.Hour || l.NextRunAt.In(time.Local).Hour()%12 != 2 {
		t.Errorf("备份策略 = %+v，下一次 %v", l.Policy, l.NextRunAt)
	}
	for _, q := range []string{"limit=101", "limit=-1", "cursor=x"} {
		if code := e.call(t, "GET", "/backups?"+q, "", &protocol.ErrorBody{}); code != 400 {
			t.Errorf("%s = %d", q, code)
		}
	}
}

// 不对的请求不写任何东西。
func TestOpsWritesInvalid(t *testing.T) {
	e := newEnv(t)
	b := e.start(t, "manual", t0)
	late := t0.Add(time.Hour).Format(time.RFC3339)
	event := func(s string) string {
		return `{"kind":"upgrade","host":"a","at":"2026-01-01T00:00:00Z","summary":"x"` + s + "}"
	}
	id := fmt.Sprintf("/backups/%d", b.ID)
	for _, c := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "/backups", `{"kind":"weekly","host":"a"}`, 400}, {"POST", "/backups", `{"kind":"manual"}`, 400}, {"POST", "/backups", `{"kind":"manual","host":"a","started_at":"` + late + `"}`, 400},
		{"PATCH", id, `{"status":"done"}`, 400}, {"PATCH", id, `{"progress":101}`, 400}, {"PATCH", id, `{"added_bytes":-1}`, 400}, {"PATCH", id, "{", 400},
		{"PATCH", id, `{"status":"failed","finished_at":"2020-01-01T00:00:00Z"}`, 400}, {"PATCH", "/backups/99", "{}", 404},
		{"POST", "/events", event(`,"kind":"reboot"`), 400}, {"POST", "/events", event(`,"summary":""`), 400}, {"POST", "/events", event(`,"at":"` + late + `"`), 400},
		{"POST", "/events", event(`,"detail":{"x":"` + strings.Repeat("长", 2000) + `"}`), 400},
	} {
		if code := e.opsCall(t, c.method, c.path, c.body, &protocol.ErrorBody{}); code != c.code {
			t.Errorf("%s %s %.60s = %d，应为 %d", c.method, c.path, c.body, code, c.code)
		}
	}
	if got, err := e.svc.Backup(t.Context(), b.ID); err != nil || got.Status != "running" || len(e.events(t))+len(e.audit.got) != 0 {
		t.Errorf("记录 = %+v %v，事件 %v", got, err, e.events(t))
	}
}

// 运维事件记进最近事件和操作日志；补发时重复的只记一次；清理操作日志的那条 imctl 自己写过日志。
func TestOpsEvents(t *testing.T) {
	e := newEnv(t)
	send := func(kind, user string, ok bool, summary string) {
		t.Helper()
		body, _ := json.Marshal(protocol.MonitorOpsEvent{Kind: kind, Host: "server-b", OSUser: user, At: t0.Add(-time.Hour), OK: ok, Summary: summary, Detail: map[string]any{"from": "1.0.3"}})
		if code := e.opsCall(t, "POST", "/events", string(body), nil); code != 204 {
			t.Errorf("%s = %d", kind, code)
		}
	}
	send("upgrade", "opsadmin", true, "升级 1.0.3 → 1.0.4")
	send("upgrade", "opsadmin", true, "升级 1.0.3 → 1.0.4")
	send("failover", "", true, "server-b 接替 server-a")
	send("restore", "opsadmin", false, "从快照 a1b2c3d4 恢复")
	send("audit_prune", "opsadmin", true, "清理 2026 年 1 月以前的操作日志")
	want := []string{"ops ok 清理 2026 年 1 月以前的操作日志：在 server-b 上执行（系统账号 opsadmin）", "ops bad 从快照 a1b2c3d4 恢复（失败）：在 server-b 上执行（系统账号 opsadmin）",
		"cluster warn server-b 接替 server-a：在 server-b 上自动执行", "ops ok 升级 1.0.3 → 1.0.4：在 server-b 上执行（系统账号 opsadmin）"}
	if got := e.events(t); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("最近事件 = %s", strings.Join(got, "\n"))
	}
	var actions []string
	for _, l := range e.audit.got {
		actions = append(actions, l.Action)
	}
	if l := e.audit.got; strings.Join(actions, " ") != "ops.upgrade ops.failover ops.restore" || l[0].Role != "ops" || l[0].Detail["os_user"] != "opsadmin" || l[0].Detail["ok"] != true || l[0].Detail["host"] != "server-b" {
		t.Errorf("操作日志 = %+v", l)
	}
}
