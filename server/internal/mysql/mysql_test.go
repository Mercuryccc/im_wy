package mysql_test

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"im/server/internal/mysql"
	"im/server/internal/mysql/mysqltest"
)

func TestLatestVersion(t *testing.T) {
	v, err := mysql.LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if v < 5 {
		t.Errorf("LatestVersion() = %d, want >= 5", v)
	}
}

func TestOpenRejectsBadDSN(t *testing.T) {
	if _, err := mysql.Open(context.Background(), "not a dsn"); err == nil {
		t.Error("Open(bad dsn) error = nil, want error")
	}
}

// 就绪检查用的连接池只有一条连接，和业务的分开。
func TestOpenProbe(t *testing.T) {
	dsn := os.Getenv("IM_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("没有设置 IM_TEST_MYSQL_DSN")
	}
	for want, open := range map[int]func(context.Context, string) (*sql.DB, error){50: mysql.Open, 1: mysql.OpenProbe} {
		db, err := open(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		if got := db.Stats().MaxOpenConnections; got != want {
			t.Errorf("最多 %d 条连接，应为 %d", got, want)
		}
		_ = db.Close()
	}
}

// 集成测试：迁移后版本是最新、会话设置统一成 UTC 和 READ COMMITTED、表的字符集是 utf8mb4。
func TestMigrateAndSessionSettings(t *testing.T) {
	db := mysqltest.New(t)
	ctx := context.Background()
	if err := mysql.CheckMigrated(ctx, db); err != nil {
		t.Fatalf("CheckMigrated() = %v", err)
	}
	if err := mysql.Migrate(ctx, db); err != nil { // 再跑一次什么都不做
		t.Fatalf("second Migrate() = %v", err)
	}
	var tz, iso string
	if err := db.QueryRowContext(ctx, "SELECT @@session.time_zone, @@session.transaction_isolation").Scan(&tz, &iso); err != nil {
		t.Fatal(err)
	}
	if tz != "+00:00" || iso != "READ-COMMITTED" {
		t.Errorf("time_zone = %q, isolation = %q; want +00:00 and READ-COMMITTED", tz, iso)
	}
	for _, table := range []string{"users", "user_roles", "devices", "sessions", "registrations"} {
		var collation string
		err := db.QueryRowContext(ctx,
			"SELECT table_collation FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", table).Scan(&collation)
		if err != nil {
			t.Fatalf("表 %s：%v", table, err)
		}
		if collation != "utf8mb4_0900_ai_ci" {
			t.Errorf("表 %s 的排序规则 = %q, want utf8mb4_0900_ai_ci", table, collation)
		}
	}
}

func TestCheckMigratedOnEmptyDatabase(t *testing.T) {
	db := mysqltest.New(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "DROP TABLE schema_migrations"); err != nil {
		t.Fatal(err)
	}
	if err := mysql.CheckMigrated(ctx, db); err == nil {
		t.Error("CheckMigrated() on a database without schema_migrations = nil, want error")
	}
}
