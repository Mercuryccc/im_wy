package audit

import (
	"slices"
	"strings"

	"im/server/internal/protocol"
)

// modules 是动作名第一段对应的模块中文名。
var modules = map[string]string{
	"auth": "登录与账号", "admin": "管理后台", "audit": "操作日志", "search": "搜索", "ops": "运维",
	"file": "文件", "space": "文件库", "notice": "公告", "workbench": "工作台", "sso": "统一认证",
	"open": "开放平台", "ai": "AI 助手",
}

// groups 是 docs/api/http/audit.md「已登记的动作」一表。新增动作时在这里和那张表里各加一行。
var groups = []struct {
	prefix string
	pairs  []string // 动作、中文名交替
}{
	{"auth.", []string{"login", "登录", "login_failed", "登录失败", "locked", "账号锁定", "logout", "退出登录",
		"password_changed", "修改密码", "kicked", "被挤下线", "device_logout", "让其他终端下线", "refresh_reused", "刷新令牌被重复使用", "device_wiped", "收到远程擦除",
		"register_submitted", "提交注册申请", "register_updated", "修改注册申请"}},
	{"admin.user.", []string{"query", "查询人员", "view", "查看人员", "create", "新建人员", "update", "修改人员",
		"disable", "禁用账号", "disable_cleanup", "禁用账号后的处理", "enable", "恢复账号", "reset_password", "重置密码", "unlock", "解除锁定", "export", "导出人员"}},
	{"admin.", []string{"locked_user.query", "查看锁定账号", "role.update", "设置管理角色",
		"dept.create", "新建部门", "dept.update", "修改部门", "dept.sort", "部门排序", "dept.delete", "删除部门", "dept.set_admins", "设置部门管理员",
		"import.upload", "上传导入文件", "import.confirm", "确认导入", "import.passwords_download", "下载初始密码", "import.issues_download", "下载导入问题清单",
		"registration.query", "查看注册申请", "registration.approve", "通过注册申请", "registration.reject", "退回注册申请",
		"visibility_rule.create", "新建可见性规则", "visibility_rule.update", "修改可见性规则", "visibility_rule.delete", "删除可见性规则",
		"field_visibility.update", "设置资料字段可见范围",
		"device.query", "查看终端", "device.kick", "强制下线", "device.wipe", "远程擦除", "settings.update", "修改系统设置",
		"dead_task.requeue", "重新投递失败的后台任务", "dead_task.discard", "放弃失败的后台任务", "retention.run", "保留期清理", "blob_gc.run", "回收无引用文件",
		"denied", "后台接口拒绝访问"}},
	{"audit.", []string{"denied", "操作日志接口拒绝访问", "log.query", "查询操作日志", "chain.verify", "校验哈希链"}},
	{"search.", []string{"reconcile.run", "搜索索引对账修复", "reindex.run", "重建搜索索引"}},
	{"ops.", []string{"backup", "备份", "unlock", "解锁", "join", "加入集群", "leave", "退出集群", "switchover", "主备切换",
		"failover", "故障切换", "fencing", "隔离故障节点", "upgrade", "升级", "rollback", "回滚", "restore", "恢复", "audit_prune", "清理操作日志",
		"admin_create", "创建内置管理员", "admin_reset_password", "重置内置管理员密码"}},
	{"file.", []string{"download", "下载文件", "preview", "预览文件", "upload_cleanup", "清理没有用掉的文件"}},
	{"space.", []string{"open", "开启群空间", "mkdir", "新建目录", "add_file", "存入文件", "rename", "重命名", "move", "移动",
		"delete", "删除", "restore", "从回收站恢复", "set_perm", "设置成员权限", "set_quota", "调整空间容量",
		"restore_version", "恢复旧版本", "share", "设置共享", "purge", "彻底删除回收站的一项", "empty_trash", "清空回收站", "trash_purge", "清理到期的回收站", "delete_space", "后台删除空间"}},
	{"notice.", []string{"publish", "发布公告", "remind", "提醒", "recall", "撤回公告", "draft_save", "保存公告草稿", "draft_delete", "删除公告草稿"}},
	{"workbench.", []string{"login_code", "工作台免密登录码"}},
	{"sso.", []string{"login", "单点登录", "logout", "单点退出", "code_exchange", "换取登录码", "logout_notify", "退出通知",
		"session.cleanup", "清理过期的单点登录会话", "settings.update", "修改统一认证设置", "key.rotate", "轮换签名密钥", "login_record.query", "查看单点登录最近登录"}},
	{"open.", []string{"call.query", "查看应用调用记录",
		"app.create", "新建应用", "app.update", "修改应用", "app.enable", "启用应用", "app.disable", "停用应用",
		"app.icon_update", "更换应用图标", "app.secret_rotate", "轮换应用密钥", "app.call_retry", "重试调用",
		"robot.create", "添加群机器人", "robot.update", "修改群机器人", "robot.delete", "删除群机器人", "robot.enable", "启用群机器人",
		"robot.disable", "停用群机器人", "robot.key_reset", "重置机器人地址", "robot.sign_secret_reset", "重置签名密钥",
		"robot.settings_update", "修改机器人设置", "robot.push", "机器人推送", "token.issue", "换取开放接口令牌",
		"message.send", "发消息", "message.recall", "撤回消息", "card.update", "更新卡片", "file.upload", "上传文件",
		"contact.read", "查部门、查人员", "contact.resolve", "换 user_id"}},
	{"ai.", []string{"provider.create", "添加提供方", "provider.update", "修改提供方", "provider.delete", "删除提供方", "provider.test", "测试连接",
		"route.update", "修改能力路由", "settings.update", "修改 AI 设置", "public.enable", "开启公网总开关", "public.disable", "关闭公网总开关",
		"sensitive_words.update", "修改补充敏感词", "usage.export", "导出用量", "kb.rebuild", "全量重建知识库", "kb.retry", "重试失败文件"}},
}

// labels 是动作名到中文名，actions 是全部动作，按动作名排列。
var labels, actions = func() (map[string]string, []protocol.AuditAction) {
	byName, list := map[string]string{}, []protocol.AuditAction{}
	for _, g := range groups {
		for p := range slices.Chunk(g.pairs, 2) {
			name := g.prefix + p[0]
			module, _, _ := strings.Cut(name, ".")
			byName[name] = p[1]
			list = append(list, protocol.AuditAction{Action: name, Label: p[1], Module: modules[module]})
		}
	}
	slices.SortFunc(list, func(x, y protocol.AuditAction) int { return strings.Compare(x.Action, y.Action) })
	return byName, list
}()

// Actions 返回登记过的全部动作，按动作名排列。
func Actions() []protocol.AuditAction { return slices.Clone(actions) }

// Label 返回动作的中文名；没有登记的动作返回动作名本身。
func Label(action string) string {
	if l, ok := labels[action]; ok {
		return l
	}
	return action
}
