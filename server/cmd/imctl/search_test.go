package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"im/server/internal/audit"
	"im/server/internal/mysql/mysqltest"
)

func TestSearchUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"x"}, {"reindex", "x"}} {
		if err := searchCmd(context.Background(), args); err == nil || !strings.Contains(err.Error(), "用法") {
			t.Errorf("%v：%v", args, err)
		}
	}
}

// 触发重建后等它完成；正在重建时接着看那一次的进度，不再触发第二次；失败时说明搜索仍用旧索引。
func TestReindexCommand(t *testing.T) {
	conn := mysqltest.New(t)
	run := func(while func()) (string, error) {
		t.Helper()
		var out bytes.Buffer
		done := make(chan error)
		go func() { done <- reindex(context.Background(), conn, audit.New(conn, nil), &out, 20*time.Millisecond) }()
		while()
		select {
		case err := <-done:
			return out.String(), err
		case <-time.After(20 * time.Second):
			t.Fatal("一直没结束")
			return "", nil
		}
	}
	finish := func(set string) { // 代替 im-worker：等有了运行记录再改
		t.Helper()
		for range 500 {
			res, err := conn.Exec("UPDATE job_runs SET " + set + " WHERE status = 'running'") //nolint:gosec // 测试里写死的语句
			if err != nil {
				t.Error(err)
				return
			}
			if n, _ := res.RowsAffected(); n > 0 {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("没有触发重建")
	}
	const succeeded = "status = 'succeeded', finished_at = started_at, summary = '重建了 6 份文档'"

	out, err := run(func() { finish("progress = 40"); time.Sleep(200 * time.Millisecond); finish(succeeded) })
	if err != nil || !strings.Contains(out, "已开始重建") || !strings.Contains(out, "40%") || !strings.Contains(out, "完成：重建了 6 份文档") {
		t.Errorf("输出 = %q，%v", out, err)
	}
	var tasks int
	if err := conn.QueryRow("SELECT COUNT(*) FROM outbox WHERE kind = 'task.job'").Scan(&tasks); err != nil || tasks != 1 {
		t.Errorf("投递了 %d 个任务，%v", tasks, err)
	}

	log := func() (n int, detail string) {
		t.Helper()
		if err := conn.QueryRow("SELECT COUNT(*), MAX(detail) FROM audit_log WHERE action = 'search.reindex.run' AND actor_role = 'ops'").Scan(&n, &detail); err != nil {
			t.Fatal(err)
		}
		return n, detail
	}
	osUser, host := whoami()
	name, _ := json.Marshal(osUser)
	if n, d := log(); n != 1 || !strings.Contains(d, `"os_user":`+string(name)) || !strings.Contains(d, `"host":"`+host+`"`) || !strings.Contains(d, `"run_id":`) {
		t.Errorf("操作日志 %d 条，%s", n, d)
	}

	if _, err := conn.Exec("INSERT INTO job_runs (kind, `trigger`, status, started_at, stats) VALUES ('search_reindex', 'imctl', 'running', NOW(3), '{}')"); err != nil {
		t.Fatal(err)
	}
	out, err = run(func() { time.Sleep(200 * time.Millisecond); finish("status = 'failed', error = '磁盘满了'") })
	if err == nil || !strings.Contains(err.Error(), "旧索引：磁盘满了") || !strings.Contains(out, "已经在重建") {
		t.Errorf("输出 = %q，%v", out, err)
	}
	if err := conn.QueryRow("SELECT COUNT(*) FROM job_runs").Scan(&tasks); err != nil || tasks != 2 {
		t.Errorf("有 %d 条运行记录，%v；正在重建时不该再触发", tasks, err)
	}
	if n, _ := log(); n != 1 {
		t.Errorf("接着看进度也写了日志，共 %d 条", n)
	}
}
