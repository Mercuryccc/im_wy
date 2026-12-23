package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"

	"im/server/internal/admin"
	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/ca"
	"im/server/internal/config"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

const adminUsage = `用法：
  imctl admin create           创建系统内置管理员 admin；已经有了就报错
  imctl admin reset-password   重置 admin 的密码，并让它的全部终端下线

随机生成的初始密码只在终端上显示一次，登录后必须先改密码。读 IM_MYSQL_DSN。`

// adminCmd 是 imctl admin <子命令>。密码不从参数里读，也不写进日志；标准输出不是终端时不执行，免得密码留在文件里。
func adminCmd(ctx context.Context, args []string, out *os.File) error {
	if len(args) != 1 || (args[0] != "create" && args[0] != "reset-password") {
		return errors.New(adminUsage)
	}
	if st, err := out.Stat(); err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return errors.New("初始密码只显示在终端上，不能把输出重定向到文件或管道；在容器里执行时要带 -it")
	}
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	if cfg.MySQLDSN == "" {
		return errors.New("没有设置 IM_MYSQL_DSN（MySQL 地址）")
	}
	conn, err := mysql.Open(ctx, cfg.MySQLDSN)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := mysql.CheckMigrated(ctx, conn); err != nil {
		return err
	}
	return builtinAdmin(ctx, conn, audit.New(conn, nil), args[0] == "create", out)
}

// builtinAdmin 创建内置管理员或重置它的密码，写一条操作日志后显示初始密码。
func builtinAdmin(ctx context.Context, conn *sql.DB, log auth.Auditor, create bool, out io.Writer) error {
	store := auth.NewMySQLStore(conn)
	store.SetCerts(ca.New(ca.Config{DB: conn})) // 重置时一起吊销设备证书；不签发，不用读证书文件
	b := admin.Builtin{DB: conn, Accounts: auth.New(auth.Config{Store: store})}
	osUser, host := whoami()
	detail := map[string]any{"os_user": osUser, "host": host}
	e := auth.AuditEntry{Action: "ops.admin_create", Role: protocol.AuditActorOps, Summary: "创建系统内置管理员", Detail: detail}
	var password string
	var err error
	if create {
		password, err = b.Create(ctx)
	} else {
		var devices int
		password, devices, err = b.ResetPassword(ctx)
		e.Action, e.Summary, detail["revoked_devices"] = "ops.admin_reset_password", "重置系统内置管理员的密码", devices
	}
	if err != nil {
		return err
	}
	log.Record(context.WithoutCancel(ctx), e) // 已经生效，这时按 Ctrl+C 也要写日志、显示密码
	_, err = fmt.Fprintf(out, "%s，完成。\n\n  登录账号：%s\n  初始密码：%s\n\n密码只显示这一次，请马上登录并改掉；没记下来时执行 imctl admin reset-password 换一个。\n",
		e.Summary, admin.BuiltinUsername, password)
	return err
}
