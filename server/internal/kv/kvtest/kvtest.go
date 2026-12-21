// Package kvtest 给集成测试一个连到真实 Redis 的 kv.Client：每次调用用一个随机的键名前缀，测试结束时删掉这些键。
//
// 环境变量 IM_TEST_REDIS_ADDR 是 Redis 地址（如 127.0.0.1:6379），IM_TEST_REDIS_PASSWORD 是密码（可不设）；
// 没设地址时跳过（本机没有 Redis 时）。CI 里同时设 IM_TEST_REDIS_REQUIRED=1，没连上就失败，免得悄悄跳过。
package kvtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/redis/go-redis/v9"

	"im/server/internal/kv"
)

// Addr 返回测试用 Redis 的地址和密码；没有设置时跳过当前测试。
func Addr(t testing.TB) (addr, password string) {
	t.Helper()
	addr = os.Getenv("IM_TEST_REDIS_ADDR")
	if addr == "" {
		if os.Getenv("IM_TEST_REDIS_REQUIRED") != "" {
			t.Fatal("设置了 IM_TEST_REDIS_REQUIRED，但没有设置 IM_TEST_REDIS_ADDR")
		}
		t.Skip("没有设置 IM_TEST_REDIS_ADDR，跳过 Redis 集成测试")
	}
	return addr, os.Getenv("IM_TEST_REDIS_PASSWORD")
}

// New 返回加了随机前缀的 kv.Client 和底层的 go-redis 客户端（用于检查键名、过期时间）。
func New(t testing.TB) (*kv.Client, *redis.Client) {
	t.Helper()
	addr, password := Addr(t)
	rdb := redis.NewClient(&redis.Options{Addr: addr, Password: password})
	ctx := context.Background()
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		t.Fatalf("连接测试用 Redis：%v", err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	prefix := "imtest:" + hex.EncodeToString(b) + ":"
	t.Cleanup(func() {
		iter := rdb.Scan(ctx, 0, prefix+"*", 200).Iterator()
		var keys []string
		for iter.Next(ctx) {
			keys = append(keys, iter.Val())
		}
		if len(keys) > 0 {
			_ = rdb.Del(ctx, keys...).Err()
		}
		_ = rdb.Close()
	})
	return kv.New(rdb, prefix), rdb
}
