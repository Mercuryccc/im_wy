package protocol

// 多个模块共用的小结构。字段含义见 docs/api/README.md「通用对象」。

// UserRef 是列表、消息、日志里引用一个用户时的最小信息。
// 需要更多资料（部门、职务、手机号等）时，按 id 查通讯录，见 docs/api/http/org.md。
type UserRef struct {
	// ID 是用户 ID。
	ID int64 `json:"id"`
	// DisplayName 是姓名。
	DisplayName string `json:"display_name"`
}

// DeptRef 是引用一个部门时的最小信息。
type DeptRef struct {
	// ID 是部门 ID。
	ID int64 `json:"id"`
	// Name 是部门名称。
	Name string `json:"name"`
}

// 终端类型（devices.platform），登录、终端列表、地址表都用这组值。
const (
	PlatformWindows = "windows" // Windows 桌面端
	PlatformWeb     = "web"     // 浏览器端
	PlatformAndroid = "android" // 安卓 App
	PlatformHarmony = "harmony" // 鸿蒙 App（ArkTS 原生版）
)

// 状态色（卡片状态、告警级别等的 tone 字段），与设计规范的状态色对应：
// ok 绿、warn 橙红、bad 红、info 紫、neutral 灰。
const (
	ToneOK      = "ok"
	ToneWarn    = "warn"
	ToneBad     = "bad"
	ToneInfo    = "info"
	ToneNeutral = "neutral"
)
