// Package mysql 打开 MySQL 连接，执行和检查数据库迁移（golang-migrate，迁移文件见 server/migrations）。
package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	drv "github.com/go-sql-driver/mysql"
	"github.com/golang-migrate/migrate/v4"
	migratemysql "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"im/server/migrations"
)

// Open 按 DSN（go-sql-driver/mysql 格式，例如 im:密码@tcp(127.0.0.1:3306)/im）打开连接池并检查能连上。
//
// 不管 DSN 里怎么写，每条连接都统一成技术设计「数据模型 · MySQL 约定」的设置：
// 时间按 UTC 读写、utf8mb4、事务隔离级别 READ COMMITTED。这样服务器配置漏了某一项也不会出错。
func Open(ctx context.Context, dsn string) (*sql.DB, error) { return open(ctx, dsn, 50) }

// OpenProbe 打开只有一条连接的连接池，给就绪检查用：业务的连接都在忙时，检查不用跟着排队，不会被当成数据库坏了。
func OpenProbe(ctx context.Context, dsn string) (*sql.DB, error) { return open(ctx, dsn, 1) }

func open(ctx context.Context, dsn string, conns int) (*sql.DB, error) {
	cfg, err := drv.ParseDSN(dsn)
	if err != nil {
		return nil, fmt.Errorf("MySQL 地址格式不对：%w", err)
	}
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	cfg.Collation = "utf8mb4_0900_ai_ci"
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	cfg.Params["time_zone"] = "'+00:00'"
	cfg.Params["transaction_isolation"] = "'READ-COMMITTED'"
	connector, err := drv.NewConnector(cfg)
	if err != nil {
		return nil, fmt.Errorf("MySQL 地址格式不对：%w", err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(min(conns, 10))
	db.SetConnMaxLifetime(30 * time.Minute)

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连不上 MySQL：%w", err)
	}
	return db, nil
}

// Migrate 把数据库迁移到最新版本；已是最新时什么都不做。迁移只向前。
func Migrate(ctx context.Context, db *sql.DB) error {
	m, closeFn, err := newMigrate(ctx, db)
	if err != nil {
		return err
	}
	defer closeFn()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("数据库迁移失败：%w", err)
	}
	return nil
}

// CheckMigrated 检查数据库已迁移到本程序带的最新版本，没有时返回错误，提示先运行 imserver migrate。
// im-server 启动时调用：表结构比代码旧时不启动，免得请求跑到一半才出错。
func CheckMigrated(ctx context.Context, db *sql.DB) error {
	m, closeFn, err := newMigrate(ctx, db)
	if err != nil {
		return err
	}
	defer closeFn()
	latest, err := LatestVersion()
	if err != nil {
		return err
	}
	cur, dirty, err := m.Version()
	switch {
	case errors.Is(err, migrate.ErrNilVersion):
		return fmt.Errorf("数据库还没有建表，请先运行 imserver migrate")
	case err != nil:
		return fmt.Errorf("读取数据库迁移版本失败：%w", err)
	case dirty:
		return fmt.Errorf("数据库迁移 %d 上次没有执行完（dirty），需要人工处理后再启动", cur)
	case cur < latest:
		return fmt.Errorf("数据库结构是第 %d 版，本程序需要第 %d 版，请先运行 imserver migrate", cur, latest)
	case cur > latest:
		return fmt.Errorf("数据库结构是第 %d 版，比本程序（第 %d 版）新，请用新版本的程序", cur, latest)
	}
	return nil
}

// LatestVersion 返回本程序带的最新迁移序号。
func LatestVersion() (uint, error) {
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return 0, fmt.Errorf("读取迁移文件失败：%w", err)
	}
	defer func() { _ = src.Close() }()
	v, err := src.First()
	if err != nil {
		return 0, fmt.Errorf("没有迁移文件：%w", err)
	}
	for {
		next, err := src.Next(v)
		if errors.Is(err, fs.ErrNotExist) {
			return v, nil
		}
		if err != nil {
			return 0, fmt.Errorf("读取迁移文件失败：%w", err)
		}
		v = next
	}
}

// newMigrate 用连接池里单独的一条连接建迁移器；关闭时只还这条连接，不关连接池。
func newMigrate(ctx context.Context, db *sql.DB) (*migrate.Migrate, func(), error) {
	src, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return nil, nil, fmt.Errorf("读取迁移文件失败：%w", err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = src.Close()
		return nil, nil, fmt.Errorf("连不上 MySQL：%w", err)
	}
	target, err := migratemysql.WithConnection(ctx, conn, &migratemysql.Config{})
	if err != nil {
		_ = conn.Close()
		_ = src.Close()
		return nil, nil, fmt.Errorf("初始化数据库迁移失败：%w", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "mysql", target)
	if err != nil {
		_ = target.Close()
		_ = src.Close()
		return nil, nil, fmt.Errorf("初始化数据库迁移失败：%w", err)
	}
	return m, func() { _, _ = m.Close() }, nil
}

// IsDuplicateKey 判断错误是否是唯一键冲突（MySQL 错误 1062）。
func IsDuplicateKey(err error) bool {
	var me *drv.MySQLError
	return errors.As(err, &me) && me.Number == 1062
}

// DuplicateKey 返回冲突的唯一键名，不是唯一键冲突时为空。错误信息的末尾是 for key '表名.键名'。
func DuplicateKey(err error) string {
	var me *drv.MySQLError
	if !errors.As(err, &me) || me.Number != 1062 {
		return ""
	}
	msg := strings.TrimSuffix(me.Message, "'")
	return msg[strings.LastIndexAny(msg, "'.")+1:]
}
