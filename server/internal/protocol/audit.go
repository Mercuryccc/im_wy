package protocol

import "time"

// 审计接口（/api/v1/audit，只有审计员能调）：聊天记录和聊天文件的检索、会话上下文、导出、
// 操作日志查询和哈希链校验。规则、action 命名和示例见 docs/api/http/audit.md。
// AI 公网留存和 AI 调用记录的审计接口见 ai.go，不在本文件。

// audit 模块的错误码，HTTP 状态和 details 见 docs/api/http/audit.md。
const (
	CodeAuditExportBusy     = "export_busy"      // 409 你已有一个导出在排队或进行中
	CodeAuditExportTooLarge = "export_too_large" // 400 超过单次导出的上限；details 见 AuditExportTooLargeDetails
	CodeAuditExportNotReady = "export_not_ready" // 409 导出还没完成，不能下载
	CodeAuditExportExpired  = "export_expired"   // 410 导出文件已过期删除
	CodeAuditVerifyRunning  = "verify_running"   // 409 已有一次哈希链校验在进行
)

// 检索结果上的标记（AuditMessageHit.Flags、AuditFileHit.Flags）。
const (
	AuditFlagRecalled   = "recalled"   // 已撤回
	AuditFlagBackfilled = "backfilled" // 降级期间直连发送、恢复后补传（消息的 origin 为 p2p）
)

// AuditConvRef 是检索结果里的会话。
type AuditConvRef struct {
	// ID 是会话 ID。
	ID int64 `json:"id"`
	// Type 是会话类型：direct、group、app。
	Type string `json:"type"`
	// Name 是显示名：群聊为群名；单聊为“张伟 与 李娜”；应用会话为“李娜 · AI 助手”。
	Name string `json:"name"`
}

// AuditParty 是消息的发送方或会话的参与方。
type AuditParty struct {
	// Kind 是类型：user、app、robot、system，与消息的 sender_kind 相同。
	Kind string `json:"kind"`
	// ID 是用户、应用或机器人的 ID；system 为 0。
	ID int64 `json:"id"`
	// Name 是姓名或应用名；已删除的应用显示“已删除的应用”。
	Name string `json:"name"`
	// Username 是工号，只对 user 出现。
	Username string `json:"username,omitempty"`
	// Disabled 为 true 表示账号已停用。
	Disabled bool `json:"disabled,omitempty"`
}

// ---------------------------------------------------------------------------
// 聊天记录检索
// ---------------------------------------------------------------------------

// AuditMessageQuery 是 GET /api/v1/audit/messages 的查询参数，也是导出聊天记录的条件（导出时不用 cursor、limit）。
// 数组参数在查询串里重复出现，例如 sender_ids=1024&sender_ids=1025。
type AuditMessageQuery struct {
	// Q 是关键词，在消息的检索文本里查找（文字正文、文件名等，同 docs/api/http/search.md）。
	Q string `json:"q,omitempty" form:"q"`
	// SenderIDs 是发送人（用户），最多 20 个。
	SenderIDs []int64 `json:"sender_ids,omitempty" form:"sender_ids"`
	// MemberID 是会话成员：只查此人参与过的会话（含已退出的群）里的消息，不论谁发的。
	MemberID int64 `json:"member_id,omitempty" form:"member_id"`
	// ConvID 是只查这个会话。
	ConvID int64 `json:"conv_id,omitempty" form:"conv_id"`
	// ConvType 是会话类型：direct、group、app。
	ConvType string `json:"conv_type,omitempty" form:"conv_type"`
	// Kinds 是消息类型：text、image、file、markdown、link、card、system。
	Kinds []string `json:"kinds,omitempty" form:"kinds"`
	// From、To 是消息时间范围（RFC 3339），含起点不含终点。
	From *time.Time `json:"from,omitempty" form:"from"`
	To   *time.Time `json:"to,omitempty" form:"to"`
	// ExcludeRecalled 为 true 时不含已撤回的消息；默认包含。
	ExcludeRecalled bool `json:"exclude_recalled,omitempty" form:"exclude_recalled"`
	// Origin 是只查 online（在线发送）或 p2p（降级期间补传）的消息。
	Origin string `json:"origin,omitempty" form:"origin"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AuditMessageHit 是一条命中的消息。
type AuditMessageHit struct {
	// Message 是完整的消息对象；已撤回的消息也带原内容（content），recalled 说明撤回人和时间。
	Message Message `json:"message"`
	// Conv 是所在会话。
	Conv AuditConvRef `json:"conv"`
	// Sender 是发送方。
	Sender AuditParty `json:"sender"`
	// Flags 是标记：recalled、backfilled；没有时为空列表。
	Flags []string `json:"flags"`
	// Highlight 是命中片段，标记方式同 docs/api/http/search.md「命中片段与高亮」（SearchHighlightStart、SearchHighlightEnd）；没有关键词时不出现。
	Highlight string `json:"highlight,omitempty"`
}

// AuditMessageSearchResponse 是聊天记录检索的结果，按消息时间从新到旧。
type AuditMessageSearchResponse struct {
	// Items 是本页消息。
	Items []AuditMessageHit `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
	// Total 是命中总数。
	Total int64 `json:"total"`
	// TotalCapped 为 true 表示命中超过 10000 条，total 只是下限。
	TotalCapped bool `json:"total_capped"`
}

// ---------------------------------------------------------------------------
// 聊天文件检索与下载
// ---------------------------------------------------------------------------

// AuditFileQuery 是 GET /api/v1/audit/files 的查询参数，也是导出聊天文件的条件（导出时不用 cursor、limit）。
type AuditFileQuery struct {
	// Q 是关键词，在文件名和抽取的正文里查找。
	Q string `json:"q,omitempty" form:"q"`
	// SenderIDs 是发送人（用户），最多 20 个。
	SenderIDs []int64 `json:"sender_ids,omitempty" form:"sender_ids"`
	// MemberID 是会话成员：只查此人参与过的会话里的文件。
	MemberID int64 `json:"member_id,omitempty" form:"member_id"`
	// ConvID 是只查这个会话。
	ConvID int64 `json:"conv_id,omitempty" form:"conv_id"`
	// ConvType 是会话类型：direct、group、app。
	ConvType string `json:"conv_type,omitempty" form:"conv_type"`
	// Exts 是扩展名，小写不带点，例如 docx、pdf。
	Exts []string `json:"exts,omitempty" form:"exts"`
	// From、To 是发送时间范围（RFC 3339），含起点不含终点。
	From *time.Time `json:"from,omitempty" form:"from"`
	To   *time.Time `json:"to,omitempty" form:"to"`
	// ExcludeRecalled 为 true 时不含已撤回消息里的文件；默认包含。
	ExcludeRecalled bool `json:"exclude_recalled,omitempty" form:"exclude_recalled"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AuditFileHit 是一个命中的聊天文件（文件消息或图片消息里的文件）。
type AuditFileHit struct {
	// File 是文件。
	File FileRef `json:"file"`
	// MsgID 是所在消息的 ID。
	MsgID string `json:"msg_id"`
	// Seq 是所在消息在会话里的序号，供打开上下文。
	Seq int64 `json:"seq"`
	// MsgKind 是所在消息的类型：file 或 image。
	MsgKind string `json:"msg_kind"`
	// Conv 是所在会话。
	Conv AuditConvRef `json:"conv"`
	// Sender 是发送方。
	Sender AuditParty `json:"sender"`
	// SentAt 是发送时间。
	SentAt time.Time `json:"sent_at"`
	// Flags 是标记：recalled、backfilled。
	Flags []string `json:"flags"`
	// Highlight 是文件名或正文里的命中片段，标记方式同 AuditMessageHit.Highlight；没有关键词时不出现。
	Highlight string `json:"highlight,omitempty"`
}

// AuditFileSearchResponse 是聊天文件检索的结果，按发送时间从新到旧。
type AuditFileSearchResponse struct {
	// Items 是本页文件。
	Items []AuditFileHit `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
	// Total 是命中总数。
	Total int64 `json:"total"`
	// TotalCapped 为 true 表示命中超过 10000 条，total 只是下限。
	TotalCapped bool `json:"total_capped"`
}

// ---------------------------------------------------------------------------
// 会话与上下文
// ---------------------------------------------------------------------------

// AuditConvQuery 是 GET /api/v1/audit/convs 的查询参数。
type AuditConvQuery struct {
	// Q 是群名里的片段，或单聊、应用会话参与人的姓名、工号。
	Q string `json:"q,omitempty" form:"q"`
	// MemberID 是只列此人参与过的会话（含已退出的群）。
	MemberID int64 `json:"member_id,omitempty" form:"member_id"`
	// Type 是会话类型：direct、group、app。
	Type string `json:"type,omitempty" form:"type"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AuditConv 是审计看到的一个会话。
type AuditConv struct {
	// ID 是会话 ID。
	ID int64 `json:"id"`
	// Type 是会话类型：direct、group、app。
	Type string `json:"type"`
	// Name 是显示名，规则同 AuditConvRef.Name。
	Name string `json:"name"`
	// Dissolved 为 true 表示群已解散。
	Dissolved bool `json:"dissolved,omitempty"`
	// Owner 是群主，只对群聊出现。
	Owner *UserRef `json:"owner,omitempty"`
	// Parties 是单聊的双方、应用会话的用户和应用；群聊不出现，成员看详情。
	Parties []AuditParty `json:"parties,omitempty"`
	// MemberCount 是当前在会话里的人数。
	MemberCount int `json:"member_count"`
	// CreatedAt 是会话创建时间。
	CreatedAt time.Time `json:"created_at"`
	// LastMsgAt 是最后一条消息的时间，没有消息为 null。
	LastMsgAt *time.Time `json:"last_msg_at"`
	// MaxSeq 是当前最大的消息序号。
	MaxSeq int64 `json:"max_seq"`
	// PurgedUntilSeq 是保留期清理已删到的序号：序号不大于它的消息已删除；没有清理过为 0。
	PurgedUntilSeq int64 `json:"purged_until_seq"`
}

// AuditConvListResponse 是会话列表，按最后一条消息的时间从新到旧。
type AuditConvListResponse struct {
	// Items 是本页会话。
	Items []AuditConv `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// 成员离开会话的方式（AuditConvMember.LeftReason）。
const (
	AuditLeftSelf    = "left"    // 自己退群
	AuditLeftRemoved = "removed" // 被移出
)

// AuditConvMember 是会话的一个成员，含已离开的。
type AuditConvMember struct {
	// User 是成员。
	User AuditParty `json:"user"`
	// Role 是当前或离开时的角色：owner、admin、member。
	Role string `json:"role"`
	// JoinedAt 是最近一次入群的时间。
	JoinedAt time.Time `json:"joined_at"`
	// JoinedSeq 是最近一次入群时的序号，此人在客户端能看到的消息从这里开始。
	JoinedSeq int64 `json:"joined_seq"`
	// LeftAt 是离开的时间，仍在会话里为 null。
	LeftAt *time.Time `json:"left_at"`
	// LeftReason 是离开方式：left、removed；仍在会话里时不出现。
	LeftReason string `json:"left_reason,omitempty"`
}

// AuditConvDetail 是 GET /api/v1/audit/convs/{conv_id} 的响应。
type AuditConvDetail struct {
	// Conv 是会话。
	Conv AuditConv `json:"conv"`
	// Members 是成员：在会话里的在前，然后是已离开的，各自按入群先后排列。
	Members []AuditConvMember `json:"members"`
}

// AuditConvMessagesQuery 是 GET /api/v1/audit/convs/{conv_id}/messages 的查询参数；三种定位方式选一种，都不填表示最新的消息。
type AuditConvMessagesQuery struct {
	// AroundSeq 是以这条消息为中心，前后各取 limit/2 条。
	AroundSeq int64 `json:"around_seq,omitempty" form:"around_seq"`
	// BeforeSeq 是取序号小于它的 limit 条（往前翻）。
	BeforeSeq int64 `json:"before_seq,omitempty" form:"before_seq"`
	// AfterSeq 是取序号大于它的 limit 条（往后翻）。
	AfterSeq int64 `json:"after_seq,omitempty" form:"after_seq"`
	// Limit 是条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AuditConvMessagesResponse 是会话上下文：一段连续的消息，按序号从小到大。
type AuditConvMessagesResponse struct {
	// Items 是消息，含 system 消息；已撤回的消息带原内容。
	Items []Message `json:"items"`
	// Parties 是这些消息里出现的发送方和 system 消息里提到的人，供显示姓名。
	Parties []AuditParty `json:"parties"`
	// HasBefore 为 true 表示前面还有消息（没到第一条或保留期截止处）。
	HasBefore bool `json:"has_before"`
	// HasAfter 为 true 表示后面还有消息。
	HasAfter bool `json:"has_after"`
	// PurgedUntilSeq 同 AuditConv.PurgedUntilSeq。
	PurgedUntilSeq int64 `json:"purged_until_seq"`
}

// ---------------------------------------------------------------------------
// 导出
// ---------------------------------------------------------------------------

// 导出内容（AuditExport.Kind）。
const (
	AuditExportMessages = "messages" // 聊天记录
	AuditExportFiles    = "files"    // 聊天文件
)

// 导出格式（AuditExport.Format）。
const (
	AuditFormatXLSX = "xlsx" // 聊天记录：Excel，一条消息一行
	AuditFormatHTML = "html" // 聊天记录：按会话分页的 HTML，连同图片打成 zip
	AuditFormatZip  = "zip"  // 聊天文件：原文件按会话分目录打成 zip，附清单
)

// 导出状态（AuditExport.Status）。
const (
	AuditExportQueued  = "queued"  // 排队中
	AuditExportRunning = "running" // 生成中
	AuditExportDone    = "done"    // 已完成，可下载
	AuditExportFailed  = "failed"  // 失败
	AuditExportExpired = "expired" // 已过期删除
)

// AuditExportCreateRequest 是 POST /api/v1/audit/exports 的请求。
type AuditExportCreateRequest struct {
	// Kind 是 messages 或 files。
	Kind string `json:"kind"`
	// Format 是格式：messages 用 xlsx 或 html；files 用 zip。
	Format string `json:"format"`
	// Messages 是导出聊天记录的条件，kind 为 messages 时必填。
	Messages *AuditMessageQuery `json:"messages,omitempty"`
	// Files 是导出聊天文件的条件，kind 为 files 时必填。
	Files *AuditFileQuery `json:"files,omitempty"`
}

// AuditExport 是一次导出。
type AuditExport struct {
	// ID 是导出 ID。
	ID int64 `json:"id"`
	// Kind 是 messages 或 files。
	Kind string `json:"kind"`
	// Format 是 xlsx、html、zip。
	Format string `json:"format"`
	// Status 是 queued、running、done、failed、expired。
	Status string `json:"status"`
	// Progress 是进度 0–100。
	Progress int `json:"progress"`
	// Conditions 是导出条件的中文说明，例如“关键词“评审”，2027-01-01 至 2027-01-10”。
	Conditions string `json:"conditions"`
	// Count 是导出的消息条数或文件个数，完成后出现。
	Count int64 `json:"count"`
	// FileName 是导出文件的文件名，完成后出现。
	FileName string `json:"file_name,omitempty"`
	// Size 是导出文件的字节数，完成后出现。
	Size int64 `json:"size,omitempty"`
	// SHA256 是导出文件的 SHA-256，十六进制小写，完成后出现。
	SHA256 string `json:"sha256,omitempty"`
	// CreatedAt 是创建时间。
	CreatedAt time.Time `json:"created_at"`
	// FinishedAt 是完成或失败的时间。
	FinishedAt *time.Time `json:"finished_at"`
	// ExpiresAt 是导出文件的删除时间（完成后 24 小时）。
	ExpiresAt *time.Time `json:"expires_at"`
	// Error 是失败原因。
	Error string `json:"error,omitempty"`
}

// AuditExportListRequest 是 GET /api/v1/audit/exports 的查询参数。
type AuditExportListRequest struct {
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 20，最大 100。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AuditExportListResponse 是本人的导出记录，按创建时间从新到旧。
type AuditExportListResponse struct {
	// Items 是本页记录。
	Items []AuditExport `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// AuditExportTooLargeDetails 是 export_too_large 的 details。
type AuditExportTooLargeDetails struct {
	// Count 是按条件会导出的消息条数或文件个数。
	Count int64 `json:"count"`
	// MaxCount 是单次导出的条数或个数上限。
	MaxCount int64 `json:"max_count"`
	// Bytes 是按条件会导出的文件总字节数，只对 files 出现。
	Bytes int64 `json:"bytes,omitempty"`
	// MaxBytes 是单次导出的文件总字节数上限，只对 files 出现。
	MaxBytes int64 `json:"max_bytes,omitempty"`
}

// ---------------------------------------------------------------------------
// 操作日志
// ---------------------------------------------------------------------------

// 操作人的身份（AuditLogEntry.ActorRole），对应 audit_log.actor_role。
const (
	AuditActorSysadmin  = "sysadmin"   // 系统管理员在后台操作
	AuditActorAuditor   = "auditor"    // 审计员在审计控制台操作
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
	// ActionPrefix 是动作名前缀，例如 admin. 或 audit.export.。
	ActionPrefix string `json:"action_prefix,omitempty" form:"action_prefix"`
	// Target 是操作对象，格式 <类型>:<ID>，例如 user:1024。
	Target string `json:"target,omitempty" form:"target"`
	// Q 是在摘要里查找的片段。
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
	// ID 是日志 ID，递增。
	ID int64 `json:"id"`
	// At 是发生时间。
	At time.Time `json:"at"`
	// ActorRole 是操作人身份。
	ActorRole string `json:"actor_role"`
	// ActorID 是操作人 ID；system、ops 为 0。
	ActorID int64 `json:"actor_id"`
	// ActorName 是操作人的姓名或应用名；system 为“系统”，ops 为“运维（imctl）”。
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
	// Detail 是详细信息，键随动作不同，见 audit.md「action 一览」。
	Detail map[string]any `json:"detail,omitempty" tstype:"Record<string, unknown>"`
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

// AuditChainVerify 是一次哈希链校验。
type AuditChainVerify struct {
	// ID 是校验记录 ID。
	ID int64 `json:"id"`
	// Trigger 是触发方式：schedule、manual、imctl。
	Trigger string `json:"trigger"`
	// Operator 是手动发起校验的审计员，其他情况为 null。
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

// AuditChainAnchor 是一次每日锚定：当时最新一条日志的 ID 和 hash，同时写进服务器系统日志和备份。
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
	// Running 是正在进行的校验，没有为 null。
	Running *AuditChainVerify `json:"running"`
	// History 是最近 30 次已结束的校验，从新到旧。
	History []AuditChainVerify `json:"history"`
}
