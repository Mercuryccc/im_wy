package open

import "im/server/internal/protocol"

// noReply 是第三方应用固定的“不能做什么”，不回答问题的自带应用也一样。
var noReply = []string{"看不到你和别人的聊天", "收不到你的回复"}

// builtins 是本系统自带的应用（apps.md「应用对象」）：不能登记、停用，也没有对外的凭证。
var builtins = map[int64]protocol.OpenAppProfile{
	protocol.AppIDAIAssistant: { // 会话总结、写作和知识库问答实现时各加一句
		Name: "AI 助手", Desc: "问答、写作和文件库问答",
		CanDo:    []string{"回答你的提问，每个对话各自接着上文", "在群里被 @ 时，参考本群最近 20 条消息回答"},
		CannotDo: []string{"看不到你和别人的聊天，群里只在被 @ 时看最近的消息", "不能替你发消息，也不能操作其他系统"}},
	protocol.AppIDNoticeAssistant: {
		Name: "公告助手", Desc: "单位和部门的公告在这里通知", CanDo: []string{"给你发公告通知和未读提醒"}, CannotDo: noReply},
	protocol.AppIDSystemNotice: {
		Name: "系统通知", Desc: "服务器的告警在这里通知系统管理员", CanDo: []string{"给系统管理员发告警和恢复的通知"}, CannotDo: noReply},
}

// Builtin 返回自带应用的信息。
func Builtin(id int64) (protocol.OpenAppProfile, bool) {
	p, ok := builtins[id]
	p.ID, p.Builtin, p.Status = id, true, protocol.OpenAppStatusActive
	return p, ok
}
