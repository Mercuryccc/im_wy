package kv

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

// addScript：KEYS[1] 计数；ARGV：加多少。INCRBY 不改过期时间。
var addScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
  redis.call('INCRBY', KEYS[1], ARGV[1])
end
return 0
`)

// AddExisting 给已有的计数 key 加 delta，过期时间不变；key 不存在时不做任何事，等下次从数据库算出来。
func (c *Client) AddExisting(ctx context.Context, key string, delta int64) error {
	return addScript.Run(ctx, c.rdb, []string{c.Key(key)}, delta).Err()
}

// addWithinScript：KEYS[1] 计数；ARGV：加多少、过期时间（毫秒）。只在新建时设过期时间。
var addWithinScript = redis.NewScript(`
redis.call('INCRBY', KEYS[1], ARGV[1])
if redis.call('PTTL', KEYS[1]) < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 0
`)

// AddWithin 给计数 key 加 delta；没有时新建，从新建算起 ttl 以后清零。
func (c *Client) AddWithin(ctx context.Context, key string, delta int64, ttl time.Duration) error {
	if err := checkTTL(ttl); err != nil {
		return err
	}
	return addWithinScript.Run(ctx, c.rdb, []string{c.Key(key)}, delta, ttl.Milliseconds()).Err()
}
