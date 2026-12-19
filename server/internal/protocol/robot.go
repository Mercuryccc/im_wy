package protocol

import (
	"encoding/json"
	"time"
)

// 群机器人：Webhook（/hooks/robot/{key}）、群设置里的机器人管理（/api/v1/convs/{conv_id}/robots）
// 和后台的群机器人设置（/api/v1/admin/robots）。
// Webhook 见 docs/api/hooks.md；管理接口见 docs/api/http/apps.md。

// 兼容格式（Robot.Format）：Webhook 请求体按它解析。
const (
	RobotFormatNative   = "native"   // 本系统格式：{kind, content}，可发 text、markdown、link、card
	RobotFormatWeCom    = "wecom"    // 企业微信群机器人格式：text、markdown
	RobotFormatDingTalk = "dingtalk" // 钉钉群机器人格式：text、markdown
)

// 机器人状态（Robot.Status、RobotProfile.Status）。
const (
	RobotStatusActive   = "active"   // 已启用
	RobotStatusDisabled = "disabled" // 已停用
	RobotStatusDeleted  = "deleted"  // 已删除，只出现在 RobotProfile（历史消息仍要显示名称）
)

// 群机器人全局设置的适用范围（RobotSettings.Scope）。
const (
	RobotScopeAll   = "all"   // 所有群
	RobotScopeDepts = "depts" // 只允许指定部门的群
)

// 企业微信、钉钉格式里支持的 msgtype。
const (
	RobotMsgTypeText     = "text"     // 文字
	RobotMsgTypeMarkdown = "markdown" // Markdown
)

// RobotWeComMentionAll 是企业微信 mentioned_list、mentioned_mobile_list 里表示 @所有人的值；本系统不支持 @所有人，忽略它。
const RobotWeComMentionAll = "@all"

// RobotMaxMentions 是机器人一条消息最多 @ 的人数：手机号和工号合并去重后、只算在群里的人，超出的忽略。
const RobotMaxMentions = 20

// 群机器人的错误码，HTTP 状态和含义见 docs/api/hooks.md「错误」和 docs/api/http/apps.md。
const (
	CodeRobotDisabled           = "robot_disabled"            // 403 机器人已被停用
	CodeRobotDisabledByAdmin    = "robot_disabled_by_admin"   // 403 系统管理员停用的机器人，群主和群管理员不能自行启用
	CodeRobotSignInvalid        = "robot_sign_invalid"        // 401 开启了签名，但缺少参数或签名不对
	CodeRobotTimestampExpired   = "robot_timestamp_expired"   // 401 签名的 timestamp 超出 5 分钟窗口
	CodeRobotIPNotAllowed       = "robot_ip_not_allowed"      // 403 来源 IP 不在机器人的 IP 白名单
	CodeRobotDeptNotAllowed     = "robot_dept_not_allowed"    // 403 本群所在部门不允许使用群机器人
	CodeRobotFormatMismatch     = "robot_format_mismatch"     // 400 请求体不是机器人所选的兼容格式
	CodeRobotMsgTypeUnsupported = "robot_msgtype_unsupported" // 400 该格式下不支持的消息类型
	CodeRobotLimitReached       = "robot_limit_reached"       // 409 本群机器人已达上限
)

// ---- Webhook /hooks/robot/{key} ----

// RobotSignQuery 是开启签名时 Webhook 地址上的查询参数。
// 签名 = Base64(HMAC-SHA256(key = 签名密钥, message = timestamp + "\n" + 签名密钥))，与钉钉加签相同。
type RobotSignQuery struct {
	// Timestamp 是发送时的 Unix 时间，毫秒，十进制字符串。
	Timestamp string `json:"timestamp,omitempty" form:"timestamp"`
	// Sign 是签名（URL 解码后的 Base64 字符串）。
	Sign string `json:"sign,omitempty" form:"sign"`
}

// RobotHookResponse 是 Webhook 的响应体，三种格式都一样；errcode 为 0 表示成功，兼容企业微信、钉钉的脚本。
type RobotHookResponse struct {
	// ErrCode 为 0 表示成功；失败时等于 HTTP 状态码。
	ErrCode int `json:"errcode"`
	// ErrMsg 成功为 ok，失败时是中文短句。
	ErrMsg string `json:"errmsg"`
	// Code 只在失败时出现：本系统的错误码。
	Code string `json:"code,omitempty"`
	// MessageID 只在成功时出现：落进群里的消息 ID。
	MessageID string `json:"message_id,omitempty"`
}

// RobotWeComRequest 是企业微信格式的请求体，字段名按企业微信原样。
type RobotWeComRequest struct {
	// MsgType 是 text 或 markdown。
	MsgType string `json:"msgtype"`
	// Text 在 msgtype 为 text 时出现。
	Text *RobotWeComText `json:"text,omitempty"`
	// Markdown 在 msgtype 为 markdown 时出现。
	Markdown *RobotWeComMarkdown `json:"markdown,omitempty"`
}

// RobotWeComText 是企业微信格式的文字消息。
type RobotWeComText struct {
	// Content 是正文，转成 text 消息，原样保存。
	Content string `json:"content"`
	// MentionedList 是要 @ 的企业微信 userid，本系统当作工号匹配群成员；@all 忽略。
	MentionedList []string `json:"mentioned_list,omitempty"`
	// MentionedMobileList 是要 @ 的手机号，按手机号匹配群成员；@all 忽略。
	MentionedMobileList []string `json:"mentioned_mobile_list,omitempty"`
}

// RobotWeComMarkdown 是企业微信格式的 Markdown 消息。
type RobotWeComMarkdown struct {
	// Content 是 Markdown 正文；标题由服务端取正文第一行。
	Content string `json:"content"`
}

// RobotDingTalkRequest 是钉钉格式的请求体，字段名按钉钉原样（含驼峰）。
type RobotDingTalkRequest struct {
	// MsgType 是 text 或 markdown。
	MsgType string `json:"msgtype"`
	// Text 在 msgtype 为 text 时出现。
	Text *RobotDingTalkText `json:"text,omitempty"`
	// Markdown 在 msgtype 为 markdown 时出现。
	Markdown *RobotDingTalkMarkdown `json:"markdown,omitempty"`
	// At 是 @ 设置：msgtype 为 text 时按手机号、工号 @ 群成员；markdown 时忽略。
	At *RobotDingTalkAt `json:"at,omitempty"`
}

// RobotDingTalkText 是钉钉格式的文字消息。
type RobotDingTalkText struct {
	// Content 是正文。
	Content string `json:"content"`
}

// RobotDingTalkMarkdown 是钉钉格式的 Markdown 消息。
type RobotDingTalkMarkdown struct {
	// Title 是摘要标题，转成 MarkdownContent.Title。
	Title string `json:"title"`
	// Text 是 Markdown 正文。
	Text string `json:"text"`
}

// RobotDingTalkAt 是钉钉格式的 @ 设置，只对 text 消息有效；只提醒在群里、启用状态的人，其余忽略。
type RobotDingTalkAt struct {
	// AtMobiles 是要 @ 的手机号，按手机号匹配群成员。
	AtMobiles []string `json:"atMobiles,omitempty"`
	// AtUserIDs 是要 @ 的钉钉 userId，本系统当作工号匹配群成员。
	AtUserIDs []string `json:"atUserIds,omitempty"`
	// IsAtAll 表示 @所有人；本系统不支持，忽略。
	IsAtAll bool `json:"isAtAll,omitempty"`
}

// RobotNativeRequest 是本系统格式的请求体。
type RobotNativeRequest struct {
	// Kind 是 text、markdown、link 或 card。
	Kind string `json:"kind"`
	// Content 是消息内容，结构同 message.go 的 TextContent、MarkdownContent、LinkContent、CardContent；
	// text 不支持 mentions、mention_all、quote，link 不支持 image。
	Content json.RawMessage `json:"content" tstype:"unknown"`
	// MentionMobiles 是要 @ 的群成员手机号，只在 Kind 为 text 时可用，其他类型带了返回 invalid_request。
	MentionMobiles []string `json:"mention_mobiles,omitempty"`
	// MentionEmployeeNos 是要 @ 的群成员工号，只在 Kind 为 text 时可用。
	MentionEmployeeNos []string `json:"mention_employee_nos,omitempty"`
}

// ---- 群设置里的机器人 /api/v1/convs/{conv_id}/robots ----

// Robot 是群机器人。Webhook 地址和签名密钥不在对象里，只在添加和重置时返回一次。
type Robot struct {
	// ID 是机器人 ID，也是它发出的消息的 sender_id。
	ID int64 `json:"id"`
	// ConvID 是所在群的会话 ID。
	ConvID int64 `json:"conv_id"`
	// Name 是名称，1–16 字。
	Name string `json:"name"`
	// Desc 是说明，最多 32 字，例如“巡检脚本”；卡片底部显示“来自 说明”。
	Desc string `json:"desc"`
	// Format 是兼容格式：native、wecom、dingtalk。
	Format string `json:"format"`
	// SignEnabled 表示是否启用签名校验。
	SignEnabled bool `json:"sign_enabled"`
	// IPAllowlist 是来源 IP 白名单，空数组表示不限制；只返回给群主、群管理员和系统管理员，其他人缺省。
	IPAllowlist *[]string `json:"ip_allowlist,omitempty"`
	// Status 是 active 或 disabled。
	Status string `json:"status"`
	// DisabledByAdmin 为 true 表示由系统管理员停用，群主和群管理员不能自行启用。
	DisabledByAdmin bool `json:"disabled_by_admin"`
	// CreatedBy 是添加人。
	CreatedBy UserRef `json:"created_by"`
	// CreatedAt 是添加时间。
	CreatedAt time.Time `json:"created_at"`
	// LastPushedAt 是最近推送时间，从未推送为 null。
	LastPushedAt *time.Time `json:"last_pushed_at"`
}

// RobotListResponse 是 GET /api/v1/convs/{conv_id}/robots 的结果，群成员都能看。
type RobotListResponse struct {
	// Items 是本群的机器人，不含已删除的。
	Items []Robot `json:"items"`
	// CanManage 表示当前用户是群主或群管理员，可以添加和管理。
	CanManage bool `json:"can_manage"`
	// BlockedReason 是本群机器人不能添加和推送的原因：feature_disabled 或 robot_dept_not_allowed；可用时不出现。
	BlockedReason string `json:"blocked_reason,omitempty"`
	// MaxRobots 是每个群最多几个机器人。
	MaxRobots int `json:"max_robots"`
}

// RobotCreateRequest 是 POST /api/v1/convs/{conv_id}/robots 的请求。
type RobotCreateRequest struct {
	// Name 是名称。
	Name string `json:"name"`
	// Desc 是说明。
	Desc string `json:"desc,omitempty"`
	// Format 是兼容格式。
	Format string `json:"format"`
	// SignEnabled 表示启用签名校验。
	SignEnabled bool `json:"sign_enabled,omitempty"`
	// IPAllowlist 是来源 IP 白名单（IP 或 CIDR，最多 20 条）。
	IPAllowlist []string `json:"ip_allowlist,omitempty"`
}

// RobotCredentials 是只显示一次的凭证：添加、重置地址、重置签名密钥、开启签名时返回。
type RobotCredentials struct {
	// WebhookURL 是 Webhook 地址，含密钥。
	WebhookURL string `json:"webhook_url,omitempty"`
	// SignSecret 是签名密钥，以 SEC 开头。
	SignSecret string `json:"sign_secret,omitempty"`
}

// RobotCreateResponse 是添加机器人的结果，HTTP 201。
type RobotCreateResponse struct {
	// Robot 是新的机器人。
	Robot Robot `json:"robot"`
	// Credentials 含 Webhook 地址，启用签名时还有签名密钥；只显示这一次。
	Credentials RobotCredentials `json:"credentials"`
}

// RobotUpdateRequest 是 PATCH /api/v1/convs/{conv_id}/robots/{robot_id} 的请求，只改出现的字段。
type RobotUpdateRequest struct {
	// Name 是名称。
	Name *string `json:"name,omitempty"`
	// Desc 是说明。
	Desc *string `json:"desc,omitempty"`
	// Format 是兼容格式。
	Format *string `json:"format,omitempty"`
	// SignEnabled 是签名开关；从 false 改为 true 时生成新的签名密钥。
	SignEnabled *bool `json:"sign_enabled,omitempty"`
	// IPAllowlist 是来源 IP 白名单（整体替换）。
	IPAllowlist *[]string `json:"ip_allowlist,omitempty"`
}

// RobotUpdateResponse 是修改机器人的结果。
type RobotUpdateResponse struct {
	// Robot 是修改后的机器人。
	Robot Robot `json:"robot"`
	// Credentials 只在开启签名时出现，含新的签名密钥，只显示一次。
	Credentials *RobotCredentials `json:"credentials,omitempty"`
}

// ---- 后台 /api/v1/admin/robots（只有系统管理员） ----

// RobotSettings 是群机器人全局设置，GET 和 PUT /api/v1/admin/robots/settings 共用。
type RobotSettings struct {
	// Enabled 为 false 时所有群机器人停止推送、不能添加，已有配置保留。
	Enabled bool `json:"enabled"`
	// Scope 是 all 或 depts。
	Scope string `json:"scope"`
	// DeptIDs 是 Scope 为 depts 时允许的部门，含下级部门。
	DeptIDs []int64 `json:"dept_ids"`
	// Depts 只在响应里出现：DeptIDs 对应的部门。
	Depts []DeptRef `json:"depts,omitempty"`
}

// RobotAdminListQuery 是 GET /api/v1/admin/robots 的查询参数。
type RobotAdminListQuery struct {
	// ConvID 只看某个群。
	ConvID int64 `json:"conv_id,omitempty" form:"conv_id"`
	// Status 是 active 或 disabled。
	Status string `json:"status,omitempty" form:"status"`
	// Limit 默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// RobotAdminItem 是后台机器人列表的一项。
type RobotAdminItem struct {
	// Robot 是机器人，含 IP 白名单。
	Robot Robot `json:"robot"`
	// Conv 是所在群。
	Conv OpenGroupRef `json:"conv"`
	// TodayCount 是今日推送条数（服务器所在时区的自然日）。
	TodayCount int `json:"today_count"`
}

// RobotAdminListResponse 是后台机器人列表。
type RobotAdminListResponse struct {
	// Items 是机器人，不含已删除的。
	Items []RobotAdminItem `json:"items"`
	// NextCursor 为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// ---- 应用信息 /api/v1/apps/lookup ----

// RobotProfile 是显示机器人消息用的机器人信息。
type RobotProfile struct {
	// ID 是机器人 ID。
	ID int64 `json:"id"`
	// ConvID 是所在群。
	ConvID int64 `json:"conv_id"`
	// Name 是名称。
	Name string `json:"name"`
	// Desc 是说明，卡片底部“来自 …”用它，为空时用名称。
	Desc string `json:"desc"`
	// Format 是兼容格式。
	Format string `json:"format"`
	// Status 是 active、disabled 或 deleted。
	Status string `json:"status"`
}
