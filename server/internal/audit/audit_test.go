package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

// logRow 是库里的一行，不经过本包的代码读出来。
type logRow struct {
	id, actorID                                                   int64
	at                                                            time.Time
	role, action, target, label, summary, detail, ip, prev, hash_ string
}

func readAll(t *testing.T, conn *sql.DB) []logRow {
	t.Helper()
	rows, err := conn.QueryContext(context.Background(),
		"SELECT id, at, actor_role, actor_id, action, target, target_label, summary, detail, ip, prev_hash, hash FROM audit_log ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []logRow
	for rows.Next() {
		var r logRow
		if err := rows.Scan(&r.id, &r.at, &r.role, &r.actorID, &r.action, &r.target, &r.label, &r.summary, &r.detail, &r.ip, &r.prev, &r.hash_); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// 几个进程同时写：一条不少，ID 连续，每条都接着上一条的哈希。
func TestConcurrentWrites(t *testing.T) {
	conn := mysqltest.New(t)
	ctx := context.Background()
	const procs, each = 3, 60
	var wg sync.WaitGroup
	for p := range procs {
		l := New(conn, nil)
		for i := range each {
			wg.Go(func() {
				l.Record(ctx, auth.AuditEntry{Action: "file.download", ActorID: int64(p + 1), Target: fmt.Sprintf("file:%d", i), Detail: map[string]any{"i": i}})
			})
		}
	}
	wg.Wait()
	rows := readAll(t, conn)
	if len(rows) != procs*each {
		t.Fatalf("写了 %d 条，应为 %d", len(rows), procs*each)
	}
	prev := strings.Repeat("0", 64)
	for i, r := range rows {
		if r.id != int64(i+1) || r.prev != prev {
			t.Fatalf("第 %d 条：id %d，prev_hash %s，应接 %s", i+1, r.id, r.prev, prev)
		}
		prev = r.hash_
	}
}

// 哈希按文档的算法算，和库里存的一致；detail 每层按键排序，其余字段原样。
func TestHashMatchesDoc(t *testing.T) {
	conn := mysqltest.New(t)
	l := New(conn, nil)
	at := time.Date(2026, 12, 15, 1, 12, 0, 123456789, time.UTC)
	l.clock = func() time.Time { return at }
	l.Record(context.Background(), auth.AuditEntry{Action: "admin.user.disable", ActorID: 9, Role: protocol.AuditActorSysadmin, Target: "user:12",
		TargetLabel: "孙悦（IT0031）", Summary: `停用 "孙悦" <原因 & 说明>`, IP: "10.0.0.1",
		Detail: map[string]any{"z": 1.5, "a": struct {
			B int64 `json:"b"`
			A []int `json:"a"`
		}{B: 1 << 60, A: []int{2, 1}}}})
	want := `[1,"2026-12-15T01:12:00.123000Z","sysadmin",9,"admin.user.disable","user:12","孙悦（IT0031）","停用 \"孙悦\" <原因 & 说明>",` +
		`{"a":{"a":[2,1],"b":1152921504606846976},"z":1.5},"10.0.0.1"]`
	sum := sha256.Sum256([]byte(strings.Repeat("0", 64) + "\n" + want))
	rows := readAll(t, conn)
	if len(rows) != 1 || rows[0].hash_ != hex.EncodeToString(sum[:]) {
		t.Fatalf("哈希和文档的算法不一致：%+v", rows)
	}
}

// 缺省值、超长和不合法的内容都能写进去。
func TestDefaultsAndLimits(t *testing.T) {
	conn := mysqltest.New(t)
	l := New(conn, nil)
	ctx := context.Background()
	l.Record(ctx, auth.AuditEntry{Action: "auth.logout", ActorID: 9})
	l.Record(ctx, auth.AuditEntry{Action: "notice.publish", Target: strings.Repeat("长", 200), TargetLabel: strings.Repeat("长", 400),
		Summary: strings.Repeat("长", 2000) + "\xff", IP: "不是地址", Detail: map[string]any{"title": "a\xffb", "names": []any{map[string]any{"name": strings.Repeat("长", 5000)}}}})
	rows := readAll(t, conn)
	if len(rows) != 2 {
		t.Fatalf("写了 %d 条", len(rows))
	}
	if r := rows[0]; r.role != protocol.AuditActorUser || r.summary != "退出登录" || r.detail != "{}" || r.ip != "" || r.target != "" {
		t.Errorf("缺省值不对：%+v", r)
	}
	r := rows[1]
	if n := len([]rune(r.target)); n != targetMax {
		t.Errorf("target 有 %d 个字", n)
	}
	if n := len([]rune(r.summary)); n != summaryMax || !strings.HasSuffix(r.summary, "…") {
		t.Errorf("summary 有 %d 个字", n)
	}
	if r.ip != "" || r.detail != `{"names":[{"name":"`+strings.Repeat("长", detailMax-1)+"…\"}],\"title\":\"a\uFFFDb\"}" {
		t.Errorf("ip %q，detail %q", r.ip, r.detail)
	}
}

// 写不进数据库时不影响业务，整条写进服务日志；锁被占着时也一样，之后能接着写。
func TestWriteFailureGoesToServiceLog(t *testing.T) {
	conn := mysqltest.New(t)
	ctx := context.Background()
	var buf bytes.Buffer
	l := New(conn, slog.New(slog.NewJSONHandler(&buf, nil)))
	if _, err := conn.ExecContext(ctx, "RENAME TABLE audit_log TO audit_log_away"); err != nil {
		t.Fatal(err)
	}
	l.Record(ctx, auth.AuditEntry{Action: "admin.user.disable", ActorID: 9, Target: "user:12", Detail: map[string]any{"reason": "离职"}})
	for _, want := range []string{"audit_write_failed", "admin.user.disable", "user:12", "离职"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("服务日志里没有 %s：%s", want, buf.String())
		}
	}
	if _, err := conn.ExecContext(ctx, "RENAME TABLE audit_log_away TO audit_log"); err != nil {
		t.Fatal(err)
	}
	l.Record(ctx, auth.AuditEntry{Action: "auth.login", ActorID: 9})
	if rows := readAll(t, conn); len(rows) != 1 || rows[0].id != 1 {
		t.Errorf("恢复后写了 %+v", rows)
	}
}

// 请求已经取消，日志照写。
func TestCancelledRequestStillLogged(t *testing.T) {
	conn := mysqltest.New(t)
	l := New(conn, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.Record(ctx, auth.AuditEntry{Action: "auth.login", ActorID: 9})
	l.Record(context.Background(), auth.AuditEntry{Action: "auth.logout", ActorID: 9}) // 等前一条所在的批写完
	if rows := readAll(t, conn); len(rows) != 2 || rows[0].action != "auth.login" {
		t.Errorf("写了 %+v", rows)
	}
}
