// Package ai 是 AI 助手（docs/api/http/ai.md）：登记模型提供方，按能力选模型，调用大模型。
// 调用大模型只经这个包，其他包不自己发请求。
package ai

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// Config 是 Service 的依赖。
type Config struct {
	DB       *sql.DB
	Org      Org
	Sealer   Sealer // 加密提供方的密钥
	Settings Settings
	Auditor  auth.Auditor
	Now      func() time.Time // 可空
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

// Settings 是要用的系统参数，由 settings.Service 实现。带 q 的用它读，可以在事务里用。
type Settings interface {
	AISettings(ctx context.Context, q *db.Queries) (protocol.AISettingsUpdateRequest, error)
	SetAI(ctx context.Context, by int64, v protocol.AISettingsUpdateRequest) (old protocol.AISettingsUpdateRequest, err error)
	AIChange(ctx context.Context) (*settings.Change, error)
	AIPublic(ctx context.Context, q *db.Queries) (settings.AIPublic, error)
	AIPublicChange(ctx context.Context) (*settings.Change, error)
}

// Service 是 AI 助手的业务。
type Service struct {
	Config
	q *db.Queries
}

// New 返回 Service。
func New(c Config) *Service {
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Service{Config: c, q: db.New(c.DB)}
}

func (s *Service) now() time.Time { return s.Now().UTC().Truncate(time.Millisecond) }

// Actor 是操作的系统管理员。
type Actor struct {
	UserID int64
	IP     string
}

func (a Actor) entry(action, target, label, summary string, detail map[string]any) auth.AuditEntry {
	return auth.AuditEntry{Action: action, ActorID: a.UserID, Role: protocol.AuthRoleSysadmin, IP: a.IP, Target: target, TargetLabel: label, Summary: summary, Detail: detail}
}

// Error 是业务错误：HTTP 状态和错误体。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string { return "ai: " + e.Body.Code }

func fail(status int, code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalidFields(fields map[string]string) *Error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

// userRef 是最后修改人。
func userRef(snap *org.Snapshot, id int64) *protocol.UserRef {
	v := &protocol.UserRef{ID: id}
	if u, ok := snap.User(id); ok {
		v.DisplayName = u.DisplayName
	}
	return v
}

// locked 在一个事务里锁住全部提供方再执行 fn，同时来的修改依次进行。
// fn 里只用 q 读写，组织数据在开事务以前取好（事务里再要一条连接，请求一多就互相等死）。
func (s *Service) locked(ctx context.Context, fn func(q *db.Queries, list []db.AiProvider) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始事务：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	list, err := q.LockAIProviders(ctx)
	if err != nil {
		return err
	}
	if err := fn(q, list); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务：%w", err)
	}
	return nil
}
