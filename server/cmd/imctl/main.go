// Command imctl 是服务器上的运维命令行：安装、解锁、备份、恢复、升级、审计日志校验、重建搜索索引。
//
// 目前只有 version、admin、ca、audit 和 search reindex；其余子命令在「部署、运维与高可用」里实现。
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"im/server/internal/version"
)

const usage = `用法：imctl <子命令>

子命令：
  version          打印版本号
  admin create     创建系统内置管理员 admin，初始密码只显示一次
  admin reset-password  重置 admin 的密码，并让它的全部终端下线
  ca init          生成内网证书（根 CA、服务 CA、设备 CA 和服务器证书）
  ca server-cert   改服务器证书里的主机名和 IP
  ca show          显示根证书指纹和服务器证书
  audit verify     校验操作日志的哈希链
  audit prune      按后台设置的保留月数清理过期的操作日志
  search reindex   全量重建搜索索引并显示进度；期间搜索照常可用

安装、解锁、备份、恢复、升级等子命令在「部署、运维与高可用」里实现。`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(version.Version)
	case "admin":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := adminCmd(ctx, os.Args[2:], os.Stdout)
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "imctl:", err)
			os.Exit(1)
		}
	case "ca":
		if err := caCmd(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "imctl:", err)
			os.Exit(1)
		}
	case "audit":
		sigs := []os.Signal{os.Interrupt, syscall.SIGTERM}
		// SSH 断开时收到 SIGHUP：清理到一半也要写完操作日志再退出。用 nohup 运行时它已被忽略，
		// 不接管，让任务跑完；要在 Notify 之前判断，接管以后就不再是忽略了。
		if !signal.Ignored(syscall.SIGHUP) {
			sigs = append(sigs, syscall.SIGHUP)
		}
		ctx, stop := signal.NotifyContext(context.Background(), sigs...)
		err := auditCmd(ctx, os.Args[2:], os.Stdout)
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "imctl:", err)
			os.Exit(1)
		}
	case "search":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := searchCmd(ctx, os.Args[2:])
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, "imctl:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "未知子命令 %q\n\n%s\n", os.Args[1], usage)
		os.Exit(2)
	}
}
