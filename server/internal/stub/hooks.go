package stub

// 群机器人：docs/api/hooks.md（Webhook /hooks/robot/{key}）和 docs/api/http/apps.md 里群机器人的管理接口
// （群设置 /api/v1/convs/{conv_id}/robots、后台 /api/v1/admin/robots）的接口桩。

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/iprange"
	"im/server/internal/protocol"
)

const (
	hookMaxRobots  = 10              // 每个群的机器人上限
	hookBodyMax    = 64 << 10        // 请求体上限
	hookSignWindow = 5 * time.Minute // 签名 timestamp 与服务器时间的最大差
	hookRate       = 20              // 每个机器人每分钟条数
	hookIPMax      = 20
)

// hookState 是群机器人的状态。
type hookState struct {
	robots   map[int64]*hookRobot
	keys     map[string]*hookRobot // Webhook key 的 SHA-256 → 机器人；重置、删除后旧 key 移除
	settings protocol.RobotSettings
}

type hookRobot struct {
	info       protocol.Robot // IPAllowlist 存全量，按调用人在 hookView 里决定给不给
	keyHash    string
	signSecret string
	deleted    bool
	pushes     []time.Time // 推送成功的时间，算今日条数
}

func hookSeed(s *Server, st *appState, now time.Time) {
	st.hook = hookState{robots: map[int64]*hookRobot{}, keys: map[string]*hookRobot{},
		settings: protocol.RobotSettings{Enabled: true, Scope: protocol.RobotScopeAll, DeptIDs: []int64{}}}
	created := now.Add(-20 * 24 * time.Hour)
	pushed := now.Add(-42 * time.Minute)
	for _, r := range []struct {
		info        protocol.Robot
		key, secret string
	}{
		{key: "stub-alarm-robot-key-0000000000000000000000", secret: "SEC" + strings.Repeat("a1b2c3d4", 8),
			info: protocol.Robot{ID: 12, ConvID: 1101, Name: "告警机器人", Desc: "巡检脚本", Format: protocol.RobotFormatWeCom,
				SignEnabled: true, CreatedBy: s.userRef(9), LastPushedAt: &pushed}},
		{key: "stub-build-robot-key-0000000000000000000000",
			info: protocol.Robot{ID: 13, ConvID: 1024, Name: "构建通知", Desc: "CI 构建结果", Format: protocol.RobotFormatNative,
				CreatedBy: s.userRef(21)}},
	} {
		r.info.Status, r.info.CreatedAt, r.info.IPAllowlist = protocol.RobotStatusActive, created, ptrOf([]string{})
		rb := &hookRobot{info: r.info, keyHash: appHash(r.key), signSecret: r.secret}
		if rb.info.LastPushedAt != nil {
			rb.pushes = []time.Time{*rb.info.LastPushedAt}
		}
		st.hook.robots[rb.info.ID] = rb
		st.hook.keys[rb.keyHash] = rb
	}
}

func hookRoutes(s *Server, pub, authed *gin.RouterGroup) {
	authed.GET("/api/v1/admin/robots/settings", s.hookGetSettings)
	authed.PUT("/api/v1/admin/robots/settings", s.hookPutSettings)
	authed.GET("/api/v1/admin/robots", s.hookAdminList)
	authed.POST("/api/v1/admin/robots/:robot_id/disable", s.hookAdminDisable)
	authed.POST("/api/v1/admin/robots/:robot_id/enable", s.hookAdminEnable)

	authed.GET("/api/v1/convs/:conv_id/robots", s.hookList)
	authed.POST("/api/v1/convs/:conv_id/robots", s.hookCreate)
	authed.PATCH("/api/v1/convs/:conv_id/robots/:robot_id", s.hookUpdate)
	authed.DELETE("/api/v1/convs/:conv_id/robots/:robot_id", s.hookDelete)
	authed.POST("/api/v1/convs/:conv_id/robots/:robot_id/disable", s.hookDisable)
	authed.POST("/api/v1/convs/:conv_id/robots/:robot_id/enable", s.hookEnable)
	authed.POST("/api/v1/convs/:conv_id/robots/:robot_id/reset-key", s.hookResetKey)
	authed.POST("/api/v1/convs/:conv_id/robots/:robot_id/reset-sign-secret", s.hookResetSign)

	pub.POST(httpapi.HookPrefix+"*key", s.hookPush)
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		pub.Handle(m, httpapi.HookPrefix+"*key", hookMethodNotAllowed)
	}
}

// ---- 公共 ----

// hookView 是机器人对象；IP 白名单只给群主、群管理员和系统管理员。
func hookView(r *hookRobot, withIP bool) protocol.Robot {
	v := r.info
	v.IPAllowlist = nil
	if withIP {
		v.IPAllowlist = ptrOf(append([]string{}, *r.info.IPAllowlist...))
	}
	return v
}

// hookDept 是群所在的部门：部门群取对应部门，普通群取群主的主部门。
func (s *Server) hookDept(cv *conv) int64 {
	if cv.deptID != 0 {
		return cv.deptID
	}
	if u := s.users[cv.ownerID]; u != nil {
		return primaryDept(u)
	}
	return 0
}

// hookBlocked 是本群机器人不能添加和推送的原因：feature_disabled、robot_dept_not_allowed；可用时为空。
func (s *Server) hookBlocked(cv *conv) string {
	set := appSt(s).hook.settings
	if !set.Enabled {
		return protocol.CodeFeatureDisabled
	}
	if set.Scope == protocol.RobotScopeDepts {
		dept := s.hookDept(cv)
		for _, id := range set.DeptIDs {
			for _, sub := range s.subDepts(id) {
				if sub == dept {
					return ""
				}
			}
		}
		return protocol.CodeRobotDeptNotAllowed
	}
	return ""
}

func hookBlockedErr(reason string) *apiError {
	if reason == protocol.CodeFeatureDisabled {
		return fail(http.StatusForbidden, protocol.CodeFeatureDisabled, "系统管理员已关闭群机器人", nil)
	}
	return fail(http.StatusForbidden, protocol.CodeRobotDeptNotAllowed, "本群所在部门不允许使用群机器人", nil)
}

// hookNewKey 生成 Webhook key（32 字节随机数的 base64url，43 个字符）。
func hookNewKey() string { return appRandom(32) }

// hookNewSecret 生成签名密钥：SEC 加 64 个十六进制字符。
func hookNewSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "SEC" + hex.EncodeToString(b)
}

func hookURL(c *gin.Context, key string) string {
	return appBaseURL(c) + "/hooks/robot/" + key
}

// hookCheckFields 校验名称、说明、兼容格式、IP 白名单，出错字段写进 fields。
func hookCheckFields(name, desc, format *string, ips *[]string, fields map[string]any) {
	if name != nil {
		if n := utf8.RuneCountInString(strings.TrimSpace(*name)); n == 0 || n > 16 {
			fields["name"] = "invalid"
		}
	}
	if desc != nil && utf8.RuneCountInString(*desc) > 32 {
		fields["desc"] = "too_long"
	}
	if format != nil {
		switch *format {
		case protocol.RobotFormatNative, protocol.RobotFormatWeCom, protocol.RobotFormatDingTalk:
		default:
			fields["format"] = "invalid"
		}
	}
	if ips != nil {
		if len(*ips) > hookIPMax {
			fields["ip_allowlist"] = "too_many"
		}
		list, ok := iprange.Clean(*ips)
		if !ok {
			fields["ip_allowlist"] = "invalid"
		}
		*ips = list
	}
}

// ---- 群主和群管理员：群机器人 ----

// hookConv 找群和本人的成员记录：会话不存在或不是群聊返回 not_found，不是成员返回 not_member。
func (s *Server) hookConv(c *gin.Context) (*conv, *member, *apiError) {
	id, e := pathID(c, "conv_id")
	if e != nil {
		return nil, nil, notFoundMsg("群不存在")
	}
	cv := s.convs[id]
	if cv == nil || cv.typ != protocol.ConvTypeGroup {
		return nil, nil, notFoundMsg("群不存在")
	}
	mem := cv.members[s.curUser(c).id]
	if mem == nil {
		return nil, nil, fail(http.StatusForbidden, protocol.CodeNotMember, "你不是这个群的成员", nil)
	}
	return cv, mem, nil
}

func hookCanManage(mem *member) bool {
	return mem.role == protocol.ConvRoleOwner || mem.role == protocol.ConvRoleAdmin
}

// hookManaged 找本群里本人能管理的机器人；不通过时已写好错误响应。
func (s *Server) hookManaged(c *gin.Context) (*conv, *hookRobot) {
	cv, mem, e := s.hookConv(c)
	if e == nil && !hookCanManage(mem) {
		e = forbidden("只有群主和群管理员可以管理机器人")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return nil, nil
	}
	id, _ := pathID(c, "robot_id")
	r := appSt(s).hook.robots[id]
	if r == nil || r.deleted || r.info.ConvID != cv.id {
		reply(c, 0, nil, notFoundMsg("机器人不存在"))
		return nil, nil
	}
	return cv, r
}

func (s *Server) hookList(c *gin.Context) {
	cv, mem, e := s.hookConv(c)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	manage := hookCanManage(mem)
	items := []protocol.Robot{}
	for _, r := range s.hookRobotsOf(cv.id) {
		items = append(items, hookView(r, manage))
	}
	reply(c, http.StatusOK, protocol.RobotListResponse{Items: items, CanManage: manage, BlockedReason: s.hookBlocked(cv),
		MaxRobots: hookMaxRobots}, nil)
}

// hookRobotsOf 返回群里没删除的机器人，按添加时间（ID）排序。
func (s *Server) hookRobotsOf(convID int64) []*hookRobot {
	var out []*hookRobot
	for _, r := range s.hookSorted() {
		if r.info.ConvID == convID && !r.deleted {
			out = append(out, r)
		}
	}
	return out
}

func (s *Server) hookSorted() []*hookRobot {
	var out []*hookRobot
	for _, r := range appSt(s).hook.robots {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].info.ID < out[j].info.ID })
	return out
}

func (s *Server) hookCreate(c *gin.Context) {
	cv, mem, e := s.hookConv(c)
	if e == nil && !hookCanManage(mem) {
		e = forbidden("只有群主和群管理员可以添加机器人")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.RobotCreateRequest
	if !bindJSON(c, &req) {
		return
	}
	fields := map[string]any{}
	hookCheckFields(&req.Name, &req.Desc, &req.Format, &req.IPAllowlist, fields)
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if reason := s.hookBlocked(cv); reason != "" {
		reply(c, 0, nil, hookBlockedErr(reason))
		return
	}
	if len(s.hookRobotsOf(cv.id)) >= hookMaxRobots {
		reply(c, 0, nil, fail(http.StatusConflict, protocol.CodeRobotLimitReached, "本群机器人已达上限（10 个）", nil))
		return
	}
	st := appSt(s)
	key := hookNewKey()
	r := &hookRobot{keyHash: appHash(key), info: protocol.Robot{ID: s.newID(), ConvID: cv.id, Name: strings.TrimSpace(req.Name),
		Desc: req.Desc, Format: req.Format, SignEnabled: req.SignEnabled, IPAllowlist: ptrOf(append([]string{}, req.IPAllowlist...)),
		Status: protocol.RobotStatusActive, CreatedBy: s.userRef(s.curUser(c).id), CreatedAt: s.appNow()}}
	creds := protocol.RobotCredentials{WebhookURL: hookURL(c, key)}
	if r.info.SignEnabled {
		r.signSecret = hookNewSecret()
		creds.SignSecret = r.signSecret
	}
	st.hook.robots[r.info.ID] = r
	st.hook.keys[r.keyHash] = r
	reply(c, http.StatusCreated, protocol.RobotCreateResponse{Robot: hookView(r, true), Credentials: creds}, nil)
}

func (s *Server) hookUpdate(c *gin.Context) {
	cv, r := s.hookManaged(c)
	if r == nil {
		return
	}
	var req protocol.RobotUpdateRequest
	if !bindJSON(c, &req) {
		return
	}
	fields := map[string]any{}
	hookCheckFields(req.Name, req.Desc, req.Format, req.IPAllowlist, fields)
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if reason := s.hookBlocked(cv); reason != "" {
		reply(c, 0, nil, hookBlockedErr(reason))
		return
	}
	if req.Name != nil {
		r.info.Name = strings.TrimSpace(*req.Name)
	}
	if req.Desc != nil {
		r.info.Desc = *req.Desc
	}
	if req.Format != nil {
		r.info.Format = *req.Format
	}
	if req.IPAllowlist != nil {
		r.info.IPAllowlist = ptrOf(append([]string{}, *req.IPAllowlist...))
	}
	resp := protocol.RobotUpdateResponse{}
	if req.SignEnabled != nil && *req.SignEnabled != r.info.SignEnabled {
		r.info.SignEnabled = *req.SignEnabled
		r.signSecret = ""
		if r.info.SignEnabled {
			// 关闭签名再打开会生成新的密钥，旧密钥作废。
			r.signSecret = hookNewSecret()
			resp.Credentials = &protocol.RobotCredentials{SignSecret: r.signSecret}
		}
	}
	resp.Robot = hookView(r, true)
	reply(c, http.StatusOK, resp, nil)
}

func (s *Server) hookDisable(c *gin.Context) {
	if _, r := s.hookManaged(c); r != nil {
		r.info.Status = protocol.RobotStatusDisabled
		reply(c, http.StatusOK, hookView(r, true), nil)
	}
}

func (s *Server) hookEnable(c *gin.Context) {
	_, r := s.hookManaged(c)
	if r == nil {
		return
	}
	if r.info.DisabledByAdmin {
		reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeRobotDisabledByAdmin, "这个机器人被系统管理员停用，不能自行启用", nil))
		return
	}
	r.info.Status = protocol.RobotStatusActive
	reply(c, http.StatusOK, hookView(r, true), nil)
}

func (s *Server) hookResetKey(c *gin.Context) {
	_, r := s.hookManaged(c)
	if r == nil {
		return
	}
	st := appSt(s)
	delete(st.hook.keys, r.keyHash)
	key := hookNewKey()
	r.keyHash = appHash(key)
	st.hook.keys[r.keyHash] = r
	reply(c, http.StatusOK, protocol.RobotCredentials{WebhookURL: hookURL(c, key)}, nil)
}

func (s *Server) hookResetSign(c *gin.Context) {
	_, r := s.hookManaged(c)
	if r == nil {
		return
	}
	if !r.info.SignEnabled {
		reply(c, 0, nil, badField("sign_enabled", "not_enabled"))
		return
	}
	r.signSecret = hookNewSecret()
	reply(c, http.StatusOK, protocol.RobotCredentials{SignSecret: r.signSecret}, nil)
}

func (s *Server) hookDelete(c *gin.Context) {
	_, r := s.hookManaged(c)
	if r == nil {
		return
	}
	delete(appSt(s).hook.keys, r.keyHash)
	r.deleted = true
	c.Status(http.StatusNoContent)
}

// ---- 系统管理员：群机器人 ----

func (s *Server) hookSettingsView() protocol.RobotSettings {
	v := appSt(s).hook.settings
	v.DeptIDs = append([]int64{}, v.DeptIDs...)
	v.Depts = nil
	for _, id := range v.DeptIDs {
		v.Depts = append(v.Depts, s.deptRef(id))
	}
	return v
}

func (s *Server) hookGetSettings(c *gin.Context) {
	if s.appAdmin(c) {
		reply(c, http.StatusOK, s.hookSettingsView(), nil)
	}
}

func (s *Server) hookPutSettings(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	var req protocol.RobotSettings
	if !bindJSON(c, &req) {
		return
	}
	fields := map[string]any{}
	switch req.Scope {
	case protocol.RobotScopeAll:
	case protocol.RobotScopeDepts:
		if len(req.DeptIDs) == 0 {
			fields["dept_ids"] = "required"
		}
	default:
		fields["scope"] = "invalid"
	}
	for _, id := range req.DeptIDs {
		if s.depts[id] == nil {
			fields["dept_ids"] = "not_found"
		}
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	appSt(s).hook.settings = protocol.RobotSettings{Enabled: req.Enabled, Scope: req.Scope, DeptIDs: appDedupe(req.DeptIDs)}
	reply(c, http.StatusOK, s.hookSettingsView(), nil)
}

// hookToday 是今天（服务器所在时区的自然日）推送的条数。
func hookToday(r *hookRobot, now time.Time) int {
	y, m, d := now.In(time.Local).Date()
	n := 0
	for _, t := range r.pushes {
		if ty, tm, td := t.In(time.Local).Date(); ty == y && tm == m && td == d {
			n++
		}
	}
	return n
}

func (s *Server) hookAdminList(c *gin.Context) {
	if !s.appAdmin(c) {
		return
	}
	convID, e := appQueryID(c, "conv_id")
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	status := c.Query("status")
	if status != "" && status != protocol.RobotStatusActive && status != protocol.RobotStatusDisabled {
		reply(c, 0, nil, badField("status", "invalid"))
		return
	}
	now := s.appNow()
	var items []protocol.RobotAdminItem
	for _, r := range s.hookSorted() {
		if r.deleted || (convID != 0 && r.info.ConvID != convID) || (status != "" && r.info.Status != status) {
			continue
		}
		ref := protocol.OpenGroupRef{ID: r.info.ConvID}
		if cv := s.convs[r.info.ConvID]; cv != nil {
			ref.Name = cv.name
		}
		items = append(items, protocol.RobotAdminItem{Robot: hookView(r, true), Conv: ref, TodayCount: hookToday(r, now)})
	}
	pg, next, e := page(c, items)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.RobotAdminListResponse{Items: pg, NextCursor: next}, nil)
}

func (s *Server) hookAdminRobot(c *gin.Context) *hookRobot {
	if !s.appAdmin(c) {
		return nil
	}
	id, e := pathID(c, "robot_id")
	if e == nil {
		if r := appSt(s).hook.robots[id]; r != nil && !r.deleted {
			return r
		}
	}
	reply(c, 0, nil, notFoundMsg("机器人不存在"))
	return nil
}

func (s *Server) hookAdminDisable(c *gin.Context) {
	if r := s.hookAdminRobot(c); r != nil {
		r.info.Status, r.info.DisabledByAdmin = protocol.RobotStatusDisabled, true
		reply(c, http.StatusOK, hookView(r, true), nil)
	}
}

func (s *Server) hookAdminEnable(c *gin.Context) {
	if r := s.hookAdminRobot(c); r != nil {
		r.info.Status, r.info.DisabledByAdmin = protocol.RobotStatusActive, false
		reply(c, http.StatusOK, hookView(r, true), nil)
	}
}

// ---- Webhook ----

// hookErr 写 Webhook 的失败响应：errcode 等于 HTTP 状态码。
func hookErr(c *gin.Context, e *apiError) {
	c.AbortWithStatusJSON(e.status, protocol.RobotHookResponse{ErrCode: e.status, ErrMsg: e.Msg, Code: e.Code})
}

func hookMethodNotAllowed(c *gin.Context) {
	c.Header("Allow", http.MethodPost)
	c.AbortWithStatusJSON(http.StatusMethodNotAllowed, protocol.RobotHookResponse{ErrCode: http.StatusMethodNotAllowed,
		ErrMsg: "群机器人地址只接受 POST"})
}

func (s *Server) hookPush(c *gin.Context) {
	st := appSt(s)
	now := s.appNow()
	r := st.hook.keys[appHash(httpapi.HookKey(c.Request))]
	var cv *conv
	if r != nil && !r.deleted {
		cv = s.convs[r.info.ConvID]
	}
	// 检查顺序：地址 → 机器人是否停用 → 全局开关与部门 → IP 白名单 → 签名 → 频率 → 请求体。
	switch {
	case cv == nil:
		hookErr(c, notFoundMsg("机器人地址不存在或已重置"))
		return
	case r.info.Status != protocol.RobotStatusActive:
		hookErr(c, fail(http.StatusForbidden, protocol.CodeRobotDisabled, "机器人已停用", nil))
		return
	}
	if reason := s.hookBlocked(cv); reason != "" {
		hookErr(c, hookBlockedErr(reason))
		return
	}
	if !appIPAllowed(*r.info.IPAllowlist, appRemoteIP(c)) {
		hookErr(c, fail(http.StatusForbidden, protocol.CodeRobotIPNotAllowed, "来源 IP 不在机器人的 IP 白名单里", nil))
		return
	}
	if r.info.SignEnabled {
		if e := hookCheckSign(c, r.signSecret, now); e != nil {
			hookErr(c, e)
			return
		}
	}
	if wait := appRateHit(st.rate, "hook:"+strconv.FormatInt(r.info.ID, 10), now, time.Minute, hookRate); wait > 0 {
		hookErr(c, appRateLimited(c, wait, "每个机器人每分钟最多发 20 条，请稍后再发"))
		return
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, hookBodyMax+1))
	if err != nil {
		hookErr(c, badField("body", "unreadable"))
		return
	}
	if len(body) > hookBodyMax {
		hookErr(c, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求体不能超过 64 KB", nil))
		return
	}
	kind, content, mentions, e := s.hookParse(r, cv, body)
	if e != nil {
		hookErr(c, e)
		return
	}
	if t, ok := content.(*protocol.TextContent); ok {
		t.Mentions = mentions
	}
	msg := s.newMsg(cv, r.info.ID, kind, mustJSON(content))
	msg.SenderKind = protocol.SenderRobot
	s.appendMsg(cv, msg, mentions, nil)
	r.info.LastPushedAt = &now
	r.pushes = append(r.pushes, now)
	c.JSON(http.StatusOK, protocol.RobotHookResponse{ErrCode: 0, ErrMsg: "ok", MessageID: msg.ID})
}

// hookCheckSign 按钉钉加签的算法校验 timestamp 和 sign。
func hookCheckSign(c *gin.Context, secret string, now time.Time) *apiError {
	invalid := fail(http.StatusUnauthorized, protocol.CodeRobotSignInvalid, "签名不正确，请检查签名密钥和算法", nil)
	ts := c.Query("timestamp")
	// 没做 URL 编码的 + 会被解成空格，换回来。
	sign := strings.ReplaceAll(c.Query("sign"), " ", "+")
	ms, err := strconv.ParseInt(ts, 10, 64)
	if ts == "" || sign == "" || err != nil {
		return invalid
	}
	if d := now.Sub(time.UnixMilli(ms)); d > hookSignWindow || d < -hookSignWindow {
		return fail(http.StatusUnauthorized, protocol.CodeRobotTimestampExpired, "timestamp 与服务器时间相差超过 5 分钟，请校准时间", nil)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(sign)) {
		return invalid
	}
	return nil
}

// hookParse 按机器人的兼容格式解析请求体，返回落库的消息类型、内容（指向 protocol 的内容结构）和要 @ 的群成员。
func (s *Server) hookParse(r *hookRobot, cv *conv, body []byte) (string, any, []int64, *apiError) {
	var probe struct {
		Kind     *string `json:"kind"`
		MsgType  *string `json:"msgtype"`
		Markdown *struct {
			Content *string `json:"content"`
			Text    *string `json:"text"`
		} `json:"markdown"`
	}
	if json.Unmarshal(body, &probe) != nil {
		return "", nil, nil, badField("body", "invalid_json")
	}
	mismatch := fail(http.StatusBadRequest, protocol.CodeRobotFormatMismatch, "请求体不是机器人所选的兼容格式", nil)
	unsupported := fail(http.StatusBadRequest, protocol.CodeRobotMsgTypeUnsupported, "该格式下不支持这种消息类型", nil)
	if r.info.Format == protocol.RobotFormatNative {
		if probe.Kind == nil {
			if probe.MsgType != nil {
				return "", nil, nil, mismatch
			}
			return "", nil, nil, badField("kind", "required")
		}
		return s.hookNative(cv, body, unsupported)
	}
	if probe.MsgType == nil {
		if probe.Kind != nil {
			return "", nil, nil, mismatch
		}
		return "", nil, nil, badField("msgtype", "required")
	}
	if *probe.MsgType == protocol.RobotMsgTypeMarkdown && probe.Markdown != nil {
		// 企业微信的 Markdown 是 content，钉钉的是 title 和 text。
		wecomShape := probe.Markdown.Content != nil && probe.Markdown.Text == nil
		dingShape := probe.Markdown.Text != nil && probe.Markdown.Content == nil
		if (r.info.Format == protocol.RobotFormatWeCom && dingShape) || (r.info.Format == protocol.RobotFormatDingTalk && wecomShape) {
			return "", nil, nil, mismatch
		}
	}
	var kind string
	var content any
	var mentions []int64
	switch {
	case *probe.MsgType == "":
		return "", nil, nil, badField("msgtype", "required")
	case r.info.Format == protocol.RobotFormatWeCom:
		var req protocol.RobotWeComRequest
		_ = json.Unmarshal(body, &req)
		switch {
		case req.MsgType == protocol.RobotMsgTypeText && req.Text != nil:
			kind, content = protocol.MsgKindText, protocol.TextContent{Text: req.Text.Content}
			mentions = s.hookMentions(cv, req.Text.MentionedMobileList, req.Text.MentionedList)
		case req.MsgType == protocol.RobotMsgTypeMarkdown && req.Markdown != nil:
			kind = protocol.MsgKindMarkdown
			content = protocol.MarkdownContent{Title: hookTitle(req.Markdown.Content), Text: req.Markdown.Content}
		case req.MsgType == protocol.RobotMsgTypeText || req.MsgType == protocol.RobotMsgTypeMarkdown:
			return "", nil, nil, badField(req.MsgType, "required")
		default:
			return "", nil, nil, unsupported
		}
	default: // 钉钉
		var req protocol.RobotDingTalkRequest
		_ = json.Unmarshal(body, &req)
		switch {
		case req.MsgType == protocol.RobotMsgTypeText && req.Text != nil:
			kind, content = protocol.MsgKindText, protocol.TextContent{Text: req.Text.Content}
			if req.At != nil {
				mentions = s.hookMentions(cv, req.At.AtMobiles, req.At.AtUserIDs)
			}
		case req.MsgType == protocol.RobotMsgTypeMarkdown && req.Markdown != nil:
			kind = protocol.MsgKindMarkdown
			content = protocol.MarkdownContent{Title: req.Markdown.Title, Text: req.Markdown.Text}
		case req.MsgType == protocol.RobotMsgTypeText || req.MsgType == protocol.RobotMsgTypeMarkdown:
			return "", nil, nil, badField(req.MsgType, "required")
		default:
			return "", nil, nil, unsupported
		}
	}
	fields := map[string]any{}
	v := openCheckContent(kind, mustJSON(content), fields)
	if len(fields) > 0 {
		return "", nil, nil, invalidRequest(fields)
	}
	return kind, v, mentions, nil
}

// hookNative 解析本系统格式：text、markdown、link、card；image、file 不支持。
func (s *Server) hookNative(cv *conv, body []byte, unsupported *apiError) (string, any, []int64, *apiError) {
	var req protocol.RobotNativeRequest
	if json.Unmarshal(body, &req) != nil {
		return "", nil, nil, badField("body", "invalid_json")
	}
	switch req.Kind {
	case protocol.MsgKindText, protocol.MsgKindMarkdown, protocol.MsgKindLink, protocol.MsgKindCard:
	case "":
		return "", nil, nil, badField("kind", "required")
	default:
		return "", nil, nil, unsupported
	}
	fields := map[string]any{}
	if req.Kind != protocol.MsgKindText && (len(req.MentionMobiles) > 0 || len(req.MentionEmployeeNos) > 0) {
		fields["mention_mobiles"] = "text_only"
	}
	v := openCheckContent(req.Kind, req.Content, fields)
	if l, ok := v.(*protocol.LinkContent); ok && l.Image != nil {
		fields["content.image"] = "not_supported"
	}
	if len(fields) > 0 {
		return "", nil, nil, invalidRequest(fields)
	}
	var mentions []int64
	if req.Kind == protocol.MsgKindText {
		mentions = s.hookMentions(cv, req.MentionMobiles, req.MentionEmployeeNos)
	}
	return req.Kind, v, mentions, nil
}

// hookMentions 按手机号、工号找群里启用状态的成员：先手机号后工号，去重，最多 20 人；对不上的忽略，@all 忽略。
func (s *Server) hookMentions(cv *conv, mobiles, employeeNos []string) []int64 {
	var ids []int64
	add := func(u *user) {
		if u == nil || u.disabled || cv.members[u.id] == nil || len(ids) >= protocol.RobotMaxMentions {
			return
		}
		for _, id := range ids {
			if id == u.id {
				return
			}
		}
		ids = append(ids, u.id)
	}
	for _, m := range mobiles {
		if m == protocol.RobotWeComMentionAll || openNormMobile(m) == "" {
			continue
		}
		for _, u := range s.sortedUsers() {
			if u.phone != "" && openNormMobile(u.phone) == openNormMobile(m) {
				add(u)
			}
		}
	}
	for _, no := range employeeNos {
		if no != protocol.RobotWeComMentionAll {
			add(s.byName[no])
		}
	}
	return ids
}

// hookTitle 取企业微信 Markdown 正文的第一行，去掉 Markdown 标记后取前 64 字。
func hookTitle(md string) string {
	for _, line := range strings.Split(md, "\n") {
		line = strings.TrimLeft(strings.TrimSpace(line), "#>-*+ ")
		line = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "").Replace(line)
		if line = strings.TrimSpace(line); line != "" {
			return truncate(line, openTitleMax)
		}
	}
	return ""
}
