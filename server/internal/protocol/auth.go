package protocol

import "time"

// 登录、令牌、本人终端、改密和自助注册的请求与响应，规则、错误码和示例见 docs/api/http/auth.md。
// 强制下线的 event.push（kind 为 kicked）见 docs/api/ws.md，不在本文件。

// auth 模块的错误码，HTTP 状态和 details 见 docs/api/http/auth.md。
const (
	CodeAuthWrongPassword        = "wrong_password"        // 401 工号或密码错误；details 见 AuthAttemptsDetails
	CodeAuthAccountLocked        = "account_locked"        // 403 连续输错已锁定；details 见 AuthLockedDetails
	CodeAuthRegistrationPending  = "registration_pending"  // 403 注册申请还在审核中
	CodeAuthRegistrationRejected = "registration_rejected" // 403 注册申请被退回；details 见 AuthRejectedDetails
	CodeAuthAccountDisabled      = "account_disabled"      // 403 账号已停用
	CodeAuthDeviceLimitReached   = "device_limit_reached"  // 403 同类终端已达上限且管理员设为拒绝新登录；details 见 AuthDeviceLimitDetails
	CodeAuthWrongOldPassword     = "wrong_old_password"    // 400 修改密码时当前密码不对；details 见 AuthAttemptsDetails
	CodeAuthWeakPassword         = "weak_password"         // 400 新密码不符合规则；details 见 AuthWeakPasswordDetails
	CodeAuthUsernameTaken        = "username_taken"        // 409 该工号已有账号或已有注册申请
	CodeAuthAlreadyApproved      = "already_approved"      // 409 注册申请已通过，不能再修改
)

// 终端类别：终端数上限按类别计算（AuthDeviceLimit.Class、AuthDeviceLimitDetails.DeviceClass）。
const (
	AuthDeviceClassWindows = "windows" // Windows 桌面端
	AuthDeviceClassWeb     = "web"     // 浏览器端，同一浏览器里的聊天页和管理后台算同一个终端
	AuthDeviceClassMobile  = "mobile"  // 手机：安卓 App 和鸿蒙 App 共用一个名额
)

// 超过终端数上限时的处理（AuthDeviceListResponse.OnExceed），由管理员在后台设置。
const (
	AuthOnExceedKickOldest = "kick_oldest" // 新登录生效，同类最早登录的终端被挤下线（默认）
	AuthOnExceedReject     = "reject"      // 拒绝新登录，返回 device_limit_reached
)

// 管理角色（AuthRole.Role），对应 user_roles.role。只有这两种，没有审计员。
const (
	AuthRoleSysadmin  = "sysadmin"   // 系统管理员
	AuthRoleDeptAdmin = "dept_admin" // 部门管理员，AuthRole.Dept 为被任命的部门，管理范围含其全部下级部门
)

// 密码规则（AuthPasswordPolicy.Rules、AuthWeakPasswordDetails.FailedRules）。
const (
	AuthPwRuleMinLength   = "min_length"   // 长度不少于 min_length
	AuthPwRuleUpperLower  = "upper_lower"  // 同时包含大写和小写字母
	AuthPwRuleDigit       = "digit"        // 包含数字
	AuthPwRuleCharClasses = "char_classes" // 大写、小写、数字、符号四类中至少包含 min_char_classes 类
	AuthPwRuleNotUsername = "not_username" // 不能与工号相同
)

// 注册申请状态（AuthRegistration.Status）。
const (
	AuthRegStatusPending  = "pending"  // 审核中
	AuthRegStatusApproved = "approved" // 已通过，可以登录
	AuthRegStatusRejected = "rejected" // 已退回，可按原因修改后重新提交
)

// AuthLoginDevice 是登录时上报的终端信息。
type AuthLoginDevice struct {
	// Platform 是终端类型：windows、web、android、harmony（见 common.go）。
	Platform string `json:"platform"`
	// ID 是本机上次登录得到的设备 ID；属于同一账号、同一终端类型时沿用，否则服务端新建设备。
	ID string `json:"id,omitempty"`
	// Name 是终端名称，例如计算机名、浏览器名或手机型号，最多 64 字。
	Name string `json:"name,omitempty"`
	// OtherIDs 是本机还存着的、别的账号登录时得到的设备 ID，最多 AuthOtherDevicesMax 个；其中有已下达远程擦除的，登录返回 device_wiped。
	OtherIDs []string `json:"other_ids,omitempty"`
}

// AuthOtherDevicesMax 是一次登录、刷新最多上报几个别的账号的设备 ID。
const AuthOtherDevicesMax = 20

// AuthLoginRequest 是 POST /api/v1/auth/login 的请求体。
type AuthLoginRequest struct {
	// Username 是工号，即登录账号。
	Username string `json:"username"`
	// Password 是密码。
	Password string `json:"password"`
	// Device 是本终端的信息。
	Device AuthLoginDevice `json:"device"`
}

// AuthUser 是登录响应里的当前用户。
type AuthUser struct {
	// ID 是用户 ID。
	ID int64 `json:"id"`
	// Username 是工号。
	Username string `json:"username"`
	// DisplayName 是姓名。
	DisplayName string `json:"display_name"`
}

// AuthLoginResponse 是登录成功的响应。
type AuthLoginResponse struct {
	// AccessToken 是访问令牌，以 at_ 开头，客户端不解析。
	AccessToken string `json:"access_token"`
	// AccessExpiresIn 是访问令牌剩余有效时间，秒（7200）。
	AccessExpiresIn int `json:"access_expires_in"`
	// RefreshToken 是刷新令牌，只有桌面端和手机端在响应体里返回；浏览器端经 Set-Cookie: im_rt 下发。
	RefreshToken string `json:"refresh_token,omitempty"`
	// RefreshExpiresIn 是刷新令牌剩余有效时间，秒。
	RefreshExpiresIn int `json:"refresh_expires_in"`
	// DeviceID 是设备 ID，客户端保存，下次登录和建连时带上。
	DeviceID string `json:"device_id"`
	// MustChangePassword 为 true 时必须先修改密码。
	MustChangePassword bool `json:"must_change_password"`
	// User 是当前用户。
	User AuthUser `json:"user"`
}

// AuthRefreshRequest 是 POST /api/v1/auth/refresh 的请求体。
// 浏览器端不带请求体（刷新令牌在 Cookie 里）；桌面端和手机端两个字段都必填。
type AuthRefreshRequest struct {
	// RefreshToken 是刷新令牌。
	RefreshToken string `json:"refresh_token,omitempty"`
	// DeviceID 是设备 ID，须与刷新令牌绑定的一致。
	DeviceID string `json:"device_id,omitempty"`
	// OtherDeviceIDs 的含义同 AuthLoginDevice.OtherIDs。
	OtherDeviceIDs []string `json:"other_device_ids,omitempty"`
}

// AuthRefreshResponse 是刷新成功的响应。
type AuthRefreshResponse struct {
	// AccessToken 是新的访问令牌。
	AccessToken string `json:"access_token"`
	// AccessExpiresIn 是访问令牌剩余有效时间，秒。
	AccessExpiresIn int `json:"access_expires_in"`
	// RefreshToken 是换发的新刷新令牌，只有桌面端和手机端返回；浏览器端经 Set-Cookie 换发。
	RefreshToken string `json:"refresh_token,omitempty"`
	// RefreshExpiresIn 是新刷新令牌剩余有效时间，秒；滑动续期，总是从本次刷新起算 30 天。
	RefreshExpiresIn int `json:"refresh_expires_in"`
}

// AuthRole 是当前用户的一个管理角色。
type AuthRole struct {
	// Role 是角色：sysadmin、dept_admin。
	Role string `json:"role"`
	// Dept 是部门管理员被任命的部门（管理范围含其全部下级部门），只在 dept_admin 时出现。
	Dept *DeptRef `json:"dept,omitempty"`
}

// AuthMeResponse 是 GET /api/v1/auth/me 的响应：当前用户和管理角色。
type AuthMeResponse struct {
	// ID 是用户 ID。
	ID int64 `json:"id"`
	// Username 是工号。
	Username string `json:"username"`
	// DisplayName 是姓名。
	DisplayName string `json:"display_name"`
	// MustChangePassword 为 true 时必须先修改密码。
	MustChangePassword bool `json:"must_change_password"`
	// Roles 是管理角色；普通用户为空列表。管理后台据此决定显示哪些菜单。
	Roles []AuthRole `json:"roles"`
}

// AuthChangePasswordRequest 是 POST /api/v1/auth/password 的请求体。
type AuthChangePasswordRequest struct {
	// OldPassword 是当前密码。
	OldPassword string `json:"old_password"`
	// NewPassword 是新密码，按当前密码规则校验。
	NewPassword string `json:"new_password"`
}

// AuthPasswordPolicy 是 GET /api/v1/auth/password-policy 的响应：当前生效的密码规则。
type AuthPasswordPolicy struct {
	// MinLength 是最短长度。
	MinLength int `json:"min_length"`
	// Rules 是除长度外启用的规则：upper_lower、digit、char_classes、not_username。
	Rules []string `json:"rules"`
	// MinCharClasses 是 char_classes 要求的字符类数（2–4），只在启用 char_classes 时出现。
	MinCharClasses int `json:"min_char_classes,omitempty"`
}

// AuthDevice 是本人已登录的一个终端。
type AuthDevice struct {
	// ID 是设备 ID。
	ID string `json:"id"`
	// Platform 是终端类型：windows、web、android、harmony。
	Platform string `json:"platform"`
	// Name 是登录时上报的终端名称，例如计算机名、浏览器名或手机型号。
	Name string `json:"name,omitempty"`
	// ClientVersion 是最近一次建连时上报的客户端版本。
	ClientVersion string `json:"client_version,omitempty"`
	// IP 是最近一次登录或建连的来源 IP。
	IP string `json:"ip"`
	// LoggedInAt 是本次登录的时间。
	LoggedInAt time.Time `json:"logged_in_at"`
	// LastSeenAt 是最近一次在线的时间，从未建连时为 null。
	LastSeenAt *time.Time `json:"last_seen_at"`
	// Online 为 true 表示现在有 WebSocket 连接。
	Online bool `json:"online"`
	// Current 为 true 表示是发起本次请求的终端。
	Current bool `json:"current"`
}

// AuthDeviceLimit 是一类终端的数量上限。
type AuthDeviceLimit struct {
	// Class 是终端类别：windows、web、mobile。
	Class string `json:"class"`
	// Max 是每个账号最多同时登录的数量。
	Max int `json:"max"`
}

// AuthDeviceListResponse 是 GET /api/v1/auth/devices 的响应。
type AuthDeviceListResponse struct {
	// Items 是本人登录状态有效的终端，本终端在最前。
	Items []AuthDevice `json:"items"`
	// Limits 是各类终端的数量上限，供界面说明“每类设备只能登录一台”。
	Limits []AuthDeviceLimit `json:"limits"`
	// OnExceed 是超出上限时的处理：kick_oldest 或 reject。
	OnExceed string `json:"on_exceed"`
}

// AuthRegisterDept 是自助注册页可选的一个部门。
type AuthRegisterDept struct {
	// ID 是部门 ID。
	ID int64 `json:"id"`
	// Name 是部门名称。
	Name string `json:"name"`
	// ParentID 是上级部门 ID，顶级部门为 null。
	ParentID *int64 `json:"parent_id"`
}

// AuthRegisterDeptListResponse 是 GET /api/v1/auth/register/departments 的响应。
type AuthRegisterDeptListResponse struct {
	// Items 是可选的部门：启用中的部门隔离规则里的部门及其下级部门不列出。
	Items []AuthRegisterDept `json:"items"`
}

// AuthRegisterRequest 是注册申请的内容：POST /api/v1/auth/register 的请求体，
// 也是 PUT /api/v1/auth/register 里的 application。
type AuthRegisterRequest struct {
	// Name 是姓名，最多 32 字。
	Name string `json:"name"`
	// DeptID 是部门 ID，取自注册页的部门列表。
	DeptID int64 `json:"dept_id"`
	// Title 是职务，最多 32 字，可空。
	Title string `json:"title,omitempty"`
	// Username 是工号，即登录账号。
	Username string `json:"username"`
	// Phone 是手机号，11 位数字。
	Phone string `json:"phone"`
	// Password 是设置的密码：提交申请时必填；修改申请时可不填，不填则沿用原密码。
	Password string `json:"password,omitempty"`
	// Note 是申请说明，最多 200 字，可空。
	Note string `json:"note,omitempty"`
	// Platform 是提交申请的终端类型，供管理员审核时参考，可空。
	Platform string `json:"platform,omitempty"`
}

// AuthRegisterStatusRequest 是 POST /api/v1/auth/register/status 的请求体。
type AuthRegisterStatusRequest struct {
	// Username 是申请的工号。
	Username string `json:"username"`
	// Password 是申请时设置的密码。
	Password string `json:"password"`
}

// AuthReviewer 是注册申请的审核人。
type AuthReviewer struct {
	// Name 是审核人姓名。
	Name string `json:"name"`
	// Role 是审核人的角色：sysadmin 或 dept_admin。
	Role string `json:"role"`
}

// AuthRegistration 是注册申请的进度。
type AuthRegistration struct {
	// Status 是状态：pending、approved、rejected。
	Status string `json:"status"`
	// Username 是工号。
	Username string `json:"username"`
	// Name 是姓名。
	Name string `json:"name"`
	// DeptID 是申请的部门 ID。
	DeptID int64 `json:"dept_id"`
	// DeptName 是申请的部门名称。
	DeptName string `json:"dept_name"`
	// Title 是职务。
	Title string `json:"title,omitempty"`
	// Phone 是手机号。
	Phone string `json:"phone"`
	// Note 是申请说明。
	Note string `json:"note,omitempty"`
	// SubmittedAt 是提交时间；重新提交后为最近一次提交的时间。
	SubmittedAt time.Time `json:"submitted_at"`
	// ReviewedAt 是审核时间，未审核为 null。
	ReviewedAt *time.Time `json:"reviewed_at"`
	// Reviewer 是审核人，未审核为 null。
	Reviewer *AuthReviewer `json:"reviewer"`
	// RejectReason 是退回原因，只在 rejected 时有值，否则为 null。
	RejectReason *string `json:"reject_reason"`
}

// AuthRegisterUpdateRequest 是 PUT /api/v1/auth/register 的请求体。
type AuthRegisterUpdateRequest struct {
	// Username 是当前申请的工号。
	Username string `json:"username"`
	// Password 是申请时设置的密码。
	Password string `json:"password"`
	// Application 是修改后的完整申请；工号写错被退回时可以在这里改工号。
	Application AuthRegisterRequest `json:"application"`
}

// AuthAttemptsDetails 是 wrong_password、wrong_old_password 的 details。
type AuthAttemptsDetails struct {
	// RemainingAttempts 是锁定前还能再试的次数。
	RemainingAttempts int `json:"remaining_attempts"`
}

// AuthLockedDetails 是 account_locked 的 details。
type AuthLockedDetails struct {
	// LockedUntil 是解锁时间。
	LockedUntil time.Time `json:"locked_until"`
	// RetryAfter 是还需等待的秒数。
	RetryAfter int `json:"retry_after"`
}

// AuthRejectedDetails 是 registration_rejected 的 details。
type AuthRejectedDetails struct {
	// Reason 是退回原因。
	Reason string `json:"reason"`
}

// AuthWeakPasswordDetails 是 weak_password 的 details。
type AuthWeakPasswordDetails struct {
	// FailedRules 是没满足的规则：min_length、upper_lower、digit、char_classes、not_username。
	FailedRules []string `json:"failed_rules"`
	// MinLength 是当前要求的最短长度。
	MinLength int `json:"min_length"`
	// MinCharClasses 是当前要求的字符类数，只在启用 char_classes 时出现。
	MinCharClasses int `json:"min_char_classes,omitempty"`
}

// AuthDeviceLimitDetails 是 device_limit_reached 的 details。
type AuthDeviceLimitDetails struct {
	// DeviceClass 是达到上限的终端类别：windows、web、mobile。
	DeviceClass string `json:"device_class"`
	// Max 是该类终端的上限。
	Max int `json:"max"`
}
