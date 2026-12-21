// Package mqtest 给集成测试连到真实 RabbitMQ 的 mq.Conn，并给一个随机的名字前缀，各测试的交换机和队列互不干扰。
//
// 环境变量 IM_TEST_RABBITMQ_URL 是 RabbitMQ 地址（如 amqp://im:密码@127.0.0.1:5672/）；没设时跳过（本机没有
// RabbitMQ 时）。CI 里同时设 IM_TEST_RABBITMQ_REQUIRED=1，没连上就失败，免得悄悄跳过。
package mqtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"im/server/internal/mq"
)

// URL 返回测试用 RabbitMQ 的地址；没有设置时跳过当前测试。
func URL(t testing.TB) string {
	t.Helper()
	url := os.Getenv("IM_TEST_RABBITMQ_URL")
	if url == "" {
		if os.Getenv("IM_TEST_RABBITMQ_REQUIRED") != "" {
			t.Fatal("设置了 IM_TEST_RABBITMQ_REQUIRED，但没有设置 IM_TEST_RABBITMQ_URL")
		}
		t.Skip("没有设置 IM_TEST_RABBITMQ_URL，跳过 RabbitMQ 集成测试")
	}
	return url
}

// New 返回已连通的 mq.Conn 和随机前缀（形如 imtest.1a2b3c4d5e6f.），测试结束时关闭连接。
// 用这个前缀建的队列由测试自己删除（task 包的拓扑有删除方法）。
func New(t testing.TB) (*mq.Conn, string) {
	t.Helper()
	conn := mq.New(URL(t), "im-test")
	if err := conn.Ping(context.Background()); err != nil {
		t.Fatalf("连接测试用 RabbitMQ：%v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return conn, "imtest." + hex.EncodeToString(b) + "."
}
