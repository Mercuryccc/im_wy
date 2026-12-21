package org

import "context"

// org 依赖的其他交付项先用接口表示，接上前用本文件的默认实现（docs/api/http/org.md「实现说明」）：
//   - Settings：「管理后台与审计 · 管理后台接口」的系统设置（资料字段的可见范围）；
//   - Convs：「即时通讯 · 网关、会话与消息写入」的会话和部门群；
//   - Notifier：「即时通讯 · 网关、会话与消息写入」的推送。

// Settings 提供资料字段的可见范围。
type Settings interface {
	FieldScopes(ctx context.Context) (FieldScopes, error)
}

// DefaultSettings 是后台设置接上前的默认值：手机号、分机、办公室都对全员可见（docs/api/http/admin.md）。
type DefaultSettings struct{}

// FieldScopes 实现 Settings。
func (DefaultSettings) FieldScopes(context.Context) (FieldScopes, error) { return FieldScopes{}, nil }

// Convs 提供会话方面的数据。
type Convs interface {
	// SharesConv 报告两人现在同在某个会话里（同群，或对方主动和你单聊过；已退出的群不算）。
	SharesConv(ctx context.Context, a, b int64) (bool, error)
	// DeptGroups 返回 userID 是成员的部门群：部门 ID → 会话 ID。
	DeptGroups(ctx context.Context, userID int64) (map[int64]int64, error)
}

// NoConvs 是会话模块接上前的实现：谁和谁都不同在会话里，没有部门群（不返回 limited 和 group_conv_id）。
type NoConvs struct{}

// SharesConv 实现 Convs。
func (NoConvs) SharesConv(context.Context, int64, int64) (bool, error) { return false, nil }

// DeptGroups 实现 Convs。
func (NoConvs) DeptGroups(context.Context, int64) (map[int64]int64, error) { return nil, nil }

// Notifier 通知在线终端。
type Notifier interface {
	// OrgChanged 给全部在线终端推 event.push 的 org_changed（10 秒内的多次合并成一次）。
	OrgChanged(ctx context.Context)
}

// NoNotifier 是网关接上前的实现：不推送，客户端在下次建连时照常同步。
type NoNotifier struct{}

// OrgChanged 实现 Notifier。
func (NoNotifier) OrgChanged(context.Context) {}
