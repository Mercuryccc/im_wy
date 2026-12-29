package kv_test

import (
	"bufio"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"im/server/internal/kv"
)

// Redis 连得上、但不再回应时，一次操作只重试一次就放弃，不占着请求和后台任务。每次要等到 ioTimeout。
func TestSilentServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	var sets atomic.Int32
	serve := func(c net.Conn) {
		defer func() { _ = c.Close() }()
		var a, b string // 前两行：命令写成“*参数个数、$长度、命令名、…”
		for s := bufio.NewScanner(c); s.Scan(); a, b = b, s.Text() {
			if !strings.HasPrefix(a, "*") {
				continue
			}
			if strings.EqualFold(s.Text(), "set") {
				sets.Add(1)
			} else { // 建立连接时的几条照常回应
				_, _ = io.WriteString(c, "-ERR unknown command\r\n")
			}
		}
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	c := kv.Open(l.Addr().String(), "")
	defer func() { _ = c.Close() }()
	if _, err := c.SetNX(t.Context(), "a", "1", time.Minute); err == nil || sets.Load() != 2 {
		t.Errorf("发了 %d 次：%v", sets.Load(), err)
	}
}
