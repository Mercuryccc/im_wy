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
