package org

import (
	"context"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/mysql/mysqltest"
)

func TestLockSnapshot(t *testing.T) {
	conn := mysqltest.New(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s：%v", q, err)
		}
	}
	at := time.Date(2027, 1, 11, 0, 0, 0, 0, time.UTC)
	for _, d := range [][2]int64{{1, 0}, {3, 1}, {4, 1}, {32, 3}} {
		exec("INSERT INTO departments (id, parent_id, name, path, source, created_at, updated_at) VALUES (?, NULLIF(?, 0), 'd', '/', 'manual', ?, ?)",
			d[0], d[1], at, at)
	}
	exec("INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at) VALUES (9, 'A9', '甲', 'x', 'active', 'manual', ?, ?)", at, at)
	exec("INSERT INTO user_departments (user_id, dept_id, is_primary, sort) VALUES (9, 32, TRUE, 4)")

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := db.New(conn).WithTx(tx)
	snap, err := LockSnapshot(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if snap.State != (State{}) || !snap.Live(32) || snap.LastSort(32, 0) != 5 || snap.LastSort(32, 9) != 1 || snap.LastSort(4, 0) != 1 {
		t.Errorf("快照不对：%+v", snap.State)
	}
	// 别的事务要等这个事务结束才能取号。
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if _, err := db.New(conn).NextOrgSeq(short); err == nil {
		t.Error("锁住之后别的事务还能取号")
	}
	seq, err := q.NextOrgSeq(ctx)
	if err != nil || seq != 1 {
		t.Fatalf("取号 %d，%v", seq, err)
	}
	if err := snap.TouchDepts(ctx, q, seq, []int64{32, 32}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := conn.QueryRowContext(ctx, "SELECT GROUP_CONCAT(id, ':', org_seq ORDER BY id) FROM departments").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "1:1,3:1,4:0,32:1" { // 部门和各级上级，不含别的分支
		t.Errorf("部门的变更序号 = %s", got)
	}
}
