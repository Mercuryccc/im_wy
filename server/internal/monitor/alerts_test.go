package monitor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"im/server/internal/db"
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
		r := round{skip: map[string]bool{}}
		if tone != "没有" {
			r.checks = []check{{kind: "cpu_high", subject: "server-a", tone: tone, title: fmt.Sprint("第 ", n, " 次"), fire: 3, clear: 2}}
		}
		for _, k := range skip {
			r.skip[k] = true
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
