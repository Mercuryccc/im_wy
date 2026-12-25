package stub

// 开放接口 /open/v1：docs/api/open.md 的接口桩。应用以 protocol.SenderApp 身份把消息写进会话（推 msg.push），
// 更新卡片推 event.push（card_updated）；失败格式是平铺的 {code, msg, request_id}。

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

const (
	openTokenTTL       = 2 * time.Hour
	openTokenOverlap   = 5 * time.Minute // 换新令牌后旧令牌最多再用多久
	openBodyMax        = 64 << 10        // JSON 请求体上限
	openFileMax        = 100 << 20       // 上传文件上限（管理员的单文件上限接口桩不模拟）
	openIdemTTL        = 24 * time.Hour  // 发消息幂等键的保存时间
	openRecallWindow   = 2 * time.Minute // 撤回时限：系统设置的默认值
	openAppRate        = 50              // 每个应用每秒请求数
	openReceiverRate   = 20              // 同一接收方每分钟收到同一应用的消息条数
	openTextMax        = 5000
	openTitleMax       = 64
	openLinkDescMax    = 200
	openURLMax         = 2048
	openCardStatusMax  = 8
	openCardFieldsMax  = 20
	openCardLabelMax   = 16
	openCardValueMax   = 500
	openCardButtonsMax = 3
	openCardButtonMax  = 10
	openResolveMax     = 100
)

var openRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// openState 是开放接口的状态。
type openState struct {
	tokens map[string]*openToken // 应用访问令牌 → 令牌
	sent   map[string]openSent   // 应用 ID + 换行 + request_id → 第一次发消息的结果
	convs  map[[2]int64]int64    // 应用 ID、用户 ID → 应用会话 ID
}

type openToken struct {
	appID int64
	exp   time.Time
}

type openSent struct {
	at   time.Time
	resp protocol.OpenSendResponse
}

func openRoutes(s *Server, pub *gin.RouterGroup) {
	pub.POST("/open/v1/auth/token", s.openToken)
	pub.POST("/open/v1/messages", s.openSend)
	pub.POST("/open/v1/messages/:message_id/recall", s.openRecall)
	pub.PUT("/open/v1/cards/:message_id", s.openCardUpdate)
	pub.GET("/open/v1/contacts/departments", s.openDepts)
	pub.GET("/open/v1/contacts/users", s.openUsers)
	pub.GET("/open/v1/contacts/users/:user_id", s.openUser)
	pub.POST("/open/v1/contacts/users/resolve", s.openResolve)
	pub.POST("/open/v1/files", httpapi.BodyWithin(httpapi.UploadTimeout), s.openUpload)
}

// openCall 是一次开放接口调用：写响应头 X-Request-Id、按开放接口的格式写结果，并记一条调用记录。
type openCall struct {
	s       *Server
	c       *gin.Context
	st      *appState
	reqID   string
	now     time.Time
	app     *appRec
	event   string
	summary string
}

func (s *Server) openBegin(c *gin.Context, event, summary string) *openCall {
	x := &openCall{s: s, c: c, st: appSt(s), reqID: "req_" + rand.Text(), now: s.appNow(), event: event, summary: summary}
	c.Header("X-Request-Id", x.reqID)
	return x
}

// openRejected 是记为“被拒绝”的错误码和摘要里的原因。
var openRejected = map[string]string{
	protocol.CodeOpenAppDisabled:        "应用已停用",
	protocol.CodeIPNotAllowed:           "IP 不在白名单",
	protocol.CodeOpenScopeRequired:      "缺少权限",
	protocol.CodeOpenReceiverNotAllowed: "接收人不允许",
}

func (x *openCall) fail(e *apiError) {
	x.c.AbortWithStatusJSON(e.status, protocol.OpenError{Code: e.Code, Msg: e.Msg, RequestID: x.reqID})
	x.record(e.status, e.Code)
}

func (x *openCall) ok(status int, v any) {
	x.c.JSON(status, v)
	x.record(status, "")
}

// record 写调用记录；还不知道是哪个应用时不写。
func (x *openCall) record(status int, code string) {
	if x.app == nil {
		return
	}
	r := protocol.OpenCallRecord{At: x.now, App: protocol.OpenAppRef{ID: x.app.info.ID, Name: x.app.info.Name},
		Event: x.event, Summary: x.summary, Result: protocol.OpenCallResultSuccess, IP: appRemoteIP(x.c),
		RequestID: x.reqID, HTTPStatus: status, LatencyMS: int(x.s.now().Sub(x.now) / time.Millisecond)}
	if code != "" {
		r.Result, r.ErrorCode = protocol.OpenCallResultFailed, code
		if reason, ok := openRejected[code]; ok {
			r.Result, r.Summary = protocol.OpenCallResultRejected, x.summary+" · "+reason
		}
	}
	x.s.appRecordCall(r)
	at := x.now
	x.app.info.LastCalledAt = &at
}

func openInvalid(msg string) *apiError {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, msg, nil)
}

func openNotFound(msg string) *apiError {
	return fail(http.StatusNotFound, protocol.CodeNotFound, msg, nil)
}

// openFieldsMsg 把出错字段写成 msg（开放接口的失败响应没有 details）。
func openFieldsMsg(fields map[string]any) *apiError {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s（%v）", k, fields[k]))
	}
	return openInvalid("参数不对：" + strings.Join(parts, "，"))
}

// auth 校验应用访问令牌，再按 check 校验应用；不通过时已写好失败响应。
func (x *openCall) auth(scope string) bool {
	tok := x.st.open.tokens[bearer(x.c)]
	if tok == nil || !x.now.Before(tok.exp) {
		x.fail(fail(http.StatusUnauthorized, protocol.CodeUnauthorized, "应用访问令牌无效或已过期，请重新换取", nil))
		return false
	}
	x.app = x.st.apps[tok.appID]
	return x.check(scope)
}

// check 依次校验应用状态、来源 IP、权限范围（scope 为空时要求至少一项服务端权限）和每秒请求数。
func (x *openCall) check(scope string) bool {
	a := x.app
	switch {
	case a.info.Status != protocol.OpenAppStatusActive:
		x.fail(fail(http.StatusForbidden, protocol.CodeOpenAppDisabled, "应用已被停用，请联系系统管理员", nil))
	case !appIPAllowed(a.info.IPAllowlist, appRemoteIP(x.c)):
		x.fail(fail(http.StatusForbidden, protocol.CodeIPNotAllowed, "来源 IP 不在应用的 IP 白名单里："+appRemoteIP(x.c), nil))
	case scope == "" && !appHasServer(a.info.Scopes):
		x.fail(fail(http.StatusForbidden, protocol.CodeOpenScopeRequired,
			"应用没有服务端权限（msg:send、contact:read、file:upload），不能换取访问令牌", nil))
	case scope != "" && !appHas(a, scope):
		x.fail(fail(http.StatusForbidden, protocol.CodeOpenScopeRequired,
			"应用缺少权限 "+scope+"，请联系系统管理员在应用设置里勾选", nil))
	default:
		key := "open:" + strconv.FormatInt(a.info.ID, 10)
		if wait := appRateHit(x.st.rate, key, x.now, time.Second, openAppRate); wait > 0 {
			x.fail(appRateLimited(x.c, wait, "请求过于频繁，请稍后再试"))
			return false
		}
		return true
	}
	return false
}

// readJSON 读不超过 64 KB 的 JSON 请求体；不通过时已写好失败响应。
func (x *openCall) readJSON(v any) bool {
	b, err := io.ReadAll(io.LimitReader(x.c.Request.Body, openBodyMax+1))
	switch {
	case err != nil:
		x.fail(openInvalid("读不到请求体"))
	case len(b) > openBodyMax:
		x.fail(fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求体不能超过 64 KB", nil))
	case json.Unmarshal(b, v) != nil:
		x.fail(openInvalid("请求体不是合法的 JSON"))
	default:
		return true
	}
	return false
}

// ---- 换令牌 ----

func (s *Server) openToken(c *gin.Context) {
	x := s.openBegin(c, protocol.OpenCallEventToken, "换访问令牌")
	var req protocol.OpenTokenRequest
	if !x.readJSON(&req) {
		return
	}
	if req.AppID == "" || req.AppSecret == "" {
		x.fail(openInvalid("app_id 和 app_secret 都必填"))
		return
	}
	a := s.appByAppID(req.AppID)
	if a == nil {
		x.fail(fail(http.StatusUnauthorized, protocol.CodeOpenInvalidCredentials, "app_id 或 app_secret 不对", nil))
		return
	}
	x.app = a
	if !appSecretOK(a, req.AppSecret, x.now) {
		x.fail(fail(http.StatusUnauthorized, protocol.CodeOpenInvalidCredentials, "app_id 或 app_secret 不对，或旧 secret 已过期", nil))
		return
	}
	if !x.check("") {
		return
	}
	// 每次都签发新令牌；本应用此前签发、仍有效的令牌在 5 分钟后失效（原到期时间更早的按原时间）。
	for k, t := range x.st.open.tokens {
		switch {
		case !x.now.Before(t.exp):
			delete(x.st.open.tokens, k)
		case t.appID == a.info.ID && t.exp.After(x.now.Add(openTokenOverlap)):
			t.exp = x.now.Add(openTokenOverlap)
		}
	}
	tok := "oat_" + appRandom(32)
	x.st.open.tokens[tok] = &openToken{appID: a.info.ID, exp: x.now.Add(openTokenTTL)}
	x.ok(http.StatusOK, protocol.OpenTokenResponse{AccessToken: tok, TokenType: "Bearer", ExpiresIn: int(openTokenTTL / time.Second)})
}

// ---- 消息内容 ----

func openRunes(s string) int { return utf8.RuneCountInString(s) }

// openHTTPURL 判断链接：http 或 https，有主机，不超过 2048 字符。
func openHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= openURLMax && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// openCheckCard 按 open.md 的字数和数量上限校验卡片，出错字段以 prefix 开头。
func openCheckCard(card *protocol.CardContent, prefix string, fields map[string]any) {
	switch n := openRunes(card.Title); {
	case strings.TrimSpace(card.Title) == "":
		fields[prefix+".title"] = "required"
	case n > openTitleMax:
		fields[prefix+".title"] = "too_long"
	}
	if st := card.Status; st != nil {
		if strings.TrimSpace(st.Text) == "" || openRunes(st.Text) > openCardStatusMax {
			fields[prefix+".status.text"] = "invalid"
		}
		switch st.Tone {
		case protocol.ToneOK, protocol.ToneWarn, protocol.ToneBad, protocol.ToneInfo, protocol.ToneNeutral:
		default:
			fields[prefix+".status.tone"] = "invalid"
		}
	}
	if len(card.Fields) > openCardFieldsMax {
		fields[prefix+".fields"] = "too_many"
	}
	for _, f := range card.Fields {
		if strings.TrimSpace(f.Label) == "" || openRunes(f.Label) > openCardLabelMax {
			fields[prefix+".fields.label"] = "invalid"
		}
		if openRunes(f.Value) > openCardValueMax {
			fields[prefix+".fields.value"] = "too_long"
		}
	}
	if len(card.Buttons) > openCardButtonsMax {
		fields[prefix+".buttons"] = "too_many"
	}
	for _, b := range card.Buttons {
		if strings.TrimSpace(b.Text) == "" || openRunes(b.Text) > openCardButtonMax {
			fields[prefix+".buttons.text"] = "invalid"
		}
		if !openHTTPURL(b.URL) {
			fields[prefix+".buttons.url"] = "invalid"
		}
	}
}

// openCheckContent 按 open.md 的规则校验应用（和本系统格式的群机器人）发的内容，返回解析好的内容（指向 protocol 的内容结构）。
// 文件引用只检查 id，由调用方补全。kind 不在六种之内时返回 nil。
func openCheckContent(kind string, raw json.RawMessage, fields map[string]any) any {
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		fields["content"] = "required"
		return nil
	}
	bad := func() any { fields["content"] = "invalid"; return nil }
	switch kind {
	case protocol.MsgKindText:
		var t protocol.TextContent
		if json.Unmarshal(raw, &t) != nil {
			return bad()
		}
		switch {
		case strings.TrimSpace(t.Text) == "":
			fields["content.text"] = "required"
		case openRunes(t.Text) > openTextMax:
			fields["content.text"] = "too_long"
		}
		if len(t.Mentions) > 0 || t.MentionAll || len(t.MentionApps) > 0 || t.Quote != nil {
			fields["content.mentions"] = "not_supported"
		}
		return &protocol.TextContent{Text: t.Text}
	case protocol.MsgKindMarkdown:
		var m protocol.MarkdownContent
		if json.Unmarshal(raw, &m) != nil {
			return bad()
		}
		if openRunes(m.Title) > openTitleMax {
			fields["content.title"] = "too_long"
		}
		switch {
		case strings.TrimSpace(m.Text) == "":
			fields["content.text"] = "required"
		case openRunes(m.Text) > openTextMax:
			fields["content.text"] = "too_long"
		}
		return &m
	case protocol.MsgKindLink:
		var l protocol.LinkContent
		if json.Unmarshal(raw, &l) != nil {
			return bad()
		}
		switch {
		case strings.TrimSpace(l.Title) == "":
			fields["content.title"] = "required"
		case openRunes(l.Title) > openTitleMax:
			fields["content.title"] = "too_long"
		}
		if openRunes(l.Desc) > openLinkDescMax {
			fields["content.desc"] = "too_long"
		}
		if !openHTTPURL(l.URL) {
			fields["content.url"] = "invalid"
		}
		if l.Image != nil && l.Image.ID <= 0 {
			fields["content.image.id"] = "required"
		}
		return &l
	case protocol.MsgKindImage:
		var im protocol.ImageContent
		if json.Unmarshal(raw, &im) != nil {
			return bad()
		}
		if im.File.ID <= 0 {
			fields["content.file.id"] = "required"
		}
		return &protocol.ImageContent{File: protocol.FileRef{ID: im.File.ID}, Width: im.Width, Height: im.Height}
	case protocol.MsgKindFile:
		var fc protocol.FileContent
		if json.Unmarshal(raw, &fc) != nil {
			return bad()
		}
		if fc.File.ID <= 0 {
			fields["content.file.id"] = "required"
		}
		return &protocol.FileContent{File: protocol.FileRef{ID: fc.File.ID}}
	case protocol.MsgKindCard:
		var cd protocol.CardContent
		if json.Unmarshal(raw, &cd) != nil {
			return bad()
		}
		openCheckCard(&cd, "content", fields)
		return &cd
	}
	fields["kind"] = "invalid"
	return nil
}

// openImageMimes 是 image 消息允许的图片类型。
var openImageMimes = []string{"image/jpeg", "image/png", "image/gif", "image/webp", "image/bmp"}

// openFile 找本应用经 POST /open/v1/files 上传的文件，每次引用都为会话 convID 新建一条记录，所以消息里的 file.id 和 file_id 不同。
// 文件不存在或不是本应用上传的返回 nil。
func (s *Server) openFile(a *appRec, id, convID int64, now time.Time) *fileRec {
	f := s.files[id]
	if f == nil || f.info.Purpose != protocol.FilePurposeOpen || f.info.UploaderKind != protocol.SenderApp ||
		f.info.UploaderID != a.info.ID {
		return nil
	}
	return s.addFile(0, f.info.Name, protocol.FilePurposeOpen, protocol.SenderApp, a.info.ID, convID, 0, f.data, now)
}

func openFileRef(f *fileRec) protocol.FileRef {
	return protocol.FileRef{ID: f.info.ID, Name: f.info.Name, Size: f.info.Size, Mime: f.info.Mime}
}

// openFillFiles 补全内容里的文件引用（名称、大小、类型，图片的尺寸）。
func (s *Server) openFillFiles(a *appRec, v any, convID int64, now time.Time) *apiError {
	missing := openNotFound("引用的文件不存在，或不是本应用上传的")
	switch c := v.(type) {
	case *protocol.ImageContent:
		f := s.openFile(a, c.File.ID, convID, now)
		if f == nil {
			return missing
		}
		if !slices.Contains(openImageMimes, f.info.Mime) {
			return openInvalid("图片只能是 JPG、PNG、GIF、WebP、BMP")
		}
		c.File = openFileRef(f)
		if c.Width <= 0 || c.Height <= 0 {
			c.Width, c.Height = openImageSize(f.data)
		}
	case *protocol.FileContent:
		f := s.openFile(a, c.File.ID, convID, now)
		if f == nil {
			return missing
		}
		c.File = openFileRef(f)
	case *protocol.LinkContent:
		if c.Image != nil {
			f := s.openFile(a, c.Image.ID, convID, now)
			if f == nil {
				return missing
			}
			ref := openFileRef(f)
			c.Image = &ref
		}
	}
	return nil
}

// openImageSize 读图片的像素尺寸；读不出时为 0（WebP、BMP 标准库不能解码）。
func openImageSize(data []byte) (int, int) {
	for _, dec := range []func(io.Reader) (image.Config, error){png.DecodeConfig, jpeg.DecodeConfig, gif.DecodeConfig} {
		if cfg, err := dec(bytes.NewReader(data)); err == nil {
			return cfg.Width, cfg.Height
		}
	}
	return 0, 0
}

// openAppConv 返回用户与应用之间的会话（类型 app），第一次发送时新建。
func (s *Server) openAppConv(a *appRec, userID int64, now time.Time) *conv {
	st := appSt(s)
	key := [2]int64{a.info.ID, userID}
	if id, ok := st.open.convs[key]; ok && s.convs[id] != nil {
		return s.convs[id]
	}
	c := s.convAppConv(userID, a.info.ID) // 会话模块统一建应用会话（peer_app_id、只读）
	if c.name == "" {
		c.name = a.info.Name
	}
	if c.createdAt.After(now) {
		c.createdAt = now
	}
	st.open.convs[key] = c.id
	return c
}

// ---- 发消息、撤回、更新卡片 ----

func (s *Server) openSend(c *gin.Context) {
	x := s.openBegin(c, protocol.OpenCallEventSend, "发消息")
	if !x.auth(protocol.OpenScopeMsgSend) {
		return
	}
	var req protocol.OpenSendRequest
	if !x.readJSON(&req) {
		return
	}
	switch req.To.Type {
	case protocol.OpenReceiverUser:
		x.event, x.summary = protocol.OpenCallEventSendUser, "发消息给个人"
	case protocol.OpenReceiverGroup:
		x.event, x.summary = protocol.OpenCallEventSendGroup, "发消息给群"
	}
	if !openRequestIDPattern.MatchString(req.RequestID) {
		x.fail(openInvalid("request_id 必须是 1–64 个字母、数字或 -_.:"))
		return
	}
	a := x.app
	idem := strconv.FormatInt(a.info.ID, 10) + "\n" + req.RequestID
	if r, ok := x.st.open.sent[idem]; ok && x.now.Sub(r.at) < openIdemTTL {
		resp := r.resp
		resp.Duplicate = true
		x.ok(http.StatusOK, resp)
		return
	}

	fields := map[string]any{}
	if req.To.Type != protocol.OpenReceiverUser && req.To.Type != protocol.OpenReceiverGroup {
		fields["to.type"] = "invalid"
	}
	if req.To.ID <= 0 {
		fields["to.id"] = "required"
	}
	content := openCheckContent(req.Kind, req.Content, fields)
	if len(fields) > 0 {
		x.fail(openFieldsMsg(fields))
		return
	}

	// 接收人：不区分“不存在”和“没有权限”。
	var cv *conv
	notAllowed := fail(http.StatusForbidden, protocol.CodeOpenReceiverNotAllowed, "接收人不存在、已停用或不在应用的可见范围内", nil)
	if req.To.Type == protocol.OpenReceiverUser {
		u := s.users[req.To.ID]
		if u == nil || u.disabled || !s.appInScope(a.info.VisibleScope, u) {
			x.fail(notAllowed)
			return
		}
		x.summary += " · " + u.name
		cv = s.openAppConv(a, u.id, x.now)
	} else {
		g := s.convs[req.To.ID]
		if g == nil || g.dissolved || g.typ != protocol.ConvTypeGroup || !slices.Contains(a.info.GroupIDs, g.id) {
			x.fail(fail(http.StatusForbidden, protocol.CodeOpenReceiverNotAllowed, "群不在应用可发消息的群里，或已解散", nil))
			return
		}
		x.summary += " · " + g.name
		cv = g
	}
	if e := s.openFillFiles(a, content, cv.id, x.now); e != nil {
		x.fail(e)
		return
	}
	recv := fmt.Sprintf("recv:%d:%s:%d", a.info.ID, req.To.Type, req.To.ID)
	if wait := appRateHit(x.st.rate, recv, x.now, time.Minute, openReceiverRate); wait > 0 {
		c.Header("Retry-After", strconv.Itoa(wait))
		x.fail(fail(http.StatusTooManyRequests, protocol.CodeOpenReceiverRateLimited,
			fmt.Sprintf("同一接收方 1 分钟内最多收到本应用 %d 条消息，请稍后再发", openReceiverRate), nil))
		return
	}

	msg := s.newMsg(cv, a.info.ID, req.Kind, mustJSON(content))
	msg.SenderKind = protocol.SenderApp
	s.appendMsg(cv, msg, nil, nil)
	resp := protocol.OpenSendResponse{MessageID: msg.ID, ConvID: cv.id, Seq: msg.Seq, CreatedAt: msg.CreatedAt}
	x.st.open.sent[idem] = openSent{at: x.now, resp: resp}
	x.ok(http.StatusCreated, resp)
}

// openOwnMsg 找本应用发出的消息；不存在或不是本应用发的返回 nil。
func (s *Server) openOwnMsg(a *appRec, id string) (*conv, *protocol.Message) {
	ref, ok := s.msgByID[id]
	if !ok {
		return nil, nil
	}
	cv := s.convs[ref.convID]
	m := &cv.msgs[ref.seq-1]
	if m.SenderKind != protocol.SenderApp || m.SenderID != a.info.ID {
		return nil, nil
	}
	return cv, m
}

func (s *Server) openRecall(c *gin.Context) {
	x := s.openBegin(c, protocol.OpenCallEventRecall, "撤回消息")
	if !x.auth(protocol.OpenScopeMsgSend) {
		return
	}
	a := x.app
	cv, m := s.openOwnMsg(a, c.Param("message_id"))
	if m == nil {
		x.fail(openNotFound("消息不存在，或不是本应用发出的"))
		return
	}
	if m.Recalled != nil {
		x.ok(http.StatusOK, protocol.OpenRecallResponse{MessageID: m.ID, RecalledAt: m.Recalled.At})
		return
	}
	if x.now.Sub(m.CreatedAt) > openRecallWindow {
		x.fail(fail(http.StatusForbidden, protocol.CodeRecallExpired,
			fmt.Sprintf("已超过 %d 分钟，不能撤回", int(openRecallWindow/time.Minute)), nil))
		return
	}
	id := m.ID
	m.Recalled = &protocol.MsgRecalled{ByKind: protocol.SenderApp, By: a.info.ID, At: x.now}
	m.Content = nil
	convHideQuotes(cv, id)
	sys := s.newMsg(cv, 0, protocol.MsgKindSystem, mustJSON(protocol.SystemContent{Event: protocol.SysEventRecall,
		ActorKind: protocol.SenderApp, ActorID: a.info.ID, MsgID: id, MsgSenderID: a.info.ID, MsgSenderKind: protocol.SenderApp}))
	sys.SenderKind = protocol.SenderSystem
	s.appendMsg(cv, sys, nil, nil)
	x.ok(http.StatusOK, protocol.OpenRecallResponse{MessageID: id, RecalledAt: x.now})
}

func (s *Server) openCardUpdate(c *gin.Context) {
	x := s.openBegin(c, protocol.OpenCallEventCardUpdate, "更新卡片")
	if !x.auth(protocol.OpenScopeMsgSend) {
		return
	}
	var req protocol.OpenCardUpdateRequest
	if !x.readJSON(&req) {
		return
	}
	fields := map[string]any{}
	openCheckCard(&req.Card, "card", fields)
	if len(fields) > 0 {
		x.fail(openFieldsMsg(fields))
		return
	}
	cv, m := s.openOwnMsg(x.app, c.Param("message_id"))
	switch {
	case m == nil:
		x.fail(openNotFound("消息不存在，或不是本应用发出的"))
	case m.Kind != protocol.MsgKindCard:
		x.fail(openInvalid("这条消息不是卡片"))
	case m.Recalled != nil:
		x.fail(fail(http.StatusConflict, protocol.CodeOpenMessageRecalled, "卡片已撤回，不能再更新", nil))
	default:
		m.Content = mustJSON(req.Card)
		var ids []int64
		for id := range cv.members {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		s.pushEvent(ids, protocol.OpenCardUpdatedEvent{Kind: protocol.EventCardUpdated, ConvID: cv.id, MsgID: m.ID,
			Seq: m.Seq, Content: req.Card, UpdatedAt: x.now})
		x.ok(http.StatusOK, protocol.OpenCardUpdateResponse{MessageID: m.ID, UpdatedAt: x.now})
	}
}

// ---- 通讯录 ----

// openVisible 判断开放接口能不能看到 u：启用状态且在可见范围内。人员隐藏规则接口桩不模拟。
func (s *Server) openVisible(a *appRec, u *user) bool {
	return u != nil && !u.disabled && s.appInScope(a.info.VisibleScope, u)
}

func (s *Server) openContact(a *appRec, u *user) protocol.OpenContactUser {
	visible := s.appScopeDepts(a.info.VisibleScope)
	v := protocol.OpenContactUser{UserID: u.id, Name: u.name, EmployeeNo: u.username, Depts: []protocol.OpenUserDept{}}
	for _, m := range u.depts {
		if slices.Contains(visible, m.DeptID) {
			v.Depts = append(v.Depts, protocol.OpenUserDept{ID: m.DeptID, Name: s.deptRef(m.DeptID).Name, IsPrimary: m.Primary})
		}
	}
	return v
}

func (s *Server) openDepts(c *gin.Context) {
	x := s.openBegin(c, protocol.OpenCallEventContactRead, "读取通讯录 · 部门")
	if !x.auth(protocol.OpenScopeContactRead) {
		return
	}
	items := []protocol.OpenDept{}
	for _, id := range s.appScopeDepts(x.app.info.VisibleScope) {
		d := s.depts[id]
		v := protocol.OpenDept{ID: d.id, Name: d.name, Sort: d.sort}
		if d.parentID != 0 {
			p := d.parentID
			v.ParentID = &p
		}
		items = append(items, v)
	}
	x.ok(http.StatusOK, protocol.OpenDeptsResponse{Items: items})
}

func (s *Server) openUsers(c *gin.Context) {
	x := s.openBegin(c, protocol.OpenCallEventContactRead, "读取通讯录 · 人员")
	if !x.auth(protocol.OpenScopeContactRead) {
		return
	}
	a := x.app
	var deptIDs []int64
	if v := c.Query("dept_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			x.fail(openInvalid("dept_id 必须是数字"))
			return
		}
		if !slices.Contains(s.appScopeDepts(a.info.VisibleScope), id) {
			x.fail(openNotFound("部门不存在或不在可见范围内"))
			return
		}
		deptIDs = []int64{id}
		recursive, err := strconv.ParseBool(c.DefaultQuery("recursive", "false"))
		if err != nil {
			x.fail(openInvalid("recursive 只能是 true 或 false"))
			return
		}
		if recursive {
			deptIDs = s.subDepts(id)
		}
	}
	var items []protocol.OpenContactUser
	for _, u := range s.sortedUsers() {
		if s.openVisible(a, u) && (deptIDs == nil || inDepts(u, deptIDs)) {
			items = append(items, s.openContact(a, u))
		}
	}
	pg, next, e := page(c, items)
	if e != nil {
		x.fail(openInvalid(e.Msg + "：limit 为 1–200，cursor 原样传回"))
		return
	}
	x.ok(http.StatusOK, protocol.OpenContactUsersResponse{Items: pg, NextCursor: next})
}

func (s *Server) openUser(c *gin.Context) {
	x := s.openBegin(c, protocol.OpenCallEventContactRead, "读取通讯录 · 人员")
	if !x.auth(protocol.OpenScopeContactRead) {
		return
	}
	id, err := strconv.ParseInt(c.Param("user_id"), 10, 64)
	if u := s.users[id]; err == nil && s.openVisible(x.app, u) {
		x.ok(http.StatusOK, s.openContact(x.app, u))
		return
	}
	x.fail(openNotFound("人员不存在、已停用或不在可见范围内"))
}

// openNormMobile 去掉空格、- 和开头的 +86。
func openNormMobile(m string) string {
	m = strings.NewReplacer(" ", "", "-", "").Replace(m)
	return strings.TrimPrefix(m, "+86")
}

func (s *Server) openResolve(c *gin.Context) {
	x := s.openBegin(c, protocol.OpenCallEventContactResolve, "按工号等换 user_id")
	if !x.auth(protocol.OpenScopeContactRead) {
		return
	}
	var req protocol.OpenResolveRequest
	if !x.readJSON(&req) {
		return
	}
	switch req.IDType {
	case protocol.OpenIDTypeEmployeeNo, protocol.OpenIDTypeMobile, protocol.OpenIDTypeEmail:
	default:
		x.fail(openInvalid("id_type 只能是 employee_no、mobile 或 email"))
		return
	}
	if len(req.Values) == 0 || len(req.Values) > openResolveMax {
		x.fail(openInvalid("values 要有 1–100 个"))
		return
	}
	items := make([]protocol.OpenResolveItem, 0, len(req.Values))
	for _, v := range req.Values {
		item := protocol.OpenResolveItem{Value: v}
		var found *user
		switch req.IDType {
		case protocol.OpenIDTypeEmployeeNo:
			found = s.byName[v]
		case protocol.OpenIDTypeMobile:
			for _, u := range s.sortedUsers() {
				if u.phone != "" && openNormMobile(u.phone) == openNormMobile(v) {
					found = u
					break
				}
			}
		case protocol.OpenIDTypeEmail:
			found = s.adminEmailOwner(strings.TrimSpace(v), 0)
		}
		if s.openVisible(x.app, found) {
			id := found.id
			item.UserID = &id
		}
		items = append(items, item)
	}
	x.ok(http.StatusOK, protocol.OpenResolveResponse{Items: items})
}

// ---- 上传文件 ----

func (s *Server) openUpload(c *gin.Context) {
	x := s.openBegin(c, protocol.OpenCallEventFileUpload, "上传文件")
	if !x.auth(protocol.OpenScopeFileUpload) {
		return
	}
	tooLarge := fail(http.StatusRequestEntityTooLarge, protocol.CodeFileTooLarge, "文件不能超过 100 MB", nil)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, openFileMax+1<<20)
	fh, err := c.FormFile("file")
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			x.fail(tooLarge)
		} else {
			x.fail(openInvalid("缺少 file 字段（multipart/form-data）"))
		}
		return
	}
	if fh.Size > openFileMax {
		x.fail(tooLarge)
		return
	}
	f, err := fh.Open()
	if err != nil {
		x.fail(openInvalid("读不到上传的文件"))
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, openFileMax+1))
	_ = f.Close()
	switch {
	case err != nil:
		x.fail(openInvalid("读不到上传的文件"))
		return
	case len(data) == 0:
		x.fail(openInvalid("文件为空"))
		return
	}
	name := c.PostForm("name")
	if name == "" {
		name = fh.Filename
	}
	if name == "" || openRunes(name) > 255 {
		x.fail(openInvalid("文件名不能为空，最多 255 个字符"))
		return
	}
	x.summary += " · " + name
	rec := s.addFile(0, name, protocol.FilePurposeOpen, protocol.SenderApp, x.app.info.ID, 0, 0, data, x.now)
	x.ok(http.StatusCreated, protocol.OpenFileUploadResponse{FileID: rec.info.ID, Name: rec.info.Name,
		Size: rec.info.Size, Mime: rec.info.Mime})
}
