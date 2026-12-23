package notice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// Org 提供组织快照，由 org.Service 实现。
type Org interface {
	Snapshot(ctx context.Context) (*org.Snapshot, error)
}

// Files 判断文件能不能用作公告附件，由 file.Service 实现。
type Files interface {
	NoticeSource(ctx context.Context, userID, id int64) (fromSpace bool, err error)
}

// Spaces 返回文件在文件库里的位置，由 space.Service 实现。
type Spaces interface {
	Location(ctx context.Context, userID, fileID int64) (string, error)
}

// KV 是 Redis 里的合并标记，由 kv.Client 实现。
type KV interface {
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
}

// Limiter 是令牌桶限频，由 kv.Client.Limiter 提供。
type Limiter interface {
	Allow(ctx context.Context, name, subject string, lim kv.Limit, now time.Time) (bool, time.Duration, error)
}

// Pusher 推给用户的全部在线终端、本人的其他终端，由网关实现。
type Pusher interface {
	Push(userIDs []int64, t string, d any, except *gateway.Conn) int
	PushOthers(userID int64, deviceID, t string, d any)
}

// Assistant 是内置应用“公告助手”，在事务 tx 里安排给 users 发提醒卡片。由「开放平台与统一认证 · 应用、凭证与开放接口」实现，
// 接上前没有实现。
type Assistant interface {
	Remind(ctx context.Context, tx *sql.Tx, noticeID int64, users []int64) error
}

// Config 是 Service 的依赖；DB、Org、Files、Spaces 必填。KV 不填时操作日志不合并，Limiter 不填时不限频，Pusher 不填时不推送，
// Auditor 不填时操作日志写进服务日志。
type Config struct {
	DB      *sql.DB
	Org     Org
	Files   Files
	Spaces  Spaces
	KV      KV
	Limiter Limiter
	Pusher  Pusher
	Auditor auth.Auditor
	// OnChange 在发布、撤回公告的事务里调用，用来安排建搜索索引；可空。
	OnChange func(ctx context.Context, q *db.Queries, id int64) error
	Now      func() time.Time
	Log      *slog.Logger
}

// Service 是公告的业务逻辑。
type Service struct {
	db        *sql.DB
	q         *db.Queries
	org       Org
	files     Files
	spaces    Spaces
	kv        KV
	limiter   Limiter
	pusher    Pusher
	assistant Assistant // 接上前为 nil，提醒未读返回 unavailable
	auditor   auth.Auditor
	onChange  func(ctx context.Context, q *db.Queries, id int64) error
	clock     func() time.Time
	log       *slog.Logger
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{db: cfg.DB, q: db.New(cfg.DB), org: cfg.Org, files: cfg.Files, spaces: cfg.Spaces, kv: cfg.KV, limiter: cfg.Limiter,
		pusher: cfg.Pusher, auditor: cfg.Auditor, onChange: cfg.OnChange, clock: cfg.Now, log: cfg.Log}
	if s.clock == nil {
		s.clock = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.auditor == nil {
		s.auditor = auth.LogAuditor{Log: s.log}
	}
	if s.onChange == nil {
		s.onChange = func(context.Context, *db.Queries, int64) error { return nil }
	}
	return s
}

// now 是当前时间：UTC、精确到毫秒，与库里 DATETIME(3) 一致。
func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Millisecond) }

// inTx 在一个事务里执行 fn；fn 返回错误时回滚。
func (s *Service) inTx(ctx context.Context, fn func(tx *sql.Tx, q *db.Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx, s.q.WithTx(tx)); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// marshal 编码存进 JSON 列的值，都是数字和字符串，不会出错。
func marshal(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// fail 返回业务错误，和文件模块用同一个类型：上传公告附件时由文件模块原样转给客户端。
func fail(status int, code, msg string, details map[string]any) error {
	return &file.Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalid(fields map[string]string) error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

func errNotFound(msg string) error {
	return fail(http.StatusNotFound, protocol.CodeNotFound, msg, nil)
}
