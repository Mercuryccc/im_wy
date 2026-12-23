package admin

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// confirmed 上传、确认并返回导入 ID。
func (e *env) confirmed(t *testing.T, users, depts []string) int64 {
	t.Helper()
	id := e.checked(t, users, depts)
	want(t, "确认", e.call(t, root, "POST", fmt.Sprint("/import/", id, "/confirm"), nil, nil), "202")
	return id
}

func (e *env) finish(t *testing.T, busy bool) {
	t.Helper()
	if got, err := e.svc.finishImports(t.Context()); got != busy || err != nil {
		t.Errorf("finishImports = %v %v，应为 %v", got, err, busy)
	}
}

func TestImportDone(t *testing.T) {
	e := newEnv(t)
	id := e.confirmed(t, []string{"甲|N0001|13900000001|后勤处、财务部|司机||", "乙|N0002|13900000002|财务部|会计||", "丙|N0003|139|财务部|会计||"}, []string{"后勤处|"})
	path := fmt.Sprint("/import/", id, "/passwords")
	s, _ := e.download(t, root, "GET", path, nil, "")
	want(t, "还没写完", s, "410 passwords_unavailable")
	e.finish(t, true)
	e.work(t, id)
	e.audits, e.orgN = nil, 0
	e.finish(t, false)
	e.finish(t, false) // 只通知一次
	if a := e.audits; e.orgN != 1 || len(a) != 1 || a[0].Action != "admin.import.confirm" || a[0].ActorID != root || a[0].Role != "sysadmin" ||
		a[0].Summary != "导入完成：新建 1 个部门、2 人，跳过 1 行" || fmt.Sprint(a[0].Detail) != "map[created_depts:1 created_users:2 skipped_rows:1]" {
		t.Errorf("推送 %d 次，日志 = %+v", e.orgN, a)
	}

	name, rows := e.download(t, root, "GET", path, nil, "初始密码")
	if name != fmt.Sprintf("初始密码-%d.xlsx", id) || len(rows) != 3 || rows[0] != "姓名|工号|主部门|初始密码" || !strings.HasPrefix(rows[1], "甲|N0001|后勤处|") {
		t.Fatalf("初始密码 = %s %q", name, rows)
	}
	if s := e.login(t, "N0002", strings.Split(rows[2], "|")[3]); s != "ok change" {
		t.Errorf("用初始密码登录 = %s", s)
	}
	if a := e.audits[1]; a.Action != "admin.import.passwords_download" || fmt.Sprint(a.Detail) != "map[count:2]" || strings.Contains(fmt.Sprint(a), strings.Split(rows[1], "|")[3]) {
		t.Errorf("日志 = %+v", a)
	}
	s, _ = e.download(t, root, "GET", path, nil, "")
	want(t, "下载第二次", s, "410 passwords_unavailable")
	if e.imported(t, id).Result.PasswordsAvailable || e.row(t, "SELECT COUNT(passwords) FROM user_imports") != "0" {
		t.Error("下载后密文应删掉")
	}
	s, _ = e.download(t, root, "GET", "/import/99/passwords", nil, "")
	want(t, "不存在", s, "404 not_found")
}

func TestImportPasswordsExpire(t *testing.T) {
	e := newEnv(t)
	id := e.confirmed(t, []string{"甲|N0001|13900000001|财务部|会计||"}, nil)
	e.work(t, id)
	e.now = t0.Add(30*time.Minute - time.Second)
	e.finish(t, false)
	if !e.imported(t, id).Result.PasswordsAvailable {
		t.Error("30 分钟内应能下载")
	}
	e.now = t0.Add(30 * time.Minute)
	s, _ := e.download(t, root, "GET", fmt.Sprint("/import/", id, "/passwords"), nil, "")
	want(t, "过期", s, "410 passwords_unavailable")
	if e.imported(t, id).Result.PasswordsAvailable || e.row(t, "SELECT COUNT(passwords) FROM user_imports") != "1" {
		t.Error("过期但还没清理")
	}
	e.finish(t, false)
	if e.row(t, "SELECT COUNT(passwords) FROM user_imports") != "0" {
		t.Error("过期后密文应删掉")
	}
}

// 一直没写完的作废，之后任务再执行也不写入；失败的也写一条结果日志。
func TestImportStuck(t *testing.T) {
	e := newEnv(t)
	id := e.confirmed(t, []string{"甲|N0001|13900000001|财务部|会计||"}, nil)
	e.now = t0.Add(2 * time.Hour)
	e.finish(t, true)
	e.now = t0.Add(2*time.Hour + time.Second)
	e.audits, e.orgN = nil, 0
	e.finish(t, false)
	e.work(t, id)
	msg := "等待写入的时间太长，已作废，请重新上传"
	if v := e.imported(t, id); v.Status != "failed" || v.Error != msg || v.Result != nil || e.row(t, "SELECT COUNT(*) FROM users") != "8" {
		t.Errorf("作废后 = %+v", v)
	}
	if a := e.audits; e.orgN != 0 || len(a) != 1 || a[0].Summary != "导入失败："+msg || fmt.Sprint(a[0].Detail) != "map[error:"+msg+"]" {
		t.Errorf("推送 %d 次，日志 = %+v", e.orgN, a)
	}
}

// RunImports 被确认叫醒，写完后自己发现并通知。
func TestRunImports(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() { defer close(stopped); e.svc.RunImports(ctx) }()
	id := e.confirmed(t, []string{"甲|N0001|13900000001|财务部|会计||"}, nil)
	e.work(t, id)
	deadline := time.Now().Add(20 * time.Second)
	for e.row(t, "SELECT COUNT(logged_at) FROM user_imports") != "1" {
		if time.Now().After(deadline) {
			t.Fatal("20 秒内没有通知")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-stopped
	if e.orgN != 1 {
		t.Errorf("推送 %d 次", e.orgN)
	}
}
