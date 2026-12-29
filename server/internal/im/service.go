package im

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// Directory 是通讯录：账号状态和可见性。
type Directory interface {
	// CanSee 报告 viewer 能否在通讯录里看到 target。
	CanSee(ctx context.Context, viewerID, targetID int64) (bool, error)
	// Users 返回这些人的姓名和是否停用；不存在的人不在结果里。
	Users(ctx context.Context, ids []int64) (map[int64]Person, error)
}

// Person 是通讯录里的一个人。
type Person struct {
	Name     string
	Disabled bool
}

// OrgDirectory 用组织模块实现 Directory。
type OrgDirectory struct{ Org *org.Service }

// CanSee 实现 Directory。
func (d OrgDirectory) CanSee(ctx context.Context, viewerID, targetID int64) (bool, error) {
	return d.Org.CanSee(ctx, viewerID, targetID)
}

// Users 实现 Directory。
func (d OrgDirectory) Users(ctx context.Context, ids []int64) (map[int64]Person, error) {
	snap, err := d.Org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]Person, len(ids))
	for _, id := range ids {
		if u, ok := snap.User(id); ok {
			out[id] = Person{Name: u.DisplayName, Disabled: u.Disabled}
		}
	}
	return out, nil
}

// Pusher 推送给在线终端（gateway.Server 实现）。
type Pusher interface {
	// Push 推给这些用户的全部在线终端（跳过 except），返回推到了的用户数。
	Push(userIDs []int64, t string, d any, except *gateway.Conn) int
	// PushWatchers 推给用 conv.watch 打开了该会话的终端，d 按终端的用户生成。
	PushWatchers(convID int64, t string, build func(userID int64) (d any, ok bool))
}

// Limiter 是 Redis 令牌桶（kv.Limiter 实现）。
type Limiter interface {
	Allow(ctx context.Context, name, subject string, lim kv.Limit, now time.Time) (bool, time.Duration, error)
	AllowN(ctx context.Context, name, subject string, lim kv.Limit, n int, now time.Time) (bool, time.Duration, error)
	// Refund 把 Allow 算上的一次还回去。
	Refund(ctx context.Context, name, subject string, lim kv.Limit, now time.Time) error
}

// Spaces 是文件库要知道的群变化（space.Service 实现）。
type Spaces interface {
	// GroupChanged 在提交后调用：群改名、解散，或 users 在群里的身份有变化。
	GroupChanged(ctx context.Context, convID int64, users []int64)
}

// Apps 给出应用和群机器人的名称（open.Service 实现）。
type Apps interface {
	Names(ctx context.Context, ids []int64) (map[int64]string, error)
	RobotNames(ctx context.Context, ids []int64) (map[int64]string, error)
}

// Config 是 Service 的依赖；Store、Directory、Pusher 必填。Limiter 不填时不限频。
type Config struct {
	Store     *Store
	Directory Directory
	Pusher    Pusher
	Limiter   Limiter
	// Files 是消息里的文件；不设时图片、文件、表情消息一律回 not_found。
	Files Files
	// Apps 不设时不能转发应用发的消息。
	Apps Apps
	// Spaces 不设时群的变化不通知文件库。
	Spaces Spaces
	// AI 不设时 AI 对话里不能提问。
	AI Assistant
	// OnGroupMembers 不为 nil 时，在建群、解散和群成员变化提交后调用（降级模式的地址表按同群成员算范围）。
	OnGroupMembers func(convID int64)
	// Org 是现在的组织数据，RunDeptGroups 按它维护部门群；不设时不管部门群。
	Org func(ctx context.Context) (*org.Snapshot, error)
	// OnDeptGroups 不为 nil 时，在有人进出部门群以后调用一次（他看到的部门的 group_conv_id 变了）。
	OnDeptGroups func(ctx context.Context)
	// Certs 是设备证书；不设时不接受补传降级消息。
	Certs Certs
	// Settings 是后台的消息与文件设置：群成员上限、撤回时限、消息保留期限；不设时用默认值。
	Settings settings.Messages
	Now      func() time.Time
	Log      *slog.Logger
}

// Service 是会话和消息的业务逻辑。
type Service struct {
	store        *Store
	dir          Directory
	pusher       Pusher
	limiter      Limiter
	files        Files
	apps         Apps
	spaces       Spaces
	ai           Assistant
	groupMembers func(convID int64)
	org          func(ctx context.Context) (*org.Snapshot, error)
	onDeptGroups func(ctx context.Context)
	depts        deptGate
	certs        Certs
	syncing      sync.Map // 正在处理 sync.offline 的连接

	settings settings.Messages
	now      func() time.Time
	log      *slog.Logger
	clock    hlcClock
	reads    *readBatch
}

// New 返回 Service。
func New(cfg Config) *Service {
	s := &Service{store: cfg.Store, dir: cfg.Directory, pusher: cfg.Pusher, limiter: cfg.Limiter, files: cfg.Files, apps: cfg.Apps, spaces: cfg.Spaces, ai: cfg.AI,
		org: cfg.Org, onDeptGroups: cfg.OnDeptGroups, depts: deptGate{kick: make(chan struct{}, 1)},
		settings: cfg.Settings, certs: cfg.Certs, now: cfg.Now, log: cfg.Log}
	if s.settings == nil {
		s.settings = settings.Static(settings.DefaultMessages())
	}
	if s.groupMembers = cfg.OnGroupMembers; s.groupMembers == nil {
		s.groupMembers = func(int64) {}
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	s.reads = &readBatch{window: ReadPushWindow, pending: map[int64]map[int64]int64{},
		flush: s.pushMemberReads}
	return s
}

// Register 在网关上登记本模块的帧。
func (s *Service) Register(gw *gateway.Server) {
	gw.Handle(protocol.FrameMsgSend, s.handleSend, true) // 同一连接按收到的顺序分配序号
	gw.Handle(protocol.FrameSyncConvs, s.handleSyncConvs, false)
	gw.Handle(protocol.FrameSyncMsgs, s.handleSyncMsgs, false)
	gw.Handle(protocol.FrameReadMark, s.handleReadMark, false)
	gw.Handle(protocol.FrameConvWatch, s.handleConvWatch, false)
	gw.Handle(protocol.FrameMsgRecall, s.handleRecall, false)
	if s.certs != nil {
		gw.Handle(protocol.FrameSyncOffline, s.handleSyncOffline, false)
	}
}

// hlcClock 是服务端的混合逻辑时钟：高 48 位毫秒、低 16 位计数；墙上时钟回拨时继续在上一个值上加 1，保证递增。
type hlcClock struct {
	mu   sync.Mutex
	last int64
}

func (c *hlcClock) next(now time.Time) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := now.UnixMilli() << 16
	if v <= c.last {
		v = c.last + 1
	}
	c.last = v
	return v
}

// Error 是返回给客户端的业务错误：HTTP 状态（REST 用）和错误体。实现 gateway.ProtocolError。
type Error struct {
	Status int
	Body   protocol.Error
}

func (e *Error) Error() string                 { return "im: " + e.Body.Code }
func (e *Error) ProtocolError() protocol.Error { return e.Body }

func fail(status int, code, msg string, details map[string]any) *Error {
	return &Error{Status: status, Body: protocol.Error{Code: code, Msg: msg, Details: details}}
}

func invalid(field, reason string) *Error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对",
		map[string]any{"fields": map[string]string{field: reason}})
}

func errConvNotFound() *Error {
	return fail(http.StatusNotFound, protocol.CodeNotFound, "会话不存在", nil)
}

// errNotMember 是已退出、被移出或群已解散。
func errNotMember(status string) *Error {
	msg := map[string]string{protocol.ConvStatusLeft: "你已退出该群聊", protocol.ConvStatusRemoved: "你已被移出该群聊",
		protocol.ConvStatusDissolved: "该群聊已解散"}[status]
	return fail(http.StatusForbidden, protocol.CodeNotMember, msg, map[string]any{"status": status})
}
