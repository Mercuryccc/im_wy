package mysqltest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"testing"

	drv "github.com/go-sql-driver/mysql"
)

// Account 建一个临时账号，返回它连 dsn 那个库的连接串；grant 为真时先给它整个库的全部权限。测试结束时删掉。
func Account(t testing.TB, db *sql.DB, dsn string, grant bool) string {
	t.Helper()
	cfg, err := drv.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name, password := "imtest_"+hex.EncodeToString(b), hex.EncodeToString(b)
	ctx := context.Background()
	exec := func(q string) {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("建测试账号：%v", err)
		}
	}
	exec("CREATE USER '" + name + "'@'%' IDENTIFIED BY '" + password + "'")
	t.Cleanup(func() { _, _ = db.ExecContext(ctx, "DROP USER '"+name+"'@'%'") })
	if grant {
		exec("GRANT ALL PRIVILEGES ON `" + cfg.DBName + "`.* TO '" + name + "'@'%'")
	}
	cfg.User, cfg.Passwd = name, password
	return cfg.FormatDSN()
}
