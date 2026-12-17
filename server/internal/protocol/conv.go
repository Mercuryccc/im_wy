package protocol

// 本文件对应 docs/api/ws.md（auth、kicked、会话与消息相关的帧）和 docs/api/http/convs.md（/api/v1/convs）。

import (
	"encoding/json"
	"time"
)

// ---------------------------------------------------------------------------
// 连接：auth、关闭码、强制下线（docs/api/ws.md「连接过程」「auth」「kicked」）
// ---------------------------------------------------------------------------

// WebSocket 关闭码，客户端按它决定是否重连，见 docs/api/ws.md「关闭码」。
const (
	WSCloseGoingAway       = 1001 // 服务端重启或停机：按重连间隔重连
	WSCloseMessageTooBig   = 1009 // 客户端发出的帧超过 1 MB：记录日志后重连，不要再发同一帧
	WSCloseInternalError   = 1011 // 服务端内部错误：按重连间隔重连
	WSCloseBadFrame        = 4000 // 帧不是合法 JSON 或缺少 t：记录日志后重连
	WSCloseUnauthenticated = 4001 // 未认证或认证失败（unauthorized、password_change_required）：按 auth 响应的错误码处理
	WSCloseKicked          = 4003 // 被强制下线或远程擦除（已先推送 kicked、device_wipe，或 auth 回了 device_wiped）：不重连，回登录页
	WSCloseIdleTimeout     = 4008 // 60 秒没收到任何帧：按重连间隔重连
	WSCloseReplaced        = 4009 // 同一设备建立了新连接，本连接被替换：不重连
	WSCloseUpgradeRequired = 4010 // 客户端版本低于最低版本（已先回 client_upgrade_required）：不重连，先升级
)

// WSAuthRequest 是 auth 帧的 d，连接后的第一帧。
type WSAuthRequest struct {
	// Token 是访问令牌，见 docs/api/http/auth.md。
	Token string `json:"token"`
	// DeviceID 是登录时服务端返回的设备 ID，须与令牌绑定的设备一致。
	DeviceID string `json:"device_id"`
	// ClientVersion 是客户端版本号，例如 "1.0.0"；低于服务端设置的最低版本时认证失败。
	ClientVersion string `json:"client_version"`
	// LanAddrs 是本机局域网 IPv4 地址，降级直连用；参与降级模式的终端必填，浏览器端不传。
	LanAddrs []string `json:"lan_addrs,omitempty"`
	// P2PPort 是本机直连端口，默认 47100；参与降级模式的终端必填，浏览器端不传。
	P2PPort int `json:"p2p_port,omitempty"`
}

// WSAuthResponse 是 auth 成功时响应的 d。
type WSAuthResponse struct {
	// UserID 是当前用户 ID。
	UserID int64 `json:"user_id"`
	// ServerTime 是服务端当前时间，客户端据此估计时钟偏差。
	ServerTime time.Time `json:"server_time"`
	// PingInterval 是心跳间隔，秒，当前为 25。
	PingInterval int `json:"ping_interval"`
	// IdleTimeout 是服务端断开空闲连接的时间，秒，当前为 60。
	IdleTimeout int `json:"idle_timeout"`
}

// event.push 的 kind（本模块负责的部分），全部 kind 见 docs/api/ws.md「event.push 类型总表」。
const (
	EventKicked       = "kicked"        // 强制下线，随后以关闭码 4003 断开
	EventConvSettings = "conv_settings" // 本人在某个终端改了会话的置顶、免打扰
)

// 强制下线的原因（WSKickedEvent.Reason）。
const (
	WSKickSamePlatformLogin = "same_platform_login" // 同类型的新终端登录，超过终端数上限，本终端被挤下线
	WSKickAdmin             = "admin"               // 管理员强制下线
	WSKickPasswordChanged   = "password_changed"    // 账号在其他终端修改了密码
	WSKickAccountDisabled   = "account_disabled"    // 账号被停用
	WSKickDeviceRemoved     = "device_removed"      // 管理员移除了这个终端
	WSKickSelfLogout        = "self_logout"         // 本人在其他终端让本机下线
)

// WSKickedEvent 是 event.push 里 kind 为 kicked 的 d。
type WSKickedEvent struct {
	// Kind 固定为 "kicked"。
	Kind string `json:"kind"`
	// Reason 是下线原因，取值见 WSKick 开头的常量。
	Reason string `json:"reason"`
	// Msg 是展示给用户的中文提示。
	Msg string `json:"msg"`
}

// ---------------------------------------------------------------------------
// 会话对象（docs/api/http/convs.md「会话对象」）
// ---------------------------------------------------------------------------

// 会话类型（Conv.Type）。
const (
	ConvTypeDirect = "direct" // 单聊：两个用户之间，唯一
	ConvTypeGroup  = "group"  // 群聊
	ConvTypeApp    = "app"    // 应用会话：某用户与某个应用之间，含内置的 AI 助手
)

// 本人在会话里的角色（Conv.Role、ConvMember.Role）。单聊和应用会话里都是 member。
const (
	ConvRoleOwner  = "owner"  // 群主
	ConvRoleAdmin  = "admin"  // 群管理员
	ConvRoleMember = "member" // 普通成员
)

// 本人在会话里的状态（Conv.Status）。
const (
	ConvStatusActive    = "active"    // 在会话中
	ConvStatusLeft      = "left"      // 自己退出了群聊
	ConvStatusRemoved   = "removed"   // 被移出了群聊
	ConvStatusDissolved = "dissolved" // 群已解散
)

// 不能发消息的原因（Conv.ReadonlyReason）；能发时为空。
const (
	ConvReadonlyAppNotice    = "app_notice"    // 应用通知会话，不能回复（AI 助手的会话除外）
	ConvReadonlyPeerDisabled = "peer_disabled" // 单聊对方账号已停用
	ConvReadonlyLeft         = "left"          // 已退出群聊
	ConvReadonlyRemoved      = "removed"       // 已被移出群聊
	ConvReadonlyDissolved    = "dissolved"     // 群已解散
)

// 群聊的数量限制。
const (
	ConvGroupMaxMembers = 500  // 单个群最多 500 人，含群主
	ConvNameMaxLen      = 30   // 群名最多 30 字
	ConvNoticeMaxLen    = 1000 // 群公告最多 1000 字
)

// 本模块的错误码，HTTP 状态和含义见 docs/api/http/convs.md 和 docs/api/ws.md。
const (
	CodeConvGroupFull         = "group_full"          // 409 群成员超过上限
	CodeConvOwnerMustTransfer = "owner_must_transfer" // 409 群主要先转让群主才能退群
	CodeConvPeerDisabled      = "peer_disabled"       // 403 单聊对方账号已停用
)

// Conv 是会话对象：sync.convs、会话详情、建群和单聊接口都返回它。
// 前半部分是会话本身的资料，后半部分是当前用户在这个会话里的状态。
type Conv struct {
	// ID 是会话 ID。
	ID int64 `json:"id"`
	// Type 是会话类型：direct、group、app。
	Type string `json:"type"`
	// Name 是群名；单聊、应用会话不出现，客户端显示对方姓名或应用名称。
	Name string `json:"name,omitempty"`
	// PeerUser 是单聊的对方；其他类型不出现。姓名不受通讯录可见性限制。
	PeerUser *UserRef `json:"peer_user,omitempty"`
	// PeerAppID 是应用会话的应用 ID（与 Message.SenderID 的应用 ID 相同）；其他类型不出现。
	PeerAppID int64 `json:"peer_app_id,omitempty"`
	// OwnerID 是群主的用户 ID；非群聊不出现。
	OwnerID int64 `json:"owner_id,omitempty"`
	// MemberCount 是当前成员数：群聊为在群里的人数，单聊为 2，应用会话为 1。
	MemberCount int `json:"member_count"`
	// Notice 是群公告；没有公告或不是群聊时不出现。
	Notice *ConvNotice `json:"notice,omitempty"`
	// CreatedAt 是会话创建时间。
	CreatedAt time.Time `json:"created_at"`

	// MaxSeq 是本人能看到的最大序号：在会话中时为会话的最大序号，已退出时为 LeftSeq。
	MaxSeq int64 `json:"max_seq"`
	// LastMsg 是本人能看到的最后一条消息（seq 等于 MaxSeq），用于会话列表的摘要；没有时不出现。
	LastMsg *Message `json:"last_msg,omitempty"`
	// Role 是本人的角色：owner、admin、member。
	Role string `json:"role"`
	// Status 是本人的状态：active、left、removed、dissolved。
	Status string `json:"status"`
	// JoinedSeq 是本人加入时的序号，只能看到 seq 大于它的消息；建群时的初始成员为 0。
	JoinedSeq int64 `json:"joined_seq"`
	// LeftSeq 是退出、被移出或群解散时那条 system 消息的序号，只能看到不大于它的消息；在会话中时不出现。
	LeftSeq int64 `json:"left_seq,omitempty"`
	// ReadSeq 是本人已读到的序号。
	ReadSeq int64 `json:"read_seq"`
	// Unread 是未读数：ReadSeq 之后、MaxSeq 以内，不是本人发的、不是 system、没有撤回的消息条数。
	Unread int64 `json:"unread"`
	// MentionSeq 是最近一条 @本人或 @所有人的消息序号；大于 ReadSeq 时会话列表显示“[有人@我]”；没有时不出现。
	MentionSeq int64 `json:"mention_seq,omitempty"`
	// Pinned 表示本人置顶了这个会话。
	Pinned bool `json:"pinned"`
	// Muted 表示本人对这个会话开启了免打扰。
	Muted bool `json:"muted"`
	// ReadonlyReason 是本人不能在这个会话发消息的原因，取值见 ConvReadonly 开头的常量；能发时不出现。
	ReadonlyReason string `json:"readonly_reason,omitempty"`
}

// ConvNotice 是群公告。
type ConvNotice struct {
	// Text 是公告正文，按纯文本显示，最多 1000 字。
	Text string `json:"text"`
	// UpdatedBy 是最后修改公告的人。
	UpdatedBy UserRef `json:"updated_by"`
	// UpdatedAt 是最后修改时间。
	UpdatedAt time.Time `json:"updated_at"`
}

// ConvBrief 是只需要群名和人数时的会话摘要，例如资料卡里的“共同群组”。
type ConvBrief struct {
	// ID 是会话 ID。
	ID int64 `json:"id"`
	// Name 是群名。
	Name string `json:"name"`
	// MemberCount 是当前成员数。
	MemberCount int `json:"member_count"`
}

// ---------------------------------------------------------------------------
// WebSocket：消息与同步（docs/api/ws.md）
// ---------------------------------------------------------------------------

// MsgSendRequest 是 msg.send 的 d。用户只能发 text、image、file。
type MsgSendRequest struct {
	// ID 是客户端生成的消息 ID（UUIDv7，小写带连字符）；重发时用同一个 ID。
	ID string `json:"id"`
	// ConvID 是会话 ID。
	ConvID int64 `json:"conv_id"`
	// Kind 是消息类型：text、image、file。
	Kind string `json:"kind"`
	// Content 是消息内容，结构见 TextContent、ImageContent、FileContent。
	Content json.RawMessage `json:"content" tstype:"unknown"`
	// HLC 是客户端的混合逻辑时钟，十进制字符串，可不填；在线发送时服务端用自己的 HLC 覆盖。
	HLC string `json:"hlc,omitempty"`
}

// MsgSendResponse 是 msg.send 成功时响应的 d。同一消息 ID 重复发送时返回第一次的结果。
type MsgSendResponse struct {
	// Seq 是服务端分配的会话内序号。
	Seq int64 `json:"seq"`
	// HLC 是服务端写库时的 HLC，十进制字符串；客户端用它更新本条消息并推进本地时钟。
	HLC string `json:"hlc"`
	// CreatedAt 是服务端写库时间。
	CreatedAt time.Time `json:"created_at"`
	// Content 是服务端补全后的内容（文件引用、引用回复）；转发文件时文件 ID 会变，客户端以这里为准。
	Content json.RawMessage `json:"content" tstype:"unknown"`
}

// MsgRecallRequest 是 msg.recall 的 d。
type MsgRecallRequest struct {
	// ConvID 是会话 ID。
	ConvID int64 `json:"conv_id"`
	// MsgID 是要撤回的消息 ID。
	MsgID string `json:"msg_id"`
}

// MsgRecallResponse 是 msg.recall 成功时响应的 d。消息已被撤回过时返回原来的撤回信息。
type MsgRecallResponse struct {
	// Recalled 是撤回人和撤回时间。
	Recalled MsgRecalled `json:"recalled"`
}

// SyncConvsResponse 是 sync.convs 成功时响应的 d。请求的 d 省略或为 {}。
type SyncConvsResponse struct {
	// Items 是本人的全部会话，含已退出、被移出、已解散的群；不含还没有任何消息的单聊和应用会话。
	Items []Conv `json:"items"`
}

// SyncMsgsRequest 是 sync.msgs 的 d。
type SyncMsgsRequest struct {
	// ConvID 是会话 ID。
	ConvID int64 `json:"conv_id"`
	// AfterSeq 是本地已有的最大序号，返回比它大的消息；本地还没有消息时填 Conv.JoinedSeq。
	AfterSeq int64 `json:"after_seq"`
	// Limit 是本页最多条数，默认 200，最大 200。
	Limit int `json:"limit,omitempty"`
}

// SyncMsgsResponse 是 sync.msgs 成功时响应的 d。
type SyncMsgsResponse struct {
	// Items 是按 seq 升序的消息；只含本人可见范围内的消息。
	Items []Message `json:"items"`
	// HasMore 为 true 表示还有更新的消息，用最后一条的 seq 作 after_seq 继续拉。
	HasMore bool `json:"has_more"`
}

// ReadMarkRequest 是 read.mark 的 d。
type ReadMarkRequest struct {
	// ConvID 是会话 ID。
	ConvID int64 `json:"conv_id"`
	// ReadSeq 是已读到的序号；服务端只增不减，超过本人可见的最大序号时按最大序号记。
	ReadSeq int64 `json:"read_seq"`
}

// ReadMarkResponse 是 read.mark 成功时响应的 d。
type ReadMarkResponse struct {
	// ReadSeq 是服务端记下的已读序号（可能比请求里的大）。
	ReadSeq int64 `json:"read_seq"`
	// Unread 是更新后的未读数。
	Unread int64 `json:"unread"`
}

// ReadPush 是 read.push 的 d：本人其他终端的已读进度，或打开中会话的成员已读变化。
type ReadPush struct {
	// ConvID 是会话 ID。
	ConvID int64 `json:"conv_id"`
	// Self 是本人在其他终端上报的已读进度；没有时不出现。
	Self *ReadSelf `json:"self,omitempty"`
	// Members 是成员已读位置的变化，只发给用 conv.watch 打开了该会话的终端，每 2 秒合并一次；没有时不出现。
	Members []ReadMember `json:"members,omitempty"`
}

// ReadSelf 是本人在某个会话的已读进度。
type ReadSelf struct {
	// ReadSeq 是本人已读到的序号。
	ReadSeq int64 `json:"read_seq"`
	// Unread 是本人在该会话的未读数。
	Unread int64 `json:"unread"`
}

// ReadMember 是某个成员的新已读位置。
type ReadMember struct {
	// UserID 是成员的用户 ID。
	UserID int64 `json:"user_id"`
	// ReadSeq 是该成员已读到的序号。
	ReadSeq int64 `json:"read_seq"`
}

// ConvWatchRequest 是 conv.watch 的 d。成功时响应的 d 为 {}。
type ConvWatchRequest struct {
	// ConvID 是当前打开的会话；0 表示不再看任何会话。
	ConvID int64 `json:"conv_id"`
}

// ConvSettingsEvent 是 event.push 里 kind 为 conv_settings 的 d：本人改了置顶或免打扰。
type ConvSettingsEvent struct {
	// Kind 固定为 "conv_settings"。
	Kind string `json:"kind"`
	// ConvID 是会话 ID。
	ConvID int64 `json:"conv_id"`
	// Pinned 是修改后的置顶状态。
	Pinned bool `json:"pinned"`
	// Muted 是修改后的免打扰状态。
	Muted bool `json:"muted"`
}

// ---------------------------------------------------------------------------
// REST：/api/v1/convs（docs/api/http/convs.md）
// ---------------------------------------------------------------------------

// ConvDirectRequest 是 POST /api/v1/convs/direct 的请求：获取或创建与某人的单聊。响应为 Conv。
type ConvDirectRequest struct {
	// UserID 是对方的用户 ID，不能是自己。
	UserID int64 `json:"user_id"`
}

// ConvCreateGroupRequest 是 POST /api/v1/convs/groups 的请求：建群。响应 201 为 Conv。
type ConvCreateGroupRequest struct {
	// Name 是群名，可不填；不填时用建群人和前两位成员的姓名，以“、”连接。
	Name string `json:"name,omitempty"`
	// UserIDs 是除建群人以外的初始成员，至少 1 人；建群人自动成为群主。
	UserIDs []int64 `json:"user_ids"`
}

// ConvUpdateRequest 是 PATCH /api/v1/convs/{conv_id} 的请求：只改出现的字段。响应为 Conv。
type ConvUpdateRequest struct {
	// Name 是新群名，1 到 30 字。
	Name *string `json:"name,omitempty"`
	// Notice 是新群公告，最多 1000 字；空字符串表示清空公告。
	Notice *string `json:"notice,omitempty"`
}

// ConvMember 是成员列表里的一项。
type ConvMember struct {
	// User 是成员；姓名不受通讯录可见性限制。
	User UserRef `json:"user"`
	// Role 是群里的角色：owner、admin、member。
	Role string `json:"role"`
	// Disabled 为 true 表示该成员的账号已停用。
	Disabled bool `json:"disabled,omitempty"`
}

// ConvMembersResponse 是 GET /api/v1/convs/{conv_id}/members 的响应。
type ConvMembersResponse struct {
	// Items 是在会话中的全部成员：群主在前，然后是群管理员，再是普通成员。
	Items []ConvMember `json:"items"`
}

// ConvAddMembersRequest 是 POST /api/v1/convs/{conv_id}/members 的请求：加人。响应为 Conv。
type ConvAddMembersRequest struct {
	// UserIDs 是要加入的用户；已在群里的会被跳过。
	UserIDs []int64 `json:"user_ids"`
}

// ConvTransferOwnerRequest 是 POST /api/v1/convs/{conv_id}/transfer-owner 的请求。
type ConvTransferOwnerRequest struct {
	// UserID 是新群主，必须是在群里、账号没有停用的成员。
	UserID int64 `json:"user_id"`
}

// ConvSettingsRequest 是 PATCH /api/v1/convs/{conv_id}/settings 的请求：只改出现的字段。
type ConvSettingsRequest struct {
	// Pinned 是否置顶。
	Pinned *bool `json:"pinned,omitempty"`
	// Muted 是否免打扰。
	Muted *bool `json:"muted,omitempty"`
}

// ConvSettings 是本人对某个会话的设置，PATCH /api/v1/convs/{conv_id}/settings 的响应。
type ConvSettings struct {
	// Pinned 是否置顶。
	Pinned bool `json:"pinned"`
	// Muted 是否免打扰。
	Muted bool `json:"muted"`
}

// ConvHistoryQuery 是 GET /api/v1/convs/{conv_id}/messages 的查询参数：向上翻页，或按消息 ID 取。
type ConvHistoryQuery struct {
	// BeforeSeq 返回 seq 小于它的消息；不传表示从本人可见的最新一条开始。
	BeforeSeq int64 `json:"before_seq,omitempty" form:"before_seq"`
	// Limit 是本页最多条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// MsgIDs 按消息 ID 取本会话的消息，逗号分隔，最多 50 个；传了它就不能再传 before_seq、limit。
	MsgIDs []string `json:"msg_ids,omitempty" form:"msg_ids" collection_format:"csv"`
}

// ConvHistoryResponse 是 GET /api/v1/convs/{conv_id}/messages 的响应。
type ConvHistoryResponse struct {
	// Items 是按 seq 升序的消息，即 BeforeSeq 之前最近的若干条。
	Items []Message `json:"items"`
	// HasMore 为 true 表示更早还有消息，用第一条的 seq 作 before_seq 继续翻。
	HasMore bool `json:"has_more"`
}

// ConvMemberRead 是某个成员的已读位置，用于客户端计算已读人数和名单。
type ConvMemberRead struct {
	// UserID 是成员的用户 ID。
	UserID int64 `json:"user_id"`
	// ReadSeq 是该成员已读到的序号。
	ReadSeq int64 `json:"read_seq"`
	// JoinedSeq 是该成员加入时的序号；seq 不大于它的消息不算该成员的已读或未读。
	JoinedSeq int64 `json:"joined_seq"`
}

// ConvReadsResponse 是 GET /api/v1/convs/{conv_id}/reads 的响应。
type ConvReadsResponse struct {
	// Items 是在会话中的全部成员的已读位置，含本人。
	Items []ConvMemberRead `json:"items"`
}

// ConvFilesQuery 是 GET /api/v1/convs/{conv_id}/files 的查询参数。
type ConvFilesQuery struct {
	// Limit 是本页最多条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// ConvFileItem 是会话文件列表里的一项，对应一条 file 消息。
type ConvFileItem struct {
	// MsgID 是这条文件消息的 ID。
	MsgID string `json:"msg_id"`
	// Seq 是这条文件消息的序号，客户端据此跳转到消息。
	Seq int64 `json:"seq"`
	// SenderKind、SenderID 是发送者，含义同 Message。
	SenderKind string `json:"sender_kind"`
	SenderID   int64  `json:"sender_id"`
	// File 是文件，字段齐全。
	File FileRef `json:"file"`
	// CreatedAt 是消息的写库时间。
	CreatedAt time.Time `json:"created_at"`
}

// ConvFilesResponse 是 GET /api/v1/convs/{conv_id}/files 的响应，按时间倒序。
type ConvFilesResponse struct {
	// Items 是本页的文件。
	Items []ConvFileItem `json:"items"`
	// NextCursor 为空或不出现表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// ConvCommonGroupsQuery 是 GET /api/v1/convs/common-groups 的查询参数。
type ConvCommonGroupsQuery struct {
	// UserID 是对方的用户 ID。
	UserID int64 `json:"user_id" form:"user_id"`
}

// ConvCommonGroupsResponse 是 GET /api/v1/convs/common-groups 的响应。
type ConvCommonGroupsResponse struct {
	// Items 是本人和对方都在其中的群，按群名排序。
	Items []ConvBrief `json:"items"`
}
