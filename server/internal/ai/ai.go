// Package ai 是 AI 助手（docs/api/http/ai.md）：登记模型提供方，按能力选模型，调用大模型。
// 调用大模型只经这个包，其他包不自己发请求。
package ai

import (
	"context"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/search"
	"im/server/internal/settings"
)

// features 是四项能力，也是响应里的顺序。
var features = []string{protocol.AIFeatureChat, protocol.AIFeatureSummary, protocol.AIFeatureWriting, protocol.AIFeatureKB}

// Config 是 Service 的依赖。
type Config struct {
	DB       *sql.DB
	Org      Org
	Sealer   Sealer            // 加密提供方的密钥
	Root     *x509.Certificate // 内网根证书，访问内网提供方时信任它；可空
	Settings Settings
	Auditor  auth.Auditor
	Spaces   Spaces
	KV       KV // 今天用掉的 token、结束了的任务
	Limiter  im.Limiter
	Sender   *im.AppSender // 写入回答
	Chats    im.Reader     // 读会话里的消息
	Pusher   Pusher
	Notices  Notices
	Log      *slog.Logger     // 可空
	Now      func() time.Time // 可空
}

// Org 提供组织数据，由 org.Service 实现。
type Org interface {
	Snapshot(ctx context.Context) (*org.Snapshot, error)
}

// KV 是用到的 Redis，由 kv.Client 实现。
type KV interface {
	Counter
	Set(ctx context.Context, key, value string, ttl time.Duration) error
}

// Pusher 推送给在线终端，由 gateway.Server 实现。
type Pusher interface {
	Push(userIDs []int64, t string, d any, except *gateway.Conn) int
	PushDevices(deviceIDs []string, t string, d any)
}

// Notices 由 notice.Service 实现。
type Notices interface {
	CanPublish(ctx context.Context, userID int64) (bool, error)
}

// Spaces 列出一个人能打开的文件库空间，由 space.Service 实现。
type Spaces interface {
	List(ctx context.Context, userID int64, req protocol.SpaceListQuery) (*protocol.SpaceListResponse, error)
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
	SwitchAIPublic(ctx context.Context, by int64, v settings.AIPublic) (now settings.AIPublic, changed bool, err error)
	AIWords(ctx context.Context, q *db.Queries) (settings.AIWords, error)
	SetAIWords(ctx context.Context, by int64, v settings.AIWords) (old settings.AIWords, err error)
	AIWordsChange(ctx context.Context) (*settings.Change, error)
}

// Service 是 AI 助手的业务。
type Service struct {
	Config
	q       *db.Queries
	longest time.Duration // 一次生成最多多久
	saving  time.Duration // 写回答最多多久
	models  *client
	pool    *pool
	tasks   tasks
	outside outside
	words   sync.Mutex // 改敏感词表和开启公网时拿着：词表空着时不能开
	finder  Finder
	asks    Questions
}

// New 返回 Service。
func New(c Config) *Service {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	return &Service{Config: c, q: db.New(c.DB), models: newClient(c.Root), pool: newPool(c.Now), longest: generateMax, saving: saveMax,
		tasks: tasks{held: map[int64]int{}, live: map[string]*task{}}}
}

func (s *Service) now() time.Time { return s.Now().UTC().Truncate(time.Millisecond) }

// SetKB 接上文件库的检索和写提问的一方。
func (s *Service) SetKB(f Finder, q Questions) { s.finder, s.asks = f, q }

// Actor 是发起请求的人；后台接口里是系统管理员。
type Actor struct {
	UserID   int64
	DeviceID string
	IP       string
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

// HTTPStatus 和 ProtocolError 让 im 把它原样回给客户端。
func (e *Error) HTTPStatus() int               { return e.Status }
func (e *Error) ProtocolError() protocol.Error { return e.Body }

// asError 取出业务错误，包括写提问和检索时别的模块返回的；不是业务错误时返回 nil。
func asError(err error) *Error {
	var e *Error
	var m *im.Error
	var f *search.Error
	switch {
	case errors.As(err, &e):
	case errors.As(err, &m):
		return &Error{m.Status, m.Body}
	case errors.As(err, &f):
		return &Error{f.Status, f.Body}
	}
	return e
}

func fail(status int, code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalidFields(fields map[string]string) *Error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

// ref 是一个模型：提供方和模型名。写成“提供方 ID:模型名”，就是接口里的 model_id，也是库里存的样子。
type ref struct {
	provider int64
	model    string
}

// id 是接口里的 model_id；零值为空。
func (r ref) id() string {
	if r == (ref{}) {
		return ""
	}
	return strconv.FormatInt(r.provider, 10) + ":" + r.model
}

// parseRef 解开 model_id；模型名里可以有冒号。不认识的返回零值，不会和任何模型相同。
func parseRef(s string) ref {
	id, model, _ := strings.Cut(s, ":")
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 || model == "" {
		return ref{}
	}
	return ref{n, model}
}

// userRef 是最后修改人。
func userRef(snap *org.Snapshot, id int64) *protocol.UserRef {
	v := &protocol.UserRef{ID: id}
	if u, ok := snap.User(id); ok {
		v.DisplayName = u.DisplayName
	}
	return v
}

// locked 在一个事务里锁住全部提供方再执行 fn：改提供方和改能力路由因此依次进行。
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
