package monitor

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/im"
)

// 连续几次不正常才告警，连续几次正常才恢复；中断过的重新数；同一个告警只有一行；没法判断时保持原样；重启后接着算。
func TestTracker(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	q := db.New(e.conn)
	tr := &tracker{q: q}
	n := 0
	step := func(tone string, skip ...string) {
		t.Helper()
		r := round{skip: map[alertKey]bool{}}
		if tone != "没有" {
			r.checks = []check{{kind: "cpu_high", subject: "server-a", tone: tone, title: fmt.Sprint("第 ", n, " 次"), fire: 3, clear: 2}}
		}
		for _, k := range skip {
			r.skipAll(k)
		}
		if err := tr.step(ctx, r, t0.Add(time.Duration(n)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		n++
	}
	rows := func(want string) {
		t.Helper()
		var got string
		if err := e.conn.QueryRow(`SELECT COALESCE(GROUP_CONCAT(CONCAT(status, ' ', tone, ' ', title, ' ', TIMESTAMPDIFF(MINUTE, ?, fired_at), '-',
			COALESCE(TIMESTAMPDIFF(MINUTE, ?, resolved_at), '')) ORDER BY id SEPARATOR ';'), '') FROM alerts`, t0, t0).Scan(&got); err != nil || got != want {
			t.Errorf("第 %d 次之后 = %q %v，应为 %q", n, got, err, want)
		}
	}
	step("warn")
	step("warn")
	step("")
	step("warn") // 3：重新数起
	step("warn")
	rows("")
	step("warn")
	rows("firing warn 第 5 次 3-")
	step("bad")
	step("")
	step("", "cpu_high") // 这一轮没法判断
	rows("firing bad 第 6 次 3-")
	tr = &tracker{q: q} // 重启
	step("")
	step("warn")
	rows("firing warn 第 10 次 3-")
	step("")
	step("没有")
	rows("resolved warn 第 10 次 3-12")
	if len(tr.tracks) != 0 {
		t.Errorf("恢复后还记着 %d 个", len(tr.tracks))
	}
	if n, err := CleanupAlerts(e.conn)(ctx, t0.Add(alertsKeep)); err != nil || n != 0 {
		t.Errorf("没到期就删了 %d %v", n, err)
	}
	if n, err := CleanupAlerts(e.conn)(ctx, t0.Add(alertsKeep+time.Hour)); err != nil || n != 1 {
		t.Errorf("到期删了 %d %v", n, err)
	}
}

// lossy 的写入都成功，但头 left 次等不到结果。
type lossy struct {
	db.DBTX
	left int
}

func (l *lossy) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	res, err := l.DBTX.ExecContext(ctx, q, args...)
	if l.left--; err == nil && l.left >= 0 {
		return nil, context.DeadlineExceeded
	}
	return res, err
}

// 写进去了、只是没等到结果的，不会再写一行；每人只收到一张开始和一张恢复。
func TestTrackerLostResult(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.exec(t, "INSERT INTO user_roles (user_id, role, created_at) VALUES (9, 'sysadmin', ?)", t0)
	e.svc.Sender = im.NewAppSender(im.NewStore(e.conn), func() time.Time { return t0 })
	conn := &lossy{DBTX: e.conn, left: 2}
	tr := &tracker{q: db.New(conn)}
	bad := round{checks: []check{{kind: "disk_usage", subject: "/data", tone: "bad", title: "磁盘 /data 已用 93%"}}}
	step := func(n int, r round, lost bool) {
		t.Helper()
		if err := tr.step(ctx, r, t0.Add(time.Duration(n)*time.Minute)); (err != nil) != lost {
			t.Errorf("第 %d 轮 = %v", n, err)
		}
		if err := e.svc.notify(ctx); err != nil {
			t.Fatal(err)
		}
	}
	step(0, bad, true)
	step(1, bad, true)
	step(2, bad, false)
	conn.left = 1
	step(3, round{}, true)
	step(4, round{}, false)
	var rows string
	if err := e.conn.QueryRow("SELECT GROUP_CONCAT(CONCAT(status, TIMESTAMPDIFF(MINUTE, ?, fired_at), TIMESTAMPDIFF(MINUTE, ?, last_seen_at)) SEPARATOR ';') FROM alerts", t0, t0).Scan(&rows); err != nil || rows != "resolved02" {
		t.Errorf("告警表 = %q %v", rows, err)
	}
	if got, _ := e.cards(t, 9); len(got) != 2 {
		t.Errorf("收到 %q", got)
	}

	// 上一轮的写入晚到了：已经重新读过表，还是撞上同一个告警
	q := db.New(e.conn)
	a := db.InsertAlertParams{Kind: "cpu_high", Subject: "a", Tone: "warn", Title: "一", Nonce: "n", Status: "firing", FiredAt: t0, LastSeenAt: t0}
	first, err1 := q.InsertAlert(ctx, a)
	a.Title, a.Nonce = "二", "m"
	second, err2 := q.InsertAlert(ctx, a)
	var row string
	if err := e.conn.QueryRow("SELECT CONCAT(title, nonce) FROM alerts WHERE id = ?", first).Scan(&row); err != nil || err1 != nil || err2 != nil || first != second || row != "二n" {
		t.Errorf("= %d %d %q %v %v %v", first, second, row, err, err1, err2)
	}
}

// MySQL 停着时发生的告警，恢复后补记一条。
func TestTrackerWhileMySQLDown(t *testing.T) {
	e := newEnv(t)
	tr := &tracker{q: e.svc.q}
	down, cancel := context.WithCancel(context.Background())
	cancel()
	bad := round{checks: []check{{kind: "health_check_failed", subject: "mysql", tone: "bad", title: "MySQL 不可用", clear: 1}}}
	for i := range 3 {
		if err := tr.step(down, bad, t0.Add(time.Duration(i)*time.Minute)); err == nil {
			t.Fatal("写不进去时应当返回错误")
		}
	}
	if err := tr.step(context.Background(), round{}, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	var a string
	if err := e.conn.QueryRow("SELECT CONCAT(status, TIMESTAMPDIFF(MINUTE, fired_at, last_seen_at), TIMESTAMPDIFF(MINUTE, fired_at, resolved_at)) FROM alerts").Scan(&a); err != nil || a != "resolved25" {
		t.Errorf("= %q %v", a, err)
	}
}
