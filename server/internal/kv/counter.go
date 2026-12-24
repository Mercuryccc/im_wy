package kv

import (
	"context"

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
