package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"im/server/internal/ca"
)

const caUsage = `用法：
  imctl ca init --host <主机名或 IP> [--host …] [--data-dir /data]
  imctl ca server-cert --host <主机名或 IP> [--host …] [--data-dir /data]
  imctl ca show [--data-dir /data]

--host 写全部终端用来访问服务器的主机名和 IP。双机部署时两台用同一套证书，写上虚拟 IP。
数据目录默认取 IM_DATA_DIR，没有设置时是 /data；证书和私钥在它的 keys/ca 下。`

type hostList []string

func (h *hostList) String() string     { return strings.Join(*h, ",") }
func (h *hostList) Set(v string) error { *h = append(*h, v); return nil }

// caCmd 是 imctl ca：不连数据库，直接读写数据目录。
func caCmd(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(caUsage)
	}
	fs := flag.NewFlagSet("ca", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var hosts hostList
	fs.Var(&hosts, "host", "")
	dir := fs.String("data-dir", cmp.Or(os.Getenv("IM_DATA_DIR"), "/data"), "")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 {
		return errors.New(caUsage)
	}
	switch args[0] {
	case "init":
		if err := ca.Init(*dir, hosts, time.Now()); err != nil {
			return err
		}
	case "server-cert":
		if err := ca.IssueServer(*dir, hosts, time.Now()); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(out, "已重新签发服务器证书，运行中的 im-server 一小时内换上，重启则马上换上。")
	case "show":
	default:
		return errors.New(caUsage)
	}
	a, err := ca.Open(*dir, nil, nil)
	if err != nil {
		return err
	}
	fp, subject, until, _ := a.RootCAInfo()
	names, serverUntil := a.ServerInfo()
	_, err = fmt.Fprintf(out, "根证书：%s，有效期到 %s\nSHA-256 指纹（请公布给用户，导入前核对）：\n  %s\n服务器证书：%s，有效期到 %s，到期前 30 天自动续期\n",
		subject, until.Format(time.DateOnly), fp, strings.Join(names, "、"), serverUntil.Format(time.DateOnly))
	return err
}
