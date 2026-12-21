package kv

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"im/server/internal/protocol"
)

// 在线状态（docs/api/http/org.md「在线状态」「GET /api/v1/org/presence」）。由「网关、会话与消息写入」的 gateway
// 在终端连上、心跳、上报空闲、断开时写入；丢了（Redis 重启）随下一次心跳或重连重建，手动状态丢了就回到自动。
//
// 键：
//   - presence:u:{用户 ID}：哈希，终端 ID → "到期时间（毫秒）:是否空闲（0/1）"。每个终端各有到期时间，
//     服务器意外退出没来得及清理的终端到期后不算在线；整个键随每次写入续期。
//   - presence:m:{用户 ID}：本人手动设置的状态（JSON），7 天过期。

// ManualTTL 是手动状态的保留时间（docs/api/http/org.md「PUT /api/v1/org/presence/me」）。
const ManualTTL = 7 * 24 * time.Hour

// DefaultDeviceTTL 是终端在线记录的有效期：客户端每 25 秒心跳、服务端 60 秒收不到帧就断开（docs/api/ws.md），
// 网关每次心跳续期，90 秒没续期就当作离线。
const DefaultDeviceTTL = 90 * time.Second

// Presence 是一个用户的在线状态。
type Presence struct {
	Status string // protocol.OrgPresenceOnline、Away、Busy、Offline
	Note   string // 手动状态的说明，只在 away、busy 时有
	Manual bool   // 本人手动设置了 away 或 busy（不论现在是否在线）
}

// Presences 读写在线状态。
type Presences struct {
	c   *Client
	ttl time.Duration
}

// Presences 返回在线状态的读写；deviceTTL 不大于 0 时用 DefaultDeviceTTL。
func (c *Client) Presences(deviceTTL time.Duration) *Presences {
	if deviceTTL <= 0 {
		deviceTTL = DefaultDeviceTTL
	}
	return &Presences{c: c, ttl: deviceTTL}
}

func presenceKey(userID int64) string { return "presence:u:" + strconv.FormatInt(userID, 10) }
func manualKey(userID int64) string   { return "presence:m:" + strconv.FormatInt(userID, 10) }

// touchScript 写一个终端的在线记录，顺带删掉已到期的终端。
// KEYS[1] 用户的在线终端；ARGV：终端 ID、现在（毫秒）、有效期（毫秒）、空闲标记（0、1，或 keep 表示沿用原值，没有原值时为 0）。
var touchScript = redis.NewScript(`
local now = tonumber(ARGV[2])
local ttl = tonumber(ARGV[3])
local idle = ARGV[4]
local all = redis.call('HGETALL', KEYS[1])
for i = 1, #all, 2 do
  local exp, flag = string.match(all[i + 1], '^(%d+):([01])$')
  if exp == nil or tonumber(exp) <= now then
    redis.call('HDEL', KEYS[1], all[i])
  elseif all[i] == ARGV[1] and idle == 'keep' then
    idle = flag
  end
end
if idle == 'keep' then idle = '0' end
redis.call('HSET', KEYS[1], ARGV[1], tostring(now + ttl) .. ':' .. idle)
redis.call('PEXPIRE', KEYS[1], ttl)
return 1
`)

func (p *Presences) touch(ctx context.Context, userID int64, deviceID, idle string, now time.Time) error {
	return touchScript.Run(ctx, p.c.rdb, []string{p.c.Key(presenceKey(userID))},
		deviceID, now.UnixMilli(), p.ttl.Milliseconds(), idle).Err()
}

// Connect 记终端连上：重连后默认不空闲（docs/api/http/org.md「PUT /api/v1/org/presence/idle」）。
func (p *Presences) Connect(ctx context.Context, userID int64, deviceID string, now time.Time) error {
	return p.touch(ctx, userID, deviceID, "0", now)
}

// Heartbeat 给终端续期，空闲标记不变；记录丢了（Redis 重启过）就重建。
func (p *Presences) Heartbeat(ctx context.Context, userID int64, deviceID string, now time.Time) error {
	return p.touch(ctx, userID, deviceID, "keep", now)
}

// SetIdle 记终端是否空闲，同时续期。
func (p *Presences) SetIdle(ctx context.Context, userID int64, deviceID string, idle bool, now time.Time) error {
	flag := "0"
	if idle {
		flag = "1"
	}
	return p.touch(ctx, userID, deviceID, flag, now)
}

// Disconnect 删掉终端的在线记录。
func (p *Presences) Disconnect(ctx context.Context, userID int64, deviceID string) error {
	return p.c.rdb.HDel(ctx, p.c.Key(presenceKey(userID)), deviceID).Err()
}

type manualState struct {
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
}

// SetManual 设置本人状态：away、busy 保留 7 天；online 清除手动状态、恢复自动。其他值报错。
func (p *Presences) SetManual(ctx context.Context, userID int64, status, note string) error {
	switch status {
	case protocol.OrgPresenceOnline:
		return p.c.Del(ctx, manualKey(userID))
	case protocol.OrgPresenceAway, protocol.OrgPresenceBusy:
		b, err := json.Marshal(manualState{Status: status, Note: note})
		if err != nil {
			return err
		}
		return p.c.Set(ctx, manualKey(userID), string(b), ManualTTL)
	default:
		return errors.New("kv: 手动状态只能是 online、away、busy")
	}
}

// Get 返回一批用户的在线状态，每个 ID 都有结果。规则见 docs/api/http/org.md「GET /api/v1/org/presence」：
// 没有在线终端为 offline；有手动状态用手动状态；全部在线终端都空闲为 away；否则 online。
func (p *Presences) Get(ctx context.Context, userIDs []int64, now time.Time) (map[int64]Presence, error) {
	out := make(map[int64]Presence, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	pipe := p.c.rdb.Pipeline()
	devs := make([]*redis.MapStringStringCmd, len(userIDs))
	mans := make([]*redis.StringCmd, len(userIDs))
	for i, id := range userIDs {
		devs[i] = pipe.HGetAll(ctx, p.c.Key(presenceKey(id)))
		mans[i] = pipe.Get(ctx, p.c.Key(manualKey(id)))
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	nowMs := now.UnixMilli()
	for i, id := range userIDs {
		online, allIdle := 0, true
		for _, v := range devs[i].Val() {
			exp, flag, ok := strings.Cut(v, ":")
			if !ok {
				continue
			}
			if ms, err := strconv.ParseInt(exp, 10, 64); err != nil || ms <= nowMs {
				continue
			}
			online++
			allIdle = allIdle && flag == "1"
		}
		var m manualState
		if raw, err := mans[i].Result(); err == nil {
			_ = json.Unmarshal([]byte(raw), &m) // 格式不对就当没有手动状态
		}
		manual := m.Status == protocol.OrgPresenceAway || m.Status == protocol.OrgPresenceBusy
		pr := Presence{Status: protocol.OrgPresenceOnline, Manual: manual}
		switch {
		case online == 0:
			pr.Status = protocol.OrgPresenceOffline
		case manual:
			pr.Status, pr.Note = m.Status, m.Note
		case allIdle:
			pr.Status = protocol.OrgPresenceAway
		}
		out[id] = pr
	}
	return out, nil
}
