package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"

	"im/server/internal/audit"
	"im/server/internal/config"
	"im/server/internal/mysql"
	"im/server/internal/settings"
)

const auditUsage = `用法：
  imctl audit verify   校验操作日志的哈希链，发现断裂时退出码为 1
  imctl audit prune    按后台设置的保留月数清理过期的操作日志；先校验，链断了不清理

verify 读 IM_MYSQL_DSN；prune 读 IM_MYSQL_AUDIT_DSN，要用能删除 audit_log 的单独账号。
锚点文件是数据目录（IM_DATA_DIR，默认 /data）下的 audit/anchors.log。`

// auditCmd 是 imctl audit <子命令>。
func auditCmd(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 1 || (args[0] != "verify" && args[0] != "prune") {
		return errors.New(auditUsage)
	}
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	name, dsn := "IM_MYSQL_DSN", cfg.MySQLDSN
	if args[0] == "prune" {
		name, dsn = "IM_MYSQL_AUDIT_DSN", cfg.MySQLAuditDSN
	}
	if dsn == "" {
		return fmt.Errorf("没有设置 %s（MySQL 地址）", name)
	}
	conn, err := mysql.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	c := audit.NewChain(conn, audit.New(conn, nil), cfg.DataDir, nil)
	if args[0] == "prune" {
		st, err := settings.New(conn).MessageSettings(ctx)
		if err != nil {
			return err
		}
		return auditPrune(ctx, c, st.AuditLogKeepMonths, out)
	}
	return auditVerify(ctx, c, out)
}

func auditVerify(ctx context.Context, c *audit.Chain, out io.Writer) error {
	osUser, host := whoami()
	res, err := c.VerifyNow(ctx, osUser, host, percent(out))
	if res == nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "范围：第 %d 条到第 %d 条\n%s\n", res.FromID, res.ToID, res.Msg())
	if res.Reason != "" {
		return errors.Join(fmt.Errorf("哈希链在第 %d 条断裂（%s）", res.BrokenAt, res.Reason), err)
	}
	if err != nil {
		return fmt.Errorf("校验通过，但没能记下这次校验：%w", err)
	}
	return nil
}

func auditPrune(ctx context.Context, c *audit.Chain, months int, out io.Writer) error {
	if months == 0 {
		_, _ = fmt.Fprintln(out, "后台没有设置操作日志的保留期，不清理")
		return nil
	}
	osUser, host := whoami()
	n, err := c.Prune(ctx, months, osUser, host, percent(out))
	if err != nil {
		if n > 0 {
			_, _ = fmt.Fprintf(out, "中断前已经删除了 %d 条，再执行一次会接着删\n", n)
		}
		return err
	}
	_, _ = fmt.Fprintf(out, "保留最近 %d 个月，删除了 %d 条\n", months, n)
	return nil
}

// percent 每走 10% 打印一次校验进度。
func percent(out io.Writer) func(int) {
	last := 0
	return func(pct int) {
		if pct/10 > last/10 {
			last = pct
			_, _ = fmt.Fprintf(out, "校验 %d%%\n", pct)
		}
	}
}

// whoami 是执行命令的系统账号和主机名，写进操作日志。用 sudo 执行时取原来的账号。
func whoami() (osUser, host string) {
	if u, err := user.Current(); err == nil {
		osUser = u.Username
	}
	host, _ = os.Hostname()
	return cmp.Or(os.Getenv("SUDO_USER"), osUser), host
}
