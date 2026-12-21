package mq_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"im/server/internal/mq"
	"im/server/internal/mq/mqtest"
)

func TestConnReconnects(t *testing.T) {
	c, _ := mqtest.New(t)
	ctx := context.Background()
	conn, err := c.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := c.Get(ctx); again != conn {
		t.Error("连接没断时应复用")
	}
	// 连接断了：下次使用时重连。
	_ = conn.Close()
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("断开后 Ping = %v", err)
	}
	if again, _ := c.Get(ctx); again == conn || again.IsClosed() {
		t.Error("应换成新连接")
	}
	_ = c.Close()
	if err := c.Ping(ctx); !errors.Is(err, mq.ErrClosed) {
		t.Errorf("关闭后 Ping = %v", err)
	}
}

func TestConnUnreachable(t *testing.T) {
	// 没人监听的端口：按超时返回错误，不卡住。
	c := mq.New("amqp://im:x@127.0.0.1:1/", "im-test")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	if err := c.Ping(ctx); err == nil {
		t.Fatal("连不上时应报错")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("用了 %s", d)
	}
}
