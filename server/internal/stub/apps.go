package stub

// 应用登记与凭证、群机器人和统一认证的后台管理、应用信息与图标：docs/api/http/apps.md 的接口桩。
//
// 开放平台模块的五份文档（http/apps.md、open.md、hooks.md、sso.md、http/workbench.md）共用本文件的状态、示例数据和路由登记；
// 开放接口、群机器人、统一认证、工作台的接口分别在 open.go、hooks.go、sso.go、workbench.go。

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func init() {
	registerModule(module{name: appModName, seed: appSeed, routes: appRoutes})
}

const (
	appModName       = "open"    // modState 的键，五份文档共用
	appIconSize      = 128       // 图标边长，像素
	appIconMax       = 256 << 10 // 上传图标的大小上限
	appOldSecretTTL  = 24 * time.Hour
	appCallsMaxRange = 90 * 24 * time.Hour
	appLookupMax     = 100
)

// 本系统自带的应用：不在后台列表里，不能修改；应用信息里 builtin 为 true。
const (
	appBuiltinAI     int64 = 1 // AI 助手，与 docs/api/http/ai.md 示例里的应用 ID 一致
	appBuiltinNotice int64 = 2 // 公告助手
)

// 示例应用的 IP 白名单：本机和私有网段，局域网里联调都能调。
var appSampleAllowlist = []string{"127.0.0.1", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}

var appIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{2,31}$`)

// appState 是开放平台模块的全部状态。
type appState struct {
	apps  map[int64]*appRec
	calls []protocol.OpenCallRecord // 调用记录，按发生先后
	rate  map[string][]time.Time    // 频率限制的计数窗口，键带前缀：open:、recv:、hook:、wb:
	open  openState
	hook  hookState
	sso   ssoState
	wb    workbenchState
}

// appRec 是一个应用。info 里存可写字段和时间；Kinds、Groups、可见范围里的名称、IconURL、SecretLast4 在 appView 里算。
type appRec struct {
	info         protocol.OpenApp
	builtin      bool
	secret       string
	oldSecret    string
	oldSecretExp time.Time
	icon         []byte // 128×128 PNG；nil 表示没有图标
	iconVer      int
}

func appSt(s *Server) *appState {
	return modState[appState](s, appModName)
}

func (s *Server) appNow() time.Time {
	return s.now().UTC().Truncate(time.Millisecond)
}

// ---- 示例数据 ----

func appSeed(s *Server) {
	st := appSt(s)
	st.apps = map[int64]*appRec{}
	st.rate = map[string][]time.Time{}
	now := s.now().UTC().Truncate(time.Minute)
	created := now.Add(-60 * 24 * time.Hour)
	wq := s.userRef(9)
	it := protocol.OpenVisibleScope{DeptIDs: []int64{3}, UserIDs: []int64{}}
	icon := samplePNG(appIconSize, appIconSize)

	for _, b := range []*appRec{
		{builtin: true, info: protocol.OpenApp{ID: appBuiltinAI, Name: "AI 助手"}},
		{builtin: true, info: protocol.OpenApp{ID: appBuiltinNotice, Name: "公告助手"}},
	} {
		b.info.Status = protocol.OpenAppStatusActive
		b.info.CreatedAt, b.info.UpdatedAt = created, created
		st.apps[b.info.ID] = b
	}

	disabledAt := now.Add(-7 * 24 * time.Hour)
	for i, a := range []*appRec{
		{secret: "sk_stub-sso-test-secret", icon: icon, iconVer: 1, info: protocol.OpenApp{ //nolint:gosec // 接口桩的示例凭证
			ID: 5, AppID: "sso-test", Name: "单点登录测试系统", Desc: "统一认证联调用的测试系统", Contact: "信息技术部 王强",
			Scopes: []string{protocol.OpenScopeSSOLogin}, VisibleScope: it,
			RedirectURIs: []string{"https://sso-test.unit.local/oidc/callback"},
			LogoutURL:    "https://sso-test.unit.local/oidc/backchannel-logout",
			HomeURL:      "https://sso-test.unit.local/", SSOProtocol: protocol.SSOProtocolOIDC,
		}},
		{secret: "sk_stub-cas-test-secret", info: protocol.OpenApp{ //nolint:gosec // 接口桩的示例凭证
			ID: 6, AppID: "cas-test", Name: "CAS 测试客户端", Desc: "CAS 协议联调用的测试客户端", Contact: "信息技术部 王强",
			Scopes: []string{protocol.OpenScopeSSOLogin}, VisibleScope: it,
			RedirectURIs: []string{"https://cas-test.unit.local/login/cas"},
			LogoutURL:    "https://cas-test.unit.local/logout/cas",
			HomeURL:      "https://cas-test.unit.local/", SSOProtocol: protocol.SSOProtocolCAS,
		}},
		{secret: "sk_stub-inspect-secret", icon: icon, iconVer: 1, info: protocol.OpenApp{ //nolint:gosec // 接口桩的示例凭证
			ID: 7, AppID: "app7c2e91d4b03a", Name: "巡检脚本", Desc: "机房巡检结果和告警通知", Contact: "信息技术部 赵磊",
			Scopes: []string{protocol.OpenScopeMsgSend, protocol.OpenScopeFileUpload}, VisibleScope: it,
			GroupIDs: []int64{1101}, IPAllowlist: slices.Clone(appSampleAllowlist),
		}},
		{secret: "sk_stub-contacts-secret", info: protocol.OpenApp{ //nolint:gosec // 接口桩的示例凭证
			ID: 8, AppID: "contacts-sync", Name: "人员信息同步", Desc: "把通讯录同步到资产管理系统", Contact: "信息技术部 张伟",
			Scopes:       []string{protocol.OpenScopeContactRead},
			VisibleScope: protocol.OpenVisibleScope{DeptIDs: []int64{3}, UserIDs: []int64{41}},
			IPAllowlist:  slices.Clone(appSampleAllowlist),
		}},
		{secret: "sk_stub-disabled-secret", info: protocol.OpenApp{ //nolint:gosec // 接口桩的示例凭证
			ID: 9, AppID: "old-attendance", Name: "旧考勤系统", Desc: "已停用", Contact: "综合办公室 周敏",
			Scopes: []string{protocol.OpenScopeMsgSend}, VisibleScope: protocol.OpenVisibleScope{All: true},
			IPAllowlist: slices.Clone(appSampleAllowlist), Status: protocol.OpenAppStatusDisabled, DisabledAt: &disabledAt,
		}},
	} {
		at := created.Add(time.Duration(i) * 24 * time.Hour)
		a.info.CreatedBy, a.info.CreatedAt, a.info.UpdatedAt = wq, at, at
		if a.info.Status == "" {
			a.info.Status = protocol.OpenAppStatusActive
		}
		appNormalize(&a.info)
		st.apps[a.info.ID] = a
	}

	// 调用记录：今天的 6 条，2 条未成功（与原型“今天 · 6 条，2 条未成功”一致），其中失败的单点退出通知可以“立即重发”。
	ref := func(id int64) protocol.OpenAppRef { return protocol.OpenAppRef{ID: id, Name: st.apps[id].info.Name} }
	for _, r := range []protocol.OpenCallRecord{
		{ID: 7001, App: ref(7), Event: protocol.OpenCallEventToken, Summary: "换访问令牌", Result: protocol.OpenCallResultSuccess,
			IP: "10.10.2.15", HTTPStatus: http.StatusOK, LatencyMS: 12},
		{ID: 7002, App: ref(7), Event: protocol.OpenCallEventSendGroup, Summary: "发消息给群 · 项目周会", Result: protocol.OpenCallResultSuccess,
			IP: "10.10.2.15", HTTPStatus: http.StatusCreated, LatencyMS: 35},
		{ID: 7003, App: ref(5), Event: protocol.OpenCallEventSSOLogin, Summary: "单点登录 · 李娜（OIDC）", Result: protocol.OpenCallResultSuccess,
			IP: "10.10.3.21", LatencyMS: 8},
		{ID: 7004, App: ref(9), Event: protocol.OpenCallEventContactRead, Summary: "读取通讯录 · 应用已停用", Result: protocol.OpenCallResultRejected,
			ErrorCode: protocol.CodeOpenAppDisabled, IP: "10.10.5.8", HTTPStatus: http.StatusForbidden, LatencyMS: 3},
		{ID: 7005, App: ref(7), Event: protocol.OpenCallEventFileUpload, Summary: "上传文件 · 夜间备份报告.pdf", Result: protocol.OpenCallResultSuccess,
			IP: "10.10.2.15", HTTPStatus: http.StatusCreated, LatencyMS: 210},
		{ID: 7006, App: ref(6), Event: protocol.OpenCallEventSLONotify, Summary: "单点退出通知 · 张伟", Result: protocol.OpenCallResultFailed,
			Attempts: 5, CanRetry: true, ErrorCode: "http_503", HTTPStatus: http.StatusServiceUnavailable, LatencyMS: 5000},
	} {
		r.At = now.Add(-time.Duration(7100-r.ID) * 10 * time.Minute)
		if r.Attempts == 0 {
			r.Attempts = 1
		}
		if r.Result == protocol.OpenCallResultSuccess {
			r.RequestID = fmt.Sprintf("req_STUB%04d", r.ID)
		}
		st.calls = append(st.calls, r)
	}

	hookSeed(s, st, now)
	ssoSeed(s, st, now)
	st.wb.codes = map[string]*workbenchCode{}
	st.open.tokens = map[string]*openToken{}
	st.open.sent = map[string]openSent{}
	st.open.convs = map[[2]int64]int64{}
}

// ---- 路由 ----

func appRoutes(s *Server, pub, authed *gin.RouterGroup) {
	authed.GET("/api/v1/admin/apps", s.appList)
	authed.POST("/api/v1/admin/apps", s.appCreate)
	authed.GET("/api/v1/admin/apps/group-options", s.appGroupOptions)
	authed.GET("/api/v1/admin/apps/calls", s.appCalls)
	authed.POST("/api/v1/admin/apps/calls/:call_id/retry", s.appCallRetry)
	authed.GET("/api/v1/admin/apps/:id", s.appGet)
	authed.PATCH("/api/v1/admin/apps/:id", s.appUpdate)
	authed.POST("/api/v1/admin/apps/:id/disable", s.appDisable)
	authed.POST("/api/v1/admin/apps/:id/enable", s.appEnable)
	authed.POST("/api/v1/admin/apps/:id/rotate-secret", s.appRotateSecret)
	authed.PUT("/api/v1/admin/apps/:id/icon", s.appPutIcon)
	authed.DELETE("/api/v1/admin/apps/:id/icon", s.appDeleteIcon)
	authed.GET("/api/v1/apps/lookup", s.appLookup)
	pub.GET("/api/v1/apps/:id/icon", s.appIcon)

	hookRoutes(s, pub, authed)
	openRoutes(s, pub)
	ssoRoutes(s, pub, authed)
	workbenchRoutes(s, authed)
}

// ---- 公共小工具 ----

// appAdmin 判断当前用户是不是系统管理员；不是时写好 forbidden。
func (s *Server) appAdmin(c *gin.Context) bool {
	if !isSysadmin(s.curUser(c)) {
		reply(c, 0, nil, forbidden("只有系统管理员可以操作"))
		return false
	}
	return true
}

// appRandom 返回 n 字节随机数的 base64url 编码（不带填充）。
func appRandom(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// appHash 是只存哈希的凭证（Webhook key、Cookie、登录码）的 SHA-256。
func appHash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// appBaseURL 是本服务的地址：接口桩按请求的 Host 拼，没有 TLS 时是 http。
func appBaseURL(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host
}

// appRemoteIP 是 TCP 连接的对端地址；不看 X-Forwarded-For（open.md「接入前提」）。
func appRemoteIP(c *gin.Context) string {
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		return c.Request.RemoteAddr
	}
	return host
}

// appValidIP 判断白名单的一条：IPv4、IPv6 地址或 CIDR。
func appValidIP(entry string) bool {
	if _, err := netip.ParseAddr(entry); err == nil {
		return true
	}
	_, err := netip.ParsePrefix(entry)
	return err == nil
}

// appIPAllowed 判断 ip 是否在白名单里；白名单为空时不限制。
func appIPAllowed(list []string, ip string) bool {
	if len(list) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, e := range list {
		if p, err := netip.ParsePrefix(e); err == nil && p.Masked().Contains(addr) {
			return true
		}
		if a, err := netip.ParseAddr(e); err == nil && a.Unmap() == addr {
			return true
		}
	}
	return false
}

// appHTTPSURL 判断地址类字段：https://，有主机，不带片段；noQuery 时也不带查询参数（CAS 的回跳地址）。
func appHTTPSURL(raw string, noQuery bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.Contains(raw, "#") {
		return false
	}
	return !noQuery || !strings.Contains(raw, "?")
}

// appRateHit 是滑动窗口计数：窗口内已达 limit 次时返回要等的秒数（不计入），否则记一次并返回 0。
func appRateHit(m map[string][]time.Time, key string, now time.Time, window time.Duration, limit int) int {
	hits := m[key]
	i := 0
	for i < len(hits) && !hits[i].After(now.Add(-window)) {
		i++
	}
	hits = hits[i:]
	if len(hits) >= limit {
		m[key] = hits
		return max(1, int((hits[0].Add(window).Sub(now)+time.Second-1)/time.Second))
	}
	m[key] = append(hits, now)
	return 0
}

// appRateLimited 是 429 rate_limited，并写 Retry-After 响应头。
func appRateLimited(c *gin.Context, wait int, msg string) *apiError {
	c.Header("Retry-After", strconv.Itoa(wait))
	return fail(http.StatusTooManyRequests, protocol.CodeRateLimited, msg, nil)
}

// appRecordCall 写一条调用记录（后台“调用记录”），ID 新分配。
func (s *Server) appRecordCall(r protocol.OpenCallRecord) {
	st := appSt(s)
	r.ID = s.newID()
	if r.Attempts == 0 {
		r.Attempts = 1
	}
	st.calls = append(st.calls, r)
}

// appByAppID 按字符串的 app_id（凭证、OIDC client_id）找第三方应用。
func (s *Server) appByAppID(appID string) *appRec {
	if appID == "" {
		return nil
	}
	for _, a := range appSt(s).apps {
		if !a.builtin && a.info.AppID == appID {
			return a
		}
	}
	return nil
}

// appSortedApps 返回全部第三方应用，按数字 ID 升序。
func (s *Server) appSortedApps() []*appRec {
	var out []*appRec
	for _, a := range appSt(s).apps {
		if !a.builtin {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].info.ID < out[j].info.ID })
	return out
}

// appDedupe 去掉重复项，保持原来的顺序，返回新切片。
func appDedupe[T comparable](in []T) []T {
	out := make([]T, 0, len(in))
	for _, v := range in {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func appHas(a *appRec, scope string) bool {
	return slices.Contains(a.info.Scopes, scope)
}

// appHasServer 判断有没有服务端权限：msg:send、contact:read、file:upload 任一项。
func appHasServer(scopes []string) bool {
	return slices.Contains(scopes, protocol.OpenScopeMsgSend) || slices.Contains(scopes, protocol.OpenScopeContactRead) ||
		slices.Contains(scopes, protocol.OpenScopeFileUpload)
}

func appKinds(scopes []string) []string {
	kinds := []string{}
	if appHasServer(scopes) {
		kinds = append(kinds, protocol.OpenAppKindServer)
	}
	if slices.Contains(scopes, protocol.OpenScopeSSOLogin) {
		kinds = append(kinds, protocol.OpenAppKindSSO)
	}
	return kinds
}

// appInScope 判断 u 是否在可见范围（也是可登录范围）内：选中的部门含全部下级部门，一人多部门时任一部门在范围内即可。
func (s *Server) appInScope(vs protocol.OpenVisibleScope, u *user) bool {
	if u == nil {
		return false
	}
	if vs.All || slices.Contains(vs.UserIDs, u.id) {
		return true
	}
	return inDepts(u, s.appScopeDepts(vs))
}

// appScopeDepts 是可见范围覆盖的部门：全部人员时是全部部门，否则是选中的部门和它们的下级部门。
func (s *Server) appScopeDepts(vs protocol.OpenVisibleScope) []int64 {
	var ids []int64
	if vs.All {
		for id := range s.depts {
			ids = append(ids, id)
		}
	} else {
		for _, d := range vs.DeptIDs {
			ids = append(ids, s.subDepts(d)...)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// appSecretOK 校验 secret：当前的，或轮换后 24 小时内的旧 secret；定长比较。
func appSecretOK(a *appRec, secret string, now time.Time) bool {
	if secret == "" {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(secret), []byte(a.secret)) == 1 {
		return true
	}
	return a.oldSecret != "" && now.Before(a.oldSecretExp) &&
		subtle.ConstantTimeCompare([]byte(secret), []byte(a.oldSecret)) == 1
}

func appIconURL(a *appRec) string {
	if a.icon == nil {
		return ""
	}
	return fmt.Sprintf("/api/v1/apps/%d/icon?v=%d", a.info.ID, a.iconVer)
}

// appNormalize 把应用对象里没有值的切片补成空切片，保证响应里是 [] 而不是 null。
func appNormalize(v *protocol.OpenApp) {
	nonNil := func(p *[]int64) {
		if *p == nil {
			*p = []int64{}
		}
	}
	nonNilS := func(p *[]string) {
		if *p == nil {
			*p = []string{}
		}
	}
	nonNilS(&v.Scopes)
	nonNilS(&v.IPAllowlist)
	nonNilS(&v.RedirectURIs)
	nonNil(&v.GroupIDs)
	nonNil(&v.VisibleScope.DeptIDs)
	nonNil(&v.VisibleScope.UserIDs)
}

// appScopeView 是响应里的可见范围：补上部门和人员的名称。
func (s *Server) appScopeView(vs protocol.OpenVisibleScope) protocol.OpenVisibleScope {
	v := protocol.OpenVisibleScope{All: vs.All, DeptIDs: slices.Clone(vs.DeptIDs), UserIDs: slices.Clone(vs.UserIDs)}
	if v.DeptIDs == nil {
		v.DeptIDs = []int64{}
	}
	if v.UserIDs == nil {
		v.UserIDs = []int64{}
	}
	depts, users := []protocol.DeptRef{}, []protocol.UserRef{}
	for _, id := range v.DeptIDs {
		depts = append(depts, s.deptRef(id))
	}
	for _, id := range v.UserIDs {
		users = append(users, s.userRef(id))
	}
	v.Depts, v.Users = &depts, &users
	return v
}

// appView 是后台看到的应用对象。
func (s *Server) appView(a *appRec) protocol.OpenApp {
	v := a.info
	v.Scopes = slices.Clone(a.info.Scopes)
	v.Kinds = appKinds(v.Scopes)
	v.VisibleScope = s.appScopeView(a.info.VisibleScope)
	v.GroupIDs = slices.Clone(a.info.GroupIDs)
	v.Groups = []protocol.OpenGroupRef{}
	for _, id := range v.GroupIDs {
		name := ""
		if c := s.convs[id]; c != nil {
			name = c.name
		}
		v.Groups = append(v.Groups, protocol.OpenGroupRef{ID: id, Name: name})
	}
	v.IPAllowlist = slices.Clone(a.info.IPAllowlist)
	v.RedirectURIs = slices.Clone(a.info.RedirectURIs)
	appNormalize(&v)
	v.IconURL = appIconURL(a)
	if n := len(a.secret); n >= 4 {
		v.SecretLast4 = a.secret[n-4:]
	}
	v.OldSecretExpiresAt = nil
	if a.oldSecret != "" && s.appNow().Before(a.oldSecretExp) {
		exp := a.oldSecretExp
		v.OldSecretExpiresAt = &exp
	}
	return v
}

// appValidate 按 apps.md「校验」检查合并后的应用对象，出错字段写进 fields；顺带整理切片（去重、补空）。
func (s *Server) appValidate(v *protocol.OpenApp, fields map[string]any) {
	v.Name = strings.TrimSpace(v.Name)
	switch n := utf8.RuneCountInString(v.Name); {
	case n == 0:
		fields["name"] = "required"
	case n > 32:
		fields["name"] = "too_long"
	}
	if utf8.RuneCountInString(v.Desc) > 64 {
		fields["desc"] = "too_long"
	}
	if utf8.RuneCountInString(v.Contact) > 64 {
		fields["contact"] = "too_long"
	}

	v.Scopes = appDedupe(v.Scopes)
	if len(v.Scopes) == 0 {
		fields["scopes"] = "required"
	}
	for _, sc := range v.Scopes {
		switch sc {
		case protocol.OpenScopeMsgSend, protocol.OpenScopeContactRead, protocol.OpenScopeFileUpload, protocol.OpenScopeSSOLogin:
		default:
			fields["scopes"] = "invalid"
		}
	}
	server, ssoLogin := appHasServer(v.Scopes), slices.Contains(v.Scopes, protocol.OpenScopeSSOLogin)
	send := slices.Contains(v.Scopes, protocol.OpenScopeMsgSend)

	vs := &v.VisibleScope
	vs.Depts, vs.Users = nil, nil
	vs.DeptIDs, vs.UserIDs = appDedupe(vs.DeptIDs), appDedupe(vs.UserIDs)
	if vs.All {
		vs.DeptIDs, vs.UserIDs = []int64{}, []int64{}
	}
	v.GroupIDs = appDedupe(v.GroupIDs)
	if (send || ssoLogin || slices.Contains(v.Scopes, protocol.OpenScopeContactRead)) && !vs.All &&
		len(vs.DeptIDs) == 0 && len(vs.UserIDs) == 0 {
		fields["visible_scope"] = "required"
	}
	for _, id := range vs.DeptIDs {
		if s.depts[id] == nil {
			fields["visible_scope.dept_ids"] = "not_found"
		}
	}
	for _, id := range vs.UserIDs {
		if s.users[id] == nil {
			fields["visible_scope.user_ids"] = "not_found"
		}
	}

	if len(v.GroupIDs) > 0 && !send {
		fields["group_ids"] = "not_allowed"
	}
	for _, id := range v.GroupIDs {
		if c := s.convs[id]; c == nil || c.typ != protocol.ConvTypeGroup {
			fields["group_ids"] = "not_found"
		}
	}

	switch {
	case len(v.IPAllowlist) == 0 && server:
		fields["ip_allowlist"] = "required"
	case len(v.IPAllowlist) > 50:
		fields["ip_allowlist"] = "too_many"
	}
	for _, e := range v.IPAllowlist {
		if !appValidIP(e) {
			fields["ip_allowlist"] = "invalid"
		}
	}

	switch v.SSOProtocol {
	case "":
		if ssoLogin {
			fields["sso_protocol"] = "required"
		}
	case protocol.SSOProtocolOIDC, protocol.SSOProtocolCAS:
		if !ssoLogin {
			fields["sso_protocol"] = "not_allowed"
		}
	default:
		fields["sso_protocol"] = "invalid"
	}
	switch {
	case len(v.RedirectURIs) == 0 && ssoLogin:
		fields["redirect_uris"] = "required"
	case len(v.RedirectURIs) > 10:
		fields["redirect_uris"] = "too_many"
	}
	for _, u := range v.RedirectURIs {
		if !appHTTPSURL(u, v.SSOProtocol == protocol.SSOProtocolCAS) {
			fields["redirect_uris"] = "invalid"
		}
	}
	if v.LogoutURL != "" && !appHTTPSURL(v.LogoutURL, false) {
		fields["logout_url"] = "invalid"
	}
	if v.HomeURL != "" && !appHTTPSURL(v.HomeURL, false) {
		fields["home_url"] = "invalid"
	}
	if v.OIDCPublicClient && v.SSOProtocol != protocol.SSOProtocolOIDC {
		fields["oidc_public_client"] = "not_allowed"
	}
	appNormalize(v)
}

// appNameTaken 判断名称是否已被别的应用（含自带应用）使用。
func (s *Server) appNameTaken(name string, self int64) bool {
	for _, a := range appSt(s).apps {
		if a.info.ID != self && a.info.Name == name {
			return true
		}
	}
	return false
}

// appFind 按路径参数 id 找后台能管的应用：不存在或是自带应用时写好 not_found。
func (s *Server) appFind(c *gin.Context) *appRec {
	id, e := pathID(c, "id")
	if e == nil {
		if a := appSt(s).apps[id]; a != nil && !a.builtin {
			return a
		}
	}
	reply(c, 0, nil, notFoundMsg("应用不存在"))
	return nil
}

// ---- 系统管理员：应用 ----

func (s *Server) appList(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	apps := s.appSortedApps()
	sort.SliceStable(apps, func(i, j int) bool {
		if !apps[i].info.CreatedAt.Equal(apps[j].info.CreatedAt) {
			return apps[i].info.CreatedAt.After(apps[j].info.CreatedAt)
		}
		return apps[i].info.ID > apps[j].info.ID
	})
	items := []protocol.OpenApp{}
	for _, a := range apps {
		items = append(items, s.appView(a))
	}
	reply(c, http.StatusOK, protocol.OpenAppListResponse{Items: items}, nil)
}

func (s *Server) appCreate(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	var req protocol.OpenAppCreateRequest
	if !bindJSON(c, &req) {
		return
	}
	now := s.appNow()
	v := protocol.OpenApp{
		AppID: req.AppID, Name: req.Name, Desc: req.Desc, Contact: req.Contact, Scopes: req.Scopes,
		GroupIDs: req.GroupIDs, IPAllowlist: req.IPAllowlist, RedirectURIs: req.RedirectURIs,
		LogoutURL: req.LogoutURL, HomeURL: req.HomeURL, SSOProtocol: req.SSOProtocol, OIDCPublicClient: req.OIDCPublicClient,
	}
	if req.VisibleScope != nil {
		v.VisibleScope = *req.VisibleScope
	}
	fields := map[string]any{}
	if req.AppID != "" && !appIDPattern.MatchString(req.AppID) {
		fields["app_id"] = "invalid"
	}
	s.appValidate(&v, fields)
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if s.appNameTaken(v.Name, 0) {
		reply(c, 0, nil, conflictMsg("已有同名的应用"))
		return
	}
	if v.AppID == "" {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		v.AppID = "app" + hex.EncodeToString(b)
	} else if s.appByAppID(v.AppID) != nil {
		reply(c, 0, nil, fail(http.StatusConflict, protocol.CodeOpenAppIDTaken, "应用 ID 已被使用，请换一个", nil))
		return
	}
	v.ID = s.newID()
	v.Status = protocol.OpenAppStatusActive
	v.CreatedBy = s.userRef(s.curUser(c).id)
	v.CreatedAt, v.UpdatedAt = now, now
	a := &appRec{info: v, secret: "sk_" + appRandom(32)}
	appSt(s).apps[v.ID] = a
	reply(c, http.StatusCreated, protocol.OpenAppCreateResponse{App: s.appView(a), AppSecret: a.secret}, nil)
}

func (s *Server) appGet(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	if a := s.appFind(c); a != nil {
		reply(c, http.StatusOK, s.appView(a), nil)
	}
}

func (s *Server) appUpdate(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	a := s.appFind(c)
	if a == nil {
		return
	}
	var req protocol.OpenAppUpdateRequest
	if !bindJSON(c, &req) {
		return
	}
	v := a.info
	v.Scopes, v.GroupIDs = slices.Clone(v.Scopes), slices.Clone(v.GroupIDs)
	v.IPAllowlist, v.RedirectURIs = slices.Clone(v.IPAllowlist), slices.Clone(v.RedirectURIs)
	v.VisibleScope.DeptIDs, v.VisibleScope.UserIDs = slices.Clone(v.VisibleScope.DeptIDs), slices.Clone(v.VisibleScope.UserIDs)
	setS := func(dst *string, p *string) {
		if p != nil {
			*dst = *p
		}
	}
	setS(&v.Name, req.Name)
	setS(&v.Desc, req.Desc)
	setS(&v.Contact, req.Contact)
	setS(&v.LogoutURL, req.LogoutURL)
	setS(&v.HomeURL, req.HomeURL)
	setS(&v.SSOProtocol, req.SSOProtocol)
	if req.Scopes != nil {
		v.Scopes = *req.Scopes
	}
	if req.VisibleScope != nil {
		v.VisibleScope = *req.VisibleScope
	}
	if req.GroupIDs != nil {
		v.GroupIDs = *req.GroupIDs
	}
	if req.IPAllowlist != nil {
		v.IPAllowlist = *req.IPAllowlist
	}
	if req.RedirectURIs != nil {
		v.RedirectURIs = *req.RedirectURIs
	}
	if req.OIDCPublicClient != nil {
		v.OIDCPublicClient = *req.OIDCPublicClient
	}
	fields := map[string]any{}
	s.appValidate(&v, fields)
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if s.appNameTaken(v.Name, a.info.ID) {
		reply(c, 0, nil, conflictMsg("已有同名的应用"))
		return
	}
	v.UpdatedAt = s.appNow()
	a.info = v
	reply(c, http.StatusOK, s.appView(a), nil)
}

func (s *Server) appDisable(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	a := s.appFind(c)
	if a == nil {
		return
	}
	if a.info.Status != protocol.OpenAppStatusDisabled {
		now := s.appNow()
		a.info.Status, a.info.DisabledAt, a.info.UpdatedAt = protocol.OpenAppStatusDisabled, &now, now
	}
	reply(c, http.StatusOK, s.appView(a), nil)
}

func (s *Server) appEnable(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	a := s.appFind(c)
	if a == nil {
		return
	}
	if a.info.Status != protocol.OpenAppStatusActive {
		a.info.Status, a.info.DisabledAt, a.info.UpdatedAt = protocol.OpenAppStatusActive, nil, s.appNow()
		// 之前签发的令牌不恢复，需要重新换令牌。
		st := appSt(s)
		for k, t := range st.open.tokens {
			if t.appID == a.info.ID {
				delete(st.open.tokens, k)
			}
		}
	}
	reply(c, http.StatusOK, s.appView(a), nil)
}

func (s *Server) appRotateSecret(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	a := s.appFind(c)
	if a == nil {
		return
	}
	now := s.appNow()
	// 只保留一个旧 secret：24 小时内再次轮换，更早的那个立即失效。
	a.oldSecret, a.oldSecretExp = a.secret, now.Add(appOldSecretTTL)
	a.secret = "sk_" + appRandom(32)
	a.info.UpdatedAt = now
	reply(c, http.StatusOK, protocol.OpenAppRotateSecretResponse{AppSecret: a.secret, OldSecretExpiresAt: a.oldSecretExp}, nil)
}

func (s *Server) appPutIcon(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	a := s.appFind(c)
	if a == nil {
		return
	}
	ct := c.ContentType()
	if ct != "image/png" && ct != "image/jpeg" {
		reply(c, 0, nil, badField("content_type", "invalid"))
		return
	}
	data, err := io.ReadAll(io.LimitReader(c.Request.Body, appIconMax+1))
	if err != nil {
		reply(c, 0, nil, badField("body", "unreadable"))
		return
	}
	if len(data) > appIconMax {
		reply(c, 0, nil, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "图标不能超过 256 KB", nil))
		return
	}
	var img image.Image
	if ct == "image/png" {
		img, err = png.Decode(bytes.NewReader(data))
	} else {
		img, err = jpeg.Decode(bytes.NewReader(data))
	}
	if err != nil || img.Bounds().Empty() {
		reply(c, 0, nil, badField("body", "invalid_image"))
		return
	}
	a.icon = appIconPNG(img)
	a.iconVer++
	a.info.UpdatedAt = s.appNow()
	reply(c, http.StatusOK, protocol.OpenAppIconResponse{IconURL: appIconURL(a)}, nil)
}

// appIconPNG 把图片从中间裁成正方形、缩放到 128×128（最近邻），转成 PNG。
func appIconPNG(src image.Image) []byte {
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	x0, y0 := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	dst := image.NewRGBA(image.Rect(0, 0, appIconSize, appIconSize))
	for y := 0; y < appIconSize; y++ {
		for x := 0; x < appIconSize; x++ {
			dst.Set(x, y, src.At(x0+x*side/appIconSize, y0+y*side/appIconSize))
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, dst)
	return buf.Bytes()
}

func (s *Server) appDeleteIcon(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	a := s.appFind(c)
	if a == nil {
		return
	}
	if a.icon != nil {
		a.icon = nil
		a.info.UpdatedAt = s.appNow()
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) appGroupOptions(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	q := strings.TrimSpace(c.Query("q"))
	if n := utf8.RuneCountInString(q); n == 0 || n > 32 {
		reply(c, 0, nil, badField("q", "invalid"))
		return
	}
	limit := 20
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 50 {
			reply(c, 0, nil, badField("limit", "out_of_range"))
			return
		}
		limit = n
	}
	items := []protocol.OpenGroupOption{}
	for _, cv := range s.convs {
		if cv.typ == protocol.ConvTypeGroup && strings.Contains(strings.ToLower(cv.name), strings.ToLower(q)) {
			items = append(items, protocol.OpenGroupOption{ID: cv.id, Name: cv.name, MemberCount: len(cv.members)})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	if len(items) > limit {
		items = items[:limit]
	}
	reply(c, http.StatusOK, protocol.OpenGroupOptionsResponse{Items: items}, nil)
}

// appTimeRange 读查询参数 from、to（RFC 3339）：都不传时为最近 24 小时，最早 90 天前；to 不传时不设上限。
func appTimeRange(c *gin.Context, now time.Time) (from, to time.Time, e *apiError) {
	parse := func(name string) (time.Time, *apiError) {
		v := c.Query(name)
		if v == "" {
			return time.Time{}, nil
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return time.Time{}, badField(name, "invalid")
		}
		return t, nil
	}
	if from, e = parse("from"); e != nil {
		return
	}
	if to, e = parse("to"); e != nil {
		return
	}
	if from.IsZero() {
		end := now
		if !to.IsZero() {
			end = to
		}
		from = end.Add(-24 * time.Hour)
	}
	if earliest := now.Add(-appCallsMaxRange); from.Before(earliest) {
		from = earliest
	}
	return from, to, nil
}

// appInRange 判断 at 是否在 [from, to)；to 为零值时不设上限。
func appInRange(at, from, to time.Time) bool {
	return !at.Before(from) && (to.IsZero() || at.Before(to))
}

// appQueryID 读可选的数字查询参数；不是正整数时返回 invalid_request。
func appQueryID(c *gin.Context, name string) (int64, *apiError) {
	v := c.Query(name)
	if v == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, badField(name, "invalid")
	}
	return id, nil
}

func (s *Server) appCalls(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	from, to, e := appTimeRange(c, s.appNow())
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	appID, e := appQueryID(c, "app_id")
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	result := c.Query("result")
	if result != "" && result != protocol.OpenCallResultSuccess && result != protocol.OpenCallResultFailed {
		reply(c, 0, nil, badField("result", "invalid"))
		return
	}
	var items []protocol.OpenCallRecord
	failed := 0
	for _, r := range appSt(s).calls {
		ok := r.Result == protocol.OpenCallResultSuccess
		if !appInRange(r.At, from, to) || (appID != 0 && r.App.ID != appID) ||
			(result == protocol.OpenCallResultSuccess && !ok) || (result == protocol.OpenCallResultFailed && ok) {
			continue
		}
		if !ok {
			failed++
		}
		items = append(items, r)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].At.Equal(items[j].At) {
			return items[i].At.After(items[j].At)
		}
		return items[i].ID > items[j].ID
	})
	pg, next, e := page(c, items)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.OpenCallsResponse{Items: pg, NextCursor: next, Total: len(items), Failed: failed}, nil)
}

func (s *Server) appCallRetry(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	id, e := pathID(c, "call_id")
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	st := appSt(s)
	for i := range st.calls {
		r := &st.calls[i]
		if r.ID != id {
			continue
		}
		if r.Event != protocol.OpenCallEventSLONotify || r.Result != protocol.OpenCallResultFailed {
			reply(c, 0, nil, conflictMsg("只有失败的单点退出通知可以立即重发"))
			return
		}
		// 接口桩不真的发出退出通知：记为重试中，停在这个状态。
		r.Result, r.CanRetry = protocol.OpenCallResultRetrying, false
		r.Attempts++
		reply(c, http.StatusOK, *r, nil)
		return
	}
	reply(c, 0, nil, notFoundMsg("调用记录不存在"))
}

// ---- 普通用户：应用和机器人信息 ----

// appCanDo 是第三方应用按权限范围生成的“能做什么”。
var appCanDo = []struct{ scope, text string }{
	{protocol.OpenScopeMsgSend, "给你发通知和卡片消息"},
	{protocol.OpenScopeContactRead, "读取通讯录里的姓名、部门和工号"},
	{protocol.OpenScopeFileUpload, "在消息里发送文件"},
	{protocol.OpenScopeSSOLogin, "用你的账号登录该系统"},
}

// appQueryIDs 读重复的数字查询参数，最多 appLookupMax 个。
func appQueryIDs(c *gin.Context, name string) ([]int64, *apiError) {
	vals := c.QueryArray(name)
	if len(vals) > appLookupMax {
		return nil, badField(name, "too_many")
	}
	var ids []int64
	for _, v := range vals {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, badField(name, "invalid")
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (s *Server) appLookup(c *gin.Context) {
	appIDs, e := appQueryIDs(c, "app_ids")
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	robotIDs, e := appQueryIDs(c, "robot_ids")
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	if len(appIDs) == 0 && len(robotIDs) == 0 {
		reply(c, 0, nil, invalidRequest(map[string]any{"app_ids": "required", "robot_ids": "required"}))
		return
	}
	st := appSt(s)
	me := s.curUser(c)
	resp := protocol.OpenLookupResponse{Apps: []protocol.OpenAppProfile{}, Robots: []protocol.RobotProfile{}}
	for _, id := range appIDs {
		a := st.apps[id]
		if a == nil {
			continue
		}
		p := protocol.OpenAppProfile{ID: a.info.ID, Name: a.info.Name, IconURL: appIconURL(a), Desc: a.info.Desc,
			Builtin: a.builtin, CanDo: []string{}, CannotDo: []string{}, Status: a.info.Status}
		if !a.builtin {
			for _, cd := range appCanDo {
				if appHas(a, cd.scope) {
					p.CanDo = append(p.CanDo, cd.text)
				}
			}
			p.CannotDo = []string{"看不到你和别人的聊天", "收不到你的回复"}
		}
		resp.Apps = append(resp.Apps, p)
	}
	for _, id := range robotIDs {
		r := st.hook.robots[id]
		if r == nil {
			continue
		}
		if cv := s.convs[r.info.ConvID]; cv == nil || cv.members[me.id] == nil {
			continue
		}
		status := r.info.Status
		if r.deleted {
			status = protocol.RobotStatusDeleted
		}
		resp.Robots = append(resp.Robots, protocol.RobotProfile{ID: r.info.ID, ConvID: r.info.ConvID, Name: r.info.Name,
			Desc: r.info.Desc, Format: r.info.Format, Status: status})
	}
	reply(c, http.StatusOK, resp, nil)
}

// appIcon 取应用图标，不需要登录。
func (s *Server) appIcon(c *gin.Context) {
	id, e := pathID(c, "id")
	if e == nil {
		if a := appSt(s).apps[id]; a != nil && !a.builtin && a.icon != nil {
			c.Header("Cache-Control", "public, max-age=86400")
			c.Header("X-Content-Type-Options", "nosniff")
			c.Data(http.StatusOK, "image/png", a.icon)
			return
		}
	}
	reply(c, 0, nil, notFoundMsg("图标不存在"))
}
