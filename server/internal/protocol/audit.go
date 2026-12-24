package protocol

import "time"

// 操作日志接口（/api/v1/audit，只有系统管理员能调）：操作日志查询、动作名列表和哈希链校验。
// 规则、action 命名和示例见 docs/api/http/audit.md。本系统不做消息审计，没有聊天记录和文件的检索、导出接口。

// audit 模块的错误码，HTTP 状态和 details 见 docs/api/http/audit.md。
const (
	CodeAuditVerifyRunning = "verify_running" // 409 已有一次哈希链校验在进行
)

// ---------------------------------------------------------------------------
// 操作日志
// ---------------------------------------------------------------------------

// 操作人的身份（AuditLogEntry.ActorRole），对应 audit_log.actor_role。
const (
	AuditActorSysadmin  = "sysadmin"   // 系统管理员在后台操作
	AuditActorDeptAdmin = "dept_admin" // 部门管理员在后台操作
	AuditActorUser      = "user"       // 用户在客户端操作（含有管理角色的人以普通用户身份操作）
	AuditActorApp       = "app"        // 应用或群机器人经开放接口调用，actor_id 为应用或机器人 ID
	AuditActorSystem    = "system"     // 服务端自动任务，actor_id 为 0
	AuditActorOps       = "ops"        // 服务器上的 imctl，actor_id 为 0，detail.os_user 为系统账号
)

// AuditLogQuery 是 GET /api/v1/audit/logs 的查询参数。
type AuditLogQuery struct {
	// ActorID 是操作人 ID（用户或应用）；同时要给 actor_role 才能区分用户和应用，不给时按用户查。
	ActorID int64 `json:"actor_id,omitempty" form:"actor_id"`
	// ActorRole 是操作人身份。
	ActorRole string `json:"actor_role,omitempty" form:"actor_role"`
	// Action 是完整的动作名，例如 admin.user.disable。
	Action string `json:"action,omitempty" form:"action"`
	// ActionPrefix 是动作名前缀，例如 admin. 或 open.app.。
	ActionPrefix string `json:"action_prefix,omitempty" form:"action_prefix"`
	// Target 是操作对象，格式 <类型>:<ID>，例如 user:1024。
	Target string `json:"target,omitempty" form:"target"`
	// Q 是在摘要和对象说明里查找的片段；没有其他条件时只查最近 30 天。
	Q string `json:"q,omitempty" form:"q"`
	// IP 是来源 IP。
	IP string `json:"ip,omitempty" form:"ip"`
	// From、To 是时间范围（RFC 3339），含起点不含终点。
	From *time.Time `json:"from,omitempty" form:"from"`
	To   *time.Time `json:"to,omitempty" form:"to"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AuditLogEntry 是一条操作日志。
type AuditLogEntry struct {
	// ID 是日志 ID，连续递增。
	ID int64 `json:"id"`
	// At 是发生时间。
	At time.Time `json:"at"`
	// ActorRole 是操作人身份。
	ActorRole string `json:"actor_role"`
	// ActorID 是操作人 ID；system、ops 为 0。
	ActorID int64 `json:"actor_id"`
	// ActorName 是操作人的姓名、应用或群机器人的名称；system 为“系统”，ops 为“运维（imctl）”。
	ActorName string `json:"actor_name"`
	// Action 是动作名。
	Action string `json:"action"`
	// ActionLabel 是动作的中文名，例如“禁用账号”。
	ActionLabel string `json:"action_label"`
	// Target 是操作对象，格式 <类型>:<ID>；没有对象时为空。
	Target string `json:"target,omitempty"`
	// TargetLabel 是对象的中文说明，例如“张伟（IT0012）”。
	TargetLabel string `json:"target_label,omitempty"`
	// Summary 是一句话摘要，例如“禁用账号 张伟（IT0012），原因：离职，转让群主 3 个群”。
	Summary string `json:"summary"`
	// Detail 是详细信息，键随动作不同，见各模块文档的「操作日志」；不含消息正文和文件内容。
	Detail map[string]any `json:"detail,omitempty" tstype:"{ [key: string]: unknown }"`
	// IP 是来源 IP；system、ops 为空。
	IP string `json:"ip,omitempty"`
}

// AuditLogListResponse 是操作日志，按时间从新到旧。
type AuditLogListResponse struct {
	// Items 是本页日志。
	Items []AuditLogEntry `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// AuditAction 是一个登记过的动作名。
type AuditAction struct {
	// Action 是动作名，例如 admin.user.disable。
	Action string `json:"action"`
	// Label 是中文名，例如“禁用账号”。
	Label string `json:"label"`
	// Module 是所属模块的中文名，例如“管理后台”。
	Module string `json:"module"`
}

// AuditActionListResponse 是 GET /api/v1/audit/actions 的响应，按动作名排列。
type AuditActionListResponse struct {
	// Items 是全部动作名，供操作日志的筛选下拉框。
	Items []AuditAction `json:"items"`
}

// ---------------------------------------------------------------------------
// 哈希链校验
// ---------------------------------------------------------------------------

// 哈希链状态和校验结果（AuditChainStatus.State、AuditChainVerify.Status）。
const (
	AuditChainOK      = "ok"      // 完整
	AuditChainBroken  = "broken"  // 断裂：有记录被改、被删或被插入
	AuditChainUnknown = "unknown" // 还没校验过
	AuditChainRunning = "running" // 校验中，只用于 AuditChainVerify.Status
	AuditChainFailed  = "failed"  // 校验没能完成（例如数据库不可用），只用于 AuditChainVerify.Status
)

// 断裂原因（AuditChainVerify.BrokenReason）。
const (
	AuditBreakHashMismatch   = "hash_mismatch"   // 记录内容与它的 hash 不符：内容被改
	AuditBreakPrevMismatch   = "prev_mismatch"   // prev_hash 与上一条的 hash 不符：中间有记录被删或被插入
	AuditBreakIDGap          = "id_gap"          // ID 不连续：有记录被删
	AuditBreakAnchorMismatch = "anchor_mismatch" // 与每日锚定的哈希不符：整段被重写
)

// AuditChainVerify 是一次哈希链校验；记录存在定时任务运行记录里（kind 为 audit_verify）。
type AuditChainVerify struct {
	// ID 是校验记录 ID，即运行记录 ID。
	ID int64 `json:"id"`
	// Trigger 是触发方式，同 monitor.go 的 MonitorTrigger 开头的常量：schedule、manual（系统管理员发起）、imctl。
	Trigger string `json:"trigger"`
	// Operator 是手动发起校验的系统管理员，其他情况为 null。
	Operator *UserRef `json:"operator"`
	// Status 是 running、ok、broken、failed。
	Status string `json:"status"`
	// StartedAt 是开始时间。
	StartedAt time.Time `json:"started_at"`
	// FinishedAt 是结束时间，进行中为 null。
	FinishedAt *time.Time `json:"finished_at"`
	// FromID、ToID 是本次校验的日志 ID 范围。
	FromID int64 `json:"from_id"`
	ToID   int64 `json:"to_id"`
	// Checked 是已校验的条数。
	Checked int64 `json:"checked"`
	// BrokenAtID 是第一处断裂的日志 ID，没有断裂为 null。
	BrokenAtID *int64 `json:"broken_at_id"`
	// BrokenReason 是断裂原因，没有断裂时不出现。
	BrokenReason string `json:"broken_reason,omitempty"`
	// Msg 是结果的中文说明。
	Msg string `json:"msg,omitempty"`
}

// AuditChainAnchor 是一次每日锚定：当时最新一条日志的 ID 和 hash，同时写进服务日志和 /data/audit/anchors.log。
type AuditChainAnchor struct {
	// At 是锚定时间。
	At time.Time `json:"at"`
	// LogID 是当时最新一条日志的 ID。
	LogID int64 `json:"log_id"`
	// Hash 是这条日志的 hash，64 位十六进制小写。
	Hash string `json:"hash"`
}

// AuditChainStatus 是 GET /api/v1/audit/chain 的响应。
type AuditChainStatus struct {
	// State 是最近一次完成的校验结果：ok、broken、unknown。
	State string `json:"state"`
	// LatestID 是当前最新一条日志的 ID。
	LatestID int64 `json:"latest_id"`
	// LatestHash 是当前最新一条日志的 hash。
	LatestHash string `json:"latest_hash"`
	// PrunedBeforeID 是已按保留期清理到的位置：ID 小于它的日志已删除；没清理过为 0。
	PrunedBeforeID int64 `json:"pruned_before_id"`
	// LatestAnchor 是最近一次每日锚定，没有为 null。
	LatestAnchor *AuditChainAnchor `json:"latest_anchor"`
	// AnchorUnreadable 为 true 表示不知道清理到哪里：LatestAnchor 为 null 时是锚点文件读不了、被改坏或不见了；
	// 有值时是前面的日志不在了、又没有清理记录，可能是文件丢失过，也可能是日志被人删除。
	AnchorUnreadable bool `json:"anchor_unreadable"`
	// Running 是正在进行的校验，没有为 null。
	Running *AuditChainVerify `json:"running"`
	// History 是最近 30 次已结束的校验，从新到旧；都没有做成时，末尾另加最近一次有结论的。
	History []AuditChainVerify `json:"history"`
}
