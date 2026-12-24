// Package open 是开放平台（docs/api/http/apps.md、docs/api/open.md）。
// 有应用的登记和管理、应用信息查询，和开放接口：换访问令牌、发消息、撤回、更新卡片、通讯录、上传文件。
package open

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/kv"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// Config 是 Service 的依赖。
type Config struct {
	DB       *sql.DB
	Org      Org
	Sealer   Sealer // 加密应用的凭证和机器人的签名密钥
	Auditor  auth.Auditor
	KV       KV
	Limiter  Limiter
	Sender   *im.AppSender
	Pusher   Pusher
	Files    Files
	Settings Settings
	Now      func() time.Time // 可空
}

// Settings 是要用的系统参数，由 settings.Service 实现。
type Settings interface {
	settings.Messages // 撤回时限
	RobotSettings(ctx context.Context, q *db.Queries) (protocol.RobotSettings, error)
	SetRobots(ctx context.Context, by int64, v protocol.RobotSettings) (old protocol.RobotSettings, err error)
}

// KV 是要用的 Redis 操作，由 kv.Client 实现。
type KV interface {
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	Get(ctx context.Context, key string) (string, bool, error)
}

// Pusher 推给在线终端，由网关实现。
type Pusher interface {
	Push(userIDs []int64, t string, d any, except *gateway.Conn) int
}

// Limiter 是频率限制的计数，由 kv.Limiter 实现。
type Limiter interface {
	Allow(ctx context.Context, name, subject string, lim kv.Limit, now time.Time) (bool, time.Duration, error)
	Window(ctx context.Context, name, subject string, lim kv.Limit, now time.Time) (bool, time.Duration, error)
}

// Org 提供组织数据，由 org.Service 实现。
type Org interface {
	Snapshot(ctx context.Context) (*org.Snapshot, error)
}

// Sealer 用主密钥加密、解开存库的数据，由 file.KEK 实现。
type Sealer interface {
	Seal(ad string, plain []byte) []byte
	Open(ad string, sealed []byte) ([]byte, error)
}

// Service 是开放平台的业务。
type Service struct {
	Config
	q       *db.Queries
	requeue func(ctx context.Context, id, by int64) (bool, error) // 见 SetRequeue
}

// New 返回 Service。
func New(c Config) *Service {
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Service{Config: c, q: db.New(c.DB)}
}

// Error 是业务错误：HTTP 状态和错误体。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string { return "open: " + e.Body.Code }

func fail(status int, code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalidFields(fields map[string]string) *Error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

func nullStrings(list []string) []sql.NullString {
	out := make([]sql.NullString, len(list))
	for i, s := range list {
		out[i] = sql.NullString{String: s, Valid: true}
	}
	return out
}

func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: true} }

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// iconURL 是图标的地址；没有图标时为空。
func iconURL(id int64, has bool, version int32) string {
	if !has {
		return ""
	}
	return fmt.Sprintf("/api/v1/apps/%d/icon?v=%d", id, version)
}

// canDo 是登记的应用按权限范围生成的“能做什么”，按这个顺序显示。
var canDo = []struct{ scope, text string }{
	{protocol.OpenScopeMsgSend, "给你发通知和卡片消息"},
	{protocol.OpenScopeContactRead, "读取通讯录里的姓名、部门和工号"},
	{protocol.OpenScopeFileUpload, "在消息里发送文件"},
	{protocol.OpenScopeSSOLogin, "用你的账号登录该系统"},
}

// Names 返回应用的名称；没有的不返回。
func (s *Service) Names(ctx context.Context, ids []int64) (map[int64]string, error) {
	list, err := s.Profiles(ctx, ids)
	out := make(map[int64]string, len(list))
	for _, p := range list {
		out[p.ID] = p.Name
	}
	return out, err
}

// Profiles 返回应用的显示信息，按 ids 的顺序；没有的不返回，停用的也返回（旧消息仍要显示名称）。
func (s *Service) Profiles(ctx context.Context, ids []int64) ([]protocol.OpenAppProfile, error) {
	found := map[int64]protocol.OpenAppProfile{}
	var registered []int64
	for _, id := range ids {
		if p, ok := Builtin(id); ok {
			found[id] = p
		} else {
			registered = append(registered, id)
		}
	}
	if len(registered) > 0 {
		rows, err := s.q.AppProfiles(ctx, registered)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			var scopes []string
			if err := json.Unmarshal(r.Scopes, &scopes); err != nil {
				return nil, fmt.Errorf("应用 %d 的权限范围：%w", r.ID, err)
			}
			p := protocol.OpenAppProfile{ID: r.ID, Name: r.Name, IconURL: iconURL(r.ID, r.HasIcon, r.IconVersion), Desc: r.Description, CanDo: []string{}, CannotDo: noReply, Status: r.Status}
			for _, c := range canDo {
				if slices.Contains(scopes, c.scope) {
					p.CanDo = append(p.CanDo, c.text)
				}
			}
			found[r.ID] = p
		}
	}
	list := make([]protocol.OpenAppProfile, 0, len(found))
	for _, id := range ids {
		if p, ok := found[id]; ok {
			list = append(list, p)
			delete(found, id) // 重复的 ID 只返回一次
		}
	}
	return list, nil
}
