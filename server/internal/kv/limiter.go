package kv

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// 令牌桶限流（各接口文档的「频率限制」）：桶容量 Count，每 Per 补满 Count 个；超出时返回还要等多久（Retry-After）。
//
// 键：rl:{名称}:{计数对象}，哈希 {t: 剩余令牌, ts: 上次计算的时间（毫秒）}，桶补满所需的时间后过期。

// Limit 是一条限额，例如每分钟 60 次为 Limit{Count: 60, Per: time.Minute}。
type Limit struct {
	Count int
	Per   time.Duration
}

// Limiter 是令牌桶限流。Redis 不可用时 Allow 返回错误，由调用方决定放行还是拒绝。
type Limiter struct{ c *Client }

// Limiter 返回令牌桶限流。
func (c *Client) Limiter() *Limiter { return &Limiter{c: c} }

// bucketScript：KEYS[1] 桶；ARGV：现在（毫秒）、容量、补满容量所需的毫秒数、本次消耗、过期时间（毫秒）。
// 返回 {是否放行, 还要等多少毫秒}。补充速度用“容量/毫秒数”两个整数算，不传小数：
// 传小数的速率再取倒数会有浮点误差（例如每小时 1 次算出 3600000.0000001 毫秒，向上取整后多 1 秒）。
var bucketScript = redis.NewScript(`
local now = tonumber(ARGV[1])
local burst = tonumber(ARGV[2])
local per = tonumber(ARGV[3])
local cost = tonumber(ARGV[4])
local b = redis.call('HMGET', KEYS[1], 't', 'ts')
local tokens = tonumber(b[1])
local ts = tonumber(b[2])
if tokens == nil or ts == nil then
  tokens = burst
  ts = now
end
if now > ts then
  tokens = math.min(burst, tokens + (now - ts) * burst / per)
  ts = now
end
local ok = 0
local wait = 0
if tokens >= cost then
  tokens = tokens - cost
  ok = 1
else
  wait = math.ceil((cost - tokens) * per / burst)
end
redis.call('HSET', KEYS[1], 't', tostring(tokens), 'ts', tostring(ts))
redis.call('PEXPIRE', KEYS[1], ARGV[5])
return {ok, wait}
`)

// Allow 从 name 的 subject（用户、设备、IP 等）的桶里取一个令牌。不放行时 retryAfter 是要等的时间（至少 1 秒）。
func (l *Limiter) Allow(ctx context.Context, name, subject string, lim Limit, now time.Time) (ok bool, retryAfter time.Duration, err error) {
	if lim.Count <= 0 || lim.Per < time.Millisecond {
		return false, 0, fmt.Errorf("kv: 限额 %s 不合法：%+v", name, lim)
	}
	ttl := lim.Per + time.Second // 桶补满后就和新桶一样，可以过期
	res, err := bucketScript.Run(ctx, l.c.rdb, []string{l.c.Key("rl:" + name + ":" + subject)},
		now.UnixMilli(), lim.Count, lim.Per.Milliseconds(), 1, ttl.Milliseconds()).Int64Slice()
	if err != nil {
		return false, 0, err
	}
	if res[0] == 1 {
		return true, 0, nil
	}
	wait := time.Duration(res[1]) * time.Millisecond
	return false, max(wait, time.Second), nil
}
