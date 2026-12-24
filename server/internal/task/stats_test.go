package task

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"im/server/internal/mq"
	"im/server/internal/mysql/mysqltest"
)

// frozenMQ 是握手以后就不再回应的 RabbitMQ。
func frozenMQ(t *testing.T) *mq.Conn {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	frame := func(payload string) []byte { // 通道 0 上的一个方法帧
		return append(append([]byte{1, 0, 0, 0, 0, 0, byte(len(payload))}, payload...), 0xCE) //nolint:gosec // 只有几十个字节
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(io.Discard, c) }()
			_, _ = c.Write(frame("\x00\x0a\x00\x0a\x00\x09\x00\x00\x00\x00\x00\x00\x00\x05PLAIN\x00\x00\x00\x05en_US")) // start
			_, _ = c.Write(frame("\x00\x0a\x00\x1e\x00\x00\x00\x00\x00\x00\x00\x00"))                                   // tune
			_, _ = c.Write(frame("\x00\x0a\x00\x29\x00"))                                                               // open-ok
		}
	}()
	conn := mq.New("amqp://a:b@"+l.Addr().String()+"/", "test")
	t.Cleanup(func() { _ = conn.Close(); _ = l.Close() })
	return conn
}

// RabbitMQ 连着但不回应时按时返回错误；没投递出去的等了多久照样给出。
func TestQueuesWhileFrozen(t *testing.T) {
	conn, now := mysqltest.New(t), time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC)
	id := NewID()
	if _, err := conn.Exec("INSERT INTO outbox (task_id, queue, kind, payload, created_at) VALUES (?, 'a', 'x', '{}', ?)", id[:], now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	c := frozenMQ(t)
	if _, err := c.Get(context.Background()); err != nil {
		t.Fatalf("握手应当成功：%v", err)
	}
	m := &Meter{DB: conn, Conn: c, KV: mapKV{}, Topo: DefaultTopology()}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := m.Queues(ctx, []QueueConfig{{Name: "a", Label: "甲"}, {Name: "b"}}, now)
	if err == nil || len(got) != 2 || got[0].Name != "im.a" || got[0].Label != "甲" || got[0].Unfinished != time.Hour || got[1].Unfinished != 0 {
		t.Errorf("= %+v %v", got, err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("等了 %v", d)
	}
}
