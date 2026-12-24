package kv_test

import (
	"context"
	"net"
	"testing"
	"time"

	"im/server/internal/kv"
)

// Redis 所在的主机没有回应时，一次操作几秒内就放弃，不占着请求和后台任务。
func TestSilentServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept() // 接下来不读也不回
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }()
		}
	}()
	c := kv.Open(l.Addr().String(), "")
	defer func() { _ = c.Close() }()
	start := time.Now()
	if _, err := c.SetNX(context.Background(), "a", "1", time.Minute); err == nil || time.Since(start) > 6*time.Second {
		t.Errorf("用了 %v：%v", time.Since(start), err)
	}
}
