package stub

// WebSocket：docs/api/ws.md 的接口桩。支持 auth、ping、msg.send、msg.push、sync.convs、sync.msgs、
// read.mark、read.push、conv.watch 和 kicked；msg.recall 在 convs.go，sync.offline、p2p.peers 在 offline.go，
// 其他模块登记的帧见 core.go；其余帧类型回 invalid_request。

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const (
	pingInterval = 25      // 秒，写在 auth 响应里
	readLimit    = 1 << 20 // 客户端帧上限 1 MB，超过时 coder/websocket 以 1009 关闭
	outQueue     = 256
	writeTimeout = 10 * time.Second
	textMaxLen   = 5000
	syncMsgsMax  = 200
)

// 允许建连的页面来源：同源总是允许，另外放行本机的开发服务器和 Tauri 页面；不带 Origin 的原生客户端不受限。
var originPatterns = []string{"localhost", "localhost:*", "127.0.0.1:*", "tauri.localhost"}

var uuidV7 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// wsConn 是一条已认证的连接。所有出站帧经 out 队列由 writeLoop 按顺序写出。
type wsConn struct {
	ws       *websocket.Conn
	userID   int64
	deviceID string
	out      chan outFrame
	closing  bool // 已安排关闭，不再排新帧；由 Server.mu 保护

	// 以下由 Server.mu 保护。
	convWatch int64 // conv.watch 声明的会话，0 表示没有
	convHold  bool  // 正在处理本连接的请求帧：推给本连接的帧先暂存，响应发出后再发，保证响应在前
	convHeld  []any // 暂存的推送帧
	// offlineP2P 表示本连接参与降级模式（Windows 终端），收 ca_crl、p2p.peers。
	offlineP2P bool
}

type outFrame struct {
	data   []byte
	code   websocket.StatusCode // 不为 0 时，写完前面的帧后以它关闭连接
	reason string
}

// push 把帧放进写队列。调用方持有 Server.mu。队列满说明客户端读得太慢，直接断开。
func (c *wsConn) push(v any) {
	if c.closing {
		return
	}
	if c.convHold {
		c.convHeld = append(c.convHeld, v)
		return
	}
	select {
	case c.out <- outFrame{data: mustJSON(v)}:
	default:
		c.closing = true
		go func() { _ = c.ws.Close(websocket.StatusInternalError, "send queue full") }()
	}
}

// closeAfter 在已排队的帧写完后以 code 关闭连接。调用方持有 Server.mu。
func (c *wsConn) closeAfter(code websocket.StatusCode, reason string) {
	if c.closing {
		return
	}
	c.closing = true
	select {
	case c.out <- outFrame{code: code, reason: reason}:
	default:
		go func() { _ = c.ws.Close(code, reason) }()
	}
}

func (c *wsConn) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-c.out:
			if f.data != nil {
				wctx, cancel := context.WithTimeout(ctx, writeTimeout)
				err := c.ws.Write(wctx, websocket.MessageText, f.data)
				cancel()
				if err != nil {
					_ = c.ws.CloseNow()
					return
				}
			}
			if f.code != 0 {
				_ = c.ws.Close(f.code, f.reason)
				return
			}
		}
	}
}

func okFrame(id int64, d any) protocol.Response {
	return protocol.Response{T: protocol.FrameRes, ID: id, OK: true, D: mustJSON(d)}
}

func errFrame(id int64, e *apiError) protocol.Response {
	return protocol.Response{T: protocol.FrameRes, ID: id, Err: &e.Error}
}

func (s *Server) handleWS(c *gin.Context) {
	ws, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{OriginPatterns: originPatterns})
	if err != nil {
		return // Accept 已写好错误响应
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(readLimit)
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()

	conn := s.authenticate(ctx, ws)
	if conn == nil {
		return
	}
	defer s.detach(conn)
	go conn.writeLoop(ctx)

	idle := time.AfterFunc(s.idleTimeout, func() { _ = ws.Close(protocol.WSCloseIdleTimeout, "idle timeout") })
	defer idle.Stop()
	for {
		f, ok := readFrame(ctx, ws)
		if !ok {
			return
		}
		idle.Reset(s.idleTimeout)
		switch {
		case f.T == protocol.FramePing:
			s.mu.Lock()
			conn.push(protocol.Frame{T: protocol.FramePong})
			s.mu.Unlock()
		case f.ID == 0: // 没有 id 的请求帧忽略
		default:
			s.handleRequest(conn, f)
		}
	}
}

// readFrame 读一帧；不是文本、不是合法 JSON 或缺少 t 时以 4000 关闭。连接已断开时返回 false。
func readFrame(ctx context.Context, ws *websocket.Conn) (protocol.Frame, bool) {
	var f protocol.Frame
	typ, data, err := ws.Read(ctx)
	if err != nil {
		return f, false
	}
	if typ != websocket.MessageText || json.Unmarshal(data, &f) != nil || f.T == "" {
		_ = ws.Close(protocol.WSCloseBadFrame, "bad frame")
		return f, false
	}
	return f, true
}

// authenticate 等第一帧 auth；成功时登记连接并把 auth 响应排进写队列，失败时回错误响应后断开。
func (s *Server) authenticate(ctx context.Context, ws *websocket.Conn) *wsConn {
	timer := time.AfterFunc(s.authTimeout, func() { _ = ws.Close(protocol.WSCloseUnauthenticated, "auth timeout") })
	defer timer.Stop()
	f, ok := readFrame(ctx, ws)
	if !ok {
		return nil
	}
	if f.T != protocol.FrameAuth {
		_ = ws.Close(protocol.WSCloseUnauthenticated, "auth required")
		return nil
	}
	var req protocol.WSAuthRequest
	_ = json.Unmarshal(f.D, &req) // d 不合法时 token 为空，按 unauthorized 处理

	s.mu.Lock()
	conn, e := s.attach(ws, f.ID, req)
	s.mu.Unlock()
	if e != nil {
		wctx, cancel := context.WithTimeout(ctx, writeTimeout)
		_ = ws.Write(wctx, websocket.MessageText, mustJSON(errFrame(f.ID, e)))
		cancel()
		code := protocol.WSCloseUnauthenticated
		if e.Code == protocol.CodeAdminDeviceWiped {
			code = protocol.WSCloseKicked
		}
		_ = ws.Close(websocket.StatusCode(code), e.Code)
	}
	return conn
}

// attach 校验 auth 并登记连接；同一设备的旧连接以 4009 关闭。调用方持有 mu。
func (s *Server) attach(ws *websocket.Conn, id int64, req protocol.WSAuthRequest) (*wsConn, *apiError) {
	sess, e := s.sessionFor(req.Token)
	if e == nil && sess.deviceID != req.DeviceID {
		e = unauthorized()
	}
	if e != nil {
		if w := s.adminDB().wiped[req.DeviceID]; w != nil && w.access == req.Token { // 令牌是这台终端的，而它离线时被远程擦除，上线才生效
			return nil, s.adminCheckWiped(req.DeviceID)
		}
		return nil, e
	}
	if s.users[sess.userID].mustChange {
		return nil, fail(http.StatusForbidden, protocol.CodePasswordChangeRequired, "请先修改密码", nil)
	}
	if req.ClientVersion == "" {
		return nil, invalidRequest(map[string]any{"client_version": "required"})
	}
	conn := &wsConn{ws: ws, userID: sess.userID, deviceID: sess.deviceID, out: make(chan outFrame, outQueue)}
	if old := s.conns[sess.deviceID]; old != nil {
		old.closeAfter(protocol.WSCloseReplaced, "replaced")
	}
	s.conns[sess.deviceID] = conn
	conn.push(okFrame(id, protocol.WSAuthResponse{
		UserID:       sess.userID,
		ServerTime:   s.now().UTC().Truncate(time.Millisecond),
		PingInterval: pingInterval,
		IdleTimeout:  int(s.idleTimeout / time.Second),
		RecallWindow: s.adminDB().messages.RecallWindow,
	}))
	if name := []rune(strings.TrimSpace(req.DeviceName)); len(name) > 0 {
		if d := authSt(s).devices[sess.deviceID]; d != nil {
			d.name = string(name[:min(64, len(name))])
		}
	}
	s.offlineAttach(conn, req)
	return conn, nil
}

func (s *Server) detach(conn *wsConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns[conn.deviceID] == conn {
		delete(s.conns, conn.deviceID)
	}
}

// kick 推送 kicked 后以 4003 断开该设备的连接。调用方持有 mu。
func (s *Server) kick(deviceID, reason, msg string) {
	if conn := s.conns[deviceID]; conn != nil {
		conn.push(protocol.Frame{T: protocol.FrameEventPush,
			D: mustJSON(protocol.WSKickedEvent{Kind: protocol.EventKicked, Reason: reason, Msg: msg})})
		conn.closeAfter(protocol.WSCloseKicked, "kicked")
	}
}

// closeConn 断开该设备的连接，不推送 kicked。调用方持有 mu。
func (s *Server) closeConn(deviceID string, code websocket.StatusCode, reason string) {
	if conn := s.conns[deviceID]; conn != nil {
		conn.closeAfter(code, reason)
	}
}

// handleRequest 在 mu 内处理一个请求帧并排入响应，所以同一连接的 msg.send 按收到的顺序分配序号。
// 处理过程中推给本连接的帧（例如撤回、补传生成的 msg.push）排在响应之后发出。
func (s *Server) handleRequest(conn *wsConn, f protocol.Frame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var d any
	var e *apiError
	conn.convHold = true
	switch f.T {
	case protocol.FrameMsgSend:
		d, e = s.msgSend(conn, f.D)
	case protocol.FrameSyncConvs:
		d = s.syncConvs(conn.userID)
	case protocol.FrameSyncMsgs:
		d, e = s.syncMsgs(conn.userID, f.D)
	case protocol.FrameReadMark:
		d, e = s.readMark(conn, f.D)
	case protocol.FrameConvWatch:
		d, e = s.convWatchFrame(conn, f.D)
	default:
		if h := s.frames[f.T]; h != nil {
			d, e = h(s, conn, f.D)
			break
		}
		e = fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "接口桩不支持这种帧："+f.T, map[string]any{"t": "unsupported"})
	}
	conn.convHold = false
	if e != nil {
		conn.push(errFrame(f.ID, e))
	} else {
		conn.push(okFrame(f.ID, d))
	}
	held := conn.convHeld
	conn.convHeld = nil
	for _, v := range held {
		conn.push(v)
	}
}

func notFound() *apiError {
	return fail(http.StatusNotFound, protocol.CodeNotFound, "会话不存在", nil)
}

// member 返回会话和本人的成员记录；不是成员时返回 not_found。调用方持有 mu。
func (s *Server) member(convID, userID int64) (*conv, *member, *apiError) {
	c := s.convs[convID]
	if c == nil || c.members[userID] == nil {
		return nil, nil, notFound()
	}
	return c, c.members[userID], nil
}

func (s *Server) msgSend(conn *wsConn, raw json.RawMessage) (any, *apiError) {
	var req protocol.MsgSendRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, invalidRequest(map[string]any{"d": "invalid_json"})
	}
	fields := map[string]any{}
	if !uuidV7.MatchString(req.ID) {
		fields["id"] = "invalid"
	}
	if req.ConvID <= 0 {
		fields["conv_id"] = "required"
	}
	switch req.Kind {
	case protocol.MsgKindText, protocol.MsgKindImage, protocol.MsgKindFile, protocol.MsgKindSticker:
	default:
		fields["kind"] = "invalid"
	}
	if !bytes.HasPrefix(bytes.TrimSpace(req.Content), []byte("{")) {
		fields["content"] = "required"
	}
	if len(fields) > 0 {
		return nil, invalidRequest(fields)
	}
	c, mem, e := s.member(req.ConvID, conn.userID)
	if e != nil {
		return nil, e
	}
	if ref, ok := s.msgByID[req.ID]; ok {
		old := s.convs[ref.convID].msgs[ref.seq-1]
		if ref.convID != c.id || old.SenderKind != protocol.SenderUser || old.SenderID != conn.userID {
			return nil, fail(http.StatusConflict, protocol.CodeConflict, "消息 ID 已被使用", nil)
		}
		return protocol.MsgSendResponse{Seq: old.Seq, HLC: old.HLC, CreatedAt: old.CreatedAt, Content: old.Content}, nil
	}
	if e := s.convCanSend(c, mem, conn.userID); e != nil {
		return nil, e
	}
	// AI 对话只能发文字，AI 可用、所选模型、额度、频率都通过才写入提问（docs/api/http/ai.md）
	if e := s.aiCheckMsgSend(c, conn.userID, req); e != nil {
		return nil, e
	}
	if c.typ == protocol.ConvTypeApp && req.Kind != protocol.MsgKindText { // 不是经 AI 模块建的 AI 对话也一样
		return nil, badField("kind", "ai_text_only")
	}
	var content json.RawMessage
	var mentioned []int64
	if req.Kind == protocol.MsgKindText {
		content, mentioned, e = s.checkContent(c, mem, req)
	} else {
		content, e = s.convFileContent(c, mem, conn.userID, req.Kind, req.Content)
	}
	if e != nil {
		return nil, e
	}
	msg := s.newMsg(c, conn.userID, req.Kind, content)
	msg.ID = req.ID
	s.appendMsg(c, msg, mentioned, conn)
	s.aiOnMsgSent(c, msg, req.ModelID) // AI 对话里的提问、群里 @AI 助手：开始回答
	if c.typ == protocol.ConvTypeDirect && req.Kind == protocol.MsgKindText {
		s.scheduleReply(c, conn.userID, content)
	}
	return protocol.MsgSendResponse{Seq: msg.Seq, HLC: msg.HLC, CreatedAt: msg.CreatedAt, Content: msg.Content}, nil
}

// checkContent 校验文字消息的内容，返回补全后的内容和被 @ 的人；图片、文件、表情见 convFileContent。
func (s *Server) checkContent(c *conv, mem *member, req protocol.MsgSendRequest) (json.RawMessage, []int64, *apiError) {
	var t protocol.TextContent
	if json.Unmarshal(req.Content, &t) != nil {
		return nil, nil, invalidRequest(map[string]any{"content": "invalid"})
	}
	fields := map[string]any{}
	switch {
	case strings.TrimSpace(t.Text) == "":
		fields["content.text"] = "required"
	case utf8.RuneCountInString(t.Text) > textMaxLen:
		fields["content.text"] = "too_long"
	}
	for _, id := range t.Mentions {
		if m := c.members[id]; m == nil || !convActive(m) {
			fields["content.mentions"] = "not_member"
		}
	}
	if len(t.Mentions) > 0 && c.typ == protocol.ConvTypeSelf {
		fields["content.mentions"] = "not_allowed" // 文件传输助手不能 @ 人
	}
	if t.MentionAll && c.typ != protocol.ConvTypeGroup {
		fields["content.mention_all"] = "not_group"
	}
	if r := aiMentionAppsErr(c, t.MentionApps); r != "" {
		fields["content.mention_apps"] = r
	}
	if t.Quote != nil {
		if q := s.convQuote(c, mem, t.Quote.MsgID); q != nil {
			t.Quote = q
		} else {
			fields["content.quote.msg_id"] = "not_found"
		}
	}
	if len(fields) > 0 {
		return nil, nil, invalidRequest(fields)
	}
	if t.MentionAll && mem.role == protocol.ConvRoleMember {
		return nil, nil, fail(http.StatusForbidden, protocol.CodeForbidden, "只有群主和群管理员可以 @所有人", nil)
	}
	mentioned := t.Mentions
	if t.MentionAll {
		mentioned = convActiveIDs(c)
	}
	return mustJSON(t), mentioned, nil
}

// summary 是引用回复里的摘要：文字取前 50 字，其余类型同会话列表；已撤回的不给摘要。
func summary(m protocol.Message) string {
	if m.Recalled != nil {
		return ""
	}
	switch m.Kind {
	case protocol.MsgKindText:
		var t protocol.TextContent
		_ = json.Unmarshal(m.Content, &t)
		return truncate(t.Text, 50)
	case protocol.MsgKindImage:
		return "[图片]"
	case protocol.MsgKindSticker:
		return "[表情]"
	case protocol.MsgKindFile:
		var fc struct {
			File protocol.FileRef `json:"file"`
		}
		_ = json.Unmarshal(m.Content, &fc)
		return strings.TrimSpace("[文件] " + fc.File.Name)
	case protocol.MsgKindMarkdown:
		var md protocol.MarkdownContent
		_ = json.Unmarshal(m.Content, &md)
		if md.Title != "" {
			return md.Title
		}
		return truncate(md.Text, 50)
	case protocol.MsgKindLink:
		var l protocol.LinkContent
		_ = json.Unmarshal(m.Content, &l)
		return "[链接] " + l.Title
	case protocol.MsgKindCard:
		var cc protocol.CardContent
		_ = json.Unmarshal(m.Content, &cc)
		return "[卡片] " + cc.Title
	case protocol.MsgKindChatRecord:
		var cr protocol.ChatRecordContent
		_ = json.Unmarshal(m.Content, &cr)
		return "[聊天记录] " + cr.Title
	}
	return ""
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// newMsg 生成下一条消息：分配序号和服务端 HLC，消息 ID 由调用方覆盖或沿用新生成的。调用方持有 mu。
func (s *Server) newMsg(c *conv, sender int64, kind string, content json.RawMessage) protocol.Message {
	now := s.now().UTC().Truncate(time.Millisecond)
	return protocol.Message{
		ConvID:     c.id,
		Seq:        int64(len(c.msgs)) + 1,
		ID:         newUUIDv7(now),
		SenderKind: protocol.SenderUser,
		SenderID:   sender,
		Kind:       kind,
		Content:    content,
		HLC:        strconv.FormatUint(s.nextHLC(now), 10),
		CreatedAt:  now,
		Origin:     protocol.MsgOriginOnline,
	}
}

// appendMsg 写入消息、更新被 @ 的人的 mention_seq，并推给在会话中的成员的全部连接（except 除外）。调用方持有 mu。
func (s *Server) appendMsg(c *conv, msg protocol.Message, mentioned []int64, except *wsConn) {
	c.msgs = append(c.msgs, msg)
	s.msgByID[msg.ID] = msgRef{convID: c.id, seq: msg.Seq}
	for _, id := range mentioned {
		if m := c.members[id]; m != nil && convActive(m) && (msg.SenderKind != protocol.SenderUser || id != msg.SenderID) {
			m.mentionSeq = msg.Seq
		}
	}
	push := protocol.Frame{T: protocol.FrameMsgPush, D: mustJSON(msg)}
	for _, conn := range s.conns {
		if m := c.members[conn.userID]; conn != except && m != nil && convActive(m) {
			conn.push(push)
		}
	}
}

// scheduleReply：单聊对方不在线时，过 replyDelay 以对方身份回一条文字，方便只开一个客户端时也能收到 msg.push。调用方持有 mu。
func (s *Server) scheduleReply(c *conv, from int64, content json.RawMessage) {
	peer := c.order[0]
	if peer == from {
		peer = c.order[1]
	}
	for _, conn := range s.conns {
		if conn.userID == peer {
			return
		}
	}
	var t protocol.TextContent
	_ = json.Unmarshal(content, &t)
	text := "（接口桩自动回复）收到：" + truncate(t.Text, 20)
	time.AfterFunc(s.replyDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.appendMsg(c, s.newMsg(c, peer, protocol.MsgKindText, mustJSON(protocol.TextContent{Text: text})), nil, nil)
	})
}

// syncConvs 返回本人的会话：不含还没有消息的单聊、应用会话和文件传输助手，也不含从列表移除后没有新消息的会话。
func (s *Server) syncConvs(userID int64) protocol.SyncConvsResponse {
	items := []protocol.Conv{}
	for _, c := range s.convs {
		mem := c.members[userID]
		if mem == nil {
			continue
		}
		maxSeq := convMaxSeq(c, mem)
		if (c.typ != protocol.ConvTypeGroup && maxSeq == 0) || (mem.hiddenSeq > 0 && maxSeq <= mem.hiddenSeq) {
			continue
		}
		items = append(items, s.convView(c, userID))
	}
	active := func(v protocol.Conv) time.Time {
		if v.LastMsg != nil {
			return v.LastMsg.CreatedAt
		}
		return v.CreatedAt
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		if !active(a).Equal(active(b)) {
			return active(a).After(active(b))
		}
		return a.ID < b.ID
	})
	return protocol.SyncConvsResponse{Items: items}
}

// convView 是 userID 看到的会话对象：已退出、被移出、群已解散时只到 left_seq 为止。调用方持有 mu。
func (s *Server) convView(c *conv, userID int64) protocol.Conv {
	mem := c.members[userID]
	maxSeq := convMaxSeq(c, mem)
	v := protocol.Conv{
		ID:         c.id,
		Type:       c.typ,
		CreatedAt:  c.createdAt,
		MaxSeq:     maxSeq,
		Role:       mem.role,
		Status:     convStatus(mem),
		JoinedSeq:  mem.joinedSeq,
		LeftSeq:    mem.leftSeq,
		ReadSeq:    mem.readSeq,
		Unread:     unread(c, userID, mem.readSeq),
		MentionSeq: mem.mentionSeq,
		Pinned:     mem.pinned,
		Muted:      mem.muted,
		HiddenSeq:  mem.hiddenSeq,
	}
	switch c.typ {
	case protocol.ConvTypeGroup:
		if v.Name, v.DeptID = convNameSeen(c, mem), c.deptID; !convActive(mem) { // 离开以后换群主、禁言、人数和公告都看不到
			break
		}
		v.OwnerID, v.Notice, v.MuteAll = c.ownerID, c.notice, c.muteAll
		v.MemberCount = len(convActiveIDs(c))
		if c.muteAll && mem.role == protocol.ConvRoleMember {
			v.ReadonlyReason = protocol.ConvReadonlyMuted
		}
	case protocol.ConvTypeDirect:
		peer := convPeer(c, userID)
		v.PeerUser = &protocol.UserRef{ID: peer, DisplayName: s.users[peer].name}
		v.MemberCount = 2
		if s.users[peer].disabled {
			v.ReadonlyReason = protocol.ConvReadonlyPeerDisabled
		}
	case protocol.ConvTypeApp:
		v.PeerAppID, v.Title, v.MemberCount = c.peerAppID, c.title, 1
		if c.peerAppID != convAIAppID { // 普通应用的会话不能回复；AI 对话可以发
			v.ReadonlyReason = protocol.ConvReadonlyAppNotice
		}
	case protocol.ConvTypeSelf:
		v.MemberCount = 1
	}
	switch v.Status {
	case protocol.ConvStatusLeft:
		v.ReadonlyReason = protocol.ConvReadonlyLeft
	case protocol.ConvStatusRemoved:
		v.ReadonlyReason = protocol.ConvReadonlyRemoved
	case protocol.ConvStatusDissolved:
		v.ReadonlyReason = protocol.ConvReadonlyDissolved
	}
	if maxSeq > 0 {
		v.LastMsg = protocol.LastMsgOf(c.msgs[maxSeq-1])
	}
	return v
}

// unread 是本人可见范围内、readSeq 之后不是本人发的、不是 system、没有撤回的消息条数。
func unread(c *conv, userID, readSeq int64) int64 {
	lo, hi := readSeq, int64(len(c.msgs))
	if mem := c.members[userID]; mem != nil {
		lo, hi = max(lo, mem.joinedSeq), convMaxSeq(c, mem)
	}
	var n int64
	for _, m := range c.msgs[min(lo, hi):hi] {
		if (m.SenderKind != protocol.SenderUser || m.SenderID != userID) && m.Kind != protocol.MsgKindSystem && m.Recalled == nil {
			n++
		}
	}
	return n
}

func (s *Server) syncMsgs(userID int64, raw json.RawMessage) (any, *apiError) {
	var req protocol.SyncMsgsRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.ConvID <= 0 {
		return nil, invalidRequest(map[string]any{"conv_id": "required"})
	}
	if req.Limit < 0 || req.Limit > syncMsgsMax {
		return nil, invalidRequest(map[string]any{"limit": "out_of_range"})
	}
	if req.AfterSeq < 0 {
		return nil, invalidRequest(map[string]any{"after_seq": "invalid"})
	}
	c, mem, e := s.member(req.ConvID, userID)
	if e != nil {
		return nil, e
	}
	limit := int64(req.Limit)
	if limit == 0 {
		limit = syncMsgsMax
	}
	total := convMaxSeq(c, mem) // 已退出、被移出、群已解散时只到 left_seq
	from := min(max(req.AfterSeq, mem.joinedSeq), total)
	to := min(from+limit, total)
	items := make([]protocol.Message, 0, to-from)
	items = append(items, c.msgs[from:to]...)
	return protocol.SyncMsgsResponse{Items: items, HasMore: to < total}, nil
}

func (s *Server) readMark(conn *wsConn, raw json.RawMessage) (any, *apiError) {
	var req protocol.ReadMarkRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.ConvID <= 0 {
		return nil, invalidRequest(map[string]any{"conv_id": "required"})
	}
	if req.ReadSeq < 0 {
		return nil, invalidRequest(map[string]any{"read_seq": "negative"})
	}
	c, mem, e := s.member(req.ConvID, conn.userID)
	if e != nil {
		return nil, e
	}
	changed := false
	if seq := min(req.ReadSeq, convMaxSeq(c, mem)); seq > mem.readSeq {
		mem.readSeq, changed = seq, true
	}
	resp := protocol.ReadMarkResponse{ReadSeq: mem.readSeq, Unread: unread(c, conn.userID, mem.readSeq), MaxSeq: convMaxSeq(c, mem)}
	if changed {
		push := protocol.Frame{T: protocol.FrameReadPush, D: mustJSON(protocol.ReadPush{
			ConvID: c.id, Self: &protocol.ReadSelf{ReadSeq: resp.ReadSeq, Unread: resp.Unread, MaxSeq: resp.MaxSeq}})}
		for _, other := range s.conns {
			if other != conn && other.userID == conn.userID {
				other.push(push)
			}
		}
		// 成员已读变化推给用 conv.watch 打开了这个会话的其他成员；接口桩立即推，不按 2 秒合并。
		if convActive(mem) {
			members := protocol.Frame{T: protocol.FrameReadPush, D: mustJSON(protocol.ReadPush{
				ConvID: c.id, Members: []protocol.ReadMember{{UserID: conn.userID, ReadSeq: mem.readSeq}}})}
			for _, other := range s.conns {
				if m := c.members[other.userID]; other.convWatch == c.id && other.userID != conn.userID && m != nil && convActive(m) {
					other.push(members)
				}
			}
		}
	}
	return resp, nil
}

// newUUIDv7 生成 UUIDv7：前 48 位是毫秒时间，其余随机。
func newUUIDv7(t time.Time) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(t.UnixMilli())) //nolint:gosec // 服务端时间在 1970 年之后
	copy(b[:6], ms[2:])
	b[6] = 0x70 | b[6]&0x0f
	b[8] = 0x80 | b[8]&0x3f
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
