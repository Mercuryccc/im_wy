package protocol

// 通讯录（部门、人员、全量与增量同步）、本人资料和在线状态，含义、可见性规则和示例见 docs/api/http/org.md。
// 所有结果都已按通讯录可见性规则过滤（与当前用户隔离的部门连名称也不返回）；后台维护人员和部门见 docs/api/http/admin.md。
// 在线状态的三个接口由「即时通讯 · 网关、会话与消息写入」提供，结构也放在本文件。

// 通讯录同步方式（OrgSyncResponse.Mode）。
const (
	OrgSyncModeFull  = "full"  // 全量：客户端用结果整体替换本地缓存
	OrgSyncModeDelta = "delta" // 增量：按 id 覆盖变化的对象，删除 removed_* 里的对象
)

// 可单独设可见范围的资料字段（OrgContact.Restricted）。
const (
	OrgFieldPhone     = "phone"     // 手机号
	OrgFieldExtension = "extension" // 分机
	OrgFieldOffice    = "office"    // 办公室
)

// 在线状态（OrgPresence.Status、OrgSetPresenceRequest.Status）。
const (
	OrgPresenceOnline  = "online"  // 在线；设置本人状态时表示清除手动状态、恢复自动
	OrgPresenceAway    = "away"    // 离开：本人设置，或全部在线终端都上报了空闲
	OrgPresenceBusy    = "busy"    // 忙碌，可带说明，例如“会议中”
	OrgPresenceOffline = "offline" // 离线：没有任何终端连着；只出现在查询结果里，不能设置
)

// event.push 的 kind：组织数据或可见性规则有变化，客户端应调用通讯录同步接口。
const EventOrgChanged = "org_changed"

// OrgChangedEvent 是 event.push 里 kind 为 org_changed 的 d。
type OrgChangedEvent struct {
	// Kind 固定为 org_changed。
	Kind string `json:"kind"`
}

// OrgDept 是通讯录里的一个部门。
type OrgDept struct {
	// ID 是部门 ID。
	ID int64 `json:"id"`
	// ParentID 是上级部门 ID，顶级部门（“本单位”）为 null。
	ParentID *int64 `json:"parent_id"`
	// Name 是部门名称。
	Name string `json:"name"`
	// Sort 是同级部门的排序，小的在前。
	Sort int `json:"sort"`
	// LeaderIDs 是部门领导的用户 ID，按显示顺序，第一个是部门负责人；没有维护时缺省。
	LeaderIDs []int64 `json:"leader_ids,omitempty"`
	// GroupConvID 是本部门的部门群的会话 ID，通讯录“进入部门群”据此打开会话；
	// 部门群的成员是本部门及其全部下级部门里账号正常的人，只在当前用户是部门群成员时返回。
	GroupConvID int64 `json:"group_conv_id,omitempty"`
	// MemberCount 是本部门及下级部门里对当前用户可见的人数（去重）；只在部门列表接口返回，缺省为 0。
	MemberCount int `json:"member_count,omitempty"`
}

// OrgMembership 是人员在一个部门里的职务和排序（user_departments）。
type OrgMembership struct {
	// DeptID 是部门 ID。
	DeptID int64 `json:"dept_id"`
	// Title 是在该部门的职务，可空。
	Title string `json:"title,omitempty"`
	// Primary 为 true 表示主部门，决定通讯录里的默认位置；每人有且只有一个。
	Primary bool `json:"primary,omitempty"`
	// Sort 是在该部门成员里的排序，小的在前。
	Sort int `json:"sort"`
}

// OrgContact 是通讯录里的一个人，已按可见性规则过滤。
type OrgContact struct {
	// ID 是用户 ID。
	ID int64 `json:"id"`
	// Username 是工号，即登录账号。
	Username string `json:"username"`
	// DisplayName 是姓名。
	DisplayName string `json:"display_name"`
	// Pinyin 是姓名全拼，小写、无空格、无声调，例如 wangqiang；由服务端用 go-pinyin 生成。
	Pinyin string `json:"pinyin,omitempty"`
	// PinyinInitials 是拼音首字母，例如 wq。
	PinyinInitials string `json:"pinyin_initials,omitempty"`
	// Depts 是所属部门、职务和排序。
	Depts []OrgMembership `json:"depts,omitempty"`
	// Phone 是手机号；不在可见范围内或未填写时不返回。
	Phone string `json:"phone,omitempty"`
	// Extension 是分机；不在可见范围内或未填写时不返回。
	Extension string `json:"extension,omitempty"`
	// Office 是办公室；不在可见范围内或未填写时不返回。
	Office string `json:"office,omitempty"`
	// Signature 是个性签名，本人可改。
	Signature string `json:"signature,omitempty"`
	// AvatarVer 是头像版本，缺省或 0 表示没有上传头像，客户端显示姓氏首字。
	AvatarVer int64 `json:"avatar_ver,omitempty"`
	// Restricted 是按可见性规则不公开的字段：phone、extension、office；客户端在这些字段处显示“按单位规定不公开”。
	Restricted []string `json:"restricted,omitempty"`
	// Disabled 为 true 表示账号已停用（离职），只返回 id、工号、姓名、拼音和部门，用于显示历史消息的发送者。
	Disabled bool `json:"disabled,omitempty"`
	// Limited 为 true 表示对方不在当前用户的通讯录可见范围内、但同在某个会话里，只返回 id 和姓名。
	Limited bool `json:"limited,omitempty"`
}

// OrgSyncQuery 是 GET /api/v1/org/contacts/sync 的查询参数。
type OrgSyncQuery struct {
	// Since 是上次同步返回的 version；不传表示要全量。
	Since string `json:"since,omitempty" form:"since"`
}

// OrgSyncResponse 是通讯录同步的结果。
type OrgSyncResponse struct {
	// Mode 是 full 或 delta。
	Mode string `json:"mode"`
	// Version 是本次结果对应的版本，不透明字符串，下次作为 since 传回。
	Version string `json:"version"`
	// Depts 是部门：全量时为全部可见部门，增量时为有变化的部门。
	Depts []OrgDept `json:"depts"`
	// Users 是人员：全量时为全部可见人员（含本人），增量时为有变化的人员。
	Users []OrgContact `json:"users"`
	// RemovedDeptIDs 是要从本地删除的部门（已删除或不再可见），只在增量时有内容。
	RemovedDeptIDs []int64 `json:"removed_dept_ids"`
	// RemovedUserIDs 是要从本地删除的人员（不再可见），只在增量时有内容。
	RemovedUserIDs []int64 `json:"removed_user_ids"`
}

// OrgDeptListResponse 是 GET /api/v1/org/depts 的响应。
type OrgDeptListResponse struct {
	// Items 是全部可见部门（平铺，带 member_count），客户端按 parent_id 组成树。
	Items []OrgDept `json:"items"`
}

// OrgDeptMembersQuery 是 GET /api/v1/org/depts/{dept_id}/members 的查询参数。
type OrgDeptMembersQuery struct {
	// DirectOnly 为 true 时只列直属成员；默认连同下级部门的成员一起列出（去重）。
	DirectOnly bool `json:"direct_only,omitempty" form:"direct_only"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// OrgContactPage 是一页人员。
type OrgContactPage struct {
	// Items 是人员。
	Items []OrgContact `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// OrgUpdateMeRequest 是 PATCH /api/v1/org/me 的请求体，只改出现的字段。
type OrgUpdateMeRequest struct {
	// Signature 是个性签名，最多 30 字；传空字符串表示清空。
	Signature *string `json:"signature,omitempty"`
	// Extension 是分机，最多 16 个字符，只能是数字和连字符；传空字符串表示清空。
	Extension *string `json:"extension,omitempty"`
}

// OrgAvatarResponse 是上传或删除头像后的响应。
type OrgAvatarResponse struct {
	// AvatarVer 是新的头像版本；删除后为 0。
	AvatarVer int64 `json:"avatar_ver"`
}

// OrgAvatarQuery 是 GET /api/v1/org/users/{user_id}/avatar 的查询参数。
type OrgAvatarQuery struct {
	// V 是头像版本，取自 OrgContact.AvatarVer，只用于让缓存在换头像后失效。
	V int64 `json:"v,omitempty" form:"v"`
}

// OrgPresenceQuery 是 GET /api/v1/org/presence 的查询参数。
type OrgPresenceQuery struct {
	// UserIDs 是要查询的用户 ID，逗号分隔，最多 500 个。
	UserIDs []int64 `json:"user_ids" form:"user_ids" collection_format:"csv"`
}

// OrgPresence 是一个用户的在线状态。
type OrgPresence struct {
	// UserID 是用户 ID。
	UserID int64 `json:"user_id"`
	// Status 是状态：online、away、busy、offline。
	Status string `json:"status"`
	// Note 是本人设置状态时填的说明，例如“会议中”；只在 away、busy 时可能出现。
	Note string `json:"note,omitempty"`
	// Manual 为 true 表示状态是本人手动设置的；只在查询本人时返回（false 也返回），查询别人时缺省。
	Manual *bool `json:"manual,omitempty"`
}

// OrgPresenceListResponse 是 GET /api/v1/org/presence 的响应。
type OrgPresenceListResponse struct {
	// Items 是查得到的用户的状态；看不到的用户不在结果里。
	Items []OrgPresence `json:"items"`
}

// OrgSetPresenceRequest 是 PUT /api/v1/org/presence/me 的请求体。
type OrgSetPresenceRequest struct {
	// Status 是 online（清除手动状态，恢复自动）、away 或 busy。
	Status string `json:"status"`
	// Note 是状态说明，最多 20 字，只在 away、busy 时有效，例如“会议中”。
	Note string `json:"note,omitempty"`
}

// OrgIdleRequest 是 PUT /api/v1/org/presence/idle 的请求体：本终端是否空闲。
type OrgIdleRequest struct {
	// Idle 为 true 表示本终端已空闲（例如 10 分钟没有键盘鼠标操作），false 表示恢复使用；必填，用指针区分没传和 false。
	Idle *bool `json:"idle" tstype:",required"`
}
