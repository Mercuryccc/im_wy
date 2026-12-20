package stub

// 操作日志：docs/api/http/audit.md 的接口桩（查询操作日志、动作名列表、哈希链状态与校验），
// 以及各模块写操作日志用的 auditWrite。哈希链按文档的计算方法用真的 SHA-256，校验也真的逐条检查。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const auditModule = "audit"

const (
	auditZeroHash     = "0000000000000000000000000000000000000000000000000000000000000000"
	auditHistoryMax   = 30
	auditQDays        = 30          // 只给 q 时默认查最近 30 天
	auditDeniedWindow = time.Minute // 同一人同一路径的拒绝访问 1 分钟内只记一条
)

func init() {
	registerModule(module{name: auditModule, seed: auditSeed, routes: auditRoutes})
}

func auditRoutes(s *Server, _, authed *gin.RouterGroup) {
	const p = "/api/v1/audit"
	authed.GET(p+"/logs", s.auditHandle((*Server).auditListLogs))
	authed.GET(p+"/actions", s.auditHandle((*Server).auditListActions))
	authed.GET(p+"/chain", s.auditHandle((*Server).auditChain))
	authed.POST(p+"/chain/verify", s.auditHandle((*Server).auditVerify))
}

// ---- 状态 ----

// auditStore 是本模块的状态。
type auditStore struct {
	logs        []*auditRec
	denied      map[string]time.Time // 最近一次记下的拒绝访问，按“用户 ID 方法 路径”
	anchors     []protocol.AuditChainAnchor
	history     []protocol.AuditChainVerify // 已结束的校验，从新到旧
	running     *protocol.AuditChainVerify
	verifyDelay time.Duration // 手动校验模拟的耗时
}

// auditRec 是一条日志和它在哈希链上的 prev_hash、hash。
type auditRec struct {
	entry    protocol.AuditLogEntry
	prevHash string
	hash     string
}

func (s *Server) auditDB() *auditStore {
	st := modState[auditStore](s, auditModule)
	if st.denied == nil {
		st.denied = map[string]time.Time{}
	}
	return st
}

// auditInput 是写一条操作日志要给的内容；detail 可以是任何能转成 JSON 对象的值。
type auditInput struct {
	role        string
	actorID     int64
	actorName   string
	action      string
	target      string
	targetLabel string
	summary     string
	detail      any
	ip          string
}

// auditContent 是参与哈希的“本条内容”：[id, at, actor_role, actor_id, action, target, detail, ip] 的紧凑 JSON，
// at 为 UTC、精确到微秒，detail 的键按字典序（encoding/json 对 map 的键本来就排序），空值写 "" 或 {}。
func auditContent(e protocol.AuditLogEntry) []byte {
	detail := e.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode([]any{e.ID, e.At.UTC().Format("2006-01-02T15:04:05.000000Z"), e.ActorRole, e.ActorID,
		e.Action, e.Target, detail, e.IP}); err != nil {
		panic(err) // detail 来自 JSON，不会出错
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

// auditHash 是 hex(SHA-256(prev_hash + "\n" + 本条内容))。
func auditHash(prev string, e protocol.AuditLogEntry) string {
	sum := sha256.Sum256(append([]byte(prev+"\n"), auditContent(e)...))
	return hex.EncodeToString(sum[:])
}

// auditAppend 把一条日志接到链尾：id 取上一条加一，prev_hash 取上一条的 hash。调用方持有 mu。
func (s *Server) auditAppend(e protocol.AuditLogEntry) *auditRec {
	st := s.auditDB()
	prev, id := auditZeroHash, int64(1)
	if n := len(st.logs); n > 0 {
		prev, id = st.logs[n-1].hash, st.logs[n-1].entry.ID+1
	}
	e.ID = id
	e.At = e.At.UTC().Truncate(time.Millisecond)
	e.ActionLabel = auditActions[e.Action].label
	switch e.ActorRole {
	case protocol.AuditActorSystem:
		e.ActorID, e.ActorName, e.IP = 0, "系统", ""
	case protocol.AuditActorOps:
		e.ActorID, e.ActorName, e.IP = 0, "运维（imctl）", ""
	}
	rec := &auditRec{entry: e, prevHash: prev, hash: auditHash(prev, e)}
	st.logs = append(st.logs, rec)
	return rec
}

// auditWrite 写一条操作日志（各模块调用）。调用方持有 mu。
func (s *Server) auditWrite(in auditInput) {
	s.auditAppend(protocol.AuditLogEntry{At: s.now(), ActorRole: in.role, ActorID: in.actorID, ActorName: in.actorName,
		Action: in.action, Target: in.target, TargetLabel: in.targetLabel, Summary: in.summary, Detail: details(in.detail), IP: in.ip})
}

// auditRoleOf 是 u 在后台或操作日志接口上的身份：系统管理员、部门管理员，否则为普通用户。
func (s *Server) auditRoleOf(u *user) string {
	switch {
	case isSysadmin(u):
		return protocol.AuditActorSysadmin
	case len(s.adminDepts(u)) > 0:
		return protocol.AuditActorDeptAdmin
	}
	return protocol.AuditActorUser
}

// auditDenied 为一次 403 写 admin.denied 或 audit.denied；同一人同一路径 1 分钟内只写一条。
func (s *Server) auditDenied(c *gin.Context, u *user, action string) {
	st := s.auditDB()
	method, path := c.Request.Method, c.Request.URL.Path
	key := fmt.Sprintf("%d %s %s", u.id, method, path)
	now := s.now()
	if last, ok := st.denied[key]; ok && now.Sub(last) < auditDeniedWindow {
		return
	}
	st.denied[key] = now
	s.auditWrite(auditInput{role: s.auditRoleOf(u), actorID: u.id, actorName: u.name, action: action,
		summary: "拒绝访问 " + method + " " + path, detail: map[string]any{"method": method, "path": path}, ip: c.ClientIP()})
}

// ---- 动作登记表 ----

type auditActionInfo struct{ label, module string }

// auditModules 是动作名第一段对应的模块中文名。
var auditModules = map[string]string{
	"auth": "登录与账号", "admin": "管理后台", "audit": "操作日志", "search": "搜索", "ops": "运维",
	"file": "文件", "space": "文件库", "notice": "公告", "workbench": "工作台", "sso": "统一认证",
	"open": "开放平台", "ai": "AI 助手",
}

// auditActions 是 docs/api/http/audit.md「已登记的动作」一表；表里只写了“文件库操作”“应用管理”等的，
// 中文名按各模块文档的接口说明取。
var auditActions = func() map[string]auditActionInfo {
	groups := []struct {
		prefix string
		pairs  []string // 动作、中文名交替
	}{
		{"auth.", []string{"login", "登录", "login_failed", "登录失败", "locked", "账号锁定", "logout", "退出登录",
			"password_changed", "修改密码", "kicked", "被挤下线", "device_logout", "让其他终端下线", "refresh_reused", "刷新令牌被重复使用",
			"register_submitted", "提交注册申请", "register_updated", "修改注册申请"}},
		{"admin.user.", []string{"query", "查询人员", "view", "查看人员", "create", "新建人员", "update", "修改人员",
			"disable", "禁用账号", "enable", "恢复账号", "reset_password", "重置密码", "unlock", "解除锁定", "export", "导出人员"}},
		{"admin.", []string{"locked_user.query", "查看锁定账号", "role.update", "设置管理角色",
			"dept.create", "新建部门", "dept.update", "修改部门", "dept.sort", "部门排序", "dept.delete", "删除部门", "dept.set_admins", "设置部门管理员",
			"import.upload", "上传导入文件", "import.confirm", "确认导入", "import.passwords_download", "下载初始密码", "import.issues_download", "下载导入问题清单",
			"registration.query", "查看注册申请", "registration.approve", "通过注册申请", "registration.reject", "退回注册申请",
			"visibility_rule.create", "新建可见性规则", "visibility_rule.update", "修改可见性规则", "visibility_rule.delete", "删除可见性规则",
			"field_visibility.update", "设置资料字段可见范围",
			"device.query", "查看终端", "device.kick", "强制下线", "device.wipe", "远程擦除", "settings.update", "修改系统设置",
			"dead_task.requeue", "重新投递死信", "dead_task.discard", "放弃死信", "retention.run", "保留期清理", "blob_gc.run", "回收无引用文件",
			"denied", "后台接口拒绝访问"}},
		{"audit.", []string{"denied", "操作日志接口拒绝访问", "log.query", "查询操作日志", "chain.verify", "校验哈希链"}},
		{"search.", []string{"reconcile.run", "搜索索引对账修复", "reindex.run", "重建搜索索引"}},
		{"ops.", []string{"backup", "备份", "unlock", "解锁", "join", "加入集群", "leave", "退出集群", "switchover", "主备切换",
			"failover", "故障切换", "fencing", "隔离故障节点", "upgrade", "升级", "rollback", "回滚", "restore", "恢复", "audit_prune", "清理操作日志"}},
		{"file.", []string{"download", "下载文件", "preview", "预览文件"}},
		{"space.", []string{"open", "开启群空间", "mkdir", "新建目录", "add_file", "存入文件", "rename", "重命名", "move", "移动",
			"delete", "删除", "restore", "从回收站恢复", "set_perm", "设置成员权限", "set_quota", "调整空间容量",
			"restore_version", "恢复旧版本", "share", "设置共享", "purge", "彻底删除回收站的一项", "empty_trash", "清空回收站", "delete_space", "后台删除空间"}},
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
	out := map[string]auditActionInfo{}
	for _, g := range groups {
		for i := 0; i+1 < len(g.pairs); i += 2 {
			action := g.prefix + g.pairs[i]
			out[action] = auditActionInfo{label: g.pairs[i+1], module: auditModules[strings.SplitN(action, ".", 2)[0]]}
		}
	}
	return out
}()

// ---- 示例数据 ----

// auditSeed 装入示例日志（ID 1–11，按时间先后）、一次每日校验和锚点，与 docs/api/stub.md「操作日志」一致。
func auditSeed(s *Server) {
	st := s.auditDB()
	st.verifyDelay = time.Second
	now := s.now().UTC().Truncate(time.Minute)
	const day = 24 * time.Hour
	type seed struct {
		ago                       time.Duration
		role                      string
		actorID                   int64
		actorName, action, target string
		label, summary            string
		detail                    map[string]any
		ip                        string
	}
	for _, e := range []seed{
		{30*day - time.Hour, protocol.AuditActorDeptAdmin, 21, "李娜", "admin.registration.approve", "registration:7000", "吴昊（IT0019）",
			"通过 吴昊（IT0019） 的注册申请", map[string]any{"username": "IT0019", "name": "吴昊", "dept_id": 33, "user_id": 19}, "10.10.20.22"},
		{10 * day, protocol.AuditActorSysadmin, 9, "王强", "admin.user.disable", "user:35", "陈静（IT0035）",
			"禁用账号 陈静（IT0035），原因：离职", map[string]any{"reason": "离职", "revoked_devices": 1, "transferred": []any{},
				"untransferred": []any{}, "revoked_roles": []any{}}, "10.10.20.21"},
		{9 * day, protocol.AuditActorSystem, 0, "", "sso.session.cleanup", "", "", "结束已过期的单点登录会话 37 个",
			map[string]any{"count": 37}, ""},
		{7 * day, protocol.AuditActorUser, 19, "吴昊", "auth.login_failed", "user:19", "吴昊（IT0019）", "工号 IT0019 登录失败：密码不对",
			map[string]any{"username": "IT0019", "code": protocol.CodeAuthWrongPassword}, "10.10.20.56"},
		{26*time.Hour - 39*time.Minute, protocol.AuditActorSysadmin, 9, "王强", "admin.registration.reject", "registration:7001", "吴涛（IT0040）",
			"退回 吴涛（IT0040） 的注册申请", map[string]any{"username": "IT0040", "name": "吴涛", "dept_id": 3,
				"reason": s.regs["IT0040"].reason}, "10.10.20.21"},
		{day, protocol.AuditActorSysadmin, 9, "王强", "admin.settings.update", "settings:messages", "消息与文件设置", "修改消息与文件设置",
			map[string]any{"changes": map[string]any{"recall_window": []any{300, 120}}}, "10.10.20.21"},
		{20 * time.Hour, protocol.AuditActorSysadmin, 9, "王强", "admin.device.kick", "device:dv_seed17web", "张伟（IT0012）",
			"张伟 的浏览器终端", map[string]any{"user_id": 17, "platform": protocol.PlatformWeb, "online": true}, "10.10.20.21"},
		{6 * time.Hour, protocol.AuditActorSystem, 0, "", "audit.chain.verify", "", "", "每日校验哈希链：完整，共 7 条", nil, ""},
		{3 * time.Hour, protocol.AuditActorUser, 9, "王强", "auth.login", "user:9", "王强（IT0021）", "王强 在浏览器登录",
			map[string]any{"platform": protocol.PlatformWeb, "device_id": "dv_seed9web"}, "10.10.20.21"},
		{2 * time.Hour, protocol.AuditActorSysadmin, 9, "王强", "admin.user.view", "user:17", "张伟（IT0012）", "查看 张伟（IT0012） 的资料",
			nil, "10.10.20.21"},
		{time.Hour, protocol.AuditActorUser, 17, "张伟", "file.download", "file:5201", "", "下载文件",
			map[string]any{"file_id": 5201}, "10.10.20.35"},
	} {
		at := now.Add(-e.ago)
		if e.action == "audit.chain.verify" {
			// 每日任务：先锚定当时最新一条，再写校验结果。
			last := st.logs[len(st.logs)-1]
			anchor := protocol.AuditChainAnchor{At: at, LogID: last.entry.ID, Hash: last.hash}
			st.anchors = append(st.anchors, anchor)
			done := at.Add(2 * time.Second)
			st.history = []protocol.AuditChainVerify{{ID: 9001, Trigger: protocol.MonitorTriggerSchedule, Status: protocol.AuditChainOK, StartedAt: at,
				FinishedAt: &done, FromID: 1, ToID: last.entry.ID, Checked: last.entry.ID, Msg: auditVerifyMsg("", 0, last.entry.ID)}}
			e.detail = map[string]any{"verify_id": 9001, "status": protocol.AuditChainOK, "from_id": 1, "to_id": last.entry.ID,
				"checked": last.entry.ID, "anchor": anchor}
			at = done
		}
		s.auditAppend(protocol.AuditLogEntry{At: at, ActorRole: e.role, ActorID: e.actorID, ActorName: e.actorName,
			Action: e.action, Target: e.target, TargetLabel: e.label, Summary: e.summary, Detail: details(e.detail), IP: e.ip})
	}
}

// ---- 接口 ----

// auditFn 处理一个操作日志接口。在 mu 锁内调用。
type auditFn func(s *Server, c *gin.Context, u *user) (int, any, *apiError)

// auditHandle 只放行系统管理员；其他人返回 forbidden 并写一条 audit.denied。
func (s *Server) auditHandle(fn auditFn) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := s.curUser(c)
		if !isSysadmin(u) {
			s.auditDenied(c, u, "audit.denied")
			reply(c, 0, nil, forbidden("只有系统管理员能查看操作日志"))
			return
		}
		status, v, e := fn(s, c, u)
		reply(c, status, v, e)
	}
}

// auditPeople 是“人”的身份：actor_id 不带 actor_role 时按这些身份查。
var auditPeople = []string{protocol.AuditActorSysadmin, protocol.AuditActorDeptAdmin, protocol.AuditActorUser}

func (s *Server) auditListLogs(c *gin.Context, u *user) (int, any, *apiError) {
	var q protocol.AuditLogQuery
	fields := map[string]any{}
	hasActor := false
	if v := c.Query("actor_id"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			fields["actor_id"] = "invalid"
		}
		q.ActorID, hasActor = n, true
	}
	q.ActorRole = c.Query("actor_role")
	roles := append(slices.Clone(auditPeople), protocol.AuditActorApp, protocol.AuditActorSystem, protocol.AuditActorOps)
	if q.ActorRole != "" && !slices.Contains(roles, q.ActorRole) {
		fields["actor_role"] = "invalid"
	}
	q.Action, q.ActionPrefix, q.Target = c.Query("action"), c.Query("action_prefix"), c.Query("target")
	q.Q, q.IP, q.Cursor = strings.TrimSpace(c.Query("q")), c.Query("ip"), c.Query("cursor")
	for key, dst := range map[string]**time.Time{"from": &q.From, "to": &q.To} {
		if v := c.Query(key); v != "" {
			t, err := time.Parse(time.RFC3339Nano, v)
			if err != nil {
				fields[key] = "invalid"
				continue
			}
			t = t.UTC()
			*dst = &t
		}
	}
	q.Limit, _ = strconv.Atoi(c.Query("limit"))
	if len(fields) > 0 {
		return 0, nil, invalidRequest(fields)
	}
	from := q.From
	if q.Q != "" && !hasActor && q.ActorRole == "" && q.Action == "" && q.ActionPrefix == "" && q.Target == "" &&
		q.IP == "" && q.From == nil && q.To == nil {
		t := s.now().AddDate(0, 0, -auditQDays)
		from = &t
	}
	st := s.auditDB()
	var matched []protocol.AuditLogEntry
	for i := len(st.logs) - 1; i >= 0; i-- {
		e := st.logs[i].entry
		switch {
		case hasActor && e.ActorID != q.ActorID,
			hasActor && q.ActorRole == "" && !slices.Contains(auditPeople, e.ActorRole),
			q.ActorRole != "" && e.ActorRole != q.ActorRole,
			q.Action != "" && e.Action != q.Action,
			q.ActionPrefix != "" && !strings.HasPrefix(e.Action, q.ActionPrefix),
			q.Target != "" && e.Target != q.Target,
			q.IP != "" && e.IP != q.IP,
			from != nil && e.At.Before(*from),
			q.To != nil && !e.At.Before(*q.To),
			q.Q != "" && !strings.Contains(e.Summary, q.Q) && !strings.Contains(e.TargetLabel, q.Q):
			continue
		}
		matched = append(matched, e)
	}
	items, next, e := page(c, matched)
	if e != nil {
		return 0, nil, e
	}
	if q.Cursor == "" {
		s.auditWrite(auditInput{role: protocol.AuditActorSysadmin, actorID: u.id, actorName: u.name, action: "audit.log.query",
			summary: fmt.Sprintf("查询操作日志，本页 %d 条", len(items)), detail: q, ip: c.ClientIP()})
	}
	return http.StatusOK, protocol.AuditLogListResponse{Items: items, NextCursor: next}, nil
}

func (s *Server) auditListActions(_ *gin.Context, _ *user) (int, any, *apiError) {
	items := make([]protocol.AuditAction, 0, len(auditActions))
	for action, info := range auditActions {
		items = append(items, protocol.AuditAction{Action: action, Label: info.label, Module: info.module})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Action < items[j].Action })
	return http.StatusOK, protocol.AuditActionListResponse{Items: items}, nil
}

func (s *Server) auditChain(_ *gin.Context, _ *user) (int, any, *apiError) {
	st := s.auditDB()
	resp := protocol.AuditChainStatus{State: protocol.AuditChainUnknown, LatestHash: auditZeroHash,
		History: []protocol.AuditChainVerify{}}
	if n := len(st.logs); n > 0 {
		resp.LatestID, resp.LatestHash = st.logs[n-1].entry.ID, st.logs[n-1].hash
	}
	for _, v := range st.history {
		if v.Status == protocol.AuditChainOK || v.Status == protocol.AuditChainBroken {
			resp.State = v.Status
			break
		}
	}
	if n := len(st.anchors); n > 0 {
		a := st.anchors[n-1]
		resp.LatestAnchor = &a
	}
	if st.running != nil {
		v := *st.running
		resp.Running = &v
	}
	resp.History = append(resp.History, st.history[:min(len(st.history), auditHistoryMax)]...)
	return http.StatusOK, resp, nil
}

func (s *Server) auditVerify(c *gin.Context, u *user) (int, any, *apiError) {
	st := s.auditDB()
	if st.running != nil {
		return 0, nil, fail(http.StatusConflict, protocol.CodeAuditVerifyRunning, "已有一次哈希链校验在进行",
			map[string]any{"verify_id": st.running.ID})
	}
	ref := s.userRef(u.id)
	v := &protocol.AuditChainVerify{ID: s.newID(), Trigger: protocol.MonitorTriggerManual, Operator: &ref, Status: protocol.AuditChainRunning,
		StartedAt: s.now().UTC().Truncate(time.Millisecond)}
	if n := len(st.logs); n > 0 {
		v.FromID, v.ToID = st.logs[0].entry.ID, st.logs[n-1].entry.ID
	}
	st.running = v
	ip := c.ClientIP()
	time.AfterFunc(st.verifyDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.auditFinishVerify(v, u, ip)
	})
	return http.StatusAccepted, *v, nil
}

// auditFinishVerify 结束一次手动校验：校验 from_id 到 to_id，记入历史，写 audit.chain.verify。调用方持有 mu。
func (s *Server) auditFinishVerify(v *protocol.AuditChainVerify, u *user, ip string) {
	st := s.auditDB()
	checked, brokenAt, reason := s.auditCheck(v.ToID)
	done := s.now().UTC().Truncate(time.Millisecond)
	v.FinishedAt, v.Checked, v.Status = &done, checked, protocol.AuditChainOK
	if reason != "" {
		id := brokenAt
		v.Status, v.BrokenAtID, v.BrokenReason = protocol.AuditChainBroken, &id, reason
	}
	v.Msg = auditVerifyMsg(reason, brokenAt, checked)
	st.history = append([]protocol.AuditChainVerify{*v}, st.history...)
	st.running = nil
	detail := map[string]any{"verify_id": v.ID, "status": v.Status, "from_id": v.FromID, "to_id": v.ToID, "checked": checked}
	if reason != "" {
		detail["broken_at_id"], detail["broken_reason"] = brokenAt, reason
	}
	if n := len(st.anchors); n > 0 {
		detail["anchor"] = st.anchors[n-1]
	}
	s.auditWrite(auditInput{role: protocol.AuditActorSysadmin, actorID: u.id, actorName: u.name, action: "audit.chain.verify",
		summary: "校验哈希链：" + v.Msg, detail: detail, ip: ip})
}

// auditCheck 从第一条校验到 ID 为 toID 的一条，返回已校验条数和第一处断裂（没有断裂时 reason 为空）。
// 每条依次检查：内容与 hash、ID 连续、prev_hash 接上一条、与锚点一致。
func (s *Server) auditCheck(toID int64) (checked, brokenAt int64, reason string) {
	st := s.auditDB()
	anchors := map[int64]string{}
	for _, a := range st.anchors {
		if a.LogID <= toID {
			anchors[a.LogID] = a.Hash
		}
	}
	prev, prevID := auditZeroHash, int64(0)
	for _, rec := range st.logs {
		id := rec.entry.ID
		if id > toID && prevID != 0 {
			break
		}
		checked++
		switch {
		case auditHash(rec.prevHash, rec.entry) != rec.hash:
			return checked, id, protocol.AuditBreakHashMismatch
		case id != prevID+1:
			return checked, id, protocol.AuditBreakIDGap
		case rec.prevHash != prev:
			return checked, id, protocol.AuditBreakPrevMismatch
		}
		if h, ok := anchors[id]; ok {
			if h != rec.hash {
				return checked, id, protocol.AuditBreakAnchorMismatch
			}
			delete(anchors, id)
		}
		prev, prevID = rec.hash, id
	}
	// 锚定过的日志已不存在：链尾被截掉。
	for id := range anchors {
		if brokenAt == 0 || id < brokenAt {
			brokenAt = id
		}
	}
	if brokenAt != 0 {
		return checked, brokenAt, protocol.AuditBreakAnchorMismatch
	}
	return checked, 0, ""
}

// auditVerifyMsg 是校验结果的中文说明。
func auditVerifyMsg(reason string, id, checked int64) string {
	switch reason {
	case protocol.AuditBreakHashMismatch:
		return fmt.Sprintf("第 %d 条的内容与哈希不符，可能被修改", id)
	case protocol.AuditBreakIDGap:
		return fmt.Sprintf("第 %d 条之前的 ID 不连续，可能有记录被删除", id)
	case protocol.AuditBreakPrevMismatch:
		return fmt.Sprintf("第 %d 条与上一条的哈希接不上，中间可能有记录被删除或插入", id)
	case protocol.AuditBreakAnchorMismatch:
		return fmt.Sprintf("第 %d 条与每日锚定的哈希不符，可能整段被重写", id)
	}
	return fmt.Sprintf("哈希链完整，共校验 %d 条", checked)
}
