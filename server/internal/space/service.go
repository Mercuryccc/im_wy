// Package space 是文件库（docs/api/http/spaces.md）：部门空间、群空间、个人空间和它们的目录、历史版本、共享、回收站、容量。
//
// 空间状态和空间管理员不存库，每次按部门、群、账号的当前数据算（perm.go）。改空间内容的操作都先锁住 spaces 的那一行，
// 锁住后再判断权限，同一空间的写操作排队进行。
package space

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// Org 提供组织快照，由 org.Service 实现。
type Org interface {
	Snapshot(ctx context.Context) (*org.Snapshot, error)
}

// Pusher 推给用户的全部在线终端，由网关实现。
type Pusher interface {
	Push(userIDs []int64, t string, d any, except *gateway.Conn) int
}

// Files 是文件库用到的文件记录操作，在 space 的事务里进行，由 file.Service 实现。
type Files interface {
	SpaceSource(ctx context.Context, userID, id int64) (*file.SpaceSource, error)
	BindSpaceFile(ctx context.Context, tx *sql.Tx, id, userID int64, name string, now time.Time) error
	CopySpaceFile(ctx context.Context, tx *sql.Tx, from, spaceID, userID int64, name string, now time.Time) (int64, error)
	RenameSpaceFile(ctx context.Context, tx *sql.Tx, id, userID int64, name string) error
}

// Config 是 Service 的依赖；DB、Org、Files 必填。Pusher 不填时不推送，Auditor 不填时操作日志写进服务日志。
type Config struct {
	DB      *sql.DB
	Org     Org
	Files   Files
	Pusher  Pusher
	Auditor auth.Auditor
	// OnChange 在名称、位置、当前版本、进出回收站或彻底删除影响到搜索结果的事务里调用，用来安排建搜索索引；可空。
	// entries 是有变化的目录项，是目录时含它的全部下级。
	OnChange func(ctx context.Context, q *db.Queries, entries []int64) error
	// Settings 是后台的消息与文件设置：新空间的默认容量、回收站天数；不设时用默认值。
	Settings settings.Messages
	Now      func() time.Time
	Log      *slog.Logger
}

// Service 是文件库的业务逻辑。
type Service struct {
	db       *sql.DB
	q        *db.Queries
	org      Org
	files    Files
	changes  *changeBatch
	pusher   Pusher
	auditor  auth.Auditor
	onChange func(ctx context.Context, q *db.Queries, entries []int64) error
	settings settings.Messages
	clock    func() time.Time
	log      *slog.Logger
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{db: cfg.DB, q: db.New(cfg.DB), org: cfg.Org, files: cfg.Files, pusher: cfg.Pusher, auditor: cfg.Auditor,
		onChange: cfg.OnChange, settings: cfg.Settings, clock: cfg.Now, log: cfg.Log}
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
		s.onChange = func(context.Context, *db.Queries, []int64) error { return nil }
	}
	if s.settings == nil {
		s.settings = settings.Static(settings.DefaultMessages())
	}
	s.changes = &changeBatch{window: pushWindow, pending: map[int64][]int64{}, flush: s.pushEntries}
	return s
}

// now 是当前时间：UTC、精确到毫秒，与库里 DATETIME(3) 一致。
func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Millisecond) }

// Actor 是发起操作的人和来源 IP（写操作日志用）。
type Actor struct {
	UserID int64
	IP     string
}

// fail 返回业务错误，和文件模块用同一个类型：上传到空间时由文件模块原样转给客户端。
func fail(status int, code, msg string, details map[string]any) error {
	return &file.Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalid(field, reason string) error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对",
		map[string]any{"fields": map[string]string{field: reason}})
}

func errNotFound() error {
	return fail(http.StatusNotFound, protocol.CodeNotFound, "空间或目录不存在，或你无权访问", nil)
}

func errForbidden(msg string) error {
	return fail(http.StatusForbidden, protocol.CodeForbidden, msg, nil)
}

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

// pushUpdated 推 space_updated 给 users：空间本身或他们在空间里的权限有变化。
func (s *Service) pushUpdated(spaceID int64, users []int64) {
	if s.pusher != nil && len(users) > 0 {
		s.pusher.Push(users, protocol.FrameEventPush, protocol.SpaceUpdatedEvent{Kind: protocol.EventSpaceUpdated, SpaceID: spaceID}, nil)
	}
}
