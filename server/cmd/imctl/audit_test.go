package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/mysql/mysqltest"
)

func TestAuditUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"x"}, {"verify", "x"}, {"prune", "x"}} {
		if err := auditCmd(context.Background(), args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "用法") {
			t.Errorf("%v：%v", args, err)
		}
	}
}

// 完整时退出码为 0，被改过时报出位置、退出码非 0；两次都写了运行记录和操作日志。
func TestAuditVerifyCommand(t *testing.T) {
	conn := mysqltest.New(t)
	ctx := context.Background()
	l := audit.New(conn, nil)
	c := audit.NewChain(conn, l, t.TempDir(), nil)
	for range 3 {
		l.Record(ctx, auth.AuditEntry{Action: "auth.login", ActorID: 9})
	}
	var out bytes.Buffer
	if err := auditVerify(ctx, c, &out); err != nil || !strings.Contains(out.String(), "哈希链完整，共校验 3 条") {
		t.Errorf("完整时 %q，%v", out.String(), err)
	}
	if _, err := conn.ExecContext(ctx, "UPDATE audit_log SET actor_id = 10 WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	if err := auditVerify(ctx, c, &out); err == nil || !strings.Contains(err.Error(), "第 2 条") {
		t.Errorf("改过之后 %v", err)
	}
	for query, want := range map[string]int{
		"SELECT COUNT(*) FROM job_runs WHERE kind = 'audit_verify' AND `trigger` = 'imctl' AND status = 'succeeded'":                            2,
		"SELECT COUNT(*) FROM audit_log WHERE action = 'audit.chain.verify' AND actor_role = 'ops' AND JSON_EXTRACT(detail, '$.os_user') <> ''": 2,
	} {
		var n int
		if err := conn.QueryRowContext(ctx, query).Scan(&n); err != nil || n != want {
			t.Errorf("%s = %d，应为 %d，%v", query, n, want, err)
		}
	}
}

// 没有设置保留期时不清理；设了才清理，没有到期的删 0 条。
func TestAuditPruneCommand(t *testing.T) {
	conn := mysqltest.New(t)
	ctx := context.Background()
	c := audit.NewChain(conn, audit.New(conn, nil), t.TempDir(), nil)
	for months, want := range map[int]string{0: "不清理", 6: "删除了 0 条"} {
		var out bytes.Buffer
		if err := auditPrune(ctx, c, months, &out); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("%d 个月：%q，%v", months, out.String(), err)
		}
	}
}
