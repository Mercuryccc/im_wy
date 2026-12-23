// Package space 是文件库（docs/api/http/spaces.md）：部门空间、群空间、个人空间和它们的目录、历史版本、共享、回收站、容量。
//
// 空间状态和空间管理员不存库，每次按部门、群、账号的当前数据算（perm.go）。改空间内容的操作都先锁住 spaces 的那一行，
// 锁住后再判断权限，同一空间的写操作排队进行。
package space

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"time"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 新空间的默认容量（docs/api/http/spaces.md「可调的默认值」）。后台的系统设置接上前用这里的值。
const (
	deptQuota     = 200 << 30
	personalQuota = 5 << 30
)

// Org 提供组织快照，由 org.Service 实现。
type Org interface {
	Snapshot(ctx context.Context) (*org.Snapshot, error)
}

// Config 是 Service 的依赖；DB、Org 必填。
type Config struct {
	DB  *sql.DB
	Org Org
	Now func() time.Time
	Log *slog.Logger
}

// Service 是文件库的业务逻辑。
type Service struct {
	db    *sql.DB
	q     *db.Queries
	org   Org
	clock func() time.Time
	log   *slog.Logger
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{db: cfg.DB, q: db.New(cfg.DB), org: cfg.Org, clock: cfg.Now, log: cfg.Log}
	if s.clock == nil {
		s.clock = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	return s
}

// now 是当前时间：UTC、精确到毫秒，与库里 DATETIME(3) 一致。
func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Millisecond) }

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
