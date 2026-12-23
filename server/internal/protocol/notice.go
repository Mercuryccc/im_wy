package protocol

import "time"

// 公告接口（/api/v1/notices）的请求、响应和 event.push 结构，含义、权限和示例见 docs/api/http/notices.md。

// 发布范围类型（NoticeScope.Kind）。
const (
	NoticeScopeAll   = "all"   // 全员，只有系统管理员能选
	NoticeScopeDepts = "depts" // 按部门，含下级部门
	NoticeScopeUsers = "users" // 指定人员，可跨部门
)

// 我收到的公告的筛选条件（NoticeListQuery.Filter）。
const (
	NoticeFilterAll     = "all"     // 全部（默认）
	NoticeFilterUnread  = "unread"  // 未读
	NoticeFilterUnacked = "unacked" // 重要公告中还没点“已阅”的，客户端启动时据此弹窗
)

// 接收人名单的筛选条件（NoticeRecipientsQuery.Status）。
const (
	NoticeRecipientRead    = "read"    // 已读，按阅读时间先后
	NoticeRecipientUnread  = "unread"  // 未读，按部门、姓名
	NoticeRecipientUnacked = "unacked" // 重要公告中没点“已阅”的，按部门、姓名
)

// 公告的 event.push 类型（kind）。
const (
	EventNoticeNew      = "notice_new"      // 收到新公告，d 为 NoticeNewEvent
	EventNoticeRecalled = "notice_recalled" // 公告被撤回，d 为 NoticeRecalledEvent
	EventNoticeState    = "notice_state"    // 本人在其他终端读了或点了“已阅”，d 为 NoticeStateEvent
)

// 公告模块的错误码。
const (
	CodeNoticeRecalled        = "notice_recalled"          // 410 公告已撤回
	CodeNoticeScopeNotAllowed = "notice_scope_not_allowed" // 403 发布范围或发布部门超出本人可发布的范围
)

// NoticeScopeNotAllowedDetails 是 notice_scope_not_allowed 的 details：超出本人可发布范围的部门和人员，没有的不出现。
type NoticeScopeNotAllowedDetails struct {
	// DeptIDs 是超出范围的部门。
	DeptIDs []int64 `json:"dept_ids,omitempty"`
	// UserIDs 是超出范围的人员。
	UserIDs []int64 `json:"user_ids,omitempty"`
}

// NoticeRemindLimitedDetails 是提醒未读时 rate_limited 的 details。
type NoticeRemindLimitedDetails struct {
	// LastRemindedAt 是上次提醒的时间；1 小时内只能提醒一次。
	LastRemindedAt time.Time `json:"last_reminded_at"`
}

// NoticeDraftLimitDetails 是新建草稿时 conflict（草稿已满）的 details。
type NoticeDraftLimitDetails struct {
	// Limit 是每人最多保存的草稿数。
	Limit int `json:"limit"`
}

// NoticeScope 是发布范围，三选一。
type NoticeScope struct {
	// Kind 是范围类型：all、depts、users。
	Kind string `json:"kind"`
	// DeptIDs 是部门 ID，kind 为 depts 时必填，1–100 个；含下级部门。
	DeptIDs []int64 `json:"dept_ids,omitempty"`
	// UserIDs 是人员 ID，kind 为 users 时必填，1–500 个。
	UserIDs []int64 `json:"user_ids,omitempty"`
}

// NoticeScopeDetail 是发布人在详情里看到的发布范围，带部门和人员名称。
type NoticeScopeDetail struct {
	// Kind 是范围类型：all、depts、users。
	Kind string `json:"kind"`
	// Depts 是范围里的部门，kind 为 depts 时有。
	Depts []DeptRef `json:"depts,omitempty"`
	// Users 是范围里的人员，kind 为 users 时有。
	Users []UserRef `json:"users,omitempty"`
}

// NoticeComposeOptions 是 GET /api/v1/notices/compose-options 的响应。
type NoticeComposeOptions struct {
	// CanPublishAll 为 true 表示能选“全员”，部门和人员也不受限制；只有系统管理员是 true。
	CanPublishAll bool `json:"can_publish_all"`
	// ScopeDepts 是部门管理员被任命的部门（各自含下级部门，也可以只选其中的下级部门）；系统管理员为空数组。
	ScopeDepts []DeptRef `json:"scope_depts"`
	// PublishDepts 是部门管理员可署名的发布部门：管理范围内的全部部门（含下级）；系统管理员为空数组，表示任一部门都可以。
	PublishDepts []DeptRef `json:"publish_depts"`
	// DefaultPublishDept 是默认的发布部门；系统管理员没有主部门时为 null。
	DefaultPublishDept *DeptRef `json:"default_publish_dept"`
	// AllUserCount 是全员人数（不含已停用账号和系统内置管理员），用于显示“全单位 186 人”。
	AllUserCount int `json:"all_user_count"`
}

// NoticeScopeCountRequest 是 POST /api/v1/notices/scope-count 的请求。
type NoticeScopeCountRequest struct {
	// Scope 是要计算的发布范围。
	Scope NoticeScope `json:"scope"`
}

// NoticeScopeCountResponse 是 POST /api/v1/notices/scope-count 的响应。
type NoticeScopeCountResponse struct {
	// RecipientCount 是按发布规则展开后的接收人数。
	RecipientCount int `json:"recipient_count"`
}

// NoticeCreateRequest 是 POST /api/v1/notices 的请求。
type NoticeCreateRequest struct {
	// Title 是标题，1–60 字。
	Title string `json:"title"`
	// BodyHTML 是正文 HTML，服务端按白名单净化后保存。
	BodyHTML string `json:"body_html"`
	// Important 为 true 表示重要公告：接收人打开客户端时弹窗，点“已阅”后才关闭。
	Important bool `json:"important,omitempty"`
	// Scope 是发布范围。
	Scope NoticeScope `json:"scope"`
	// PublishDeptID 是发布部门（署名），0 或不填取默认发布部门。
	PublishDeptID int64 `json:"publish_dept_id,omitempty"`
	// AttachmentFileIDs 是附件的文件 ID，最多 10 个：本人用 purpose=notice 上传的文件（含草稿里的），或本人能访问的文件库文件。
	AttachmentFileIDs []int64 `json:"attachment_file_ids,omitempty"`
	// DraftID 是从草稿发布时的草稿 ID，发布成功后草稿删除；草稿不存在时返回 not_found，不发布。
	DraftID int64 `json:"draft_id,omitempty"`
	// RequestID 是客户端生成的 UUID，同一发布人用同一个值重复提交，始终只发布一次。
	RequestID string `json:"request_id,omitempty"`
}

// NoticeDraftSaveRequest 是新建草稿（POST /api/v1/notices/drafts）和保存草稿（PUT /api/v1/notices/drafts/{draft_id}）的请求。
// 字段都可选；PUT 整体替换，没给的字段清空。
type NoticeDraftSaveRequest struct {
	// Title 是标题，0–60 字。
	Title string `json:"title,omitempty"`
	// BodyHTML 是正文 HTML，保存前按白名单净化。
	BodyHTML string `json:"body_html,omitempty"`
	// Important 为 true 表示重要公告。
	Important bool `json:"important,omitempty"`
	// Scope 是发布范围；填了就按发布的规则检查。
	Scope *NoticeScope `json:"scope,omitempty"`
	// PublishDeptID 是发布部门，0 或不填表示还没选。
	PublishDeptID int64 `json:"publish_dept_id,omitempty"`
	// AttachmentFileIDs 是附件的文件 ID，最多 10 个，来源同发布；文件库的文件在保存时为公告新建记录。
	AttachmentFileIDs []int64 `json:"attachment_file_ids,omitempty"`
}

// NoticeDraft 是一份公告草稿：新建、保存、GET /api/v1/notices/drafts/{draft_id} 的响应。只有起草人能看到。
type NoticeDraft struct {
	// ID 是草稿 ID。
	ID int64 `json:"id"`
	// Title 是标题，可为空字符串。
	Title string `json:"title"`
	// BodyHTML 是净化后的正文，可为空字符串。
	BodyHTML string `json:"body_html"`
	// Important 为 true 表示重要公告。
	Important bool `json:"important"`
	// Scope 是发布范围，带部门和人员名称；还没选时为 null。
	Scope *NoticeScopeDetail `json:"scope"`
	// PublishDept 是选定的发布部门；没选时为 null，发布时取默认发布部门。
	PublishDept *DeptRef `json:"publish_dept"`
	// Attachments 是附件，没有时为空数组；文件 ID 发布时直接使用。
	Attachments []NoticeAttachment `json:"attachments"`
	// CreatedAt 是创建时间。
	CreatedAt time.Time `json:"created_at"`
	// UpdatedAt 是最后保存时间。
	UpdatedAt time.Time `json:"updated_at"`
}

// NoticeDraftSummary 是草稿列表里的一项。
type NoticeDraftSummary struct {
	// ID 是草稿 ID。
	ID int64 `json:"id"`
	// Title 是标题，可为空字符串。
	Title string `json:"title"`
	// Summary 是正文的纯文本摘要，前 100 字。
	Summary string `json:"summary"`
	// Important 为 true 表示重要公告。
	Important bool `json:"important"`
	// ScopeKind 是范围类型：all、depts、users；还没选范围时缺省。
	ScopeKind string `json:"scope_kind,omitempty"`
	// AttachmentCount 是附件数。
	AttachmentCount int `json:"attachment_count"`
	// UpdatedAt 是最后保存时间。
	UpdatedAt time.Time `json:"updated_at"`
}

// NoticeDraftListResponse 是 GET /api/v1/notices/drafts 的响应，不分页（每人最多 20 份）。
type NoticeDraftListResponse struct {
	// Items 是我的草稿，按最后保存时间倒序。
	Items []NoticeDraftSummary `json:"items"`
}

// NoticeAttachment 是公告的一个附件。
type NoticeAttachment struct {
	// File 是附件文件，预览和下载见 docs/api/http/files.md。
	File FileRef `json:"file"`
	// Source 是从文件库选择时的位置，如“综合办公室空间 / 值班安排”；本机上传的没有。
	Source string `json:"source,omitempty"`
}

// NoticeSummary 是公告列表里的一项，也用于 notice_new 推送。
type NoticeSummary struct {
	// ID 是公告 ID。
	ID int64 `json:"id"`
	// Title 是标题。
	Title string `json:"title"`
	// Summary 是纯文本摘要，正文去掉标签后的前 100 字。
	Summary string `json:"summary"`
	// Important 为 true 表示重要公告。
	Important bool `json:"important"`
	// ScopeKind 是范围类型：all、depts、users，客户端据此显示“全员”“部门”等标签。
	ScopeKind string `json:"scope_kind"`
	// PublishDept 是发布部门。
	PublishDept DeptRef `json:"publish_dept"`
	// Publisher 是发布人。
	Publisher UserRef `json:"publisher"`
	// PublishedAt 是发布时间。
	PublishedAt time.Time `json:"published_at"`
	// AttachmentCount 是附件数。
	AttachmentCount int `json:"attachment_count"`
	// ReadAt 是我读的时间，未读为 null。
	ReadAt *time.Time `json:"read_at"`
	// AckedAt 是我点“已阅”的时间，没点或不是重要公告为 null。
	AckedAt *time.Time `json:"acked_at"`
}

// NoticeListQuery 是 GET /api/v1/notices 的查询参数。
type NoticeListQuery struct {
	// Filter 是筛选条件：all（默认）、unread、unacked。
	Filter string `json:"filter,omitempty" form:"filter"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// NoticeListResponse 是 GET /api/v1/notices 的响应。
type NoticeListResponse struct {
	// Items 是我收到的公告，按发布时间倒序，不含已撤回的。
	Items []NoticeSummary `json:"items"`
	// NextCursor 是下一页游标，没有更多时为空。
	NextCursor string `json:"next_cursor,omitempty"`
	// UnreadCount 是我未读的公告数，不受 filter 影响。
	UnreadCount int `json:"unread_count"`
	// UnackedCount 是我还没点“已阅”的重要公告数。
	UnackedCount int `json:"unacked_count"`
}

// NoticePublishedQuery 是 GET /api/v1/notices/published 的查询参数。
type NoticePublishedQuery struct {
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// NoticePublishedItem 是“我发布的公告”里的一项。
type NoticePublishedItem struct {
	// ID 是公告 ID。
	ID int64 `json:"id"`
	// Title 是标题。
	Title string `json:"title"`
	// Important 为 true 表示重要公告。
	Important bool `json:"important"`
	// ScopeKind 是范围类型：all、depts、users。
	ScopeKind string `json:"scope_kind"`
	// PublishDept 是发布部门。
	PublishDept DeptRef `json:"publish_dept"`
	// PublishedAt 是发布时间。
	PublishedAt time.Time `json:"published_at"`
	// RecalledAt 是撤回时间，未撤回为 null。
	RecalledAt *time.Time `json:"recalled_at"`
	// RecipientCount 是接收人数。
	RecipientCount int `json:"recipient_count"`
	// ReadCount 是已读人数，撤回后停在撤回时刻。
	ReadCount int `json:"read_count"`
	// AckedCount 是已点“已阅”的人数，只对重要公告有意义。
	AckedCount int `json:"acked_count"`
}

// NoticePublishedResponse 是 GET /api/v1/notices/published 的响应。
type NoticePublishedResponse struct {
	// Items 是本人发布的公告，按发布时间倒序，含已撤回的。
	Items []NoticePublishedItem `json:"items"`
	// NextCursor 是下一页游标，没有更多时为空。
	NextCursor string `json:"next_cursor,omitempty"`
}

// NoticeDetail 是公告详情：GET /api/v1/notices/{notice_id}、发布和撤回的响应。
type NoticeDetail struct {
	// ID 是公告 ID。
	ID int64 `json:"id"`
	// Title 是标题。
	Title string `json:"title"`
	// Summary 是纯文本摘要，前 100 字。
	Summary string `json:"summary"`
	// BodyHTML 是净化后的正文，客户端显示前再用同一白名单净化一次。
	BodyHTML string `json:"body_html"`
	// Important 为 true 表示重要公告。
	Important bool `json:"important"`
	// ScopeKind 是范围类型：all、depts、users。
	ScopeKind string `json:"scope_kind"`
	// RecipientCount 是接收人数。
	RecipientCount int `json:"recipient_count"`
	// PublishDept 是发布部门。
	PublishDept DeptRef `json:"publish_dept"`
	// Publisher 是发布人。
	Publisher UserRef `json:"publisher"`
	// PublishedAt 是发布时间。
	PublishedAt time.Time `json:"published_at"`
	// RecalledAt 是撤回时间；接收人看到的总是 null（撤回后接收人取详情返回 notice_recalled）。
	RecalledAt *time.Time `json:"recalled_at"`
	// Attachments 是附件，没有时为空数组。
	Attachments []NoticeAttachment `json:"attachments"`
	// IsRecipient 为 true 表示我是接收人。
	IsRecipient bool `json:"is_recipient"`
	// ReadAt 是我读的时间；未读或不是接收人时为 null。
	ReadAt *time.Time `json:"read_at"`
	// AckedAt 是我点“已阅”的时间；没点或不是接收人时为 null。
	AckedAt *time.Time `json:"acked_at"`
	// PublishedByMe 为 true 表示是我发布的，客户端据此显示阅读统计、提醒未读和撤回。
	PublishedByMe bool `json:"published_by_me"`
	// Scope 是完整的发布范围，只有发布人能看到。
	Scope *NoticeScopeDetail `json:"scope,omitempty"`
}

// NoticeReadResponse 是标记已读（read）和“已阅”（ack）的响应。
type NoticeReadResponse struct {
	// ReadAt 是阅读时间，重复调用保留第一次的时间。
	ReadAt time.Time `json:"read_at"`
	// AckedAt 是点“已阅”的时间，没点为 null。
	AckedAt *time.Time `json:"acked_at"`
}

// NoticeDeptUnread 是阅读统计里一个部门的未读汇总。
type NoticeDeptUnread struct {
	// Dept 是主部门；没有主部门的人归到 {id: 0, name: "未分配部门"}。
	Dept DeptRef `json:"dept"`
	// Count 是该部门未读的人数。
	Count int `json:"count"`
	// Users 是该部门未读的前 6 人。
	Users []UserRef `json:"users"`
}

// NoticeStats 是 GET /api/v1/notices/{notice_id}/stats 的响应。
type NoticeStats struct {
	// NoticeID 是公告 ID。
	NoticeID int64 `json:"notice_id"`
	// RecipientCount 是接收人数。
	RecipientCount int `json:"recipient_count"`
	// ReadCount 是已读人数。
	ReadCount int `json:"read_count"`
	// UnreadCount 是未读人数。
	UnreadCount int `json:"unread_count"`
	// AckedCount 是已点“已阅”的人数，只对重要公告有意义。
	AckedCount int `json:"acked_count"`
	// UnreadByDept 是未读的人按主部门汇总，人数多的在前。
	UnreadByDept []NoticeDeptUnread `json:"unread_by_dept"`
	// LastRemindedAt 是最近一次提醒的时间，没提醒过为 null。
	LastRemindedAt *time.Time `json:"last_reminded_at"`
	// RecalledAt 是撤回时间，未撤回为 null；撤回后统计停在撤回时刻。
	RecalledAt *time.Time `json:"recalled_at"`
	// UpdatedAt 是统计时间。
	UpdatedAt time.Time `json:"updated_at"`
}

// NoticeRecipientsQuery 是 GET /api/v1/notices/{notice_id}/recipients 的查询参数。
type NoticeRecipientsQuery struct {
	// Status 是名单类型：read、unread、unacked。
	Status string `json:"status" form:"status"`
	// DeptID 只看主部门是它的人；0 表示没有主部门的人（阅读统计里的“未分配部门”），不填表示全部。
	DeptID *int64 `json:"dept_id,omitempty" form:"dept_id"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// NoticeRecipient 是接收人名单里的一人。
type NoticeRecipient struct {
	// User 是接收人。
	User UserRef `json:"user"`
	// Dept 是接收人的主部门，没有时为 null。
	Dept *DeptRef `json:"dept"`
	// ReadAt 是阅读时间，未读为 null。
	ReadAt *time.Time `json:"read_at"`
	// AckedAt 是点“已阅”的时间，没点为 null。
	AckedAt *time.Time `json:"acked_at"`
}

// NoticeRecipientsResponse 是 GET /api/v1/notices/{notice_id}/recipients 的响应。
type NoticeRecipientsResponse struct {
	// Items 是名单。
	Items []NoticeRecipient `json:"items"`
	// NextCursor 是下一页游标，没有更多时为空。
	NextCursor string `json:"next_cursor,omitempty"`
}

// NoticeRemindResponse 是 POST /api/v1/notices/{notice_id}/remind 的响应。
type NoticeRemindResponse struct {
	// RemindedCount 是本次提醒的人数（此刻未读的人）。
	RemindedCount int `json:"reminded_count"`
	// RemindedAt 是提醒时间。
	RemindedAt time.Time `json:"reminded_at"`
}

// NoticeNewEvent 是 event.push 的 notice_new：新公告送达接收人的在线终端。
type NoticeNewEvent struct {
	// Kind 固定为 "notice_new"。
	Kind string `json:"kind"`
	// Notice 是公告摘要；Important 为 true 时客户端弹窗。
	Notice NoticeSummary `json:"notice"`
}

// NoticeRecalledEvent 是 event.push 的 notice_recalled：公告被撤回。
type NoticeRecalledEvent struct {
	// Kind 固定为 "notice_recalled"。
	Kind string `json:"kind"`
	// NoticeID 是被撤回的公告；客户端从列表里去掉，关闭正在显示的详情和弹窗。
	NoticeID int64 `json:"notice_id"`
}

// NoticeStateEvent 是 event.push 的 notice_state：本人在其他终端读了公告或点了“已阅”。
type NoticeStateEvent struct {
	// Kind 固定为 "notice_state"。
	Kind string `json:"kind"`
	// NoticeID 是公告 ID。
	NoticeID int64 `json:"notice_id"`
	// ReadAt 是阅读时间。
	ReadAt *time.Time `json:"read_at"`
	// AckedAt 是点“已阅”的时间；不为 null 时客户端关闭这条公告的弹窗。
	AckedAt *time.Time `json:"acked_at"`
}
