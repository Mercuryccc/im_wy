// Command imctl 是服务器上的运维命令行：安装、解锁、备份、恢复、升级、审计日志校验、重建搜索索引。
//
// 目前只有 version 和 search reindex；其余子命令在「部署、运维与高可用」里实现。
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
