// Package monitor 是后台的运行监控接口（docs/api/http/monitor.md）：运行概览、在线曲线和最近事件、告警、死信、定时任务的运行记录和计划、搜索索引的状态。
// 只给系统管理员用，返回的都是运行数据，不含消息正文和文件名。
package monitor

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/health"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

const (
	pageDefault  = 50
	pageMax      = 200
	maxBodyBytes = 64 << 10
)

// Error 是业务错误：HTTP 状态和错误体。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string { return "monitor: " + e.Body.Code }

func invalid(field, reason string) *Error {
	return &Error{Status: http.StatusBadRequest, Body: protocol.Error{Code: protocol.CodeInvalidRequest, Msg: "请求参数不对",
		Details: map[string]any{"fields": map[string]string{field: reason}}}}
}

// Config 是 Service 的依赖。
type Config struct {
	DB       *sql.DB
	Registry *task.Registry // 和 im-worker 用同一份登记
	Topology task.Topology
	Index    Index // 没有配置 Elasticsearch 时为 nil
	Meter    Meter
	AI       AI // 可空
	Health   *health.Checker
	Gateway  Gateway
	Versions Versions
	Redis    Redis
	Certs    func(now time.Time) []protocol.MonitorCert // 没有内网证书时为 nil
	DataDir  string                                     // 数据目录，看它所在的磁盘
	HostName string                                     // 主机名，不知道时为空
	Sender   Sender                                     // 发告警通知
	Address  string                                     // 服务器地址（https://主机名），通知里的按钮打开后台概览页；不知道时为空，不带按钮
	Kick     func()                                     // 投递任务后调用（Publisher.Kick），可空
	Auditor  auth.Auditor
	Log      *slog.Logger
	Now      func() time.Time
}

// Service 是运行监控。
type Service struct {
	Config
	q *db.Queries

	// 运行概览：下面几个只在 Run 的协程里用
	host    hostMeter
	failing map[string]bool // 采集失败的几项
	once    sync.Once
	sampled time.Time // 上次记在线人数的时刻
	alerts  tracker
	owner   string // 本进程，见 leading

	partTimeout time.Duration // 只有测试改短
	started     time.Time     // 本进程启动的时间
	reporter    string        // 最近一次用的主机名，见 cluster

	latest atomic.Pointer[protocol.MonitorOverview]
	ready  chan struct{} // 第一次采集完后关闭
}

// New 返回 Service。
func New(c Config) *Service {
	if c.Kick == nil {
		c.Kick = func() {}
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	q := db.New(c.DB)
	return &Service{Config: c, q: q, alerts: tracker{q: q}, owner: task.NewID().String(), host: hostMeter{proc: "/proc", dataDir: c.DataDir}, failing: map[string]bool{}, partTimeout: partTimeout, started: c.Now(), ready: make(chan struct{})}
}

// Actor 是发起请求的系统管理员。
type Actor struct {
	UserID int64
	IP     string
}

// position 是游标：上一页最后一条的时间（毫秒）和 ID。
type position struct {
	At   int64 `json:"at"`
	ID   int64 `json:"id"`
	Past bool  `json:"past,omitempty"` // 只用于告警：正在告警的已经列完
}

func after(at time.Time, id int64) position { return position{At: at.UnixMilli(), ID: id} }

func (p position) time() time.Time { return time.UnixMilli(p.At).UTC() }

// window 检查分页参数：返回从哪里接着往下取，和每页多少条。
func window(cursor string, limit int) (position, int, error) {
	p := position{At: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), ID: math.MaxInt64}
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(raw, &p) != nil || p.ID < 1 {
			return p, 0, invalid("cursor", "invalid")
		}
	}
	if limit == 0 {
		limit = pageDefault
	}
	if limit < 0 || limit > pageMax {
		return p, 0, invalid("limit", "out_of_range")
	}
	return p, limit, nil
}

// cut 把多取了一条的 rows 截成一页，后面还有时给出下一页的游标。
func cut[T any](rows []T, limit int, at func(T) position) ([]T, string) {
	if len(rows) <= limit {
		return rows, ""
	}
	raw, _ := json.Marshal(at(rows[limit-1]))
	return rows[:limit], base64.RawURLEncoding.EncodeToString(raw)
}

func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: true} }

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

// Handler 是 HTTP 层。
type Handler struct {
	svc   *Service
	gates []gin.HandlerFunc
	user  func(*gin.Context) int64
}

// NewHandler 返回 Handler。gates 只放行系统管理员（admin.Handler.SysadminOnly），user 从请求上下文取当前用户 ID。
func NewHandler(svc *Service, gates []gin.HandlerFunc, user func(*gin.Context) int64) *Handler {
	return &Handler{svc: svc, gates: gates, user: user}
}

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	g := r.Group("/api/v1/admin", h.gates...)
	g.GET("/monitor/overview", handle(h, bindQuery, func(ctx context.Context, _ Actor, _ struct{}) (any, error) {
		return h.svc.Overview(ctx)
	}))
	g.GET("/monitor/online-history", handle(h, bindQuery, func(ctx context.Context, _ Actor, q protocol.MonitorOnlineHistoryRequest) (any, error) {
		return h.svc.OnlineHistory(ctx, q)
	}))
	g.GET("/monitor/events", handle(h, bindQuery, func(ctx context.Context, _ Actor, q protocol.MonitorEventListRequest) (any, error) {
		return h.svc.Events(ctx, q)
	}))
	g.GET("/cluster", handle(h, bindQuery, func(ctx context.Context, _ Actor, _ struct{}) (any, error) {
		return h.svc.Cluster(ctx)
	}))
	g.GET("/backups", handle(h, bindQuery, func(ctx context.Context, _ Actor, q protocol.MonitorBackupListRequest) (any, error) {
		return h.svc.Backups(ctx, q)
	}))
	g.GET("/backups/:backup_id", handle(h, bindBackupID, func(ctx context.Context, _ Actor, id int64) (any, error) {
		return h.svc.Backup(ctx, id)
	}))
	g.GET("/alerts", handle(h, bindQuery, func(ctx context.Context, _ Actor, q protocol.MonitorAlertListRequest) (any, error) {
		return h.svc.Alerts(ctx, q)
	}))
	g.GET("/alert-rules", handle(h, bindQuery, func(ctx context.Context, _ Actor, _ struct{}) (any, error) {
		return h.svc.AlertRules(ctx)
	}))
	g.GET("/dead-tasks", handle(h, bindQuery, func(ctx context.Context, _ Actor, q protocol.MonitorDeadTaskListRequest) (any, error) {
		return h.svc.DeadTasks(ctx, q)
	}))
	g.POST("/dead-tasks/requeue", handle(h, bindJSON, h.svc.Requeue))
	g.POST("/dead-tasks/discard", handle(h, bindJSON, h.svc.Discard))
	g.GET("/jobs", handle(h, bindQuery, func(ctx context.Context, _ Actor, q protocol.MonitorJobListRequest) (any, error) {
		return h.svc.Jobs(ctx, q)
	}))
	g.GET("/jobs/schedules", handle(h, bindQuery, func(ctx context.Context, _ Actor, _ struct{}) (any, error) {
		return h.svc.Schedules(ctx)
	}))
	g.GET("/search/status", handle(h, bindQuery, func(ctx context.Context, _ Actor, _ struct{}) (any, error) {
		return h.svc.SearchStatus(ctx)
	}))
}

func bindQuery(c *gin.Context, v any) error {
	if c.ShouldBindQuery(v) != nil {
		return invalid("query", "invalid")
	}
	return nil
}

// bindBackupID 取路径里的备份编号；v 是 *int64。
func bindBackupID(c *gin.Context, v any) (err error) {
	id := v.(*int64)
	if *id, err = strconv.ParseInt(c.Param("backup_id"), 10, 64); err != nil {
		return notFound("备份记录不存在")
	}
	return nil
}

func bindJSON(c *gin.Context, v any) error { return bindBody(c, v, maxBodyBytes) }

func bindBody(c *gin.Context, v any, limit int64) error {
	if json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit)).Decode(v) != nil {
		return invalid("body", "invalid_json")
	}
	return nil
}

// handle 解析请求、调用 fn，写出结果或错误。
func handle[T any](h *Handler, bind func(*gin.Context, any) error, fn func(context.Context, Actor, T) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		var req T
		var body any
		err := bind(c, &req)
		if err == nil {
			body, err = fn(ctx, Actor{UserID: h.user(c), IP: c.ClientIP()}, req)
		}
		h.svc.write(c, http.StatusOK, body, err)
	}
}

// write 写出结果或错误；204 没有响应体。
func (s *Service) write(c *gin.Context, status int, body any, err error) {
	var e *Error
	switch {
	case errors.As(err, &e):
		httpapi.WriteError(c, e.Status, e.Body)
	case err != nil && httpapi.ClientGone(c, err): // 已经断开，不用再写响应
	case err != nil:
		s.Log.ErrorContext(c.Request.Context(), "monitor request failed", "path", c.FullPath(), "err", err)
		httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
	case status == http.StatusNoContent:
		c.Status(status)
	default:
		c.JSON(status, body)
	}
}
