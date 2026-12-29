// Package sso 是统一认证（docs/api/sso.md）：接入系统用本系统的账号单点登录。
// 已有 OIDC 身份提供、CAS、单点登录会话、统一登录页的接口和从工作台免密打开。
package sso

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// Config 是 Service 的依赖。
type Config struct {
	DB     *sql.DB
	Sealer Sealer // 加密签名私钥
	// Issuer 是签发方，即接入系统配置的地址，如 https://im.local；为空时（本机开发，没有 HTTPS）用请求里的地址。
	Issuer   string
	Sessions *Sessions
	Apps     Apps
	Org      Org
	Accounts Accounts
	KV       KV
	Auditor  auth.Auditor
	Notices  *http.Client     // 发退出通知用，见 NoticeClient；只有 im-worker 需要
	Now      func() time.Time // 可空
	Log      *slog.Logger     // 可空
}

// Apps 提供接入系统的信息，由 open.Service 实现。
type Apps interface {
	Apps(ctx context.Context) (*protocol.OpenAppListResponse, error)
	Names(ctx context.Context, ids []int64) (map[int64]string, error)
	ClientApp(ctx context.Context, appID string) (*protocol.OpenApp, error)
	RegisteredApp(ctx context.Context, id int64) (*protocol.OpenApp, error)
	CASApp(ctx context.Context, service string) (*protocol.OpenApp, error)
	SecretOK(ctx context.Context, appID, secret string) (bool, error)
	PublicOrigin(ctx context.Context, origin string) (bool, error)
	SignInScope(ctx context.Context, a *protocol.OpenApp) (func(userID int64) bool, error) // 要在开事务以前取
	Touch(ctx context.Context, a *protocol.OpenApp, at time.Time)
}

// Org 提供组织数据，由 org.Service 实现。
type Org interface {
	Snapshot(ctx context.Context) (*org.Snapshot, error)
}

// Accounts 校验工号和密码，由 auth.Service 实现。
type Accounts interface {
	VerifyLogin(ctx context.Context, username, password, ip string, then func(q *db.Queries, u auth.User) error) (auth.User, error)
}

// KV 是要用的 Redis 操作，由 kv.Client 实现。
type KV interface {
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	Get(ctx context.Context, key string) (string, bool, error)
	Del(ctx context.Context, keys ...string) error
	PutOnce(ctx context.Context, kind, code, value string, ttl time.Duration) error
	TakeOnce(ctx context.Context, kind, code string) (string, bool, error)
}

// Sealer 用主密钥加密、解开存库的数据，由 file.KEK 实现。
type Sealer interface {
	Seal(ad string, plain []byte) []byte
	Open(ad string, sealed []byte) ([]byte, error)
}

// Service 是统一认证的业务。
type Service struct {
	Config
	q *db.Queries

	mu     sync.Mutex
	parsed map[string]*key // 解开过的签名密钥，按 kid

	noticeTotal time.Duration // 用例里改小，0 是默认值
}

// New 返回 Service。
func New(c Config) *Service {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	return &Service{Config: c, q: db.New(c.DB), parsed: map[string]*key{}}
}

// now 是当前时间：UTC、精确到毫秒，与库里 DATETIME(3) 一致。
func (s *Service) now() time.Time { return s.Now().UTC().Truncate(time.Millisecond) }

// Warm 在启动时把签名密钥准备好，还没有就生成。失败时只写日志：不影响聊天，用到时会再试。
func (s *Service) Warm(ctx context.Context) {
	if _, err := s.keys(ctx); err != nil && ctx.Err() == nil {
		s.Log.ErrorContext(ctx, "准备统一认证的签名密钥失败，接入系统暂时不能登录", "err", err)
	}
}

// issuer 是签发方。请求头里的主机名由对方自己填，所以设了 Issuer 就不看请求。
func (s *Service) issuer(r *http.Request) string {
	if s.Issuer != "" {
		return s.Issuer
	}
	return "http://" + strings.ToLower(r.Host)
}

func (s *Service) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(db.New(tx)); err != nil {
		return err
	}
	return tx.Commit()
}
