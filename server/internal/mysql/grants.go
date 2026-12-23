package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	drv "github.com/go-sql-driver/mysql"
)

// Grants 是一个数据库账号在各表上的权限，“*”是没列出来的表；没有“*”时，没列出来的表没有权限。
type Grants map[string]string

var (
	// AppGrants 是 im-server、im-worker 用的账号的权限：操作日志只能查和写，不能改、不能删（技术设计「操作日志防篡改」）。
	AppGrants = Grants{"*": "SELECT, INSERT, UPDATE, DELETE", "audit_log": "SELECT, INSERT", "schema_migrations": "SELECT"}
	// AuditGrants 是 imctl audit prune 用的账号的权限。
	AuditGrants = Grants{"audit_log": "SELECT, INSERT, DELETE", "settings": "SELECT"}
)

// Grant 把 dsn 的账号在 admin 所在库的权限设成 g：先按表授权，再收回整库的权限，已经在用的连接中间不会断。
// admin 的账号要能授权。每次迁移后都要做，新表才有权限。
func Grant(ctx context.Context, admin *sql.DB, dsn string, g Grants) error {
	var me string
	var schema sql.NullString
	if err := admin.QueryRowContext(ctx, "SELECT CURRENT_USER(), DATABASE()").Scan(&me, &schema); err != nil {
		return err
	}
	cfg, err := drv.ParseDSN(dsn)
	if err != nil {
		return fmt.Errorf("MySQL 地址格式不对：%w", err)
	} else if cfg.DBName != schema.String {
		return fmt.Errorf("两个 MySQL 地址不是同一个库：%s 和 %s", cfg.DBName, schema.String)
	}
	who, err := currentUser(ctx, cfg)
	if err != nil {
		return err
	} else if who == me {
		return fmt.Errorf("要限制权限的账号和管理账号是同一个：%s", who)
	}
	tables, err := baseTables(ctx, admin)
	if err != nil {
		return err
	}
	i := strings.LastIndexByte(who, '@')
	to := quote(who[:i]) + "@" + quote(who[i+1:])
	run := func(stmt string, missing uint16) error {
		_, err := admin.ExecContext(ctx, stmt)
		if err != nil && !isError(err, missing) {
			return fmt.Errorf("设置账号 %s 的权限：%w", who, err)
		}
		return nil
	}
	var extra []string
	for _, t := range tables {
		priv, ok := g[t]
		if !ok {
			priv = g["*"]
		}
		if priv == "" {
			continue
		}
		if err := run("GRANT "+priv+" ON "+ident(schema.String)+"."+ident(t)+" TO "+to, 0); err != nil {
			return err
		}
		more := slices.DeleteFunc([]string{"SELECT", "INSERT", "UPDATE", "DELETE"}, func(p string) bool { return strings.Contains(priv, p) })
		if len(more) > 0 {
			extra = append(extra, "REVOKE "+strings.Join(more, ", ")+" ON "+ident(schema.String)+"."+ident(t)+" FROM "+to)
		}
	}
	// 库名里的 _、% 在整库授权里是通配符，授权时可能转义过，两种写法都收回。
	names := []string{schema.String, strings.NewReplacer("_", `\_`, "%", `\%`).Replace(schema.String)}
	for _, name := range slices.Compact(names) {
		if err := run("REVOKE ALL PRIVILEGES ON "+ident(name)+".* FROM "+to, 1141); err != nil { // 1141：没有这条授权
			return err
		}
	}
	for _, stmt := range extra {
		if err := run(stmt, 1147); err != nil { // 1147：没有这张表的授权
			return err
		}
	}
	return nil
}

// CanChange 报告 db 的账号能不能修改或删除表 table 的数据；只解释语句，不执行。
func CanChange(ctx context.Context, db *sql.DB, table string) (bool, error) {
	for _, stmt := range []string{"UPDATE " + ident(table) + " SET id = id WHERE 1 = 0", "DELETE FROM " + ident(table) + " WHERE 1 = 0"} {
		rows, err := db.QueryContext(ctx, "EXPLAIN "+stmt)
		if err == nil {
			return true, errors.Join(rows.Err(), rows.Close())
		} else if !isError(err, 1142) && !isError(err, 1143) { // 没有表、列的权限
			return false, err
		}
	}
	return false, nil
}

// currentUser 是 cfg 的账号在 MySQL 里的“用户名@主机”。连接时不带库名：账号可能还没有这个库的权限。
func currentUser(ctx context.Context, cfg *drv.Config) (string, error) {
	c := cfg.Clone()
	c.DBName = ""
	db, err := Open(ctx, c.FormatDSN())
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	var who string
	err = db.QueryRowContext(ctx, "SELECT CURRENT_USER()").Scan(&who)
	return who, err
}

func baseTables(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE' ORDER BY table_name")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func ident(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }

func quote(s string) string { return "'" + strings.NewReplacer(`\`, `\\`, "'", "''").Replace(s) + "'" }

func isError(err error, number uint16) bool {
	var me *drv.MySQLError
	return errors.As(err, &me) && me.Number == number
}
