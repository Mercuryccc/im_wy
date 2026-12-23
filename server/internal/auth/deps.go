package auth

import (
	"cmp"
	"context"
	"log/slog"
	"time"

	"im/server/internal/protocol"
)

// 本文件是 auth 依赖的其他模块。那些模块还没合并时用这里的默认实现，各自合并时换成真实实现：
//   - Notifier：「即时通讯 · 网关、会话与消息写入」的 gateway；
//   - Auditor：audit_log，由 internal/audit 实现；
//   - Settings：「管理后台与审计 · 管理后台接口」的系统参数（登录限制与密码策略）；
//   - Departments：「账号、组织与登录 · 组织、通讯录与可见性」的部门树和隔离规则（已接上：org.Service.Departments）；
//   - AttemptCounter：「即时通讯 · Redis 与异步任务框架」的 Redis（已接上：kv.Attempts）。

// Notifier 通知终端的在线连接。
type Notifier interface {
	// Kick 给该终端推送 event.push（kind 为 kicked），随后以关闭码 4003 断开；终端不在线时什么都不做。
	Kick(deviceID, reason, msg string)
	// Close 不推送，直接以 code 断开该终端的连接；终端不在线时什么都不做。
	Close(deviceID string, code int, reason string)
	// Online 返回该终端现在有没有 WebSocket 连接。
	Online(deviceID string) bool
}

// AuditEntry 是一条操作日志，动作名见 docs/api/http/audit.md。不能放令牌、密码和 Cookie。
type AuditEntry struct {
	Action  string         // 例如 auth.login
	ActorID int64          // 操作人的用户 ID；工号不存在、还没有账号时为 0
	Role    string         // 操作人身份 actor_role：后台操作为 sysadmin 或 dept_admin；空表示普通用户
	Target  string         // 操作对象“类型:ID”，例如 user:12（docs/api/http/audit.md「日志对象」）；没有时为空
	IP      string         // 来源 IP
	Detail  map[string]any // 其他记录项

	TargetLabel string // 对象的中文说明，例如“孙悦（IT0031）”；可空
	Summary     string // 一句话摘要；可空
}

// Auditor 写操作日志。写入失败不影响业务结果，由实现自己记录服务日志。
type Auditor interface {
	Record(ctx context.Context, e AuditEntry)
}

// Settings 读取登录限制与密码策略（docs/api/http/admin.md「登录限制与密码策略」）。
type Settings interface {
	LoginSettings(ctx context.Context) (protocol.AdminLoginSettings, error)
}

// Departments 提供自助注册要用的部门数据。
type Departments interface {
	// ForRegistration 返回注册页可选的部门：启用中的部门隔离规则里的部门和它们的下级部门都不列出，先上级后下级。
	ForRegistration(ctx context.Context) ([]protocol.AuthRegisterDept, error)
	// Names 按 ID 返回部门名称；不存在或已删除的部门不在结果里。
	Names(ctx context.Context, ids []int64) (map[int64]string, error)
}

// AttemptCounter 是还没有账号的工号（不存在的工号、还不能登录的注册申请）的密码失败计数。
// 有账号的工号计在 users 表的 failed_count、locked_until 里，不经过它。
type AttemptCounter interface {
	// LockedUntil 返回锁定到期时间；没锁定时为零值。
	LockedUntil(ctx context.Context, key string, now time.Time) (time.Time, error)
	// Fail 记一次失败，返回连续失败的次数；达到 threshold 时锁定 lockFor，并返回锁定到期时间。
	// 计数从最后一次失败起 lockFor 后过期。
	Fail(ctx context.Context, key string, now time.Time, threshold int, lockFor time.Duration) (count int, lockedUntil time.Time, err error)
	// Reset 清零计数（密码正确时）。
	Reset(ctx context.Context, key string) error
}

// DefaultLoginSettings 是登录限制与密码策略的默认值（docs/api/http/admin.md「登录限制与密码策略」）。
func DefaultLoginSettings() protocol.AdminLoginSettings {
	return protocol.AdminLoginSettings{
		IPAllowlist: []string{},
		DeviceLimits: []protocol.AuthDeviceLimit{
			{Class: protocol.AuthDeviceClassWindows, Max: 1},
			{Class: protocol.AuthDeviceClassWeb, Max: 1},
			{Class: protocol.AuthDeviceClassMobile, Max: 1},
		},
		OnExceed: protocol.AuthOnExceedKickOldest,
		Password: protocol.AdminPasswordPolicy{
			MinLength:             8,
			Rules:                 []string{protocol.AuthPwRuleUpperLower, protocol.AuthPwRuleDigit, protocol.AuthPwRuleNotUsername},
			LockThreshold:         5,
			LockDuration:          900,
			ForceChangeAfterReset: true,
		},
	}
}

// StaticSettings 总是返回同一份设置；后台的系统参数接入前用默认值。
type StaticSettings protocol.AdminLoginSettings

// LoginSettings 实现 Settings。
func (s StaticSettings) LoginSettings(context.Context) (protocol.AdminLoginSettings, error) {
	return protocol.AdminLoginSettings(s), nil
}

// NoDepartments 没有任何可注册的部门：注册页没有可选部门，提交申请一律因部门不对被拒绝。
// imserver 用 org 的实现；不传 Departments 时（测试）用它。
type NoDepartments struct{}

// ForRegistration 实现 Departments。
func (NoDepartments) ForRegistration(context.Context) ([]protocol.AuthRegisterDept, error) {
	return []protocol.AuthRegisterDept{}, nil
}

// Names 实现 Departments。
func (NoDepartments) Names(context.Context, []int64) (map[int64]string, error) {
	return map[int64]string{}, nil
}

// OfflineNotifier 在 gateway 接入前使用：没有任何在线连接，推送和断开都不做，只写调试日志。
// 令牌照样立即吊销，所以被挤下线的终端下次请求就会被拒绝。
type OfflineNotifier struct{ Log *slog.Logger }

// Kick 实现 Notifier。
func (n OfflineNotifier) Kick(deviceID, reason, _ string) {
	n.logger().Debug("kicked not pushed: gateway not wired", "device_id", deviceID, "reason", reason)
}

// Close 实现 Notifier。
func (n OfflineNotifier) Close(deviceID string, code int, _ string) {
	n.logger().Debug("close not sent: gateway not wired", "device_id", deviceID, "code", code)
}

// Online 实现 Notifier。
func (OfflineNotifier) Online(string) bool { return false }

func (n OfflineNotifier) logger() *slog.Logger {
	if n.Log != nil {
		return n.Log
	}
	return slog.Default()
}

// LogAuditor 把操作日志写进服务日志，没有接 audit.Log 时用（im-worker 的部分模块、测试）。
type LogAuditor struct{ Log *slog.Logger }

// Record 实现 Auditor。
func (a LogAuditor) Record(ctx context.Context, e AuditEntry) {
	l := a.Log
	if l == nil {
		l = slog.Default()
	}
	l.InfoContext(ctx, "audit", "action", e.Action, "actor_id", e.ActorID, "actor_role", cmp.Or(e.Role, "user"), "target", e.Target,
		"target_label", e.TargetLabel, "summary", e.Summary, "ip", e.IP, "detail", e.Detail)
}
