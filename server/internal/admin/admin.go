// Package admin 是管理后台接口（/api/v1/admin，docs/api/http/admin.md）：人员、角色、部门、导入、注册审核、
// 通讯录可见性、终端管控和系统参数。
//
// 权限在 Service 里逐个接口判断：角色和管理范围每个请求重新读（actor.go），不依赖前端隐藏菜单。
// 写操作都经 Service.record 记操作日志。本包没有任何读消息内容、文件内容的接口。
package admin

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// Org 提供组织快照，由 org.Service 实现。
type Org interface {
	Snapshot(ctx context.Context) (*org.Snapshot, error)
}

// Notifier 通知组织数据有变化：在线终端收到 org_changed，由网关实现。
type Notifier interface {
	OrgChanged(ctx context.Context)
}

// Accounts 是账号模块提供的操作，由 auth.Service 实现。
type Accounts interface {
	HashPassword(password string) (string, error)
	// ForceLogout 在事务 q 里让账号的全部终端（deviceID 不为空时只有这一个）下线，提交后调用返回值的 Done。
	ForceLogout(ctx context.Context, q *db.Queries, userID int64, deviceID, reason string) (*auth.ForcedLogout, error)
	// ForceLogoutDevice 让一个终端下线，在线时收到 kicked 后断开；没有有效的登录时返回 false。
	ForceLogoutDevice(ctx context.Context, deviceID, reason string) (bool, error)
	// KickOnline 断开登录已经失效、长连接却还在的终端，返回有没有断开。
	KickOnline(deviceID, reason string) bool
}

// Gateway 是长连接上的操作，由 gateway.Server 实现。
type Gateway interface {
	Online(deviceID string) bool
	OnlineDevices() []gateway.Identity
	// CloseWith 推送内容为 event 的 event.push，随后以 code 断开该终端。
	CloseWith(deviceID string, event any, code int, reason string)
	// RecallWindowChanged 在撤回时限改了并提交以后，把现在的值推给全部在线终端。
	RecallWindowChanged(ctx context.Context)
}

// Versions 判断终端版本是否低于现在发布的版本，由 client.Release 实现。
type Versions interface {
	Outdated(platform, version string) bool
}

// Groups 是会话模块提供的操作，由 im.Service 实现。
type Groups interface {
	// TransferOwnedGroups 在账号停用后转让他担任群主的群，返回转让了的群和没有其他可用成员、没有转让的群。
	TransferOwnedGroups(ctx context.Context, userID int64) (done []im.OwnerTransfer, left []int64, err error)
	// DeptsChanged 在部门、人员或部门管理员的变化提交后通知部门群跟着调整，不等结果。
	DeptsChanged()
	// HoldDepts 让部门群等到调用 release 以后再调整：逐人提交的批量操作在每个群里只写一条事件。
	HoldDepts() (release func())
}

// Spaces 是文件库提供的操作，由 space.Service 实现。
type Spaces interface {
	// UserDisabled 在账号停用后删除他发出的共享和别人共享给他的共享，返回删除的个数。
	UserDisabled(ctx context.Context, userID int64) (int64, error)
	// DeptsChanged 在部门的成员或管理员变化后，把这些部门空间的 space_updated 推给 users。
	DeptsChanged(ctx context.Context, deptIDs, users []int64)
	// RemoveDept 在删除部门的事务 q 里删掉空的部门空间；空间里还有目录项（含回收站）时什么都不做，返回个数。
	RemoveDept(ctx context.Context, q *db.Queries, deptID int64) (entries int, err error)
}

// KV 是合并重复的越权、查看日志要用的 Redis 操作，由 kv.Client 实现。
type KV = audit.KV

// Config 是 Service 的依赖；从 DB 到 Settings 必填。Versions 不设时终端都不算旧版本。People 不设时人员检索返回 unavailable。KV 不填时越权日志不合并；Auditor 不填时操作日志写进服务日志。
type Config struct {
	DB       *sql.DB
	Org      Org
	Notifier Notifier
	Gateway  Gateway
	Accounts Accounts
	Groups   Groups
	Spaces   Spaces
	Settings *settings.Service
	Versions Versions
	People   People
	Sealer   Sealer // 导入用
	KV       KV
	Auditor  auth.Auditor
	Now      func() time.Time
	Log      *slog.Logger
}

// Service 是管理后台的业务逻辑。
type Service struct {
	db       *sql.DB
	q        *db.Queries
	org      Org
	notifier Notifier
	gateway  Gateway
	versions Versions
	accounts Accounts
	groups   Groups
	spaces   Spaces
	settings *settings.Service
	people   People
	sealer   Sealer
	kv       KV
	auditor  auth.Auditor
	clock    func() time.Time
	log      *slog.Logger
	cleanup  time.Duration // 见 disableCleanup，测试里改短

	importWake chan struct{} // 确认导入后叫醒 RunImports
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{db: cfg.DB, q: db.New(cfg.DB), org: cfg.Org, notifier: cfg.Notifier, gateway: cfg.Gateway, versions: cfg.Versions, accounts: cfg.Accounts,
		groups: cfg.Groups, spaces: cfg.Spaces, settings: cfg.Settings, people: cfg.People, sealer: cfg.Sealer, importWake: make(chan struct{}, 1), kv: cfg.KV, auditor: cfg.Auditor, clock: cfg.Now, log: cfg.Log, cleanup: disableCleanup}
	if s.clock == nil {
		s.clock = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.auditor == nil {
		s.auditor = auth.LogAuditor{Log: s.log}
	}
	return s
}

// now 是当前时间：UTC、精确到毫秒，与库里 DATETIME(3) 一致。
func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Millisecond) }

// Error 是业务错误：HTTP 状态和错误体。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string { return "admin: " + e.Body.Code }

func fail(status int, code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalidFields(fields map[string]string) *Error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

func invalid(field, reason string) *Error { return invalidFields(map[string]string{field: reason}) }

// forbidden 是部门管理员越权：fields 是越权的请求字段，没有具体字段时不带 details。
func forbidden(msg string, fields ...string) *Error {
	var details map[string]any
	if len(fields) > 0 {
		details = map[string]any{"fields": fields}
	}
	return fail(http.StatusForbidden, protocol.CodeForbidden, msg, details)
}

// entry 是一条后台操作的日志，action 和 detail 见 docs/api/http/admin.md「操作日志的 detail」。
type entry struct {
	action  string
	target  string // “类型:ID”
	label   string // 对象的中文说明
	summary string
	detail  map[string]any
}

// record 是后台写操作日志的唯一入口：每个写操作在事务提交后调用一次，查看个人信息的接口也用它。
func (s *Service) record(ctx context.Context, a *Actor, e entry) {
	s.auditor.Record(ctx, auth.AuditEntry{Action: e.action, ActorID: a.UserID, Role: a.role(), Target: e.target,
		TargetLabel: e.label, Summary: e.summary, IP: a.IP, Detail: e.detail})
}

// recordList 记一条查看个人信息列表的日志，filter 是筛选条件：第一页总是写，翻页时近期没有同样条件的记录也写。
func (s *Service) recordList(ctx context.Context, a *Actor, page int, action, summary string, filter map[string]any, total int) {
	if !audit.NewView(ctx, s.kv, page <= 1, a.UserID, action, filter) {
		return
	}
	filter["total"] = total
	if page > 1 {
		filter["page"] = page
	}
	s.record(ctx, a, entry{action: action, summary: summary, detail: filter})
}

const (
	deniedKey = "admin:denied:"
	deniedTTL = time.Minute
	pathMax   = 200 // 被拒绝的路径最多记多少字：路径参数里可以塞进任意长的内容
)

// recordDenied 记下被拒绝的请求；同一人同一路径 1 分钟内只写一条。Redis 不可用时照写。
func (s *Service) recordDenied(ctx context.Context, a *Actor, method, path string) {
	if r := []rune(path); len(r) > pathMax {
		path = string(r[:pathMax]) + "…"
	}
	if s.kv != nil {
		first, err := s.kv.SetNX(ctx, fmt.Sprintf("%s%d:%s %s", deniedKey, a.UserID, method, path), "1", deniedTTL)
		if err == nil && !first {
			return
		}
	}
	s.record(ctx, a, entry{action: "admin.denied", summary: "没有权限：" + method + " " + path,
		detail: map[string]any{"method": method, "path": path}})
}
