package protocol

import (
	"encoding/json"
	"time"
)

// 消息结构，含义、显示规则和示例见 docs/api/messages.md。
// msg.push、sync.msgs、搜索结果、开放接口和 AI 助手都用同一个 Message。

// 消息类型（Message.Kind）。
const (
	MsgKindText       = "text"        // 文字，含表情、@ 和引用回复；用户、应用、群机器人、AI 助手可发
	MsgKindImage      = "image"       // 图片，截图也按图片发送
	MsgKindFile       = "file"        // 文件
	MsgKindSticker    = "sticker"     // 表情：图片表情，用户从收藏表情里发出
	MsgKindMarkdown   = "markdown"    // Markdown，只有应用、群机器人和 AI 助手能发
	MsgKindLink       = "link"        // 链接，只有应用和群机器人（本系统格式）能发
	MsgKindCard       = "card"        // 卡片，只有应用和群机器人（本系统格式）能发
	MsgKindChatRecord = "chat_record" // 聊天记录：合并转发生成，只由服务端按转发接口写入
	MsgKindSystem     = "system"      // 系统事件：撤回、群成员和群资料变化；只由服务端生成
)

// 发送者类型（Message.SenderKind）。
const (
	SenderUser   = "user"   // 用户，sender_id 为用户 ID
	SenderApp    = "app"    // 应用（含 AI 助手等本系统自带应用），sender_id 为应用 ID
	SenderRobot  = "robot"  // 群机器人，sender_id 为机器人 ID
	SenderSystem = "system" // 系统事件，sender_id 为 0
)

// 消息来源（Message.Origin）。
const (
	MsgOriginOnline = "online" // 在线时经服务端发送
	MsgOriginP2P    = "p2p"    // 降级模式下直连发送、恢复后补传
)

// Message 是会话里的一条消息。
type Message struct {
	// ConvID 是会话 ID。
	ConvID int64 `json:"conv_id"`
	// Seq 是会话内序号，从 1 开始连续递增；只用于同步和已读，不决定显示顺序。
	Seq int64 `json:"seq"`
	// ID 是消息 ID（UUIDv7），由发送端生成，全局唯一，用于去重和引用。
	ID string `json:"id"`
	// SenderKind 是发送者类型：user、app、robot、system。
	SenderKind string `json:"sender_kind"`
	// SenderID 是发送者 ID，含义随 SenderKind；system 时为 0。
	SenderID int64 `json:"sender_id"`
	// Kind 是消息类型，决定 Content 的结构。
	Kind string `json:"kind"`
	// Content 是消息内容，结构见 TextContent 等；撤回后不再返回。
	Content json.RawMessage `json:"content,omitempty" tstype:"unknown"`
	// HLC 是混合逻辑时钟，十进制字符串；客户端按 (hlc, id) 排序显示。
	HLC string `json:"hlc"`
	// CreatedAt 是服务端写库的时间；降级消息是补传入库的时间，不是发送时间。
	CreatedAt time.Time `json:"created_at"`
	// Origin 是来源：online 或 p2p。
	Origin string `json:"origin"`
	// Recalled 不为空表示已撤回。
	Recalled *MsgRecalled `json:"recalled,omitempty"`
	// AI 在两种消息上出现：AI 助手的回答（sender_kind=app），
	// 以及用户转发的 AI 内容：回答、会话总结（sender_kind=user，forwarded 为 true）。结构见 docs/api/http/ai.md。
	AI *AIMessageMeta `json:"ai,omitempty"`
}

// MsgRecalled 记录撤回信息。
type MsgRecalled struct {
	// ByKind 是撤回人类型：user 或 app；缺省为 user。应用经开放接口撤回自己发的消息时为 app。
	ByKind string `json:"by_kind,omitempty"`
	// By 是撤回人 ID：user 时为用户 ID（发送者本人，或群主、群管理员），app 时为应用 ID。
	By int64 `json:"by"`
	// At 是撤回时间。
	At time.Time `json:"at"`
}

// FileRef 是消息里引用的文件。发送时只需填 id，其余字段由服务端按文件记录补全。
type FileRef struct {
	// ID 是文件 ID，取自上传完成的结果，见 docs/api/http/files.md。
	// 服务端可能为这条消息新建文件记录（例如转发、发表情），所以入库后的 id 可能与发送时填的不同，以 msg.send 的响应为准。
	// 为 0 表示降级期间发送、文件还没补传。
	ID int64 `json:"id"`
	// Name 是文件名。
	Name string `json:"name,omitempty"`
	// Size 是字节数。
	Size int64 `json:"size,omitempty"`
	// Mime 是 MIME 类型。
	Mime string `json:"mime,omitempty"`
}

// MsgQuote 是引用回复里被引用的消息。发送时只需填 msg_id，其余字段由服务端补全。
type MsgQuote struct {
	// MsgID 是被引用消息的 ID，必须在同一会话里、且发送者能看到。
	MsgID string `json:"msg_id"`
	// Seq 是被引用消息的序号，客户端据此跳转。
	Seq int64 `json:"seq,omitempty"`
	// SenderKind、SenderID 是被引用消息的发送者。
	SenderKind string `json:"sender_kind,omitempty"`
	SenderID   int64  `json:"sender_id,omitempty"`
	// Kind 是被引用消息的类型。
	Kind string `json:"kind,omitempty"`
	// Summary 是被引用消息的摘要：文字取前 50 字，其余类型同会话列表的摘要，例如“[图片]”“[文件] 文件名”“[表情]”。
	// 被引用的消息撤回后，客户端显示“该消息已撤回”，不再显示摘要。
	Summary string `json:"summary,omitempty"`
	// Expired 为 true 表示被引用的消息过了保留期、已经删掉，这时 summary 为空，客户端显示“原消息已过保留期”。只由服务端填，发送时填了不算。
	Expired bool `json:"expired,omitempty"`
}

// TextContent 是 text 消息的内容。表情是文字里的 Unicode 字符；图片表情用 sticker 消息。
type TextContent struct {
	// Text 是正文，按纯文本显示；以 http://、https:// 开头的网址显示为链接。
	Text string `json:"text"`
	// Mentions 是被 @ 的用户 ID，只能是本会话在会话中的成员。
	// 群机器人按手机号、工号 @ 人时由服务端换算成用户 ID，最多 20 人，见 docs/api/hooks.md。
	Mentions []int64 `json:"mentions,omitempty"`
	// MentionAll 为 true 表示 @所有人，只有群主和群管理员能用。
	MentionAll bool `json:"mention_all,omitempty"`
	// MentionApps 是被 @ 的应用 ID；V1 只能 @ AI 助手，见 docs/api/http/ai.md。
	MentionApps []int64 `json:"mention_apps,omitempty"`
	// Quote 是引用回复。
	Quote *MsgQuote `json:"quote,omitempty"`
}

// ImageContent 是 image 消息的内容。
type ImageContent struct {
	// File 是图片文件；缩略图按文件 ID 获取。
	File FileRef `json:"file"`
	// Width、Height 是原图像素尺寸，由发送端填写，用于占位。
	Width  int `json:"width"`
	Height int `json:"height"`
	// Quote 是引用回复。
	Quote *MsgQuote `json:"quote,omitempty"`
}

// FileContent 是 file 消息的内容。
type FileContent struct {
	// File 是文件。
	File FileRef `json:"file"`
	// Quote 是引用回复。
	Quote *MsgQuote `json:"quote,omitempty"`
}

// StickerContent 是 sticker 消息的内容：一张图片表情，不能带引用回复。
type StickerContent struct {
	// File 是表情图片：发送时填本人收藏表情的文件 ID，或收到的表情消息里的文件 ID；
	// 服务端为本会话新建文件记录，入库后的 id 以 msg.send 的响应为准。
	File FileRef `json:"file"`
	// Width、Height 是图片像素尺寸，取自收藏表情（docs/api/http/stickers.md），用于占位。
	Width  int `json:"width"`
	Height int `json:"height"`
}

// MarkdownContent 是 markdown 消息的内容。客户端按标签白名单渲染，见 docs/api/messages.md。
type MarkdownContent struct {
	// Title 是会话列表和通知里显示的摘要标题，可空。
	Title string `json:"title,omitempty"`
	// Text 是 Markdown 正文。
	Text string `json:"text"`
}

// LinkContent 是 link 消息的内容。
type LinkContent struct {
	// Title 是标题。
	Title string `json:"title"`
	// Desc 是描述，可空。
	Desc string `json:"desc,omitempty"`
	// URL 是点击后打开的地址，只允许 http 和 https；本服务器的公告、文件库地址在应用内打开，
	// 见 docs/api/messages.md「应用内打开的链接」。
	URL string `json:"url"`
	// Image 是配图，可空。
	Image *FileRef `json:"image,omitempty"`
}

// CardContent 是 card 消息的内容：标题、状态、若干字段和最多 3 个链接按钮。
// 卡片可以由发出它的应用更新，见 docs/api/open.md。
type CardContent struct {
	// Title 是标题。
	Title string `json:"title"`
	// Status 是标题旁的状态标签，可空，例如“审批中”“已恢复”。
	Status *CardStatus `json:"status,omitempty"`
	// Fields 是字段列表，按顺序显示。
	Fields []CardField `json:"fields,omitempty"`
	// Buttons 是按钮，最多 3 个；V1 的按钮只能打开链接。
	Buttons []CardButton `json:"buttons,omitempty"`
}

// CardStatus 是卡片的状态标签。
type CardStatus struct {
	// Text 是标签文字。
	Text string `json:"text"`
	// Tone 是状态色：ok、warn、bad、info、neutral。
	Tone string `json:"tone"`
}

// CardField 是卡片里的一个字段。
type CardField struct {
	// Label 是字段名，例如“审批人”。
	Label string `json:"label"`
	// Value 是字段值，按纯文本显示。
	Value string `json:"value"`
}

// CardButton 是卡片按钮。
type CardButton struct {
	// Text 是按钮文字，例如“查看详情”。
	Text string `json:"text"`
	// URL 是点击后打开的地址，只允许 http 和 https；本服务器的公告、文件库地址在应用内打开，
	// 见 docs/api/messages.md「应用内打开的链接」。
	URL string `json:"url"`
}

// ChatRecordContent 是 chat_record 消息的内容：合并转发的一组消息。
// 由服务端按消息 ID 组装（docs/api/http/convs.md 的转发接口），客户端不能直接发。
type ChatRecordContent struct {
	// Title 是标题，由服务端生成，例如“信息技术部的聊天记录”“王强和张伟的聊天记录”。
	Title string `json:"title"`
	// Items 是被转发的消息，按原来的显示顺序，最多 100 条。
	// 嵌在另一条聊天记录的条目里时不出现，客户端只显示标题、不能再点开。
	Items []ChatRecordItem `json:"items,omitempty"`
}

// ChatRecordItem 是聊天记录里的一条消息，内容是转发时的快照。
type ChatRecordItem struct {
	// SenderKind 是原消息的发送者类型：user、app、robot。
	SenderKind string `json:"sender_kind"`
	// SenderName 是转发时原发送者的姓名，应用和机器人为名称。
	SenderName string `json:"sender_name"`
	// Kind 是原消息的类型：text、image、file、sticker、markdown、link、card、chat_record。
	Kind string `json:"kind"`
	// Content 是处理后的原消息内容：文字去掉 @ 和引用；文件、图片、表情、链接配图换成为目标会话新建的文件记录；
	// 嵌套的聊天记录只保留 title。
	Content json.RawMessage `json:"content" tstype:"unknown"`
	// SentAt 是原消息的发送时间（HLC 的时间部分；在线消息与 created_at 相同）。
	SentAt time.Time `json:"sent_at"`
	// AI 是原消息的 AI 字段（AI 回答），保留出处，forwarded 为 true、去掉 reply_to；没有时不出现。
	AI *AIMessageMeta `json:"ai,omitempty"`
}

// 系统事件（SystemContent.Event）。
const (
	SysEventRecall           = "recall"            // 撤回：msg_id、msg_sender_id
	SysEventGroupCreated     = "group_created"     // 建群：actor_id、user_ids（初始成员）
	SysEventMembersAdded     = "members_added"     // 加人：actor_id、user_ids
	SysEventMemberRemoved    = "member_removed"    // 移出：actor_id、user_ids
	SysEventMemberLeft       = "member_left"       // 退群：actor_id
	SysEventGroupRenamed     = "group_renamed"     // 改群名：actor_id、name
	SysEventGroupNotice      = "group_notice"      // 改群公告：actor_id、text
	SysEventGroupMuteAll     = "group_mute_all"    // 开关全员禁言：actor_id、mute_all（开启时为 true）
	SysEventOwnerTransferred = "owner_transferred" // 转让群主：actor_id（为 0 表示原群主账号停用后系统自动转让）、user_ids（新群主）
	SysEventAdminsAdded      = "admins_added"      // 设群管理员：actor_id、user_ids
	SysEventAdminsRemoved    = "admins_removed"    // 取消群管理员：actor_id、user_ids
	SysEventGroupDissolved   = "group_dissolved"   // 解散群：actor_id
)

// SystemContent 是 system 消息的内容。
type SystemContent struct {
	// Event 是事件类型。
	Event string `json:"event"`
	// ActorKind 是操作人类型：user 或 app；缺省为 user。只有应用撤回自己的消息时为 app。
	ActorKind string `json:"actor_kind,omitempty"`
	// ActorID 是操作人 ID：user 时为用户 ID，app 时为应用 ID；
	// 为 0 表示系统自动操作，例如原群主停用后的自动转让、部门群随组织变化的自动调整。
	ActorID int64 `json:"actor_id,omitempty"`
	// UserIDs 是被操作的成员；group_created 时为初始成员，不含建群人。
	UserIDs []int64 `json:"user_ids,omitempty"`
	// MsgID、MsgSenderID 是被撤回的消息及其发送者（recall）。
	MsgID       string `json:"msg_id,omitempty"`
	MsgSenderID int64  `json:"msg_sender_id,omitempty"`
	// MsgSenderKind 是被撤回消息的发送者类型（recall）：user、app、robot，同 Message.SenderKind；缺省为 user。
	// 群主、群管理员撤回应用、群机器人或 AI 助手的消息时为 app 或 robot。
	MsgSenderKind string `json:"msg_sender_kind,omitempty"`
	// Name 是新群名（group_renamed）。
	Name string `json:"name,omitempty"`
	// Text 是新群公告（group_notice）。
	Text string `json:"text,omitempty"`
	// MuteAll 是全员禁言的新状态（group_mute_all）：开启时为 true，关闭时不出现。
	MuteAll bool `json:"mute_all,omitempty"`
}
