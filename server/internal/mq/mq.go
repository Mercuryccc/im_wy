// Package mq 管理到 RabbitMQ 的连接：按需连接，断线后下次使用时重连。
// 队列拓扑、发布和消费在 internal/task（技术设计「关键取舍」：后台任务走消息队列）。
package mq

import (
	"context"
	"errors"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// 连接超时：就绪检查每项 2 秒（docs/api/http/monitor.md）。心跳 10 秒，RabbitMQ 停掉后约 20 秒内发现。
const (
	dialTimeout = 2 * time.Second
	heartbeat   = 10 * time.Second
)

// Conn 是一条可重连的 RabbitMQ 连接，可并发使用。
type Conn struct {
	url  string
	name string

	mu     sync.Mutex
	conn   *amqp.Connection
	closed bool
}

// ErrClosed 是 Conn 已关闭；ErrURL 是地址写错了，不带原来的错误：它会把整个地址连同密码写进日志。
var (
	ErrClosed = errors.New("mq: 连接已关闭")
	ErrURL    = errors.New("RabbitMQ 地址的格式不对，应为 amqp://用户:密码@主机:5672/，密码里的特殊字符要写成 %XX")
)

// New 返回 Conn；name 是在 RabbitMQ 管理界面里显示的连接名（如 im-server、im-worker）。不在这里连接：
// RabbitMQ 暂时不可用时，im-server 照常启动，由就绪检查报告不可用。
func New(url, name string) *Conn {
	return &Conn{url: url, name: name}
}

// Get 返回当前可用的连接，断开过就重连。返回的连接随时可能断开，调用方用 NotifyClose 或出错后再调 Get。
func (c *Conn) Get(ctx context.Context) (*amqp.Connection, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}
	if c.conn != nil && !c.conn.IsClosed() {
		return c.conn, nil
	}
	if _, err := amqp.ParseURI(c.url); err != nil {
		return nil, ErrURL
	}
	type result struct {
		conn *amqp.Connection
		err  error
	}
	done := make(chan result, 1)
	go func() {
		conn, err := amqp.DialConfig(c.url, amqp.Config{
			Dial:       amqp.DefaultDial(dialTimeout),
			Heartbeat:  heartbeat,
			Properties: amqp.Table{"connection_name": c.name},
		})
		done <- result{conn, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return nil, r.err
		}
		c.conn = r.conn
		return r.conn, nil
	case <-ctx.Done():
		go func() { // 等拨号结束后关掉，免得留下没人用的连接
			if r := <-done; r.conn != nil {
				_ = r.conn.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// Channel 在当前连接上开一个通道，用完由调用方关闭。
func (c *Conn) Channel(ctx context.Context) (*amqp.Channel, error) {
	conn, err := c.Get(ctx)
	if err != nil {
		return nil, err
	}
	return conn.Channel()
}

// Ping 检查连接和通道可用：开一个通道再关掉。
func (c *Conn) Ping(ctx context.Context) error {
	ch, err := c.Channel(ctx)
	if err != nil {
		return err
	}
	return ch.Close()
}

// Close 关闭连接，之后 Get 返回 ErrClosed。RabbitMQ 不回应时最多等 dialTimeout。
func (c *Conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.conn == nil || c.conn.IsClosed() {
		return nil
	}
	return c.conn.CloseDeadline(time.Now().Add(dialTimeout))
}
