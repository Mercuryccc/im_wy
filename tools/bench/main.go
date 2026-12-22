// Command bench 造虚构的聊天数据写进 Elasticsearch，量建索引的速度和占用
// （「工程与技术验证 · 验证：搜索、异步任务与并发」）。用法见 README.md。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "失败：", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法：bench load|report|reset，参数见 README.md")
	}
	e := newES()
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	switch args[0] {
	case "load":
		var s State
		fs.Int64Var(&s.Messages, "messages", 100_000, "消息条数")
		fs.Int64Var(&s.Files, "files", 1000, "文件份数")
		fs.IntVar(&s.MinGram, "min-gram", 2, "n 元子字段的最小长度：2 是技术设计的二元，1 是一元加二元")
		workers := fs.Int("workers", 4, "同时写入的协程数")
		_ = fs.Parse(args[1:])
		if s.Messages < 1 || s.Files < 0 || *workers < 1 || s.MinGram < 1 || s.MinGram > 2 {
			return fmt.Errorf("参数不对")
		}
		if err := load(ctx, e, s, *workers); err != nil {
			return err
		}
		return report(ctx, e)
	case "report":
		return report(ctx, e)
	case "reset":
		return e.reset(ctx)
	default:
		return fmt.Errorf("没有 %q 这个子命令", args[0])
	}
}
