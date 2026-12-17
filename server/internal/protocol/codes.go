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
