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

// Account 是一个要限制权限的账号。
type Account struct {
	Env    string // 给出地址的环境变量，报错时用
	DSN    string
	Grants Grants
}

// restriction 是一个账号查好的情况：who 是“用户名@主机”，granted 是现在各表、各列上单独给过的权限。
type restriction struct {
	Account
	who     string
	granted []tableGrant
}

// Restrict 把各个账号在 admin 所在库的权限设成规定的：先按表授权，再收回整库的权限和各表、各列上多出来的权限，
// 已经在用的连接中间不会断。admin 的账号要能授权、能读 mysql 库。每次迁移后都要做，新表才有权限。
// 地址填错、账号重复、管理账号读不了 mysql 库，都在动手之前查出来，这时一条权限也不改。
func Restrict(ctx context.Context, admin *sql.DB, accounts ...Account) error {
	var me string
	var schema sql.NullString
	if err := admin.QueryRowContext(ctx, "SELECT CURRENT_USER(), DATABASE()").Scan(&me, &schema); err != nil {
		return err
	}
	var list []restriction
	for _, a := range accounts {
		cfg, err := drv.ParseDSN(a.DSN)
		if err != nil {
			return fmt.Errorf("%s 的格式不对：%w", a.Env, err)
		} else if cfg.DBName != schema.String {
			return fmt.Errorf("%s 和管理账号的地址不是同一个库：%s 和 %s", a.Env, cfg.DBName, schema.String)
		}
		r := restriction{Account: a}
		if r.who, err = currentUser(ctx, cfg); err != nil {
			return fmt.Errorf("%s：%w", a.Env, err)
		} else if r.who == me {
			return fmt.Errorf("%s 和管理账号是同一个账号 %s，要换一个只给本库用的账号", a.Env, me)
		}
		for _, o := range list {
			if o.who == r.who {
				return fmt.Errorf("%s 和 %s 是同一个账号 %s，要分成两个账号", a.Env, o.Env, r.who)
			}
		}
		r.granted, err = tableGrants(ctx, admin, r.who)
		if isError(err, 1142) {
			return fmt.Errorf("管理账号 %s 读不了 mysql 库，请给它 mysql.tables_priv 和 mysql.columns_priv 的 SELECT 权限：%w", me, err)
		} else if err != nil {
			return fmt.Errorf("查账号 %s 的权限：%w", r.who, err)
		}
		list = append(list, r)
	}
	tables, err := baseTables(ctx, admin)
	if err != nil {
		return err
	}
	for _, r := range list {
		if err := r.apply(ctx, admin, schema.String, tables); err != nil {
			return fmt.Errorf("设置账号 %s 的权限：%w", r.who, err)
		}
	}
	return nil
}

func (r restriction) apply(ctx context.Context, admin *sql.DB, schema string, tables []string) error {
	user, host := splitUser(r.who)
	to := quote(user) + "@" + quote(host)
	run := func(stmt string, missing uint16) error {
		if _, err := admin.ExecContext(ctx, stmt); err != nil && !isError(err, missing) {
			return err
		}
		return nil
	}
	for _, t := range tables {
		if priv := r.Grants.on(t); priv != "" {
			if err := run("GRANT "+priv+" ON "+ident(schema)+"."+ident(t)+" TO "+to, 0); err != nil {
				return err
			}
		}
	}
	// 库名里的 _、% 在整库授权里是通配符，授权时可能转义过，两种写法都收回。ALL PRIVILEGES 不含授权权，要单独收。
	names := []string{schema, strings.NewReplacer("_", `\_`, "%", `\%`).Replace(schema)}
	for _, name := range slices.Compact(names) {
		for _, what := range []string{"ALL PRIVILEGES", "GRANT OPTION"} {
			if err := run("REVOKE "+what+" ON "+ident(name)+".* FROM "+to, 1141); err != nil { // 1141：没有这条授权
				return err
			}
		}
	}
	// 只收回查到的、规定之外的，每项一条语句：一条语句里有一项没授过，MySQL 8.4 会整条报错，一项也不收回。
	for _, p := range r.granted {
		if slices.Contains(strings.Split(r.Grants.on(p.table), ", "), p.priv) {
			continue
		}
		what := p.priv
		if p.column != "" {
			what += " (" + ident(p.column) + ")"
		}
		if err := run("REVOKE "+what+" ON "+ident(schema)+"."+ident(p.table)+" FROM "+to, 0); err != nil {
			return err
		}
	}
	return nil
}

// splitUser 把 CURRENT_USER() 的“用户名@主机”分开；用户名里可以有 @。
func splitUser(who string) (user, host string) {
	i := strings.LastIndexByte(who, '@')
	return who[:i], who[i+1:]
}

// on 是规定的表 table 的权限。
func (g Grants) on(table string) string {
	if priv, ok := g[table]; ok {
		return priv
	}
	return g["*"]
}

type tableGrant struct{ table, column, priv string } // column 为空是整张表的权限

// tableGrants 查账号在当前库各表、各列上单独给过的权限，列的在前。
// 直接读授权表：没有权限时会报错；information_schema 只会少返回，容易当成没有多余的权限。
func tableGrants(ctx context.Context, db *sql.DB, who string) ([]tableGrant, error) {
	user, host := splitUser(who)
	rows, err := db.QueryContext(ctx, `
		SELECT 0 AS whole, Table_name, Column_name, Column_priv FROM mysql.columns_priv WHERE Db = DATABASE() AND User = ? AND Host = ?
		UNION ALL
		SELECT 1, Table_name, '', Table_priv FROM mysql.tables_priv WHERE Db = DATABASE() AND User = ? AND Host = ?
		ORDER BY whole`, user, host, user, host)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []tableGrant
	for rows.Next() {
		var whole bool
		var p tableGrant
		var privs string
		if err := rows.Scan(&whole, &p.table, &p.column, &privs); err != nil {
			return nil, err
		}
		for name := range strings.SplitSeq(privs, ",") {
			if p.priv = strings.ToUpper(name); p.priv == "" { // 表上只有列的权限
				continue
			} else if p.priv == "GRANT" {
				p.priv = "GRANT OPTION"
			}
			out = append(out, p)
		}
	}
	return out, rows.Err()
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
