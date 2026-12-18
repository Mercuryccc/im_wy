package protocol

// 工作台接口（/api/v1/workbench）的请求和响应结构，含义、权限和示例见 docs/api/http/workbench.md。
// 一次性登录码的消费（GET /sso/workbench）见 docs/api/sso.md。

// 工作台应用的类型（WorkbenchApp.Kind）。
const (
	WorkbenchKindBuiltin = "builtin" // 本系统 V1 自带的功能
	WorkbenchKindSSO     = "sso"     // 已接入统一认证、放到工作台的系统
)

// 自带功能（WorkbenchApp.Key）。审批、考勤、运维工单、项目工单、待办是 V2 功能，V1 不返回。
const (
	WorkbenchBuiltinNotices = "notices" // 公告
	WorkbenchBuiltinSpaces  = "spaces"  // 文件库
	WorkbenchBuiltinAI      = "ai"      // AI 助手
)

// WorkbenchApp 是工作台“我的应用”里的一项。
type WorkbenchApp struct {
	// Kind 是类型：builtin、sso。
	Kind string `json:"kind"`
	// Key 是自带功能的标识：notices、spaces、ai；只有 builtin 有。
	Key string `json:"key,omitempty"`
	// AppID 是接入系统的应用 ID（apps.id，不是 OIDC 的 client_id）；只有 sso 有。
	AppID int64 `json:"app_id,omitempty"`
	// Name 是名称。
	Name string `json:"name"`
	// Desc 是一句话说明，可缺省。
	Desc string `json:"desc,omitempty"`
	// IconURL 是接入系统的图标地址（本服务器上的路径，见 docs/api/http/apps.md）；缺省时客户端显示名称首字。
	IconURL string `json:"icon_url,omitempty"`
	// HomeURL 是接入系统的首页；关闭免密打开时客户端直接打开它。只有 sso 有。
	HomeURL string `json:"home_url,omitempty"`
	// Available 为 false 表示当前不能用，例如 AI 助手没有可用的模型（由 ai 模块给出，见 docs/api/http/ai.md）。
	Available bool `json:"available"`
	// UnavailableMsg 是不能用时显示的说明。
	UnavailableMsg string `json:"unavailable_msg,omitempty"`
	// Badge 是角标数字，缺省为 0；V1 只有公告有（我的未读公告数）。
	Badge int `json:"badge,omitempty"`
}

// WorkbenchAppsResponse 是 GET /api/v1/workbench/apps 的响应。
type WorkbenchAppsResponse struct {
	// Items 是自带功能（固定顺序：公告、文件库、AI 助手）和当前用户有权登录的接入系统。
	Items []WorkbenchApp `json:"items"`
	// PasswordlessEnabled 是“从工作台免密打开”是否开启；为 false 时客户端直接打开 HomeURL。
	PasswordlessEnabled bool `json:"passwordless_enabled"`
}

// WorkbenchLoginCodeResponse 是 POST /api/v1/workbench/apps/{app_id}/login-code 的响应。
type WorkbenchLoginCodeResponse struct {
	// Code 是一次性登录码，以 wl_ 开头；只能用一次，客户端不保存、不解析。
	Code string `json:"code"`
	// OpenURL 是客户端要打开的地址：https://<服务器>/sso/workbench?code=<code>&app_id=<app_id>，原样打开。
	OpenURL string `json:"open_url"`
	// ExpiresIn 是剩余有效时间，秒。
	ExpiresIn int `json:"expires_in"`
}
