// Command imctl 是服务器上的运维命令行：安装、解锁、备份、恢复、升级、审计日志校验。
//
// 骨架阶段只有 version；其余子命令在「部署、运维与高可用」里实现。
package main

import (
	"fmt"
	"os"

	"im/server/internal/version"
)

const usage = `用法：imctl <子命令>

子命令：
  version   打印版本号

安装、解锁、备份、恢复、升级等子命令在「部署、运维与高可用」里实现。`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		fmt.Println(version.Version)
	default:
		fmt.Fprintf(os.Stderr, "未知子命令 %q\n\n%s\n", os.Args[1], usage)
		os.Exit(2)
	}
}
