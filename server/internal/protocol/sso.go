package protocol

import "time"

// 统一认证：OIDC（/.well-known、/oauth2）、CAS（/cas）、单点退出、统一登录页（/api/v1/sso）、
// 工作台免密打开（/sso/workbench）和后台统一认证设置（/api/v1/admin/sso）。
// 含义和规则见 docs/api/sso.md；后台见 docs/api/http/apps.md。
// OIDC、CAS 的字段名和错误格式按各自标准，不用本系统的 {"err": ...}；CAS 的 XML 响应只写在文档里。

// SSOCookieName 是浏览器单点登录会话的 Cookie 名（HttpOnly、Secure、SameSite=Lax、Path=/，Max-Age 为会话剩余有效秒数）。
// 统一登录页登录、浏览器端登录聊天（POST /api/v1/auth/login，platform 为 web）、工作台免密打开时下发；
// 浏览器端退出聊天（POST /api/v1/auth/logout）、/cas/logout 时清除。规则见 docs/api/sso.md「单点登录会话」。
const SSOCookieName = "im_sso"

// 接入系统的单点登录协议（OpenApp.SSOProtocol、SSOConnectedApp.Protocol）。
const (
	SSOProtocolOIDC = "oidc" // OpenID Connect 授权码流程
	SSOProtocolCAS  = "cas"  // CAS 2.0、3.0
)

// 登录请求的状态（SSORequestInfo.Status）。
const (
	SSORequestLoginRequired = "login_required" // 要输入工号和密码
	SSORequestAccessDenied  = "access_denied"  // 当前会话的账号不在该系统的可登录范围，显示“无权访问”
)

// 统一登录页地址上的 sso_error 参数：不能安全跳回接入系统时，服务端跳到 /login?sso_error=…。
const (
	SSOPageErrInvalidClient      = "invalid_client"       // client_id 不存在
	SSOPageErrInvalidRedirectURI = "invalid_redirect_uri" // 回跳地址不在白名单
	SSOPageErrAppUnavailable     = "app_unavailable"      // 应用已停用、没有 sso:login 或协议不符
)

// OAuth 2.0 / OIDC 的错误码（SSOOAuthError.Error，或跳回 redirect_uri 时的 error 参数）。
const (
	SSOOAuthErrInvalidRequest          = "invalid_request"           // 缺少或重复参数，PKCE 参数不对
	SSOOAuthErrInvalidClient           = "invalid_client"            // 客户端认证失败、应用已停用或 IP 不在白名单
	SSOOAuthErrInvalidGrant            = "invalid_grant"             // 授权码无效、过期、已使用，或 PKCE 校验失败
	SSOOAuthErrUnauthorizedClient      = "unauthorized_client"       // 应用没有 sso:login 或协议不是 oidc
	SSOOAuthErrUnsupportedGrantType    = "unsupported_grant_type"    // grant_type 不是 authorization_code
	SSOOAuthErrUnsupportedResponseType = "unsupported_response_type" // response_type 不是 code
	SSOOAuthErrInvalidScope            = "invalid_scope"             // scope 不含 openid
	SSOOAuthErrAccessDenied            = "access_denied"             // prompt=none 且不在可登录范围
	SSOOAuthErrLoginRequired           = "login_required"            // prompt=none 且没有有效会话
	SSOOAuthErrRequestNotSupported     = "request_not_supported"     // 带了 request 参数
	SSOOAuthErrRequestURINotSupported  = "request_uri_not_supported" // 带了 request_uri 参数
	SSOOAuthErrServerError             = "server_error"              // 服务端内部错误
	SSOOAuthErrInvalidToken            = "invalid_token"             // userinfo 的访问令牌无效（WWW-Authenticate 头里）
)

// CAS 票据校验失败的 code（cas:authenticationFailure 的 code 属性）。
const (
	SSOCASErrInvalidRequest = "INVALID_REQUEST" // 缺少 service 或 ticket
	SSOCASErrInvalidTicket  = "INVALID_TICKET"  // 票据不存在、过期、已使用
	SSOCASErrInvalidService = "INVALID_SERVICE" // service 与签发时不同、应用已停用或 IP 不在白名单
	SSOCASErrInternal       = "INTERNAL_ERROR"  // 服务端内部错误
)

// SSOBackchannelLogoutEvent 是 OIDC 后端退出令牌 events 里的事件名。
const SSOBackchannelLogoutEvent = "http://schemas.openid.net/event/backchannel-logout"

// 登录记录的事件（SSOLoginRecord.Event）。
const (
	SSOEventLogin        = "login"         // 单点登录
	SSOEventLogout       = "logout"        // 单点登录会话结束
	SSOEventLogoutNotify = "logout_notify" // 向接入系统发退出通知
)

// 登录方式（SSOLoginRecord.Method）。
const (
	SSOMethodPassword  = "password"  // 在统一登录页输入密码
	SSOMethodSession   = "session"   // 已有单点登录会话
	SSOMethodWorkbench = "workbench" // 从工作台免密打开
)

// 登录记录的结果（SSOLoginRecord.Result）。查询时的筛选值只用 success 和 failed。
const (
	SSOResultSuccess         = "success"          // 成功
	SSOResultFailed          = "failed"           // 查询筛选：除成功以外的全部
	SSOResultWrongPassword   = "wrong_password"   // 密码错误
	SSOResultAccountLocked   = "account_locked"   // 账号已锁定
	SSOResultAccountDisabled = "account_disabled" // 账号已停用
	SSOResultOutOfScope      = "out_of_scope"     // 不在可登录范围
	SSOResultAppUnavailable  = "app_unavailable"  // 应用已停用
	SSOResultWrongAccount    = "wrong_account"    // 密码对了，但不是接入系统用 id_token_hint 指定的账号
	SSOResultNotifyRetrying  = "notify_retrying"  // 退出通知失败，重试中
	SSOResultNotifyFailed    = "notify_failed"    // 退出通知失败
)

// 统一登录页接口（/api/v1/sso）的错误码；密码错误、锁定、停用等沿用 docs/api/http/auth.md 的错误码。
const (
	CodeSSORequestNotFound = "sso_request_not_found" // 404 登录请求不存在或已过期（10 分钟）
	CodeSSOAccessDenied    = "sso_access_denied"     // 403 不在该系统的可登录范围
	CodeSSOAppUnavailable  = "sso_app_unavailable"   // 403 接入系统已停用或没有开通单点登录
)

// SSOAccessDeniedDetails 是 sso_access_denied 的 details。
type SSOAccessDeniedDetails struct {
	// AppName 是接入系统的名称，用于统一登录页的提示。
	AppName string `json:"app_name"`
}

// ---- OIDC ----

// SSODiscovery 是 GET /.well-known/openid-configuration 的响应。
type SSODiscovery struct {
	// Issuer 是签发方，https://<服务器>。
	Issuer string `json:"issuer"`
	// AuthorizationEndpoint 是 /oauth2/authorize 的完整地址。
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	// TokenEndpoint 是 /oauth2/token 的完整地址。
	TokenEndpoint string `json:"token_endpoint"`
	// UserinfoEndpoint 是 /oauth2/userinfo 的完整地址。
	UserinfoEndpoint string `json:"userinfo_endpoint"`
	// JWKSURI 是 /oauth2/jwks 的完整地址。
	JWKSURI string `json:"jwks_uri"`
	// ResponseTypesSupported 固定为 ["code"]。
	ResponseTypesSupported []string `json:"response_types_supported"`
	// ResponseModesSupported 固定为 ["query"]。
	ResponseModesSupported []string `json:"response_modes_supported"`
	// GrantTypesSupported 固定为 ["authorization_code"]。
	GrantTypesSupported []string `json:"grant_types_supported"`
	// SubjectTypesSupported 固定为 ["public"]。
	SubjectTypesSupported []string `json:"subject_types_supported"`
	// IDTokenSigningAlgValuesSupported 固定为 ["RS256"]。
	IDTokenSigningAlgValuesSupported []string `json:"id_token_signing_alg_values_supported"`
	// ScopesSupported 是 ["openid", "profile"]。
	ScopesSupported []string `json:"scopes_supported"`
	// ClaimsSupported 是 id_token 和 userinfo 可能给出的声明。
	ClaimsSupported []string `json:"claims_supported"`
	// TokenEndpointAuthMethodsSupported 是 client_secret_basic、client_secret_post、none（没有后端的系统）。
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	// CodeChallengeMethodsSupported 固定为 ["S256"]。
	CodeChallengeMethodsSupported []string `json:"code_challenge_methods_supported"`
	// BackchannelLogoutSupported 为 true：支持后端退出通知。
	BackchannelLogoutSupported bool `json:"backchannel_logout_supported"`
	// BackchannelLogoutSessionSupported 为 true：退出令牌带 sid。
	BackchannelLogoutSessionSupported bool `json:"backchannel_logout_session_supported"`
	// RequestParameterSupported 为 false：不支持 request 参数。
	RequestParameterSupported bool `json:"request_parameter_supported"`
	// RequestURIParameterSupported 为 false：不支持 request_uri 参数（不写时按标准默认是支持）。
	RequestURIParameterSupported bool `json:"request_uri_parameter_supported"`
}

// SSOJWKS 是 GET /oauth2/jwks 的响应：当前密钥和 24 小时内的旧密钥。
type SSOJWKS struct {
	// Keys 是公钥列表。
	Keys []SSOJWK `json:"keys"`
}

// SSOJWK 是一个 RSA 公钥（RFC 7517）。
type SSOJWK struct {
	// Kty 固定为 RSA。
	Kty string `json:"kty"`
	// Use 固定为 sig。
	Use string `json:"use"`
	// Alg 固定为 RS256。
	Alg string `json:"alg"`
	// Kid 是密钥编号，如 k-20270111-01。
	Kid string `json:"kid"`
	// N 是模数，base64url。
	N string `json:"n"`
	// E 是公开指数，base64url。
	E string `json:"e"`
}

// SSOAuthorizeQuery 是 /oauth2/authorize 的参数（GET 查询参数，或 POST 表单）。
type SSOAuthorizeQuery struct {
	// ResponseType 固定为 code。
	ResponseType string `json:"response_type" form:"response_type"`
	// ClientID 是应用的 app_id。
	ClientID string `json:"client_id" form:"client_id"`
	// RedirectURI 必须与登记的某个回跳地址完全相同。
	RedirectURI string `json:"redirect_uri" form:"redirect_uri"`
	// Scope 必须含 openid；含 profile 时给姓名、工号、部门。
	Scope string `json:"scope" form:"scope"`
	// State 原样带回。
	State string `json:"state,omitempty" form:"state"`
	// Nonce 原样写进 id_token。
	Nonce string `json:"nonce,omitempty" form:"nonce"`
	// CodeChallenge 是 PKCE 的 BASE64URL(SHA256(code_verifier))，没有后端的系统必填。
	CodeChallenge string `json:"code_challenge,omitempty" form:"code_challenge"`
	// CodeChallengeMethod 只支持 S256。
	CodeChallengeMethod string `json:"code_challenge_method,omitempty" form:"code_challenge_method"`
	// Prompt 是 none 或 login，其他值忽略。
	Prompt string `json:"prompt,omitempty" form:"prompt"`
	// MaxAge 是秒；会话的登录时间早于它时要求重新输入密码。0 也有意义，所以用指针。
	MaxAge *int `json:"max_age,omitempty" form:"max_age"`
	// LoginHint 是预填的工号。
	LoginHint string `json:"login_hint,omitempty" form:"login_hint"`
}

// SSOTokenRequest 是 POST /oauth2/token 的表单（application/x-www-form-urlencoded）。
type SSOTokenRequest struct {
	// GrantType 固定为 authorization_code。
	GrantType string `json:"grant_type" form:"grant_type"`
	// Code 是授权码。
	Code string `json:"code" form:"code"`
	// RedirectURI 必须与申请授权码时相同。
	RedirectURI string `json:"redirect_uri" form:"redirect_uri"`
	// ClientID 在 client_secret_post 或没有后端的系统时必填。
	ClientID string `json:"client_id,omitempty" form:"client_id"`
	// ClientSecret 在 client_secret_post 时填；也可以用 HTTP Basic。
	ClientSecret string `json:"client_secret,omitempty" form:"client_secret"`
	// CodeVerifier 是 PKCE 原文，用了 PKCE 时必填。
	CodeVerifier string `json:"code_verifier,omitempty" form:"code_verifier"`
}

// SSOTokenResponse 是换令牌的结果（Cache-Control: no-store），不发刷新令牌。
type SSOTokenResponse struct {
	// AccessToken 是以 sat_ 开头的随机串，只能调 /oauth2/userinfo，10 分钟有效。
	AccessToken string `json:"access_token"`
	// TokenType 固定为 Bearer。
	TokenType string `json:"token_type"`
	// ExpiresIn 是访问令牌有效时间，秒。
	ExpiresIn int `json:"expires_in"`
	// IDToken 是 RS256 签名的 JWT，声明见 SSOIDTokenClaims。
	IDToken string `json:"id_token"`
	// Scope 是实际授予的范围，如 "openid profile"。
	Scope string `json:"scope"`
}

// SSOOAuthError 是 /oauth2/token 等接口失败时的响应体（OAuth 2.0 格式）。
type SSOOAuthError struct {
	// Error 是 OAuth 错误码，见 SSOOAuthErr* 常量。
	Error string `json:"error"`
	// ErrorDescription 是中文说明。
	ErrorDescription string `json:"error_description,omitempty"`
}

// SSODeptClaim 是 id_token、userinfo 里的一个部门。
type SSODeptClaim struct {
	// ID 是部门 ID。
	ID int64 `json:"id"`
	// Name 是部门名称。
	Name string `json:"name"`
	// IsPrimary 表示是否主部门。
	IsPrimary bool `json:"is_primary"`
}

// SSOUserInfo 是 /oauth2/userinfo 的响应；除 sub 外的声明只在 scope 含 profile 时给出。
type SSOUserInfo struct {
	// Sub 是用户 ID 的十进制字符串，永远不变。
	Sub string `json:"sub"`
	// Name 是姓名。
	Name string `json:"name,omitempty"`
	// PreferredUsername 是登录账号，即工号（users.username）。
	PreferredUsername string `json:"preferred_username,omitempty"`
	// EmployeeNo 是工号（users.employee_no）；普通账号与 PreferredUsername 相同，系统内置管理员没有工号，不给。
	EmployeeNo string `json:"employee_no,omitempty"`
	// DeptID 是主部门 ID；没有主部门时不给。
	DeptID int64 `json:"dept_id,omitempty"`
	// DeptName 是主部门名称。
	DeptName string `json:"dept_name,omitempty"`
	// Depts 是全部所属部门。
	Depts []SSODeptClaim `json:"depts,omitempty"`
}

// SSOIDTokenClaims 是 id_token 的声明。时间声明按 JWT 标准用 Unix 秒。
type SSOIDTokenClaims struct {
	// Iss 是签发方。
	Iss string `json:"iss"`
	// Sub 是用户 ID 的十进制字符串。
	Sub string `json:"sub"`
	// Aud 是接入系统的 client_id。
	Aud string `json:"aud"`
	// Exp 是过期时间（Unix 秒），签发后 10 分钟。
	Exp int64 `json:"exp"`
	// Iat 是签发时间（Unix 秒）。
	Iat int64 `json:"iat"`
	// AuthTime 是单点登录会话的登录时间（Unix 秒）：最近一次输入密码（统一登录页或浏览器端登录聊天）的时间，
	// 从工作台免密打开建立的会话为打开的时间。
	AuthTime int64 `json:"auth_time"`
	// Nonce 是授权请求里的 nonce，原样带回。
	Nonce string `json:"nonce,omitempty"`
	// Sid 是单点登录会话编号（不是 Cookie 值），单点退出时用。
	Sid string `json:"sid"`
	// AtHash 是访问令牌的哈希（OIDC 标准算法）。
	AtHash string `json:"at_hash,omitempty"`
	// Name 是姓名，profile 时给。
	Name string `json:"name,omitempty"`
	// PreferredUsername 是登录账号（工号），profile 时给。
	PreferredUsername string `json:"preferred_username,omitempty"`
	// EmployeeNo 是工号，profile 时给；系统内置管理员没有工号，不给。
	EmployeeNo string `json:"employee_no,omitempty"`
	// DeptID 是主部门 ID，profile 时给。
	DeptID int64 `json:"dept_id,omitempty"`
	// DeptName 是主部门名称，profile 时给。
	DeptName string `json:"dept_name,omitempty"`
	// Depts 是全部所属部门，profile 时给。
	Depts []SSODeptClaim `json:"depts,omitempty"`
}

// SSOLogoutTokenClaims 是 OIDC 后端退出通知里 logout_token 的声明（RS256 签名）。
type SSOLogoutTokenClaims struct {
	// Iss 是签发方。
	Iss string `json:"iss"`
	// Aud 是接入系统的 client_id。
	Aud string `json:"aud"`
	// Iat 是签发时间（Unix 秒）。
	Iat int64 `json:"iat"`
	// Exp 是过期时间（Unix 秒），签发后 2 分钟。
	Exp int64 `json:"exp"`
	// Jti 是随机编号，接收方据此去重。
	Jti string `json:"jti"`
	// Sub 是用户 ID 的十进制字符串。
	Sub string `json:"sub"`
	// Sid 是单点登录会话编号，与 id_token 的 sid 相同。
	Sid string `json:"sid"`
	// Events 固定为 {"http://schemas.openid.net/event/backchannel-logout": {}}。
	Events map[string]map[string]any `json:"events" tstype:"{ [key: string]: { [key: string]: unknown } }"`
}

// ---- CAS ----

// SSOCASLoginQuery 是 GET /cas/login 的查询参数。
type SSOCASLoginQuery struct {
	// Service 是登录后跳回的地址，去掉查询参数后必须与登记的回跳地址相同。
	Service string `json:"service,omitempty" form:"service"`
	// Renew 为 true 时即使有会话也要重新输入密码。
	Renew bool `json:"renew,omitempty" form:"renew"`
	// Gateway 为 true 时没有会话直接跳回 service，不显示登录页。
	Gateway bool `json:"gateway,omitempty" form:"gateway"`
}

// SSOCASValidateQuery 是 /cas/serviceValidate、/cas/p3/serviceValidate 的查询参数；响应是 CAS 标准 XML。
type SSOCASValidateQuery struct {
	// Service 必须与签发票据时的原文相同。
	Service string `json:"service" form:"service"`
	// Ticket 是 ST- 开头的票据，5 分钟有效、只能用一次。
	Ticket string `json:"ticket" form:"ticket"`
	// Renew 为 true 时只接受刚输入过密码签发的票据。
	Renew bool `json:"renew,omitempty" form:"renew"`
}

// SSOCASLogoutQuery 是 GET /cas/logout 的查询参数。
type SSOCASLogoutQuery struct {
	// Service 是退出后跳去的地址，在回跳地址白名单里才跳。
	Service string `json:"service,omitempty" form:"service"`
}

// ---- 工作台免密打开 ----

// SSOWorkbenchQuery 是 GET /sso/workbench 的查询参数，参数名以 docs/api/http/workbench.md 为准。
type SSOWorkbenchQuery struct {
	// Code 是一次性登录码，由工作台接口签发，只能用一次。
	Code string `json:"code" form:"code"`
	// AppID 是应用的数字 ID（apps.id），不是开放接口用的字符串 app_id。
	AppID int64 `json:"app_id" form:"app_id"`
}

// ---- 统一登录页 /api/v1/sso ----

// SSOAppBrief 是统一登录页显示的接入系统。
type SSOAppBrief struct {
	// ID 是应用的数字 ID。
	ID int64 `json:"id"`
	// Name 是接入系统名称。
	Name string `json:"name"`
	// IconURL 是图标地址，没有时不出现。
	IconURL string `json:"icon_url,omitempty"`
}

// SSORequestInfo 是 GET /api/v1/sso/requests/{req_id} 的结果。
type SSORequestInfo struct {
	// Status 是 login_required 或 access_denied。
	Status string `json:"status"`
	// App 是接入系统。
	App SSOAppBrief `json:"app"`
	// Protocol 是 oidc 或 cas。
	Protocol string `json:"protocol"`
	// LoginHint 是预填的工号，没有时不出现。
	LoginHint string `json:"login_hint,omitempty"`
	// User 只在 access_denied 时出现：当前会话的账号。
	User *UserRef `json:"user,omitempty"`
}

// SSOLoginRequest 是 POST /api/v1/sso/login 的请求。
type SSOLoginRequest struct {
	// ReqID 是登录请求 ID（页面地址里的 sso_req）。
	ReqID string `json:"req_id"`
	// Username 是工号。
	Username string `json:"username"`
	// Password 是密码。
	Password string `json:"password"`
}

// SSOLoginResponse 是统一登录页登录成功的结果；同时下发 im_sso Cookie。
type SSOLoginResponse struct {
	// RedirectURL 是接入系统的回跳地址，已带授权码或票据。
	RedirectURL string `json:"redirect_url"`
}

// ---- 后台 /api/v1/admin/sso（只有系统管理员） ----

// SSOSettings 是统一认证设置，GET 时在 SSOOverview 里，PUT /api/v1/admin/sso/settings 整体替换。
type SSOSettings struct {
	// SessionTTL 是单点登录会话有效期，秒：14400、28800（默认）、43200；浏览器端登录聊天建立的会话也按它。
	SessionTTL int `json:"session_ttl"`
	// IdleTimeout 是空闲超时，秒：1800、3600、7200（默认）、14400；不能大于 SessionTTL。
	IdleTimeout int `json:"idle_timeout"`
	// SLOEnabled 是单点退出开关：退出时通知已登录的接入系统。
	SLOEnabled bool `json:"slo_enabled"`
	// WorkbenchLoginEnabled 是“从工作台免密打开”开关。
	WorkbenchLoginEnabled bool `json:"workbench_login_enabled"`
}

// SSOKeyInfo 是一个签名密钥的信息，不含私钥。
type SSOKeyInfo struct {
	// Kid 是密钥编号。
	Kid string `json:"kid"`
	// Alg 固定为 RS256。
	Alg string `json:"alg"`
	// CreatedAt 是创建时间。
	CreatedAt time.Time `json:"created_at"`
	// ExpiresAt 只在旧密钥上出现：从 JWKS 删除的时间（轮换后 24 小时）。
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// SSOKeys 是签名密钥；POST /api/v1/admin/sso/keys/rotate 也返回它。
type SSOKeys struct {
	// Current 是当前用于签名的密钥。
	Current SSOKeyInfo `json:"current"`
	// Previous 是还在保留期的旧密钥，没有时为 null。
	Previous *SSOKeyInfo `json:"previous"`
}

// SSOLoginStats 是今日单点登录统计。
type SSOLoginStats struct {
	// Logins 是今日单点登录次数。
	Logins int `json:"logins"`
	// Rejected 是其中被拒绝的次数。
	Rejected int `json:"rejected"`
}

// SSOConnectedApp 是统一认证页“接入的系统”的一行。
type SSOConnectedApp struct {
	// App 是应用。
	App OpenAppRef `json:"app"`
	// IconURL 是图标地址，没有时不出现。
	IconURL string `json:"icon_url,omitempty"`
	// Protocol 是 oidc 或 cas。
	Protocol string `json:"protocol"`
	// ClientID 是 OIDC 的 client_id（即 app_id），CAS 时不出现。
	ClientID string `json:"client_id,omitempty"`
	// ServiceURL 是 CAS 的第一个回跳地址，OIDC 时不出现。
	ServiceURL string `json:"service_url,omitempty"`
	// VisibleScope 是可登录范围。
	VisibleScope OpenVisibleScope `json:"visible_scope"`
	// TodayLogins 是今日登录次数。
	TodayLogins int `json:"today_logins"`
	// Status 是 active 或 disabled。
	Status string `json:"status"`
}

// SSOOverview 是 GET /api/v1/admin/sso 的结果：统一认证页的全部数据。
type SSOOverview struct {
	// Issuer 是签发方。
	Issuer string `json:"issuer"`
	// DiscoveryURL 是 OIDC 发现地址。
	DiscoveryURL string `json:"discovery_url"`
	// CASURL 是 CAS 地址前缀。
	CASURL string `json:"cas_url"`
	// Settings 是会话与开关设置。
	Settings SSOSettings `json:"settings"`
	// Keys 是签名密钥。
	Keys SSOKeys `json:"keys"`
	// Today 是今日统计。
	Today SSOLoginStats `json:"today"`
	// Apps 是接入的系统（权限范围含 sso:login 的应用）。
	Apps []SSOConnectedApp `json:"apps"`
}

// SSOLoginsQuery 是 GET /api/v1/admin/sso/logins 的查询参数。
type SSOLoginsQuery struct {
	// From 是开始时间（含）；From、To 都不传时为最近 24 小时，最早 90 天前。
	From *time.Time `json:"from,omitempty" form:"from"`
	// To 是结束时间（不含），不传为现在。
	To *time.Time `json:"to,omitempty" form:"to"`
	// AppID 是应用的数字 ID。
	AppID int64 `json:"app_id,omitempty" form:"app_id"`
	// Result 是 success 或 failed。
	Result string `json:"result,omitempty" form:"result"`
	// Limit 默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// SSOLoginRecord 是一条登录、退出或退出通知的记录。
type SSOLoginRecord struct {
	// ID 是记录 ID。
	ID int64 `json:"id"`
	// At 是时间。
	At time.Time `json:"at"`
	// User 是用户；输入的工号不存在时为 null。
	User *UserRef `json:"user"`
	// Username 是输入的工号，User 为 null 时用它显示。
	Username string `json:"username"`
	// App 是接入系统；会话结束（logout）不是由某个接入系统发起时为 null。
	App *OpenAppRef `json:"app"`
	// Protocol 是 oidc 或 cas；App 为 null 时不出现。
	Protocol string `json:"protocol,omitempty"`
	// Event 是 login、logout 或 logout_notify。
	Event string `json:"event"`
	// Method 是登录方式：password、session、workbench；非登录事件不出现。
	Method string `json:"method,omitempty"`
	// Result 是结果，见 SSOResult* 常量。
	Result string `json:"result"`
	// IP 是员工浏览器的 IP；退出通知为空。
	IP string `json:"ip"`
}

// SSOLoginsResponse 是登录记录列表。
type SSOLoginsResponse struct {
	// Items 是记录，按时间倒序。
	Items []SSOLoginRecord `json:"items"`
	// NextCursor 为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
	// Total 是符合条件的总条数。
	Total int `json:"total"`
	// Rejected 是其中被拒绝和失败的条数。
	Rejected int `json:"rejected"`
}
