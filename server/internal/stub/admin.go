package stub

// 管理后台：docs/api/http/admin.md 的接口桩（人员与部门、Excel 导入、注册审核、可见性规则、终端管控、系统参数）。
// 本文件是模块登记、示例数据和各组接口共用的部分，各组接口在 admin_*.go；操作日志的写入在 audit.go。

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/org"
	"im/server/internal/protocol"
)

const adminModule = "admin"

const (
	adminPageSizeDefault = 20
	adminPageSizeMax     = 100
	adminNameMax         = 32 // 姓名、部门名、禁用原因的字数上限
	adminPasswordLen     = 12 // 初始密码的长度（密码策略要求更长时按策略）
)

func init() {
	registerModule(module{name: adminModule, seed: adminSeed, routes: adminRoutes})
}

func adminRoutes(s *Server, _, authed *gin.RouterGroup) {
	const p = "/api/v1/admin"
	h := s.adminHandle
	// 人员与管理角色
	authed.GET(p+"/users", h(adminAny, (*Server).adminListUsers))
	authed.GET(p+"/users/:user_id", h(adminAny, (*Server).adminGetUser))
	authed.POST(p+"/users", h(adminAny, (*Server).adminCreateUser))
	authed.PATCH(p+"/users/:user_id", h(adminAny, (*Server).adminUpdateUser))
	authed.POST(p+"/users/:user_id/disable", h(adminAny, (*Server).adminDisableUser))
	authed.POST(p+"/users/:user_id/enable", h(adminAny, (*Server).adminEnableUser))
	authed.POST(p+"/users/:user_id/reset-password", h(adminAny, (*Server).adminResetPassword))
	authed.POST(p+"/users/:user_id/unlock", h(adminSys, (*Server).adminUnlockUser))
	authed.POST(p+"/users/batch", h(adminAny, (*Server).adminBatchUsers))
	authed.POST(p+"/users/export", h(adminAny, (*Server).adminExportUsers))
	authed.GET(p+"/locked-users", h(adminSys, (*Server).adminLockedUsers))
	authed.GET(p+"/user-search", h(adminAny, (*Server).adminSearchUsers))
	authed.GET(p+"/roles", h(adminSys, (*Server).adminListRoles))
	authed.PUT(p+"/users/:user_id/roles", h(adminSys, (*Server).adminSetRoles))
	// 部门
	authed.GET(p+"/depts", h(adminAny, (*Server).adminListDepts))
	authed.POST(p+"/depts", h(adminSys, (*Server).adminCreateDept))
	authed.PATCH(p+"/depts/:dept_id", h(adminSys, (*Server).adminUpdateDept))
	authed.POST(p+"/depts/sort", h(adminSys, (*Server).adminSortDepts))
	authed.DELETE(p+"/depts/:dept_id", h(adminSys, (*Server).adminDeleteDept))
	authed.PUT(p+"/depts/:dept_id/admins", h(adminSys, (*Server).adminSetDeptAdmins))
	// Excel 导入
	authed.GET(p+"/import/template", h(adminSys, (*Server).adminImportTemplate))
	authed.POST(p+"/import", h(adminSys, (*Server).adminImportUpload))
	authed.GET(p+"/import/:import_id", h(adminSys, (*Server).adminGetImport))
	authed.GET(p+"/import/:import_id/issues", h(adminSys, (*Server).adminImportIssues))
	authed.POST(p+"/import/:import_id/confirm", h(adminSys, (*Server).adminImportConfirm))
	authed.GET(p+"/import/:import_id/passwords", h(adminSys, (*Server).adminImportPasswords))
	// 注册审核
	authed.GET(p+"/registrations", h(adminAny, (*Server).adminListRegs))
	authed.POST(p+"/registrations/:reg_id/approve", h(adminAny, (*Server).adminApproveReg))
	authed.POST(p+"/registrations/:reg_id/reject", h(adminAny, (*Server).adminRejectReg))
	// 通讯录可见性
	authed.GET(p+"/visibility/rules", h(adminSys, (*Server).adminListRules))
	authed.POST(p+"/visibility/rules", h(adminSys, (*Server).adminCreateRule))
	authed.PATCH(p+"/visibility/rules/:rule_id", h(adminSys, (*Server).adminUpdateRule))
	authed.DELETE(p+"/visibility/rules/:rule_id", h(adminSys, (*Server).adminDeleteRule))
	authed.GET(p+"/visibility/preview", h(adminSys, (*Server).adminPreviewVisibility))
	authed.GET(p+"/visibility/fields", h(adminSys, (*Server).adminGetFields))
	authed.PUT(p+"/visibility/fields", h(adminSys, (*Server).adminPutFields))
	// 终端管控
	authed.GET(p+"/devices", h(adminSys, (*Server).adminListDevices))
	authed.POST(p+"/devices/:device_id/kick", h(adminSys, (*Server).adminKickDevice))
	authed.POST(p+"/devices/:device_id/wipe", h(adminSys, (*Server).adminWipeDevice))
	// 系统参数
	authed.GET(p+"/settings/login", h(adminSys, (*Server).adminGetLoginSettings))
	authed.PUT(p+"/settings/login", h(adminSys, (*Server).adminPutLoginSettings))
	authed.GET(p+"/settings/messages", h(adminSys, (*Server).adminGetMessageSettings))
	authed.PUT(p+"/settings/messages", h(adminSys, (*Server).adminPutMessageSettings))
	authed.GET(p+"/retention/preview", h(adminSys, (*Server).adminRetentionPreview))
}

// ---- 状态与示例数据 ----

// adminStore 是本模块的状态。人员、部门、注册申请的公共部分在 Server 里，这里只放后台多出来的字段。
type adminStore struct {
	meta        map[int64]*adminUserMeta // 人员的后台资料，按用户 ID
	logins      map[*session]time.Time   // 第一次看到某个会话时记下的登录时间
	regs        map[string]*adminReg     // 注册申请，按工号；待审核、已退回的与 Server.regs 同步
	codes       map[int64]string         // 部门编号
	rules       []*adminRule             // 可见性规则，按创建顺序
	fieldScopes map[string]string        // 资料字段对全员的可见范围
	overrides   []protocol.AdminFieldOverride
	imports     map[int64]*adminImport
	wiped       map[string]*adminWiped // 已下达远程擦除的终端，按设备 ID
	login       protocol.AdminLoginSettings
	messages    protocol.AdminMessageSettings
	importDelay time.Duration // 确认导入后模拟的写入耗时
}

// adminUserMeta 是 Server.user 没有的人员字段。
type adminUserMeta struct {
	source         string
	builtin        bool
	email          string
	joinedOn       string
	lastLoginAt    *time.Time // 示例数据的最近登录；接口桩运行中的登录从会话推算，见 adminLastLogin
	disabledReason string
	disabledAt     *time.Time
}

func (s *Server) adminDB() *adminStore { return modState[adminStore](s, adminModule) }

// adminSeed 装入本模块的示例数据，与 docs/api/stub.md「管理后台」一致。
func adminSeed(s *Server) {
	st := s.adminDB()
	now := s.now().UTC().Truncate(time.Minute)
	ago := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	const day = 24 * time.Hour
	st.meta = map[int64]*adminUserMeta{
		9:  {source: protocol.AdminSourceImport, email: "wangqiang@corp.local", joinedOn: "2015-07-01", lastLoginAt: ago(time.Hour)},
		21: {source: protocol.AdminSourceImport, email: "lina@corp.local", joinedOn: "2012-03-01", lastLoginAt: ago(2 * time.Hour)},
		12: {source: protocol.AdminSourceImport, joinedOn: "2008-09-01", lastLoginAt: ago(day)},
		17: {source: protocol.AdminSourceImport, email: "zhangwei@corp.local", joinedOn: "2016-09-01", lastLoginAt: ago(3 * time.Hour)},
		19: {source: protocol.AdminSourceRegister, lastLoginAt: ago(5 * day)},
		31: {source: protocol.AdminSourceManual, joinedOn: "2026-12-14"},
		35: {source: protocol.AdminSourceImport, joinedOn: "2019-04-01", lastLoginAt: ago(12 * day),
			disabledReason: "离职", disabledAt: ago(10 * day)},
		41: {source: protocol.AdminSourceImport, joinedOn: "2010-05-01", lastLoginAt: ago(day)},
		51: {source: protocol.AdminSourceManual, lastLoginAt: ago(7 * day)},
	}
	st.logins = map[*session]time.Time{}
	st.codes = map[int64]string{1: "D-01", 4: "D-0101", 3: "D-0102", 7: "D-0103", 32: "D-010201", 33: "D-010202"}
	st.imports = map[int64]*adminImport{}
	st.wiped = map[string]*adminWiped{}
	st.importDelay = time.Second
	st.login, st.messages = adminLoginDefaults(), adminMessageDefaults()
	adminSeedRegs(s, now)
	adminSeedVisibility(s, now)
}

// ---- 请求处理 ----

// adminNeed 是接口要求的管理角色。
type adminNeed int

const (
	adminSys adminNeed = iota // 只有系统管理员
	adminAny                  // 系统管理员或部门管理员（管理范围内）
)

// adminReq 是一次后台请求：当前用户和他的管理范围。
type adminReq struct {
	c     *gin.Context
	u     *user
	sys   bool
	scope []int64 // 部门管理员的管理范围（含下级部门）；系统管理员不用
}

// adminFn 处理一个后台接口，返回 HTTP 状态和响应体（*adminDownload 表示文件），或错误。在 mu 锁内调用。
type adminFn func(s *Server, r *adminReq) (int, any, *apiError)

// adminHandle 做角色检查，调用 fn 并写响应；返回 forbidden 时写一条 admin.denied。
func (s *Server) adminHandle(need adminNeed, fn adminFn) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := s.curUser(c)
		r := &adminReq{c: c, u: u, sys: isSysadmin(u)}
		if !r.sys {
			r.scope = s.adminDepts(u)
		}
		var (
			status int
			v      any
			e      *apiError
		)
		switch {
		case !r.sys && need == adminSys:
			e = forbidden("只有系统管理员能使用这项功能")
		case !r.sys && len(r.scope) == 0:
			e = forbidden("只有系统管理员和部门管理员能使用管理后台")
		default:
			status, v, e = fn(s, r)
		}
		if e != nil && e.Code == protocol.CodeForbidden {
			s.auditDenied(c, u, "admin.denied")
		}
		if f, ok := v.(*adminDownload); ok && e == nil {
			f.write(c)
			return
		}
		reply(c, status, v, e)
	}
}

// inScope 判断部门是否在管理范围内；系统管理员总是 true。
func (r *adminReq) inScope(deptID int64) bool {
	return r.sys || slices.Contains(r.scope, deptID)
}

// sees 判断能否查看此人：部门管理员要求此人至少有一个所属部门在管理范围内。
func (r *adminReq) sees(t *user) bool {
	return r.sys || inDepts(t, r.scope)
}

// managesPrimary 判断此人的主部门是否在管理范围内。
func (r *adminReq) managesPrimary(t *user) bool {
	return r.inScope(primaryDept(t))
}

// role 是操作日志里的 actor_role。
func (r *adminReq) role() string {
	if r.sys {
		return protocol.AuditActorSysadmin
	}
	return protocol.AuditActorDeptAdmin
}

// adminLog 以当前管理员的身份写一条操作日志。
func (s *Server) adminLog(r *adminReq, action, target, targetLabel, summary string, detail any) {
	s.auditWrite(auditInput{
		role: r.role(), actorID: r.u.id, actorName: r.u.name, action: action,
		target: target, targetLabel: targetLabel, summary: summary, detail: detail, ip: r.c.ClientIP(),
	})
}

// adminBody 读 JSON 请求体到 v；请求体为空时 v 保持零值（由各接口的必填检查报错）。
func adminBody(c *gin.Context, v any) *apiError {
	b, err := c.GetRawData()
	if err != nil {
		return badField("body", "unreadable")
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	if json.Unmarshal(b, v) != nil {
		return badField("body", "invalid_json")
	}
	return nil
}

// adminQuery 读查询参数到 v（按 form 标签）。
func adminQuery(c *gin.Context, v any) *apiError {
	if c.ShouldBindQuery(v) != nil {
		return badField("query", "invalid")
	}
	return nil
}

// adminPaging 校验页码分页参数（docs/api/http/admin.md「分页」），返回 total 条里这一页的起止下标。
func adminPaging(page, size, total int) (int, int, *apiError) {
	fields := map[string]any{}
	if page < 0 {
		fields["page"] = "out_of_range"
	}
	if size < 0 || size > adminPageSizeMax {
		fields["page_size"] = "out_of_range"
	}
	if len(fields) > 0 {
		return 0, 0, invalidRequest(fields)
	}
	page, size = max(page, 1), cmp.Or(size, adminPageSizeDefault)
	start := total
	if page-1 < total/size+1 {
		start = min((page-1)*size, total)
	}
	return start, min(start+size, total), nil
}

// adminDownload 是要作为附件下载的文件。
type adminDownload struct {
	name string
	mime string
	data []byte
}

func (f *adminDownload) write(c *gin.Context) {
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, f.name, url.PathEscape(f.name)))
	c.Data(http.StatusOK, f.mime, f.data)
}

// ---- 人员 ----

// adminMeta 返回人员的后台资料；别的模块新建的人员没有记录时按“后台新建”补一条。
func (s *Server) adminMeta(u *user) *adminUserMeta {
	st := s.adminDB()
	m := st.meta[u.id]
	if m == nil {
		m = &adminUserMeta{source: protocol.AdminSourceManual}
		st.meta[u.id] = m
	}
	return m
}

// adminLoginAt 是会话的登录时间：第一次看到会话时按访问令牌的签发时间记下（刷新过的会话会记成最近一次刷新的时间）。
func (s *Server) adminLoginAt(sess *session) time.Time {
	if d := authSt(s).devices[sess.deviceID]; d != nil { // 登录接口记下的登录时间
		return d.loggedInAt
	}
	st := s.adminDB()
	if t, ok := st.logins[sess]; ok {
		return t
	}
	t := sess.accessExp.Add(-accessTTL)
	if now := s.now(); t.After(now) {
		t = now
	}
	t = t.UTC().Truncate(time.Millisecond)
	st.logins[sess] = t
	return t
}

// adminLastLogin 是最近一次登录时间：示例数据里的时间和接口桩里登录过的会话取较新的；从未登录为 nil。
func (s *Server) adminLastLogin(u *user) *time.Time {
	last := s.adminMeta(u).lastLoginAt
	for _, sess := range s.sessions {
		if sess.userID != u.id {
			continue
		}
		if t := s.adminLoginAt(sess); last == nil || t.After(*last) {
			last = &t
		}
	}
	if last == nil {
		return nil
	}
	t := last.UTC().Truncate(time.Millisecond)
	return &t
}

// adminLockedUntil 是锁定的到期时间；没有锁定为 nil。
func (s *Server) adminLockedUntil(u *user) *time.Time {
	f := s.failures[u.username]
	if f == nil || f.lockedUntil.IsZero() || !s.now().Before(f.lockedUntil) {
		return nil
	}
	t := f.lockedUntil.UTC().Truncate(time.Millisecond)
	return &t
}

// adminUserState 按“已禁用 > 锁定中 > 待激活 > 正常”给出账号状态。
func (s *Server) adminUserState(u *user) string {
	switch {
	case u.disabled:
		return protocol.AdminUserStateDisabled
	case s.adminLockedUntil(u) != nil:
		return protocol.AdminUserStateLocked
	case s.adminLastLogin(u) == nil:
		return protocol.AdminUserStateNotActivated
	}
	return protocol.AdminUserStateActive
}

// adminUserView 是后台看到的人员对象。
func (s *Server) adminUserView(u *user) protocol.AdminUser {
	m := s.adminMeta(u)
	v := protocol.AdminUser{
		ID:          u.id,
		DisplayName: u.name,
		Username:    u.username,
		EmployeeNo:  u.username,
		Phone:       u.phone,
		Email:       m.email,
		JoinedOn:    m.joinedOn,
		Office:      u.office,
		Depts:       append([]protocol.OrgMembership{}, u.depts...),
		Roles:       append([]protocol.AuthRole{}, u.roles...),
		State:       s.adminUserState(u),
		Source:      m.source,
		Builtin:     m.builtin,
		LastLoginAt: s.adminLastLogin(u),
		CreatedAt:   u.createdAt.UTC().Truncate(time.Millisecond),
	}
	if m.builtin {
		v.EmployeeNo = ""
	}
	switch v.State {
	case protocol.AdminUserStateDisabled:
		v.DisabledReason = m.disabledReason
		if m.disabledAt != nil {
			t := m.disabledAt.UTC().Truncate(time.Millisecond)
			v.DisabledAt = &t
		}
	case protocol.AdminUserStateLocked:
		v.LockedUntil = s.adminLockedUntil(u)
	}
	return v
}

// adminFindUser 按路径参数 user_id 找此人；不存在或不在部门管理员的管理范围内时返回 not_found。
func (s *Server) adminFindUser(r *adminReq) (*user, *apiError) {
	id, e := pathID(r.c, "user_id")
	if e != nil {
		return nil, e
	}
	u := s.users[id]
	if u == nil || !r.sees(u) {
		return nil, notFoundMsg("人员不存在")
	}
	return u, nil
}

// adminUserLabel 是日志里的人员说明，例如“张伟（IT0012）”。
func adminUserLabel(u *user) string {
	return fmt.Sprintf("%s（%s）", u.name, u.username)
}

// adminUsernameTaken 判断工号是否已有账号（except 除外）或待审核的注册申请，不区分大小写。
func (s *Server) adminUsernameTaken(username string, except int64) bool {
	for _, u := range s.users {
		if u.id != except && strings.EqualFold(u.username, username) {
			return true
		}
	}
	for name, reg := range s.regs {
		if reg.status == protocol.AuthRegStatusPending && strings.EqualFold(name, username) {
			return true
		}
	}
	return false
}

// adminDropRejectedReg 删掉同一工号已退回的注册申请：账号已由后台开通，申请作废（否则登录会一直返回 registration_rejected）。
func (s *Server) adminDropRejectedReg(username string) {
	for name, reg := range s.regs {
		if reg.status == protocol.AuthRegStatusRejected && strings.EqualFold(name, username) {
			delete(s.regs, name)
			delete(s.adminDB().regs, name)
		}
	}
}

// adminPhoneOwner 返回手机号或邮箱相同的人（except 除外）；没有时为 nil。邮箱不区分大小写。
func (s *Server) adminPhoneOwner(phone string, except int64) *user {
	for _, u := range s.sortedUsers() {
		if u.id != except && phone != "" && u.phone == phone {
			return u
		}
	}
	return nil
}

func (s *Server) adminEmailOwner(email string, except int64) *user {
	for _, u := range s.sortedUsers() {
		if u.id != except && email != "" && strings.EqualFold(s.adminMeta(u).email, email) {
			return u
		}
	}
	return nil
}

// adminDupError 是手机号或邮箱重复的 conflict；部门管理员看不到已有人员时不给 user_id。
func adminDupError(r *adminReq, field string, owner *user) *apiError {
	d := map[string]any{"field": field}
	if r.sees(owner) {
		d["user_id"] = owner.id
	}
	msg := "手机号已被其他人员使用"
	if field == "email" {
		msg = "邮箱已被其他人员使用"
	}
	return fail(http.StatusConflict, protocol.CodeConflict, msg, d)
}

// adminNewPassword 生成随机初始密码：含大小写字母、数字和符号，满足任何一种可设的密码规则。
func (s *Server) adminNewPassword() string {
	n := max(adminPasswordLen, s.adminDB().login.Password.MinLength)
	sets := []string{"ABCDEFGHJKLMNPQRSTUVWXYZ", "abcdefghijkmnpqrstuvwxyz", "23456789", "#%+=@"}
	all := strings.Join(sets, "")
	b := make([]byte, 0, n)
	for _, set := range sets {
		b = append(b, set[adminRandIndex(len(set))])
	}
	for len(b) < n {
		b = append(b, all[adminRandIndex(len(all))])
	}
	for i := len(b) - 1; i > 0; i-- {
		j := adminRandIndex(i + 1)
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

func adminRandIndex(n int) int {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return int(binary.BigEndian.Uint16(b[:])) % n
}

// adminRevokeAll 吊销此人全部终端的登录；在线终端收到 kicked 后断开。返回吊销的终端数。
func (s *Server) adminRevokeAll(u *user, reason, msg string) int {
	n := 0
	for id, sess := range s.sessions {
		if sess.userID == u.id && !sess.revoked {
			s.revoke(sess)
			s.kick(id, reason, msg)
			n++
		}
	}
	return n
}

// adminLastSort 是排在部门 deptID 最后时用的排序号。
func (s *Server) adminLastSort(deptID, except int64) int {
	n := 0
	for _, u := range s.users {
		for _, m := range u.depts {
			if u.id != except && m.DeptID == deptID {
				n = max(n, m.Sort)
			}
		}
	}
	return min(n+1, org.SortMax)
}

// adminCheckDepts 校验所属部门列表（新建、修改共用）：至少一个、部门存在、不重复、正好一个主部门、主部门的职务必填。
// 返回整理后的列表（主部门在最前，排序不大于 0 的排在该部门最后）；不合格时返回 details.fields 里 depts 的原因。
func (s *Server) adminCheckDepts(list []protocol.OrgMembership, self int64) ([]protocol.OrgMembership, string) {
	if len(list) == 0 {
		return nil, "required"
	}
	seen := map[int64]bool{}
	primaries := 0
	for _, m := range list {
		switch {
		case s.depts[m.DeptID] == nil:
			return nil, "dept_not_found"
		case seen[m.DeptID]:
			return nil, "duplicate"
		}
		seen[m.DeptID] = true
		if m.Primary {
			primaries++
			if strings.TrimSpace(m.Title) == "" {
				return nil, "title_required"
			}
		}
	}
	if primaries != 1 {
		return nil, "primary_count"
	}
	out := make([]protocol.OrgMembership, 0, len(list))
	for _, m := range list {
		if m.Sort <= 0 {
			m.Sort = s.adminLastSort(m.DeptID, self)
		}
		m.Title = strings.TrimSpace(m.Title)
		if m.Primary {
			out = append([]protocol.OrgMembership{m}, out...)
		} else {
			out = append(out, m)
		}
	}
	return out, ""
}

// adminDeptLines 是人员的部门名，主部门在前，用“、”分隔（导出用）。
func (s *Server) adminDeptLines(u *user) string {
	var names []string
	for _, m := range u.depts {
		names = append(names, s.deptRef(m.DeptID).Name)
	}
	return strings.Join(names, "、")
}

// ---- 部门群与群主 ----

// adminSyncGroups 让此人在部门群里的成员身份与组织一致：账号正常时是所属部门及其各级上级部门的部门群成员，
// 在本人任部门管理员的部门群里是群管理员；不再属于的部门群移出。只调整部门群，不动普通群。
// 加入、移出用会话模块的 convJoin、convDepart，群里会出现 members_added、member_removed 系统消息（操作人为系统）。
func (s *Server) adminSyncGroups(u *user) {
	want := map[int64]string{}
	if !u.disabled {
		for _, m := range u.depts {
			for id := m.DeptID; id != 0 && s.depts[id] != nil; id = s.depts[id].parentID {
				if g := s.depts[id].groupConvID; g != 0 {
					want[g] = protocol.ConvRoleMember
				}
			}
		}
		for _, r := range u.roles {
			if r.Role == protocol.AuthRoleDeptAdmin && r.Dept != nil && s.depts[r.Dept.ID] != nil {
				if g := s.depts[r.Dept.ID].groupConvID; g != 0 {
					want[g] = protocol.ConvRoleAdmin
				}
			}
		}
	}
	for _, c := range s.convs {
		if c.typ != protocol.ConvTypeGroup || c.deptID == 0 {
			continue
		}
		role, ok := want[c.id]
		mem := c.members[u.id]
		active := mem != nil && convActive(mem)
		switch {
		case ok && !active: // 生成 members_added，以前离开过的也按重新入群处理
			s.convJoin(c, []int64{u.id}, 0)
			c.members[u.id].role = role
		case ok && mem.role != protocol.ConvRoleOwner:
			mem.role = role
		case !ok && active: // 生成 member_removed，操作人为系统
			s.convDepart(c, []int64{u.id}, protocol.ConvStatusRemoved,
				protocol.SystemContent{Event: protocol.SysEventMemberRemoved, UserIDs: []int64{u.id}})
		}
	}
}
