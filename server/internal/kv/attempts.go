package kv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Attempts 是放在 Redis 里的密码失败计数，给还没有账号的工号用（实现 auth.AttemptCounter；有账号的计在 users 表）。
// 计数从最后一次失败起 lockFor 后过期；达到阈值时锁定 lockFor，锁定到期后清零。Redis 重启后清零，和原来放内存一样是可丢失的数据。
//
// 键：attempt:{工号的 SHA-256}，哈希 {c: 次数, l: 锁定到期时间（毫秒），没锁为 0}。
type Attempts struct{ c *Client }

// Attempts 返回密码失败计数。
func (c *Client) Attempts() *Attempts { return &Attempts{c: c} }

func attemptKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "attempt:" + hex.EncodeToString(sum[:])
}

// failScript：KEYS[1] 计数；ARGV：现在（毫秒）、锁定时长（毫秒）、阈值。返回 {次数, 锁定到期（毫秒，没锁为 0）}。
var failScript = redis.NewScript(`
local now = tonumber(ARGV[1])
local lockMs = tonumber(ARGV[2])
local l = tonumber(redis.call('HGET', KEYS[1], 'l') or '0')
if l > 0 and l <= now then
  redis.call('DEL', KEYS[1])
  l = 0
end
local c = redis.call('HINCRBY', KEYS[1], 'c', 1)
if c >= tonumber(ARGV[3]) then
  l = now + lockMs
end
redis.call('HSET', KEYS[1], 'l', tostring(l))
redis.call('PEXPIRE', KEYS[1], lockMs)
return {c, l}
`)

// LockedUntil 返回锁定到期时间；没锁定时为零值。
func (a *Attempts) LockedUntil(ctx context.Context, key string, now time.Time) (time.Time, error) {
	v, err := a.c.rdb.HGet(ctx, a.c.Key(attemptKey(key)), "l").Result()
	if errors.Is(err, redis.Nil) {
		return time.Time{}, nil
	} else if err != nil {
		return time.Time{}, err
	}
	ms, err := strconv.ParseInt(v, 10, 64)
	if err != nil || ms <= now.UnixMilli() {
		return time.Time{}, nil
	}
	return time.UnixMilli(ms).UTC(), nil
}

// Fail 记一次失败，返回连续失败的次数；达到 threshold 时锁定 lockFor，并返回锁定到期时间。
func (a *Attempts) Fail(ctx context.Context, key string, now time.Time, threshold int, lockFor time.Duration) (int, time.Time, error) {
	if lockFor <= 0 {
		return 0, time.Time{}, ErrNoTTL
	}
	res, err := failScript.Run(ctx, a.c.rdb, []string{a.c.Key(attemptKey(key))},
		now.UnixMilli(), lockFor.Milliseconds(), threshold).Int64Slice()
	if err != nil {
		return 0, time.Time{}, err
	}
	var until time.Time
	if res[1] > 0 {
		until = time.UnixMilli(res[1]).UTC()
	}
	return int(res[0]), until, nil
}

// Reset 清零计数（密码正确时）。
func (a *Attempts) Reset(ctx context.Context, key string) error {
	return a.c.Del(ctx, attemptKey(key))
}

// 同时进行的请求数（例如同一 IP 同时下载安装包的个数，docs/api/http/client.md「频率限制」）。
//
// 键：slots:{名称}:{计数对象}，有序集合，成员是一次请求的令牌，分数是它的到期时间（毫秒）。请求结束时释放；
// 进程意外退出没释放的，到期后不再占位。

// acquireScript：KEYS[1] 集合；ARGV：现在（毫秒）、上限、令牌、到期（毫秒）、键的过期时间（毫秒）。返回 1 表示拿到。
var acquireScript = redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[2]) then
  return 0
end
redis.call('ZADD', KEYS[1], ARGV[4], ARGV[3])
redis.call('PEXPIRE', KEYS[1], ARGV[5])
return 1
`)

// Acquire 占一个名额；已有 limit 个没释放也没到期时 ok 为 false。拿到时返回释放用的令牌，hold 后自动到期。
func (c *Client) Acquire(ctx context.Context, name, subject string, limit int, hold time.Duration, now time.Time) (token string, ok bool, err error) {
	if hold <= 0 {
		return "", false, ErrNoTTL
	}
	token = NewCode()
	n, err := acquireScript.Run(ctx, c.rdb, []string{c.Key("slots:" + name + ":" + subject)},
		now.UnixMilli(), limit, token, now.Add(hold).UnixMilli(), hold.Milliseconds()).Int()
	if err != nil || n != 1 {
		return "", false, err
	}
	return token, true, nil
}

// Release 释放 Acquire 占的名额。
func (c *Client) Release(ctx context.Context, name, subject, token string) error {
	return c.rdb.ZRem(ctx, c.Key("slots:"+name+":"+subject), token).Err()
}
