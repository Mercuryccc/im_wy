// Command bench 造虚构的聊天数据写进 Elasticsearch，量建索引的速度和占用、搜索用时和新消息可搜到的延迟
// （「工程与技术验证 · 验证：搜索、异步任务与并发」）。用法见 README.md。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "失败：", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法：bench load|search|report|reset|seed|chat-report|upload|messages-sql|timing|ai|ai-model|resources|outage-report|score|judge，参数见 README.md")
	}
	e := newES()
	fs := flag.NewFlagSet(args[0], flag.ExitOnError)
	switch args[0] {
	case "load":
		var s State
		fs.Int64Var(&s.Messages, "messages", 100_000, "消息条数")
		fs.Int64Var(&s.Files, "files", 1000, "文件份数")
		fs.IntVar(&s.MinGram, "min-gram", 1, "n 元子字段的最小长度：1 是一元加二元（单字也能搜到），2 是只有二元")
		workers := fs.Int("workers", 4, "同时写入的协程数")
		_ = fs.Parse(args[1:])
		if s.Messages < 1 || s.Files < 0 || *workers < 1 || s.MinGram < 1 || s.MinGram > 2 {
			return fmt.Errorf("参数不对")
		}
		if err := load(ctx, e, s, *workers); err != nil {
			return err
		}
		return report(ctx, e)
	case "search":
		n := fs.Int("n", 1800, "每轮查询次数")
		workers := fs.Int("workers", 8, "并发数")
		rate := fs.Int("rate", 20, "同时每秒写入的新消息条数")
		_ = fs.Parse(args[1:])
		if *n < 1 || *workers < 1 || *rate < 1 {
			return fmt.Errorf("参数不对")
		}
		return search(ctx, e, *n, *workers, *rate)
	case "seed":
		if len(args) != 2 {
			return fmt.Errorf("用法：bench seed <目录>")
		}
		return seed(args[1])
	case "upload":
		url := fs.String("url", "http://127.0.0.1:18080", "im-server 地址")
		kind := fs.String("kind", "image", "image 图片，docx、text 存进文件库的 Word 文档、文本文件")
		n := fs.Int("n", 100, "份数")
		width := fs.Int("width", 1200, "图片宽度，高是它的四分之三")
		every := fs.Duration("every", 0, "逐份上传时的间隔；0 为 16 路并发")
		_ = fs.Parse(args[1:])
		return upload(ctx, *url, fs.Arg(0), *kind, *n, *width, *every)
	case "messages-sql":
		n := fs.Int64("n", 1_000_000, "条数")
		_ = fs.Parse(args[1:])
		return messagesSQL(*n, os.Stdout)
	case "ai":
		url := fs.String("url", "http://127.0.0.1:18080", "im-server 地址")
		n := fs.Int("n", 50, "同时用的人数")
		rounds := fs.Int("rounds", 3, "每人生成几次")
		_ = fs.Parse(args[1:])
		return aiLoad(ctx, *url, fs.Arg(0), *n, *rounds)
	case "ai-model":
		listen := fs.String("listen", "127.0.0.1:18090", "监听地址")
		first := fs.Duration("first", time.Second, "多久出第一个字")
		speed := fs.Int("speed", 40, "每秒几个字")
		chars := fs.Int("chars", 300, "一共几个字")
		_ = fs.Parse(args[1:])
		if *speed < 1 || *chars < 1 {
			return errors.New("-speed 和 -chars 至少是 1")
		}
		srv := &http.Server{Addr: *listen, Handler: aiModel(*first, *speed, *chars), ReadHeaderTimeout: 10 * time.Second}
		defer context.AfterFunc(ctx, func() { _ = srv.Close() })() // 停止信号只取消 ctx，不关就一直不退出
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case "timing":
		api := fs.String("api", "127.0.0.1:18081=http://127.0.0.1:18080", "监听地址=imserver 地址")
		es := fs.String("es", "127.0.0.1:19200=http://127.0.0.1:9200", "监听地址=Elasticsearch 地址")
		_ = fs.Parse(args[1:])
		apiListen, apiURL, ok1 := strings.Cut(*api, "=")
		esListen, esURL, ok2 := strings.Cut(*es, "=")
		if !ok1 || !ok2 || fs.NArg() != 1 {
			return fmt.Errorf("用法：bench timing [-api …] [-es …] <停下时把用时写到哪个文件>")
		}
		return timing(ctx, apiListen, apiURL, esListen, esURL, fs.Arg(0))
	case "score":
		_ = fs.Parse(args[1:])
		if fs.NArg() != 1 {
			return errors.New("用法：bench score <记分的文件>")
		}
		return saveScore(fs.Arg(0), 10*time.Second)
	case "judge":
		_ = fs.Parse(args[1:])
		if fs.NArg() != 2 {
			return errors.New("用法：bench judge <记分的文件> <k6 的结果>")
		}
		return judge(fs.Arg(0), fs.Arg(1), os.Stdout)
	case "chat-report":
		restarts := fs.String("restarts", "", "server.sh 记下的重启时刻")
		_ = fs.Parse(args[1:])
		return chatReport(fs.Arg(0), *restarts)
	case "outage-report":
		terminals := fs.Int("terminals", 0, "应有多少个聊天终端")
		_ = fs.Parse(args[1:])
		if fs.NArg() != 3 {
			return errors.New("用法：bench outage-report -terminals <个数> <k6 的输出> <停和恢复的时刻> <数据库里多出来的消息 ID>")
		}
		return reportOutage(fs.Arg(0), fs.Arg(1), fs.Arg(2), *terminals, os.Stdout)
	case "resources":
		if len(args) != 2 {
			return errors.New("用法：bench resources <mixed.sh 记下的用量>")
		}
		return resources(args[1], os.Stdout)
	case "report":
		return report(ctx, e)
	case "reset":
		return e.reset(ctx)
	default:
		return fmt.Errorf("没有 %q 这个子命令", args[0])
	}
}
