package protocol

import (
	"encoding/json"
	"time"
)

// 开放接口（/open/v1）、后台应用管理（/api/v1/admin/apps）和应用信息（/api/v1/apps）的结构。
// 开放接口的含义、规则和示例见 docs/api/open.md；后台与应用信息见 docs/api/http/apps.md。
// 开放接口只增不改：v1 内只能新增字段，不能删除或改变含义。

// 本系统自带应用的应用 ID，固定不变，也是这些应用会话的 peer_app_id 和消息的 sender_id（sender_kind 为 app）。
// 后台登记的应用从别的号开始，不会与它们重复；客户端据此显示内置图标。
const (
	AppIDAIAssistant     int64 = 1 // AI 助手
	AppIDNoticeAssistant int64 = 2 // 公告助手：发布公告时给接收人发卡片
	AppIDSystemNotice    int64 = 3 // 系统通知：给系统管理员发告警等卡片
)

// 应用的权限范围（OpenApp.Scopes）。
const (
	OpenScopeMsgSend     = "msg:send"     // 发消息、撤回、更新卡片
	OpenScopeContactRead = "contact:read" // 查部门和人员、按工号等换 user_id
	OpenScopeFileUpload  = "file:upload"  // 上传文件
	OpenScopeSSOLogin    = "sso:login"    // 统一认证（OIDC、CAS）单点登录
)

// 应用类型（OpenApp.Kinds），由权限范围算出，可兼具。
const (
	OpenAppKindServer = "server" // 服务端应用：有 msg:send、contact:read、file:upload 任一项
	OpenAppKindSSO    = "sso"    // 单点登录应用：有 sso:login
)

// 应用状态（OpenApp.Status、OpenAppProfile.Status、SSOConnectedApp.Status）。
const (
	OpenAppStatusActive   = "active"   // 启用
	OpenAppStatusDisabled = "disabled" // 已停用：令牌失效、单点登录拒绝、工作台隐藏
)

// 发消息的接收方类型（OpenReceiver.Type）。
const (
	OpenReceiverUser  = "user"  // 个人，id 为用户 ID
	OpenReceiverGroup = "group" // 群，id 为群的会话 ID，须在应用登记的可发消息的群里
)

// 换 user_id 时的标识类型（OpenResolveRequest.IDType）。
const (
	OpenIDTypeEmployeeNo = "employee_no" // 工号
	OpenIDTypeMobile     = "mobile"      // 手机号
	OpenIDTypeEmail      = "email"       // 邮箱：按后台录入的邮箱比较，不区分大小写；没填邮箱的人查不到
)

// 调用记录的事件（OpenCallRecord.Event）。
const (
	OpenCallEventToken          = "token"           // 换访问令牌
	OpenCallEventSend           = "send"            // 发消息，还没读到发给谁就被拒绝了
	OpenCallEventSendUser       = "send_user"       // 发消息给个人
	OpenCallEventSendGroup      = "send_group"      // 发消息给群
	OpenCallEventRecall         = "recall"          // 撤回消息
	OpenCallEventCardUpdate     = "card_update"     // 更新卡片
	OpenCallEventContactRead    = "contact_read"    // 读取通讯录
	OpenCallEventContactResolve = "contact_resolve" // 按工号等换 user_id
	OpenCallEventFileUpload     = "file_upload"     // 上传文件
	OpenCallEventSSOLogin       = "sso_login"       // 单点登录
	OpenCallEventSLONotify      = "slo_notify"      // 单点退出通知
)

// 调用记录的结果（OpenCallRecord.Result）。查询时的筛选值只用 success 和 failed（failed 含 rejected、retrying）。
const (
	OpenCallResultSuccess  = "success"  // 成功
	OpenCallResultFailed   = "failed"   // 失败
	OpenCallResultRejected = "rejected" // 被拒绝：应用已停用、缺权限、IP 不在白名单等
	OpenCallResultRetrying = "retrying" // 重试中（单点退出通知）
)

// EventCardUpdated 是 event.push 的 kind：应用更新了已发出的卡片，d 为 OpenCardUpdatedEvent。
const EventCardUpdated = "card_updated"

// 开放接口和应用管理的错误码，HTTP 状态和含义见 docs/api/open.md「错误码」和 docs/api/http/apps.md。
// 通用的 invalid_request、unauthorized、not_found、rate_limited 等见 codes.go。
const (
	CodeOpenInvalidCredentials  = "invalid_credentials"   // 401 app_id 或 app_secret 不对，或轮换前的旧 secret 已超过 24 小时
	CodeOpenAppDisabled         = "app_disabled"          // 403 应用已停用
	CodeOpenScopeRequired       = "scope_required"        // 403 应用没有接口需要的权限范围，msg 写出缺的权限
	CodeOpenReceiverNotAllowed  = "receiver_not_allowed"  // 403 接收人不存在、已停用或不在可见范围；或群不在可发消息的群里、已解散
	CodeOpenMessageRecalled     = "message_recalled"      // 409 卡片已撤回，不能更新
	CodeOpenReceiverRateLimited = "receiver_rate_limited" // 429 同一人或同一群 1 分钟内收到本应用的消息已达上限
	CodeOpenAppIDTaken          = "app_id_taken"          // 409 后台登记应用时自定义的 app_id 已被使用
)

// ---- 开放接口 /open/v1 ----

// OpenError 是 /open/v1 的失败响应体：平铺的 {code, msg, request_id}，没有 err 外层和 details。
type OpenError struct {
	// Code 是错误码，调用方只按它判断。
	Code string `json:"code"`
	// Msg 是中文短句，可以直接写进调用方日志。
	Msg string `json:"msg"`
	// RequestID 是服务端为本次 HTTP 请求生成的编号，与响应头 X-Request-Id 相同；不是发消息请求里的幂等键。
	RequestID string `json:"request_id"`
}

// OpenTokenRequest 是 POST /open/v1/auth/token 的请求。
type OpenTokenRequest struct {
	// AppID 是应用 ID（凭证）。
	AppID string `json:"app_id"`
	// AppSecret 是应用密钥，以 sk_ 开头。
	AppSecret string `json:"app_secret"`
}

// OpenTokenResponse 是换令牌的结果。
type OpenTokenResponse struct {
	// AccessToken 是访问令牌，以 oat_ 开头的随机串，不是 JWT。
	AccessToken string `json:"access_token"`
	// TokenType 固定为 Bearer。
	TokenType string `json:"token_type"`
	// ExpiresIn 是有效时间，秒（7200）。
	ExpiresIn int `json:"expires_in"`
}

// OpenReceiver 是发消息的接收方。
type OpenReceiver struct {
	// Type 是 user 或 group。
	Type string `json:"type"`
	// ID 是用户 ID（user）或群的会话 ID（group）。
	ID int64 `json:"id"`
}

// OpenSendRequest 是 POST /open/v1/messages 的请求。
type OpenSendRequest struct {
	// RequestID 是幂等键，调用方生成，同一应用内唯一，1–64 个字符；用同一个值重试返回第一次的结果。
	RequestID string `json:"request_id"`
	// To 是接收方。
	To OpenReceiver `json:"to"`
	// Kind 是消息类型：text、markdown、link、image、file、card。
	Kind string `json:"kind"`
	// Content 是消息内容，结构随 Kind（TextContent、MarkdownContent 等，见 message.go），应用发送时的限制见 docs/api/open.md。
	Content json.RawMessage `json:"content" tstype:"unknown"`
}

// OpenSendResponse 是发消息的结果；新发出时 HTTP 201，重复请求时 200。
type OpenSendResponse struct {
	// MessageID 是消息 ID（UUIDv7，服务端生成）。
	MessageID string `json:"message_id"`
	// ConvID 是消息所在会话：发给个人时是用户与本应用之间的会话（类型 app），发给群时是群的会话 ID。
	ConvID int64 `json:"conv_id"`
	// Seq 是会话内序号。
	Seq int64 `json:"seq"`
	// CreatedAt 是入库时间。
	CreatedAt time.Time `json:"created_at"`
	// Duplicate 为 true 表示这是重复请求，返回的是第一次的结果。
	Duplicate bool `json:"duplicate"`
}

// OpenRecallResponse 是 POST /open/v1/messages/{message_id}/recall 的结果。
type OpenRecallResponse struct {
	// MessageID 是被撤回的消息 ID。
	MessageID string `json:"message_id"`
	// RecalledAt 是撤回时间。
	RecalledAt time.Time `json:"recalled_at"`
}

// OpenCardUpdateRequest 是 PUT /open/v1/cards/{message_id} 的请求：用新内容整体替换卡片。
type OpenCardUpdateRequest struct {
	// Card 是新的卡片内容。
	Card CardContent `json:"card"`
}

// OpenCardUpdateResponse 是更新卡片的结果。
type OpenCardUpdateResponse struct {
	// MessageID 是卡片消息 ID。
	MessageID string `json:"message_id"`
	// UpdatedAt 是更新时间。
	UpdatedAt time.Time `json:"updated_at"`
}

// OpenCardUpdatedEvent 是 event.push（kind = card_updated）的 d：卡片更新后推给会话全部成员的在线终端。
type OpenCardUpdatedEvent struct {
	// Kind 固定为 card_updated。
	Kind string `json:"kind"`
	// ConvID 是会话 ID。
	ConvID int64 `json:"conv_id"`
	// MsgID 是被更新的卡片消息 ID。
	MsgID string `json:"msg_id"`
	// Seq 是该消息的序号，不变。
	Seq int64 `json:"seq"`
	// Content 是更新后的完整卡片内容，客户端整体替换。
	Content CardContent `json:"content"`
	// UpdatedAt 是更新时间。
	UpdatedAt time.Time `json:"updated_at"`
}

// OpenDept 是开放接口返回的部门。
type OpenDept struct {
	// ID 是部门 ID。
	ID int64 `json:"id"`
	// Name 是部门名称。
	Name string `json:"name"`
	// ParentID 是上级部门 ID，顶级部门为 null；上级不在返回列表里时调用方按顶级处理。
	ParentID *int64 `json:"parent_id"`
	// Sort 是同级排序，小的在前。
	Sort int `json:"sort"`
}

// OpenDeptsResponse 是 GET /open/v1/contacts/departments 的结果，不分页。
type OpenDeptsResponse struct {
	// Items 是可见范围内的部门。
	Items []OpenDept `json:"items"`
}

// OpenUserDept 是人员所属的一个部门。
type OpenUserDept struct {
	// ID 是部门 ID。
	ID int64 `json:"id"`
	// Name 是部门名称。
	Name string `json:"name"`
	// IsPrimary 表示是否主部门。
	IsPrimary bool `json:"is_primary"`
}

// OpenContactUser 是开放接口返回的人员，只有姓名、部门、工号。
type OpenContactUser struct {
	// UserID 是用户 ID，发消息时用。
	UserID int64 `json:"user_id"`
	// Name 是姓名。
	Name string `json:"name"`
	// EmployeeNo 是工号。
	EmployeeNo string `json:"employee_no"`
	// Depts 是所属部门，只列可见范围内的。
	Depts []OpenUserDept `json:"depts"`
}

// OpenContactUsersQuery 是 GET /open/v1/contacts/users 的查询参数。
type OpenContactUsersQuery struct {
	// DeptID 只查这个部门的人员；不传查可见范围内全部人员。
	DeptID int64 `json:"dept_id,omitempty" form:"dept_id"`
	// Recursive 为 true 时含下级部门的人员。
	Recursive bool `json:"recursive,omitempty" form:"recursive"`
	// Limit 默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// OpenContactUsersResponse 是人员列表。
type OpenContactUsersResponse struct {
	// Items 是人员。
	Items []OpenContactUser `json:"items"`
	// NextCursor 为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// OpenResolveRequest 是 POST /open/v1/contacts/users/resolve 的请求。
type OpenResolveRequest struct {
	// IDType 是 employee_no、mobile 或 email。
	IDType string `json:"id_type"`
	// Values 是要换的值，1–100 个。
	Values []string `json:"values"`
}

// OpenResolveItem 是一个值的换算结果。
type OpenResolveItem struct {
	// Value 是请求里的值。
	Value string `json:"value"`
	// UserID 是对应的用户 ID；找不到、已停用、不在可见范围内或被“人员隐藏”规则隐藏时为 null，不区分原因。
	UserID *int64 `json:"user_id"`
}

// OpenResolveResponse 是换 user_id 的结果，与请求的 values 一一对应、顺序相同。
type OpenResolveResponse struct {
	// Items 是换算结果。
	Items []OpenResolveItem `json:"items"`
}

// OpenFileUploadResponse 是 POST /open/v1/files（multipart/form-data）的结果，HTTP 201。
type OpenFileUploadResponse struct {
	// FileID 是文件 ID，发 image、file、link 消息时引用。
	FileID int64 `json:"file_id"`
	// Name 是文件名。
	Name string `json:"name"`
	// Size 是字节数。
	Size int64 `json:"size"`
	// Mime 是 MIME 类型。
	Mime string `json:"mime"`
}

// ---- 后台应用管理 /api/v1/admin/apps（只有系统管理员） ----

// OpenAppRef 是引用一个应用时的最小信息。
type OpenAppRef struct {
	// ID 是应用的数字 ID。
	ID int64 `json:"id"`
	// Name 是应用名称。
	Name string `json:"name"`
}

// OpenGroupRef 是引用一个群时的最小信息。
type OpenGroupRef struct {
	// ID 是群的会话 ID。
	ID int64 `json:"id"`
	// Name 是群名称。
	Name string `json:"name"`
}

// OpenVisibleScope 是应用的可见范围，也是单点登录的可登录范围。
type OpenVisibleScope struct {
	// All 为 true 表示全部人员，此时忽略 DeptIDs、UserIDs。
	All bool `json:"all"`
	// DeptIDs 是部门 ID，含它的全部下级部门；一人属多个部门时任一部门在范围内即可。
	DeptIDs []int64 `json:"dept_ids"`
	// UserIDs 是单独加入的人员。
	UserIDs []int64 `json:"user_ids"`
	// Depts 只在响应里出现（可以是空数组）：DeptIDs 对应的部门；请求里不传。
	Depts *[]DeptRef `json:"depts,omitempty"`
	// Users 只在响应里出现（可以是空数组）：UserIDs 对应的人员；请求里不传。
	Users *[]UserRef `json:"users,omitempty"`
}

// OpenApp 是后台看到的应用，列表和详情相同。本系统自带的应用不在后台出现。
type OpenApp struct {
	// ID 是应用的数字 ID；消息里应用的 sender_id、工作台、调用记录都用它。
	ID int64 `json:"id"`
	// AppID 是应用 ID（凭证），也是 OIDC 的 client_id；创建后不能改。
	AppID string `json:"app_id"`
	// Name 是名称，最多 32 字，不能重名。
	Name string `json:"name"`
	// IconURL 是图标地址；没有图标时不出现。
	IconURL string `json:"icon_url,omitempty"`
	// Desc 是给员工看的说明，最多 64 字。
	Desc string `json:"desc"`
	// Contact 是对接方，最多 64 字。
	Contact string `json:"contact"`
	// Kinds 是类型（server、sso），由权限范围算出，只读。
	Kinds []string `json:"kinds"`
	// Scopes 是权限范围。
	Scopes []string `json:"scopes"`
	// VisibleScope 是可见范围，也是单点登录的可登录范围。
	VisibleScope OpenVisibleScope `json:"visible_scope"`
	// GroupIDs 是可发消息的群（会话 ID），只有 msg:send 时可设。
	GroupIDs []int64 `json:"group_ids"`
	// Groups 是 GroupIDs 对应的群，只在响应里出现。
	Groups []OpenGroupRef `json:"groups"`
	// IPAllowlist 是 IP 白名单（IP 或 CIDR），有服务端权限时必填。
	IPAllowlist []string `json:"ip_allowlist"`
	// RedirectURIs 是登录回跳地址（OIDC redirect_uri 或 CAS service），必须是 https。
	RedirectURIs []string `json:"redirect_uris"`
	// LogoutURL 是单点退出地址，必须是 https；为空不发退出通知。
	LogoutURL string `json:"logout_url"`
	// HomeURL 是工作台首页地址，必须是 https；填了且有 sso:login 时出现在工作台。
	HomeURL string `json:"home_url"`
	// SSOProtocol 是单点登录协议：oidc 或 cas；没有 sso:login 时为空。
	SSOProtocol string `json:"sso_protocol"`
	// OIDCPublicClient 为 true 表示没有后端的系统：不用 secret，必须用 PKCE。
	OIDCPublicClient bool `json:"oidc_public_client"`
	// Status 是 active 或 disabled。
	Status string `json:"status"`
	// SecretLast4 是当前 secret 的末 4 位，用于核对。
	SecretLast4 string `json:"secret_last4"`
	// OldSecretExpiresAt 是轮换后旧 secret 的失效时间；没有旧 secret 时为 null。
	OldSecretExpiresAt *time.Time `json:"old_secret_expires_at"`
	// CreatedBy 是登记人。
	CreatedBy UserRef `json:"created_by"`
	// CreatedAt 是登记时间。
	CreatedAt time.Time `json:"created_at"`
	// UpdatedAt 是最近修改时间。
	UpdatedAt time.Time `json:"updated_at"`
	// DisabledAt 是停用时间，启用状态为 null。
	DisabledAt *time.Time `json:"disabled_at"`
	// LastCalledAt 是最近一次调用开放接口或单点登录的时间。
	LastCalledAt *time.Time `json:"last_called_at"`
}

// OpenAppListResponse 是 GET /api/v1/admin/apps 的结果，不分页。
type OpenAppListResponse struct {
	// Items 是应用，按登记时间倒序。
	Items []OpenApp `json:"items"`
}

// OpenAppCreateRequest 是 POST /api/v1/admin/apps 的请求。
type OpenAppCreateRequest struct {
	// AppID 是自定义应用 ID（3–32 个小写字母、数字或连字符，以字母开头）；不填由服务端生成。
	AppID string `json:"app_id,omitempty"`
	// Name 是名称。
	Name string `json:"name"`
	// Desc 是说明。
	Desc string `json:"desc,omitempty"`
	// Contact 是对接方。
	Contact string `json:"contact,omitempty"`
	// Scopes 是权限范围，至少一个。
	Scopes []string `json:"scopes"`
	// VisibleScope 是可见范围；有 msg:send、contact:read 或 sso:login 时不能为空。
	VisibleScope *OpenVisibleScope `json:"visible_scope,omitempty"`
	// GroupIDs 是可发消息的群。
	GroupIDs []int64 `json:"group_ids,omitempty"`
	// IPAllowlist 是 IP 白名单。
	IPAllowlist []string `json:"ip_allowlist,omitempty"`
	// RedirectURIs 是登录回跳地址。
	RedirectURIs []string `json:"redirect_uris,omitempty"`
	// LogoutURL 是单点退出地址。
	LogoutURL string `json:"logout_url,omitempty"`
	// HomeURL 是工作台首页地址。
	HomeURL string `json:"home_url,omitempty"`
	// SSOProtocol 是 oidc 或 cas。
	SSOProtocol string `json:"sso_protocol,omitempty"`
	// OIDCPublicClient 表示没有后端的系统。
	OIDCPublicClient bool `json:"oidc_public_client,omitempty"`
}

// OpenAppCreateResponse 是登记应用的结果，HTTP 201。
type OpenAppCreateResponse struct {
	// App 是新的应用。
	App OpenApp `json:"app"`
	// AppSecret 是应用密钥，只在这次响应里出现，之后不能再查看。
	AppSecret string `json:"app_secret"`
}

// OpenAppUpdateRequest 是 PATCH /api/v1/admin/apps/{id} 的请求，只改出现的字段；app_id 不能改。
type OpenAppUpdateRequest struct {
	// Name 是名称。
	Name *string `json:"name,omitempty"`
	// Desc 是说明。
	Desc *string `json:"desc,omitempty"`
	// Contact 是对接方。
	Contact *string `json:"contact,omitempty"`
	// Scopes 是权限范围。
	Scopes *[]string `json:"scopes,omitempty"`
	// VisibleScope 是可见范围（整体替换）。
	VisibleScope *OpenVisibleScope `json:"visible_scope,omitempty"`
	// GroupIDs 是可发消息的群（整体替换）。
	GroupIDs *[]int64 `json:"group_ids,omitempty"`
	// IPAllowlist 是 IP 白名单（整体替换）。
	IPAllowlist *[]string `json:"ip_allowlist,omitempty"`
	// RedirectURIs 是登录回跳地址（整体替换）。
	RedirectURIs *[]string `json:"redirect_uris,omitempty"`
	// LogoutURL 是单点退出地址。
	LogoutURL *string `json:"logout_url,omitempty"`
	// HomeURL 是工作台首页地址。
	HomeURL *string `json:"home_url,omitempty"`
	// SSOProtocol 是 oidc 或 cas。
	SSOProtocol *string `json:"sso_protocol,omitempty"`
	// OIDCPublicClient 表示没有后端的系统。
	OIDCPublicClient *bool `json:"oidc_public_client,omitempty"`
}

// OpenAppRotateSecretResponse 是 POST /api/v1/admin/apps/{id}/rotate-secret 的结果。
type OpenAppRotateSecretResponse struct {
	// AppSecret 是新 secret，只在这次响应里出现。
	AppSecret string `json:"app_secret"`
	// OldSecretExpiresAt 是旧 secret 的失效时间（现在起 24 小时）。
	OldSecretExpiresAt time.Time `json:"old_secret_expires_at"`
}

// OpenAppIconResponse 是 PUT /api/v1/admin/apps/{id}/icon 的结果。
type OpenAppIconResponse struct {
	// IconURL 是新的图标地址，带版本参数。
	IconURL string `json:"icon_url"`
}

// OpenGroupOptionsQuery 是 GET /api/v1/admin/apps/group-options 的查询参数。
type OpenGroupOptionsQuery struct {
	// Q 是群名关键字，1–32 字。
	Q string `json:"q" form:"q"`
	// Limit 默认 20，最大 50。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// OpenGroupOption 是选“可发消息的群”时的候选群。
type OpenGroupOption struct {
	// ID 是群的会话 ID。
	ID int64 `json:"id"`
	// Name 是群名称。
	Name string `json:"name"`
	// MemberCount 是成员人数。
	MemberCount int `json:"member_count"`
}

// OpenGroupOptionsResponse 是候选群列表。
type OpenGroupOptionsResponse struct {
	// Items 是未解散的群聊。
	Items []OpenGroupOption `json:"items"`
}

// OpenCallsQuery 是 GET /api/v1/admin/apps/calls 的查询参数。
type OpenCallsQuery struct {
	// From 是开始时间（含）；From、To 都不传时为最近 24 小时，最早 90 天前。
	From *time.Time `json:"from,omitempty" form:"from"`
	// To 是结束时间（不含），不传为现在。
	To *time.Time `json:"to,omitempty" form:"to"`
	// AppID 是应用的数字 ID。
	AppID int64 `json:"app_id,omitempty" form:"app_id"`
	// Result 是 success 或 failed（含 rejected、retrying）。
	Result string `json:"result,omitempty" form:"result"`
	// Limit 默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// OpenCallRecord 是一条调用记录（开放接口调用、单点登录、单点退出通知），从操作日志读出，只有元数据，不含消息内容。
type OpenCallRecord struct {
	// ID 是对应操作日志的 ID；单点退出通知的多次尝试合并为一条，取第一次尝试的。
	ID int64 `json:"id"`
	// At 是时间。
	At time.Time `json:"at"`
	// App 是应用。
	App OpenAppRef `json:"app"`
	// Event 是事件，见 OpenCallEvent* 常量。
	Event string `json:"event"`
	// Summary 是摘要，例如“发消息给群 · 监控告警群”。
	Summary string `json:"summary"`
	// Result 是 success、failed、rejected 或 retrying；单点退出通知为最近一次尝试的结果。
	Result string `json:"result"`
	// Attempts 是尝试次数；单点退出通知的多次重试合并为一条。
	Attempts int `json:"attempts"`
	// CanRetry 为 true 时可以“立即重发”，只有失败的单点退出通知。
	CanRetry bool `json:"can_retry"`
	// ErrorCode 是失败时的错误码；成功时不出现。
	ErrorCode string `json:"error_code,omitempty"`
	// IP 是来源 IP；单点退出通知为空。
	IP string `json:"ip"`
	// RequestID 是开放接口的请求编号（X-Request-Id），没有时不出现。
	RequestID string `json:"request_id,omitempty"`
	// HTTPStatus 是返回的或退出通知收到的 HTTP 状态，没有时不出现。
	HTTPStatus int `json:"http_status,omitempty"`
	// LatencyMS 是耗时，毫秒。
	LatencyMS int `json:"latency_ms"`
}

// OpenCallsResponse 是调用记录列表。
type OpenCallsResponse struct {
	// Items 是调用记录，按时间倒序。
	Items []OpenCallRecord `json:"items"`
	// NextCursor 为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
	// Total 是符合条件的总条数。
	Total int `json:"total"`
	// Failed 是其中未成功的条数。
	Failed int `json:"failed"`
}

// ---- 应用信息 /api/v1/apps（已登录用户） ----

// OpenLookupQuery 是 GET /api/v1/apps/lookup 的查询参数，重复参数传多个 ID。
type OpenLookupQuery struct {
	// AppIDs 是应用的数字 ID（消息的 sender_id），最多 100 个。
	AppIDs []int64 `json:"app_ids,omitempty" form:"app_ids"`
	// RobotIDs 是机器人 ID，最多 100 个。
	RobotIDs []int64 `json:"robot_ids,omitempty" form:"robot_ids"`
}

// OpenAppProfile 是显示应用消息和应用信息面板用的应用信息。
type OpenAppProfile struct {
	// ID 是应用的数字 ID。
	ID int64 `json:"id"`
	// Name 是名称。
	Name string `json:"name"`
	// IconURL 是图标地址；没有时不出现，客户端显示名称首字。
	IconURL string `json:"icon_url,omitempty"`
	// Desc 是说明。
	Desc string `json:"desc"`
	// Builtin 为 true 表示本系统自带的应用（如 AI 助手）。
	Builtin bool `json:"builtin"`
	// CanDo 是“能做什么”的短句。
	CanDo []string `json:"can_do"`
	// CannotDo 是“不能做什么”的短句。
	CannotDo []string `json:"cannot_do"`
	// Status 是 active 或 disabled。
	Status string `json:"status"`
}

// OpenLookupResponse 是按 ID 批量查应用和机器人的结果；不存在或无权查看的 ID 不返回。
type OpenLookupResponse struct {
	// Apps 是应用信息。
	Apps []OpenAppProfile `json:"apps"`
	// Robots 是机器人信息，只含当前用户所在或曾在的群里的。
	Robots []RobotProfile `json:"robots"`
}
