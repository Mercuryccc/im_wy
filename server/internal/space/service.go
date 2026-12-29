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
	"math"
	"net/http"
	"strconv"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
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
	// OnMoveDir 在移动目录 dir 的事务里调用，下面的文件只换了位置；不设时调 OnChange。
	OnMoveDir func(ctx context.Context, q *db.Queries, dir int64) error
	// Limiter 限制移动、删除、恢复目录的频率；不设时不限。
	Limiter ratelimit.Buckets
	// Settings 是后台的消息与文件设置：新空间的默认容量、回收站天数；不设时用默认值。
	Settings settings.Messages
	Now      func() time.Time
	Log      *slog.Logger
}

// Service 是文件库的业务逻辑。
type Service struct {
	db        *sql.DB
	q         *db.Queries
	org       Org
	files     Files
	changes   *changeBatch
	pusher    Pusher
	auditor   auth.Auditor
	onChange  func(ctx context.Context, q *db.Queries, entries []int64) error
	onMoveDir func(ctx context.Context, q *db.Queries, dir int64) error
	limiter   ratelimit.Buckets
	settings  settings.Messages
	clock     func() time.Time
	log       *slog.Logger
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{db: cfg.DB, q: db.New(cfg.DB), org: cfg.Org, files: cfg.Files, pusher: cfg.Pusher, auditor: cfg.Auditor,
		onChange: cfg.OnChange, onMoveDir: cfg.OnMoveDir, limiter: cfg.Limiter, settings: cfg.Settings, clock: cfg.Now, log: cfg.Log}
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
	if s.onMoveDir == nil {
		s.onMoveDir = func(ctx context.Context, q *db.Queries, dir int64) error { return s.onChange(ctx, q, []int64{dir}) }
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

// limitDirs 是每人移动、删除、恢复目录的次数：每次都要更新下面全部文件的搜索索引。
var limitDirs = kv.Limit{Count: 30, Per: time.Minute}

// limitDir 在移动、删除、恢复目录项 e 以前检查频率，不是目录时不限；Redis 出错时放行。
func (s *Service) limitDir(ctx context.Context, userID int64, e *db.SpaceEntry) error {
	if s.limiter == nil || !e.IsDir {
		return nil
	}
	ok, wait, err := s.limiter.Allow(ctx, "space.dirs", strconv.FormatInt(userID, 10), limitDirs, s.now())
	if err != nil {
		s.log.WarnContext(ctx, "限频出错，放行", "name", "space.dirs", "err", err)
		return nil
	} else if ok {
		return nil
	}
	return fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "移动、删除文件夹太频繁，请稍后再试",
		map[string]any{"retry_after": max(1, int(math.Ceil(wait.Seconds())))})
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
