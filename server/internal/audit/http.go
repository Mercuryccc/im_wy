package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
	"im/server/internal/task"
)

const (
	historyMax = 30 // 返回最近多少次已结束的校验
	deniedTTL  = time.Minute
)

// limitLogs 是查询操作日志的频率限制（docs/api/http/audit.md「频率限制」），按用户计数。
var limitLogs = ratelimit.PerMinute("audit_logs", 60)

// Error 是业务错误：HTTP 状态和错误体。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string { return "audit: " + e.Body.Code }

func fail(status int, code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

// Actor 是发起请求的人。
type Actor struct {
	UserID int64
	IP     string
}

// KV 是合并重复的越权、查看日志要用的 Redis 操作，由 kv.Client 实现。
type KV interface {
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	SetNX(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
}

// Service 是操作日志的查询和哈希链校验接口，只给系统管理员用。
type Service struct {
	q       *db.Queries
	db      *sql.DB
	auditor auth.Auditor
	chain   *Chain
	reg     *task.Registry // 只用来登记校验任务，在 im-worker 里执行
	kick    func()
	kv      KV
	log     *slog.Logger
	clock   func() time.Time
}

// NewService 返回 Service。kick 在投递校验任务后调用（一般是 Publisher.Kick），可空；kv 为空时越权日志不合并。
func NewService(sqlDB *sql.DB, auditor auth.Auditor, chain *Chain, kick func(), kv KV, log *slog.Logger) *Service {
	if kick == nil {
		kick = func() {}
	}
	if log == nil {
		log = slog.Default()
	}
	s := &Service{q: db.New(sqlDB), db: sqlDB, auditor: auditor, chain: chain, reg: task.NewRegistry(), kick: kick, kv: kv, log: log, clock: time.Now}
	chain.RegisterTasks(s.reg)
	return s
}

// authorize 只放行系统管理员；其他人返回 forbidden，并写一条 audit.denied（同一人同一路径 1 分钟内只写一条，Redis 不可用时照写）。
func (s *Service) authorize(ctx context.Context, a Actor, method, path string) error {
	roles, err := s.q.ListUserRoles(ctx, a.UserID)
	if err != nil {
		return err
	}
	role := protocol.AuditActorUser
	for _, r := range roles {
		switch r.Role {
		case protocol.AuthRoleSysadmin:
			return nil
		case protocol.AuthRoleDeptAdmin:
			role = protocol.AuditActorDeptAdmin
		}
	}
	first := true
	if s.kv != nil {
		if ok, err := s.kv.SetNX(ctx, fmt.Sprintf("audit:denied:%d:%s %s", a.UserID, method, path), "1", deniedTTL); err == nil {
			first = ok
		}
	}
	if first {
		s.auditor.Record(ctx, auth.AuditEntry{Action: "audit.denied", ActorID: a.UserID, Role: role, IP: a.IP,
			Summary: "没有权限：" + method + " " + path, Detail: map[string]any{"method": method, "path": path}})
	}
	return fail(http.StatusForbidden, protocol.CodeForbidden, "只有系统管理员能查看操作日志", nil)
}

// ChainStatus 是哈希链的状态：最新一条、最近的锚点和校验记录。
// 锚点文件读不了、被改坏或不见了时照常返回，不带锚点并注明读不到，不能让管理员只看到服务器出错。
func (s *Service) ChainStatus(ctx context.Context) (*protocol.AuditChainStatus, error) {
	all, err := s.chain.anchors.load()
	if err != nil {
		s.log.ErrorContext(ctx, "读不了操作日志的锚点", "event", "audit_anchor_unreadable", "err", err)
	}
	unreadable := err != nil
	pruned, anchors := split(all)
	latest, err := s.q.LastAuditLog(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		latest.Hash = zeroHash
	} else if err != nil {
		return nil, err
	}
	resp := &protocol.AuditChainStatus{State: protocol.AuditChainUnknown, LatestID: latest.ID, LatestHash: latest.Hash,
		AnchorUnreadable: unreadable, History: []protocol.AuditChainVerify{}}
	if pruned.LogID != 0 {
		resp.PrunedBeforeID = pruned.LogID + 1
	} else if latest.ID != 0 { // 清理总是先写清理记录再删；前面的日志没了却没有清理记录：文件丢过、后来又由每日任务新建了一个，或者日志被人直接删了
		first, err := s.q.FirstAuditLogID(ctx)
		if err != nil {
			return nil, err
		}
		resp.AnchorUnreadable = unreadable || first > 1
	}
	if n := len(anchors); n > 0 {
		a := anchors[n-1]
		resp.LatestAnchor = &protocol.AuditChainAnchor{At: a.At, LogID: a.LogID, Hash: a.Hash}
	}
	// 没做成的没有结论，一直往前找到最近一次有结论的
	const batch = historyMax + 5
	for before := int64(math.MaxInt64); ; {
		rows, err := s.q.ListAuditVerifies(ctx, db.ListAuditVerifiesParams{Before: before, Limit: batch})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			before = r.ID
			v, err := verifyOf(r, pruned.LogID+1, latest.ID)
			if err != nil {
				return nil, err
			}
			if v.Status == protocol.AuditChainRunning {
				if resp.Running == nil {
					resp.Running = v
				}
				continue
			}
			latestDone := resp.State == protocol.AuditChainUnknown && v.Status != protocol.AuditChainFailed
			if latestDone {
				resp.State = v.Status
			}
			if len(resp.History) < historyMax || latestDone {
				resp.History = append(resp.History, *v)
			}
			// 每日任务做完就有锚点，查出断裂的也一样；一条都没有，是文件被删掉了
			if len(all) == 0 && v.Trigger == protocol.MonitorTriggerSchedule && v.Status != protocol.AuditChainFailed && v.ToID > 0 {
				resp.AnchorUnreadable = true
			}
		}
		if len(rows) < batch || resp.State != protocol.AuditChainUnknown {
			return resp, nil
		}
	}
}

// verifyOf 把运行记录换成校验记录；正在进行的，范围是现在的第一条到最新一条，条数按进度估算。
func verifyOf(r db.ListAuditVerifiesRow, first, latest int64) (*protocol.AuditChainVerify, error) {
	v := &protocol.AuditChainVerify{ID: r.ID, Trigger: r.Trigger, StartedAt: r.StartedAt}
	if r.OperatorID.Valid {
		v.Operator = &protocol.UserRef{ID: r.OperatorID.Int64, DisplayName: r.OperatorName}
	}
	if r.FinishedAt.Valid {
		v.FinishedAt = &r.FinishedAt.Time
	}
	if r.Status == protocol.MonitorRunRunning {
		v.Status = protocol.AuditChainRunning
		if latest >= first {
			v.FromID, v.ToID = first, latest
			v.Checked = (latest - first + 1) * int64(r.Progress.Int32) / 100
		}
		return v, nil
	}
	var res Result
	if err := json.Unmarshal(r.Stats, &res); err != nil {
		return nil, fmt.Errorf("运行记录 %d 的 stats：%w", r.ID, err)
	}
	if r.Status == protocol.MonitorRunFailed && res.Reason == "" {
		v.Status, v.Msg = protocol.AuditChainFailed, "没能完成校验："+r.Error
		return v, nil
	}
	v.Status, v.FromID, v.ToID, v.Checked, v.Msg = res.Status(), res.FromID, res.ToID, res.Checked, res.Msg()
	if res.Reason != "" {
		v.BrokenAtID, v.BrokenReason = &res.BrokenAt, res.Reason
	}
	if r.Status == protocol.MonitorRunFailed { // 已经查出断裂，只是后面锚点没写进去
		v.Msg += "；另外，" + r.Error
	}
	return v, nil
}

// StartVerify 发起一次校验，由 im-worker 执行。
func (s *Service) StartVerify(ctx context.Context, a Actor) (*protocol.AuditChainVerify, error) {
	id, err := s.q.RunningJob(ctx, protocol.MonitorJobAuditVerify)
	if err == nil {
		return nil, fail(http.StatusConflict, protocol.CodeAuditVerifyRunning, "已有一次哈希链校验在进行", map[string]any{"verify_id": id})
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	id, err = task.TriggerJob(ctx, s.db, s.reg, protocol.MonitorJobAuditVerify, protocol.MonitorTriggerManual, a.UserID, s.clock())
	if err != nil {
		return nil, err
	}
	s.kick()
	s.auditor.Record(ctx, auth.AuditEntry{Action: "audit.chain.verify", ActorID: a.UserID, Role: protocol.AuditActorSysadmin, IP: a.IP,
		Summary: "发起哈希链校验", Detail: map[string]any{"verify_id": id, "trigger": protocol.MonitorTriggerManual}})
	st, err := s.ChainStatus(ctx)
	if err != nil {
		return nil, err
	}
	if st.Running != nil && st.Running.ID == id {
		return st.Running, nil
	}
	for i := range st.History { // 日志很少时可能已经校验完了
		if st.History[i].ID == id {
			return &st.History[i], nil
		}
	}
	return nil, fmt.Errorf("找不到刚发起的校验 %d", id)
}

// Handler 是 /api/v1/audit 的 HTTP 层。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
	user         func(*gin.Context) int64
	rl           *ratelimit.Limiter
}

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，user 从请求上下文取当前用户 ID（都由 auth 提供）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc, user func(*gin.Context) int64) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin, user: user}
}

// SetLimiter 接上频率限制；不接时不限频。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	byUser := func(c *gin.Context) string { return strconv.FormatInt(h.user(c), 10) }
	g := r.Group("/api/v1/audit", h.requireLogin)
	g.GET("/logs", h.rl.By(limitLogs, byUser), h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
		var q protocol.AuditLogQuery
		if c.ShouldBindQuery(&q) != nil {
			return nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": map[string]string{"query": "invalid"}})
		}
		return h.svc.Logs(c.Request.Context(), a, q, c.Query("actor_id") != "")
	}))
	g.GET("/actions", h.handle(http.StatusOK, func(*gin.Context, Actor) (any, error) {
		return protocol.AuditActionListResponse{Items: Actions()}, nil
	}))
	g.GET("/chain", h.handle(http.StatusOK, func(c *gin.Context, _ Actor) (any, error) { return h.svc.ChainStatus(c.Request.Context()) }))
	g.POST("/chain/verify", h.handle(http.StatusAccepted, func(c *gin.Context, a Actor) (any, error) { return h.svc.StartVerify(c.Request.Context(), a) }))
}

func (h *Handler) handle(status int, fn func(c *gin.Context, a Actor) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		a := Actor{UserID: h.user(c), IP: c.ClientIP()}
		var body any
		err := h.svc.authorize(ctx, a, c.Request.Method, c.Request.URL.Path)
		if err == nil {
			body, err = fn(c, a)
		}
		var e *Error
		switch {
		case errors.As(err, &e):
			httpapi.WriteError(c, e.Status, e.Body)
		case err != nil && httpapi.ClientGone(c, err): // 已经断开，不用再写响应
		case err != nil:
			h.svc.log.ErrorContext(ctx, "audit request failed", "path", c.FullPath(), "err", err)
			httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
		default:
			c.JSON(status, body)
		}
	}
}
