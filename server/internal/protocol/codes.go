package protocol

// 通用错误码，HTTP 状态和含义见 docs/api/README.md「通用错误码」。
// 各模块自己的错误码定义在各自的协议文件里，并写进对应的接口文档。
const (
	CodeInvalidRequest         = "invalid_request"          // 400 参数缺失或格式不对
	CodeUnauthorized           = "unauthorized"             // 401 未带令牌，或令牌无效、过期
	CodePasswordChangeRequired = "password_change_required" // 403 必须先修改密码
	CodeForbidden              = "forbidden"                // 403 没有权限
	CodeNotFound               = "not_found"                // 404 资源或接口不存在
	CodeConflict               = "conflict"                 // 409 与现有数据冲突
	CodePayloadTooLarge        = "payload_too_large"        // 413 请求体超过上限
	CodeRateLimited            = "rate_limited"             // 429 请求过于频繁
	CodeInternal               = "internal"                 // 500 服务端内部错误
	CodeUnavailable            = "unavailable"              // 503 依赖的服务暂不可用
)

// 跨模块共用的业务错误码，含义见 docs/api/README.md「通用错误码」。
const (
	CodeNotMember          = "not_member"            // 403 不是该会话的成员，或已退出、被移出
	CodeFileTooLarge       = "file_too_large"        // 413 超过管理员设置的单文件大小上限
	CodeFileTypeNotAllowed = "file_type_not_allowed" // 400 文件类型被管理员禁止
	CodeFeatureDisabled    = "feature_disabled"      // 403 功能已被管理员关闭
	CodeSpaceReadOnly      = "space_readonly"        // 403 本人在这里只有只读权限（只读成员、群解散后的原群主、共享权限为 view），不能上传、修改
	CodeSpaceQuotaExceeded = "space_quota_exceeded"  // 409 文件库空间剩余容量不足
	CodeIPNotAllowed       = "ip_not_allowed"        // 403 来源 IP 不在允许范围：登录的允许网段、应用的 IP 白名单
	CodeRecallExpired      = "recall_expired"        // 403 超过撤回时限；details.limit_seconds 为时限（秒）
)
