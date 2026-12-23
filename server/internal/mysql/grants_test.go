package mysql_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"im/server/internal/mysql"
	"im/server/internal/mysql/mysqltest"
)

// 应用账号对操作日志只能查和写，其他表照常读写，不能改表结构；清理账号只能碰操作日志和设置。
func TestGrant(t *testing.T) {
	admin, dsn := mysqltest.NewDSN(t)
	ctx := context.Background()
	open := func(dsn string) *sql.DB {
		t.Helper()
		db, err := mysql.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	try := func(name string, db *sql.DB, ok bool, stmts ...string) {
		t.Helper()
		for _, s := range stmts {
			if _, err := db.ExecContext(ctx, s); (err == nil) != ok {
				t.Errorf("%s执行 %q：%v，应能执行：%v", name, s, err, ok)
			}
		}
	}
	grant := func(dsn string, g mysql.Grants) {
		t.Helper()
		if err := mysql.Restrict(ctx, admin, mysql.Account{Env: "IM_MYSQL_DSN", DSN: dsn, Grants: g}); err != nil {
			t.Fatal(err)
		}
	}
	insert := `INSERT INTO audit_log (id, at, actor_role, actor_id, action, target, target_label, summary, detail, ip, prev_hash, hash)
		VALUES (1, NOW(3), 'user', 1, 'auth.login', '', '', '', '{}', '', REPEAT('0', 64), REPEAT('0', 64))`

	for name, whole := range map[string]bool{"有整库权限的": true, "没有权限的": false} {
		app := mysqltest.Account(t, admin, dsn, whole)
		if whole {
			if can, err := mysql.CanChange(ctx, open(app), "audit_log"); err != nil || !can {
				t.Errorf("限制前应能改操作日志：%v，%v", can, err)
			}
			// 整库的授权权，单独给过表、列的权限也要收回
			try("管理账号", admin, true, "GRANT USAGE ON "+database(app)+".* TO "+account(app)+" WITH GRANT OPTION",
				"GRANT UPDATE ON audit_log TO "+account(app), "GRANT DROP, ALTER, TRIGGER, UPDATE (ip) ON audit_log TO "+account(app),
				"GRANT ALTER ON users TO "+account(app)+" WITH GRANT OPTION", "GRANT UPDATE (dirty) ON schema_migrations TO "+account(app))
		}
		grant(app, mysql.AppGrants)
		grant(app, mysql.AppGrants) // 每次迁移都做一遍
		db := open(app)
		try(name, db, true, insert, "INSERT INTO settings (name, value, updated_by, updated_at) VALUES ('x', '{}', 1, NOW(3))", "UPDATE settings SET value = '[]'", "DELETE FROM settings")
		try(name, db, false, "UPDATE audit_log SET ip = '1'", "DELETE FROM audit_log", "TRUNCATE audit_log", "DROP TABLE audit_log",
			"CREATE TABLE x (id INT)", "ALTER TABLE users ADD x INT", "ALTER TABLE audit_log ADD x INT", "CREATE TRIGGER x BEFORE INSERT ON audit_log FOR EACH ROW SET NEW.ip = ''",
			"GRANT SELECT ON users TO "+account(app), "UPDATE schema_migrations SET dirty = 1")
		if can, err := mysql.CanChange(ctx, db, "audit_log"); err != nil || can {
			t.Errorf("%s限制后不应能改操作日志：%v，%v", name, can, err)
		}
		if err := mysql.CheckMigrated(ctx, db); err != nil {
			t.Errorf("%s限制后启动检查：%v", name, err)
		}
		try("管理账号", admin, true, "DELETE FROM audit_log", "CREATE TABLE later (id INT)")
		try(name, db, false, "INSERT INTO later VALUES (1)")
		grant(app, mysql.AppGrants)
		try(name, db, true, "INSERT INTO later VALUES (1)")
		try("管理账号", admin, true, "DROP TABLE later")
	}

	prune := mysqltest.Account(t, admin, dsn, false)
	try("管理账号", admin, true, "GRANT SELECT ON users TO "+account(prune)) // 规定里没有的表也要收回
	grant(prune, mysql.AuditGrants)
	db := open(prune)
	try("清理账号", db, true, insert, "DELETE FROM audit_log", "DO (SELECT COUNT(*) FROM settings)")
	try("清理账号", db, false, "UPDATE audit_log SET ip = '1'", "DO (SELECT COUNT(*) FROM users)", "DELETE FROM settings")

}

// 配置有问题时在动手之前就报错，说清是哪个环境变量、哪个账号，已有的权限不变。
func TestRestrictRefuses(t *testing.T) {
	root, dsn := mysqltest.NewDSN(t)
	ctx := context.Background()
	app, prune, blind := mysqltest.Account(t, root, dsn, true), mysqltest.Account(t, root, dsn, false), mysqltest.Account(t, root, dsn, true)
	if _, err := root.ExecContext(ctx, "GRANT USAGE ON "+database(dsn)+".* TO "+account(blind)+" WITH GRANT OPTION"); err != nil {
		t.Fatal(err)
	}
	grants := func() (out []string) {
		t.Helper()
		for _, a := range []string{app, prune} {
			rows, err := root.QueryContext(ctx, "SHOW GRANTS FOR "+account(a))
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var g string
				if err := rows.Scan(&g); err != nil {
					t.Fatal(err)
				}
				out = append(out, g)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	before := grants()
	for _, c := range []struct{ name, admin, app, prune, want string }{
		{"两个账号相同", dsn, app, app, "IM_MYSQL_AUDIT_DSN 和 IM_MYSQL_DSN 是同一个账号"},
		{"清理账号就是管理账号", dsn, app, dsn, "IM_MYSQL_AUDIT_DSN 和管理账号是同一个账号"},
		{"不是同一个库", dsn, app, strings.Replace(prune, "/imtest_", "/other_", 1), "IM_MYSQL_AUDIT_DSN 和管理账号的地址不是同一个库"},
		{"管理账号读不了 mysql 库", blind, app, prune, "管理账号 " + strings.Split(blind, ":")[0] + "@% 读不了 mysql 库"},
	} {
		admin, err := mysql.Open(ctx, c.admin)
		if err != nil {
			t.Fatal(err)
		}
		err = mysql.Restrict(ctx, admin, mysql.Account{Env: "IM_MYSQL_DSN", DSN: c.app, Grants: mysql.AppGrants},
			mysql.Account{Env: "IM_MYSQL_AUDIT_DSN", DSN: c.prune, Grants: mysql.AuditGrants})
		_ = admin.Close()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：%v", c.name, err)
		}
		if after := grants(); !slices.Equal(after, before) {
			t.Errorf("%s：权限变了\n前：%q\n后：%q", c.name, before, after)
		}
	}
}

// database 是连接串里的库名，写成 SQL 里的样子。
func database(dsn string) string {
	_, name, _ := strings.Cut(dsn, "/")
	name, _, _ = strings.Cut(name, "?")
	return "`" + name + "`"
}

// account 是连接串里的账号，写成 SQL 里的样子。
func account(dsn string) string {
	user, _, _ := strings.Cut(dsn, ":")
	return "'" + user + "'@'%'"
}
