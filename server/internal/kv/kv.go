// Package kv 封装 Redis（技术设计「技术选型」：Redis 只放可丢失、可重建、带过期时间的临时数据）。
//
// 约定：
//   - 键名统一加前缀（生产为 DefaultPrefix），调用方只给后半段；各模块用自己的第一段，如 presence:、rl:、otc:。
//   - 写入一律带过期时间：本包只提供带过期时间的写操作，过期时间不大于 0 时报错，不会留下永久的键。
//   - Redis 不可用时返回错误，由调用方决定怎样降级；权威数据只在 MySQL。
package kv

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// DefaultPrefix 是生产环境的键名前缀。
const DefaultPrefix = "im:"

// 连接和单次命令的超时：就绪检查每项 2 秒（docs/api/http/monitor.md），命令超时不应比它长。
const (
	dialTimeout = 2 * time.Second
	ioTimeout   = 2 * time.Second
	// 默认拨号 5 次、命令重试 3 次，主机没有回应时一次操作要等 40 多秒。用的地方在 Redis 不可用时都有退路，等不了这么久。
	// 命令留一次重试：Redis 重启后，连接池里的旧连接第一次用会失败。
	dialTries  = 1
	cmdRetries = 1
)

// ErrNoTTL 是写入时没有给过期时间。
var ErrNoTTL = errors.New("kv: 写入 Redis 必须带过期时间")

// Client 是加了前缀的 Redis 客户端，可并发使用。连接断开后由 go-redis 自动重连。
type Client struct {
	rdb    *redis.Client
	prefix string
}

// Open 返回连到 addr 的客户端，键名前缀为 DefaultPrefix。不在这里连通：Redis 暂时不可用时，
// im-server 照常启动，由就绪检查报告不可用（docs/api/http/monitor.md「GET /readyz」）。
func Open(addr, password string) *Client {
	return New(redis.NewClient(&redis.Options{
		Addr:          addr,
		Password:      password,
		DialTimeout:   dialTimeout,
		ReadTimeout:   ioTimeout,
		WriteTimeout:  ioTimeout,
		DialerRetries: dialTries,
		MaxRetries:    cmdRetries,
	}), DefaultPrefix)
}

// New 用已有的 go-redis 客户端和前缀组装 Client（测试用不同的前缀隔离）。
func New(rdb *redis.Client, prefix string) *Client {
	return &Client{rdb: rdb, prefix: prefix}
}

// Key 返回加了前缀的完整键名。
func (c *Client) Key(k string) string { return c.prefix + k }

// Ping 检查 Redis 可用。
func (c *Client) Ping(ctx context.Context) error {
	return c.rdb.Ping(ctx).Err()
}

// Memory 返回 Redis 占用的内存和上限（maxmemory，没有设置时为 0），字节。
func (c *Client) Memory(ctx context.Context) (used, limit int64, err error) {
	info, err := c.rdb.Info(ctx, "memory").Result()
	if err != nil {
		return 0, 0, err
	}
	for line := range strings.Lines(info) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), ":")
		switch k {
		case "used_memory":
			used, err = strconv.ParseInt(v, 10, 64)
		case "maxmemory":
			limit, err = strconv.ParseInt(v, 10, 64)
		}
		if err != nil {
			return 0, 0, fmt.Errorf("读 Redis 的内存信息：%w", err)
		}
	}
	return used, limit, nil
}

// Close 关闭连接池。
func (c *Client) Close() error { return c.rdb.Close() }

func checkTTL(ttl time.Duration) error {
	if ttl <= 0 {
		return fmt.Errorf("%w（当前为 %s）", ErrNoTTL, ttl)
	}
	return nil
}

// Set 写入 key，ttl 后过期。
func (c *Client) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	if err := checkTTL(ttl); err != nil {
		return err
	}
	return c.rdb.Set(ctx, c.Key(key), value, ttl).Err()
}

// SetNX 在 key 不存在时写入并返回 true；已存在时不改、返回 false。
func (c *Client) SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	if err := checkTTL(ttl); err != nil {
		return false, err
	}
	err := c.rdb.SetArgs(ctx, c.Key(key), value, redis.SetArgs{Mode: "NX", TTL: ttl}).Err()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	return err == nil, err
}

// Get 读 key；不存在（或已过期）时 ok 为 false。
func (c *Client) Get(ctx context.Context, key string) (value string, ok bool, err error) {
	v, err := c.rdb.Get(ctx, c.Key(key)).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	return v, err == nil, err
}

// GetDel 读出 key 并删除，两步是一个原子操作：同一个键只有一个调用方能取到。
func (c *Client) GetDel(ctx context.Context, key string) (value string, ok bool, err error) {
	v, err := c.rdb.GetDel(ctx, c.Key(key)).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	return v, err == nil, err
}

// Del 删除 key（不存在时不报错）。
func (c *Client) Del(ctx context.Context, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	full := make([]string, len(keys))
	for i, k := range keys {
		full[i] = c.Key(k)
	}
	return c.rdb.Del(ctx, full...).Err()
}

// TTL 返回 key 剩余的过期时间；不存在时 ok 为 false。
func (c *Client) TTL(ctx context.Context, key string) (ttl time.Duration, ok bool, err error) {
	d, err := c.rdb.PTTL(ctx, c.Key(key)).Result()
	if err != nil {
		return 0, false, err
	}
	if d < 0 { // -2 不存在；-1 没有过期时间（本包不会写出这样的键）
		return 0, false, nil
	}
	return d, true, nil
}
