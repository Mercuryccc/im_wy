package notice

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

// Service 是公告的业务逻辑。
type Service struct {
	q     *db.Queries
	org   Org
	clock func() time.Time
	log   *slog.Logger
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{q: db.New(cfg.DB), org: cfg.Org, clock: cfg.Now, log: cfg.Log}
	if s.clock == nil {
		s.clock = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	return s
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
