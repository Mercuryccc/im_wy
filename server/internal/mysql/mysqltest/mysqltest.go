// Package mysqltest 给集成测试建临时数据库：每次调用新建一个库并迁移到最新版本，测试结束时删掉。
//
// 环境变量 IM_TEST_MYSQL_DSN 指向一个有建库权限的账号，例如 root:root@tcp(127.0.0.1:3306)/；
// 没设时跳过集成测试（本机没有 MySQL 时）。CI 里同时设 IM_TEST_MYSQL_REQUIRED=1，没连上就失败，免得悄悄跳过。
package mysqltest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"testing"

	drv "github.com/go-sql-driver/mysql"

	"im/server/internal/mysql"
)

// New 返回一个迁移到最新版本的新数据库；没有设置 IM_TEST_MYSQL_DSN 时跳过当前测试。
func New(t testing.TB) *sql.DB {
	t.Helper()
	db, _ := NewDSN(t)
	return db
}

// NewDSN 同 New，另外返回这个库的连接串（给测试里启动的子进程用）。
func NewDSN(t testing.TB) (*sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("IM_TEST_MYSQL_DSN")
	if dsn == "" {
		if os.Getenv("IM_TEST_MYSQL_REQUIRED") != "" {
			t.Fatal("设置了 IM_TEST_MYSQL_REQUIRED，但没有设置 IM_TEST_MYSQL_DSN")
		}
		t.Skip("没有设置 IM_TEST_MYSQL_DSN，跳过 MySQL 集成测试")
	}
	ctx := context.Background()
	admin, err := mysql.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("连接测试用 MySQL：%v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "imtest_" + hex.EncodeToString(b)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name+" CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci"); err != nil {
		t.Fatalf("建测试库：%v", err)
	}
	t.Cleanup(func() { _, _ = admin.ExecContext(context.Background(), "DROP DATABASE "+name) })

	cfg, err := drv.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("IM_TEST_MYSQL_DSN 格式不对：%v", err)
	}
	cfg.DBName = name
	db, err := mysql.Open(ctx, cfg.FormatDSN())
	if err != nil {
		t.Fatalf("连接测试库：%v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := mysql.Migrate(ctx, db); err != nil {
		t.Fatalf("迁移测试库：%v", err)
	}
	return db, cfg.FormatDSN()
}
