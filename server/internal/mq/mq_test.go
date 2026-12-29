package mq_test

import (
	"context"
	"errors"
	"net"
	"strings"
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

// 地址写错时的错误里没有密码。
func TestBadURL(t *testing.T) {
	for _, url := range []string{"amqp://im:Key%zz@127.0.0.1:5672/", "amqp://im:Key/1@127.0.0.1:5672/", "http://im:Key@127.0.0.1/"} {
		if err := mq.New(url, "im-test").Ping(context.Background()); !errors.Is(err, mq.ErrURL) || strings.Contains(err.Error(), "Key") {
			t.Errorf("%s：%v", url, err)
		}
	}
}

// 没人监听的报错；连得上但不回应的，到 ctx 的时限就返回，不等客户端库自己的超时。
func TestConnUnreachable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := mq.New("amqp://im:x@127.0.0.1:1/", "im-test").Ping(ctx); err == nil {
		t.Error("连不上时应报错")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	short, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	if err := mq.New("amqp://im:x@"+l.Addr().String()+"/", "im-test").Ping(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("不回应的 = %v", err)
	}
}
