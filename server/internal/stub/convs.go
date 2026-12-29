package stub

// 会话与群管理：docs/api/http/convs.md 的接口桩（单聊、文件传输助手、建群、会话详情、改群资料、成员与群管理员、
// 转让群主、退群、解散、个人设置、历史消息、提醒未读、转发、已读位置、会话文件、共同群组），
// docs/api/ws.md 的 msg.recall、conv.watch，以及撤回、群成员和群资料变化生成的 system 消息（docs/api/messages.md）。
// msg.send 对图片、文件、表情的处理（convFileContent）也在这里。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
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

const (
	convGroupMaxMembers  = 500            // 群人数上限 group_max_members 的默认值；接口桩不读后台设置
	convHistoryLimit     = 50             // 历史消息默认每页条数
	convHistoryMaxIDs    = 50             // 历史消息按 ID 取时最多几个
	convForwardKeep      = 24 * time.Hour // 转发请求 ID 的幂等时间
	convRecordTitleMax   = 64             // 聊天记录标题最多几个字
	convForwardPerMinute = 20             // 转发每人每分钟最多几次
)

// 本系统自带应用的应用 ID，见 protocol 的 AppID 开头的常量和 docs/api/http/apps.md。
const (
	convAIAppID        = protocol.AppIDAIAssistant
	convNoticeAppID    = protocol.AppIDNoticeAssistant
	convSysNoticeAppID = protocol.AppIDSystemNotice
)

// convAppNames 是自带应用的名称（docs/api/http/apps.md、notices.md、monitor.md）。
var convAppNames = map[int64]string{convAIAppID: "AI 助手", convNoticeAppID: "公告助手", convSysNoticeAppID: "系统通知"}

// convUUID 是消息 ID 的格式：小写带连字符的 UUID。
var convUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// convImageExts、convStickerExts 是能按图片、表情发送的扩展名（docs/api/messages.md）。
var (
	convImageExts   = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true}
	convStickerExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}
)

func init() {
	registerModule(module{
		name:   "conv",
		routes: convRoutes,
		frames: map[string]frameHandler{protocol.FrameMsgRecall: convRecallFrame},
	})
}

// convState 是本模块自己的状态。
type convState struct {
	forwards  map[string]*convForwardRec // 用户 ID/请求 ID → 第一次转发的结果
	forwardAt map[int64][]time.Time      // 用户 ID → 最近一分钟内执行转发的时间，算每人每分钟 20 次
	reminds   map[string]time.Time       // 消息 ID → 最近一次提醒未读的时间
	goneFiles map[int64]msgRef           // 所在消息已撤回的文件 → 那条消息；这些文件不能再引用
}

type convForwardRec struct {
	fingerprint string // 请求内容，同一 ID 内容不同时返回 conflict
	at          time.Time
	resp        protocol.ConvForwardResponse
}

func convMod(s *Server) *convState {
	st := modState[convState](s, "conv")
	if st.forwards == nil {
		st.forwards, st.reminds, st.goneFiles = map[string]*convForwardRec{}, map[string]time.Time{}, map[int64]msgRef{}
		st.forwardAt = map[int64][]time.Time{}
	}
	return st
}

func convRoutes(s *Server, _, authed *gin.RouterGroup) {
	g := authed.Group("/api/v1/convs")
	g.POST("/direct", s.convDirect)
	g.POST("/self", s.convSelf)
	g.POST("/groups", s.convCreateGroup)
	g.GET("/common-groups", s.convCommonGroups)
	g.GET("/:conv_id", s.convDetail)
	g.PATCH("/:conv_id", s.convUpdate)
	g.GET("/:conv_id/members", s.convMembers)
	g.POST("/:conv_id/members", s.convAddMembers)
	g.DELETE("/:conv_id/members/:user_id", s.convRemoveMember)
	g.PUT("/:conv_id/admins/:user_id", func(c *gin.Context) { s.convAdmin(c, true) })
	g.DELETE("/:conv_id/admins/:user_id", func(c *gin.Context) { s.convAdmin(c, false) })
	g.POST("/:conv_id/transfer-owner", s.convTransferOwner)
	g.POST("/:conv_id/leave", s.convLeave)
	g.POST("/:conv_id/dissolve", s.convDissolve)
	g.PATCH("/:conv_id/settings", s.convSettings)
	g.GET("/:conv_id/messages", s.convHistory)
	g.POST("/:conv_id/messages/:msg_id/remind", s.convRemind)
	g.POST("/:conv_id/forward", s.convForward)
	g.GET("/:conv_id/reads", s.convReads)
	g.GET("/:conv_id/files", s.convFiles)
}

// ---- 成员状态与可见范围 ----

func convActive(m *member) bool { return m.status == "" }

func convStatus(m *member) string {
	if m.status == "" {
		return protocol.ConvStatusActive
	}
	return m.status
}

// convMaxSeq 是本人能看到的最大序号：在会话中时是会话的最大序号，已退出、被移出、群已解散时是 left_seq。
func convMaxSeq(c *conv, m *member) int64 {
	if convActive(m) {
		return int64(len(c.msgs))
	}
	return m.leftSeq
}

// convNameSeen 是成员看到的群名：离开以后一直是离开时的。
func convNameSeen(c *conv, m *member) string {
	if convActive(m) {
		return c.name
	}
	return m.leftName
}

// convVisible 判断序号为 seq 的消息是否在本人的可见范围内。
func convVisible(c *conv, m *member, seq int64) bool {
	return seq > m.joinedSeq && seq <= convMaxSeq(c, m)
}

// convActiveIDs 返回在会话中的成员，按入会先后。
func convActiveIDs(c *conv) []int64 {
	ids := []int64{}
	for _, id := range c.order {
		if m := c.members[id]; m != nil && convActive(m) {
			ids = append(ids, id)
		}
	}
	return ids
}

// convPeer 返回单聊里 userID 的对方。
func convPeer(c *conv, userID int64) int64 {
	if c.order[0] == userID {
		return c.order[1]
	}
	return c.order[0]
}

// convJoinedAt 是最近一次入会的时间；示例成员没有记录时按会话创建时间算。
func convJoinedAt(c *conv, m *member) time.Time {
	if m.joinedAt.IsZero() {
		return c.createdAt
	}
	return m.joinedAt
}

// convAppName 是应用名称；接口桩只知道自带应用的名称，其他应用用“应用”代替。
func convAppName(appID int64) string {
	if n, ok := convAppNames[appID]; ok {
		return n
	}
	return "应用"
}

// convAppConv 找到或新建 userID 与应用 appID 之间的应用会话（docs/api/http/convs.md「会话类型」：每人与每个应用一个）。
// 供公告、开放接口、AI 等模块以应用身份发消息前调用；AI 助手可以有多个对话，这里返回 ID 最小的一个，
// 另开新对话用 convNewAppConv。调用方持有 mu。
func (s *Server) convAppConv(userID, appID int64) *conv {
	var found *conv
	for _, c := range s.convs {
		if c.typ == protocol.ConvTypeApp && c.peerAppID == appID && c.members[userID] != nil && (found == nil || c.id < found.id) {
			found = c
		}
	}
	if found != nil {
		return found
	}
	return s.convNewAppConv(userID, appID, "")
}

// convNewAppConv 新建一个应用会话：成员只有本人，没有消息，不生成 system 事件；title 只用于 AI 对话。调用方持有 mu。
func (s *Server) convNewAppConv(userID, appID int64, title string) *conv {
	now := s.convNow()
	return s.addConv(&conv{id: s.newID(), typ: protocol.ConvTypeApp, peerAppID: appID, title: title, createdAt: now},
		[]int64{userID}, map[int64]*member{userID: {role: protocol.ConvRoleMember, joinedAt: now}})
}

// convNotMember 在本人已退出、被移出或群已解散时返回 not_member，否则返回 nil。
func convNotMember(m *member) *apiError {
	var msg string
	switch m.status {
	case "":
		return nil
	case protocol.ConvStatusLeft:
		msg = "你已退出该群聊"
	case protocol.ConvStatusRemoved:
		msg = "你已被移出该群聊"
	default:
		msg = "该群聊已解散"
	}
	return fail(http.StatusForbidden, protocol.CodeNotMember, msg, map[string]any{"status": m.status})
}

// convHLCTime 是 HLC 的时间部分（高 48 位的毫秒）。
func convHLCTime(hlc string) time.Time {
	h, _ := strconv.ParseUint(hlc, 10, 64)
	return time.UnixMilli(int64(h >> 16)).UTC() //nolint:gosec // 右移 16 位后不超过 2^48
}

func (s *Server) convNow() time.Time {
	return s.now().UTC().Truncate(time.Millisecond)
}

// convCanSend 判断本人能不能在这个会话发消息，msg.send 和转发共用。调用方持有 mu。
func (s *Server) convCanSend(c *conv, mem *member, userID int64) *apiError {
	if e := convNotMember(mem); e != nil {
		return e
	}
	switch c.typ {
	case protocol.ConvTypeApp:
		if c.peerAppID != convAIAppID {
			return forbidden("这是应用通知会话，不能直接回复")
		}
	case protocol.ConvTypeDirect:
		if u := s.users[convPeer(c, userID)]; u == nil || u.disabled {
			return fail(http.StatusForbidden, protocol.CodeConvPeerDisabled, "对方账号已停用，不能再发消息", nil)
		}
	case protocol.ConvTypeGroup:
		if c.muteAll && mem.role == protocol.ConvRoleMember {
			return fail(http.StatusForbidden, protocol.CodeConvMuted, "全员禁言中，只有群主和群管理员可以发言", nil)
		}
	}
	return nil
}

// convQuote 按消息 ID 补全引用回复；被引用的消息不在本会话或不在本人可见范围时返回 nil。调用方持有 mu。
func (s *Server) convQuote(c *conv, mem *member, msgID string) *protocol.MsgQuote {
	ref, ok := s.msgByID[msgID]
	if !ok || ref.convID != c.id || !convVisible(c, mem, ref.seq) {
		return nil
	}
	q := c.msgs[ref.seq-1]
	return &protocol.MsgQuote{MsgID: q.ID, Seq: q.Seq, SenderKind: q.SenderKind, SenderID: q.SenderID, Kind: q.Kind, Summary: summary(q)}
}

// convHideQuotes 清掉会话里引用消息 id 的摘要：这条消息撤回了。调用方持有 mu。
func convHideQuotes(c *conv, id string) {
	for i := range c.msgs {
		var v map[string]json.RawMessage
		var q protocol.MsgQuote
		if m := &c.msgs[i]; json.Unmarshal(m.Content, &v) == nil && json.Unmarshal(v["quote"], &q) == nil && q.MsgID == id {
			q.Summary = ""
			v["quote"] = mustJSON(q)
			m.Content = mustJSON(v)
		}
	}
}

// convSystem 在会话里追加一条 system 消息，推给在会话中的成员的全部终端（含操作人）。调用方持有 mu。
func (s *Server) convSystem(c *conv, sc protocol.SystemContent) protocol.Message {
	msg := s.newMsg(c, 0, protocol.MsgKindSystem, mustJSON(sc))
	msg.SenderKind = protocol.SenderSystem
	s.appendMsg(c, msg, nil, nil)
	return msg
}

// convJoin 把这些人加进群（含以前退出、被移出的人），生成 members_added；新成员的 joined_seq 是这条事件的序号减 1。调用方持有 mu。
func (s *Server) convJoin(c *conv, ids []int64, actor int64) {
	joined := int64(len(c.msgs))
	now := s.convNow()
	for _, id := range ids {
		old := c.members[id]
		m := &member{role: protocol.ConvRoleMember, joinedSeq: joined, readSeq: joined, joinedAt: now}
		if old != nil {
			m.readSeq, m.pinned, m.muted = max(old.readSeq, joined), old.pinned, old.muted
		}
		c.members[id] = m
		c.order = append(slices.DeleteFunc(c.order, func(x int64) bool { return x == id }), id)
	}
	s.convSystem(c, protocol.SystemContent{Event: protocol.SysEventMembersAdded, ActorID: actor, UserIDs: ids})
}

// convDepart 生成 system 事件后把这些人的状态改为 status（left、removed、dissolved），left_seq 是这条事件的序号。
// 事件先推送，所以离开的人也会收到。调用方持有 mu。
func (s *Server) convDepart(c *conv, ids []int64, status string, sc protocol.SystemContent) {
	msg := s.convSystem(c, sc)
	for _, id := range ids {
		m := c.members[id]
		m.status, m.leftSeq, m.leftAt, m.leftName = status, msg.Seq, msg.CreatedAt, c.name
		if status != protocol.ConvStatusDissolved {
			m.role = protocol.ConvRoleMember
		}
	}
}

// ---- 文件 ----

// convMsgFileIDs 返回消息内容里引用的全部文件 ID（图片、文件、表情、链接配图、聊天记录里的文件）。
func convMsgFileIDs(kind string, content json.RawMessage) []int64 {
	var ids []int64
	switch kind {
	case protocol.MsgKindImage, protocol.MsgKindFile, protocol.MsgKindSticker:
		var fc struct {
			File protocol.FileRef `json:"file"`
		}
		if json.Unmarshal(content, &fc) == nil && fc.File.ID > 0 {
			ids = append(ids, fc.File.ID)
		}
	case protocol.MsgKindLink:
		var l protocol.LinkContent
		if json.Unmarshal(content, &l) == nil && l.Image != nil && l.Image.ID > 0 {
			ids = append(ids, l.Image.ID)
		}
	case protocol.MsgKindChatRecord:
		var cr protocol.ChatRecordContent
		if json.Unmarshal(content, &cr) == nil {
			for _, it := range cr.Items {
				ids = append(ids, convMsgFileIDs(it.Kind, it.Content)...)
			}
		}
	}
	return ids
}

// convFileMsg 返回引用这个聊天文件的消息（含已撤回的）；还没被消息引用时返回 nil。调用方持有 mu。
func (s *Server) convFileMsg(f *fileRec) *protocol.Message {
	if ref, ok := convMod(s).goneFiles[f.info.ID]; ok {
		return &s.convs[ref.convID].msgs[ref.seq-1]
	}
	c := s.convs[f.info.ConvID]
	if f.info.Purpose != protocol.FilePurposeChat || c == nil {
		return nil
	}
	for i := range c.msgs {
		if slices.Contains(convMsgFileIDs(c.msgs[i].Kind, c.msgs[i].Content), f.info.ID) {
			return &c.msgs[i]
		}
	}
	return nil
}

// convCanUseFile 判断 userID 能否在消息里引用这个文件，规则同 docs/api/http/files.md「访问权限」。
// 接口桩不判断收藏表情、公告附件和文件库的权限：这几类只允许上传人引用。调用方持有 mu。
func (s *Server) convCanUseFile(userID int64, f *fileRec) bool {
	if _, gone := convMod(s).goneFiles[f.info.ID]; gone {
		return false
	}
	own := f.info.UploaderKind == protocol.SenderUser && f.info.UploaderID == userID
	switch f.info.Purpose {
	case protocol.FilePurposeChat:
		msg := s.convFileMsg(f)
		if msg == nil {
			return own // 还没被消息引用的聊天文件只有上传人能用
		}
		c := s.convs[f.info.ConvID]
		m := c.members[userID]
		return m != nil && m.status != protocol.ConvStatusLeft && m.status != protocol.ConvStatusRemoved && convVisible(c, m, msg.Seq)
	case protocol.FilePurposeSticker, protocol.FilePurposeNotice, protocol.FilePurposeSpace:
		return own
	}
	return false
}

// convBindFile 返回消息里用的文件引用：本会话还没被消息引用的聊天文件直接用，其他情况为本会话新建一条文件记录（同一内容）。调用方持有 mu。
func (s *Server) convBindFile(c *conv, f *fileRec, uploader int64) protocol.FileRef {
	if f.info.Purpose != protocol.FilePurposeChat || f.info.ConvID != c.id || s.convFileMsg(f) != nil {
		f = s.addFile(0, f.info.Name, protocol.FilePurposeChat, protocol.SenderUser, uploader, c.id, 0, f.data, s.now())
	}
	return protocol.FileRef{ID: f.info.ID, Name: f.info.Name, Size: f.info.Size, Mime: f.info.Mime}
}

// convCopyFile 为目标会话新建一条文件记录（转发用）；原文件不存在时原样返回引用。调用方持有 mu。
func (s *Server) convCopyFile(ref protocol.FileRef, c *conv, uploader int64) protocol.FileRef {
	f := s.files[ref.ID]
	if f == nil {
		return ref
	}
	nf := s.addFile(0, f.info.Name, protocol.FilePurposeChat, protocol.SenderUser, uploader, c.id, 0, f.data, s.now())
	return protocol.FileRef{ID: nf.info.ID, Name: nf.info.Name, Size: nf.info.Size, Mime: nf.info.Mime}
}

// convFileContent 校验 msg.send 的图片、文件、表情内容：文件必须存在且本人有权引用，图片和表情必须是支持的格式；
// 补全文件名、大小和类型，并按 docs/api/http/files.md「在消息里使用文件」绑定文件或为本会话新建文件记录。调用方持有 mu。
func (s *Server) convFileContent(c *conv, mem *member, sender int64, kind string, raw json.RawMessage) (json.RawMessage, *apiError) {
	var in struct {
		File   *protocol.FileRef  `json:"file"`
		Width  int                `json:"width"`
		Height int                `json:"height"`
		Quote  *protocol.MsgQuote `json:"quote"`
	}
	if json.Unmarshal(raw, &in) != nil || in.File == nil || in.File.ID <= 0 {
		return nil, invalidRequest(map[string]any{"content.file.id": "required"})
	}
	fields := map[string]any{}
	if kind != protocol.MsgKindFile {
		if in.Width <= 0 {
			fields["content.width"] = "required"
		}
		if in.Height <= 0 {
			fields["content.height"] = "required"
		}
	}
	var quote *protocol.MsgQuote
	if in.Quote != nil {
		if kind == protocol.MsgKindSticker {
			fields["content.quote"] = "not_allowed"
		} else if quote = s.convQuote(c, mem, in.Quote.MsgID); quote == nil {
			fields["content.quote.msg_id"] = "not_found"
		}
	}
	if len(fields) > 0 {
		return nil, invalidRequest(fields)
	}
	f := s.files[in.File.ID]
	if f == nil || !s.convCanUseFile(sender, f) {
		return nil, notFoundMsg("文件不存在或你无权使用")
	}
	ext := strings.ToLower(path.Ext(f.info.Name))
	switch {
	case kind == protocol.MsgKindImage && !convImageExts[ext], kind == protocol.MsgKindSticker && !convStickerExts[ext]:
		return nil, invalidRequest(map[string]any{"content.file.id": "not_image"})
	case kind == protocol.MsgKindSticker && f.info.Size > protocol.StickerMaxBytes:
		return nil, invalidRequest(map[string]any{"content.file.id": "too_large"})
	case kind == protocol.MsgKindSticker:
		var ok bool
		if in.Width, in.Height, ok = stickerImageSize(f.info.Name, f.data); !ok {
			return nil, invalidRequest(map[string]any{"content.file.id": "not_image"})
		} else if max(in.Width, in.Height) > protocol.StickerMaxEdge {
			return nil, invalidRequest(map[string]any{"content.file.id": "too_large_dimensions"})
		}
	}
	ref := s.convBindFile(c, f, sender)
	switch kind {
	case protocol.MsgKindImage:
		return mustJSON(protocol.ImageContent{File: ref, Width: in.Width, Height: in.Height, Quote: quote}), nil
	case protocol.MsgKindFile:
		return mustJSON(protocol.FileContent{File: ref, Quote: quote}), nil
	}
	return mustJSON(protocol.StickerContent{File: ref, Width: in.Width, Height: in.Height}), nil
}

// ---- 请求参数 ----

// convFromPath 读路径里的 conv_id，返回会话和本人的成员记录；从没加入过时返回 not_found。调用方持有 mu。
func (s *Server) convFromPath(c *gin.Context, userID int64) (*conv, *member, *apiError) {
	id, err := strconv.ParseInt(c.Param("conv_id"), 10, 64)
	if err != nil || id <= 0 {
		return nil, nil, notFound()
	}
	return s.member(id, userID)
}

// convPathUser 读路径里的 user_id。
func convPathUser(c *gin.Context) (int64, *apiError) {
	id, err := strconv.ParseInt(c.Param("user_id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, badField("user_id", "invalid")
	}
	return id, nil
}

// convGroupOp 是群管理接口的公共检查：必须是群聊、本人在群里；deptMsg 不为空时部门群返回 forbidden。
func convGroupOp(c *conv, mem *member, deptMsg string) *apiError {
	if c.typ != protocol.ConvTypeGroup {
		return badField("conv_id", "not_group")
	}
	if e := convNotMember(mem); e != nil {
		return e
	}
	if deptMsg != "" && c.deptID != 0 {
		return forbidden(deptMsg)
	}
	return nil
}

// convUniqueIDs 去掉重复的 ID 和 skip，保持原顺序。
func convUniqueIDs(ids []int64, skip int64) []int64 {
	out := []int64{}
	for _, id := range ids {
		if id != skip && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// convBadUsers 返回不存在或已停用的人。接口桩不模拟通讯录可见性：其余的人都算看得到。调用方持有 mu。
func (s *Server) convBadUsers(ids []int64) []int64 {
	bad := []int64{}
	for _, id := range ids {
		if u := s.users[id]; u == nil || u.disabled {
			bad = append(bad, id)
		}
	}
	return bad
}

// convBindOptional 读可以没有的请求体；请求体为空时 v 保持零值。
func convBindOptional(c *gin.Context, v any) bool {
	body, err := c.GetRawData()
	if err != nil {
		reply(c, 0, nil, badField("body", "unreadable"))
		return false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return true
	}
	if json.Unmarshal(body, v) != nil {
		reply(c, 0, nil, badField("body", "invalid_json"))
		return false
	}
	return true
}

// ---- 单聊、文件传输助手、建群、详情 ----

func (s *Server) convDirect(c *gin.Context) {
	u := s.curUser(c)
	var req protocol.ConvDirectRequest
	if !bindJSON(c, &req) {
		return
	}
	switch {
	case req.UserID <= 0:
		reply(c, 0, nil, badField("user_id", "required"))
		return
	case req.UserID == u.id:
		reply(c, 0, nil, badField("user_id", "self"))
		return
	}
	for _, cv := range s.convs {
		if cv.typ == protocol.ConvTypeDirect && cv.members[u.id] != nil && cv.members[req.UserID] != nil {
			reply(c, http.StatusOK, s.convView(cv, u.id), nil) // 已有单聊直接返回，不再判断对方状态
			return
		}
	}
	if peer := s.users[req.UserID]; peer == nil || peer.disabled {
		reply(c, 0, nil, notFoundMsg("用户不存在或你看不到他"))
		return
	}
	now := s.convNow()
	cv := s.addConv(&conv{id: s.newID(), typ: protocol.ConvTypeDirect, createdAt: now}, []int64{u.id, req.UserID},
		map[int64]*member{u.id: {role: protocol.ConvRoleMember, joinedAt: now}, req.UserID: {role: protocol.ConvRoleMember, joinedAt: now}})
	reply(c, http.StatusCreated, s.convView(cv, u.id), nil)
}

func (s *Server) convSelf(c *gin.Context) {
	u := s.curUser(c)
	for _, cv := range s.convs {
		if cv.typ == protocol.ConvTypeSelf && cv.members[u.id] != nil {
			reply(c, http.StatusOK, s.convView(cv, u.id), nil)
			return
		}
	}
	now := s.convNow()
	cv := s.addConv(&conv{id: s.newID(), typ: protocol.ConvTypeSelf, createdAt: now}, []int64{u.id},
		map[int64]*member{u.id: {role: protocol.ConvRoleMember, joinedAt: now}})
	reply(c, http.StatusCreated, s.convView(cv, u.id), nil)
}

func (s *Server) convCreateGroup(c *gin.Context) {
	u := s.curUser(c)
	var req protocol.ConvCreateGroupRequest
	if !bindJSON(c, &req) {
		return
	}
	ids := convUniqueIDs(req.UserIDs, u.id)
	name := strings.TrimSpace(req.Name)
	fields := map[string]any{}
	if len(ids) == 0 {
		fields["user_ids"] = "required"
	}
	if utf8.RuneCountInString(name) > protocol.ConvNameMaxLen {
		fields["name"] = "too_long"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if n := len(ids) + 1; n > convGroupMaxMembers {
		reply(c, 0, nil, fail(http.StatusConflict, protocol.CodeConvGroupFull,
			fmt.Sprintf("群成员不能超过 %d 人", convGroupMaxMembers), map[string]any{"max_members": convGroupMaxMembers, "member_count": n}))
		return
	}
	if bad := s.convBadUsers(ids); len(bad) > 0 {
		reply(c, 0, nil, fail(http.StatusNotFound, protocol.CodeNotFound, "有成员不存在、已停用或你看不到", map[string]any{"user_ids": bad}))
		return
	}
	if name == "" { // 不填时用建群人和前两位成员的姓名
		names := []string{u.name}
		for _, id := range ids[:min(2, len(ids))] {
			names = append(names, s.users[id].name)
		}
		name = truncate(strings.Join(names, "、"), protocol.ConvNameMaxLen)
	}
	now := s.convNow()
	members := map[int64]*member{u.id: {role: protocol.ConvRoleOwner, joinedAt: now}}
	for _, id := range ids {
		members[id] = &member{role: protocol.ConvRoleMember, joinedAt: now}
	}
	cv := s.addConv(&conv{id: s.newID(), typ: protocol.ConvTypeGroup, name: name, ownerID: u.id, createdAt: now},
		append([]int64{u.id}, ids...), members)
	s.convSystem(cv, protocol.SystemContent{Event: protocol.SysEventGroupCreated, ActorID: u.id, UserIDs: ids})
	reply(c, http.StatusCreated, s.convView(cv, u.id), nil)
}

func (s *Server) convDetail(c *gin.Context) {
	u := s.curUser(c)
	cv, _, e := s.convFromPath(c, u.id)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, s.convView(cv, u.id), nil)
}

// ---- 群资料与成员 ----

func (s *Server) convUpdate(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil {
		e = convGroupOp(cv, mem, "")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.ConvUpdateRequest
	if !bindJSON(c, &req) {
		return
	}
	fields := map[string]any{}
	if req.Name == nil && req.Notice == nil && req.MuteAll == nil {
		fields["body"] = "empty"
	}
	var name string
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		switch n := utf8.RuneCountInString(name); {
		case n == 0:
			fields["name"] = "required"
		case n > protocol.ConvNameMaxLen:
			fields["name"] = "too_long"
		}
	}
	if req.Notice != nil && utf8.RuneCountInString(*req.Notice) > protocol.ConvNoticeMaxLen {
		fields["notice"] = "too_long"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	switch {
	case mem.role == protocol.ConvRoleMember:
		reply(c, 0, nil, forbidden("只有群主和群管理员可以修改群资料"))
		return
	case req.Name != nil && cv.deptID != 0:
		reply(c, 0, nil, forbidden("部门群的群名跟随部门名称，不能修改"))
		return
	}
	// 按群名、群公告、全员禁言的顺序生成事件；值没变的不生成。
	if req.Name != nil && name != cv.name {
		cv.name = name
		s.convSystem(cv, protocol.SystemContent{Event: protocol.SysEventGroupRenamed, ActorID: u.id, Name: name})
	}
	old := ""
	if cv.notice != nil {
		old = cv.notice.Text
	}
	if req.Notice != nil && *req.Notice != old {
		cv.notice = nil
		if *req.Notice != "" {
			cv.notice = &protocol.ConvNotice{Text: *req.Notice, UpdatedBy: s.userRef(u.id), UpdatedAt: s.convNow()}
		}
		s.convSystem(cv, protocol.SystemContent{Event: protocol.SysEventGroupNotice, ActorID: u.id, Text: *req.Notice})
	}
	if req.MuteAll != nil && *req.MuteAll != cv.muteAll {
		cv.muteAll = *req.MuteAll
		s.convSystem(cv, protocol.SystemContent{Event: protocol.SysEventGroupMuteAll, ActorID: u.id, MuteAll: cv.muteAll})
	}
	reply(c, http.StatusOK, s.convView(cv, u.id), nil)
}

func (s *Server) convMembers(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil {
		e = convNotMember(mem)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	items := []protocol.ConvMember{}
	active := convActiveIDs(cv)
	for _, role := range []string{protocol.ConvRoleOwner, protocol.ConvRoleAdmin, protocol.ConvRoleMember} {
		for _, id := range active {
			if cv.members[id].role == role {
				items = append(items, protocol.ConvMember{User: s.userRef(id), Role: role, Disabled: s.users[id] != nil && s.users[id].disabled})
			}
		}
	}
	reply(c, http.StatusOK, protocol.ConvMembersResponse{Items: items}, nil)
}

func (s *Server) convAddMembers(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil {
		e = convGroupOp(cv, mem, "部门群的成员由组织架构决定，不能手动加人")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.ConvAddMembersRequest
	if !bindJSON(c, &req) {
		return
	}
	ids := convUniqueIDs(req.UserIDs, 0)
	if len(ids) == 0 {
		reply(c, 0, nil, badField("user_ids", "required"))
		return
	}
	if bad := s.convBadUsers(ids); len(bad) > 0 {
		reply(c, 0, nil, fail(http.StatusNotFound, protocol.CodeNotFound, "有成员不存在、已停用或你看不到", map[string]any{"user_ids": bad}))
		return
	}
	added := []int64{}
	for _, id := range ids {
		if m := cv.members[id]; m == nil || !convActive(m) {
			added = append(added, id)
		}
	}
	if n := len(convActiveIDs(cv)); len(added) > 0 && n+len(added) > convGroupMaxMembers {
		reply(c, 0, nil, fail(http.StatusConflict, protocol.CodeConvGroupFull,
			fmt.Sprintf("群成员不能超过 %d 人", convGroupMaxMembers), map[string]any{"max_members": convGroupMaxMembers, "member_count": n}))
		return
	}
	if len(added) > 0 {
		s.convJoin(cv, added, u.id)
	}
	reply(c, http.StatusOK, s.convView(cv, u.id), nil)
}

func (s *Server) convRemoveMember(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil {
		e = convGroupOp(cv, mem, "部门群的成员由组织架构决定，不能手动移人")
	}
	var target int64
	if e == nil {
		target, e = convPathUser(c)
	}
	if e == nil && target == u.id {
		e = badField("user_id", "self")
	}
	if e == nil && mem.role == protocol.ConvRoleMember {
		e = forbidden("只有群主和群管理员可以移出成员")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	tm := cv.members[target]
	switch {
	case tm == nil || !convActive(tm):
		c.Status(http.StatusNoContent) // 对方已经不在群里
		return
	case tm.role == protocol.ConvRoleOwner:
		reply(c, 0, nil, forbidden("不能移出群主"))
		return
	case tm.role == protocol.ConvRoleAdmin && mem.role != protocol.ConvRoleOwner:
		reply(c, 0, nil, forbidden("群管理员只能移出普通成员"))
		return
	}
	s.convDepart(cv, []int64{target}, protocol.ConvStatusRemoved,
		protocol.SystemContent{Event: protocol.SysEventMemberRemoved, ActorID: u.id, UserIDs: []int64{target}})
	c.Status(http.StatusNoContent)
}

// convAdmin 设为（set 为 true）或取消群管理员。
func (s *Server) convAdmin(c *gin.Context, set bool) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil {
		e = convGroupOp(cv, mem, "部门群的群管理员随部门管理员的任命变化，不能手动设置")
	}
	var target int64
	if e == nil {
		target, e = convPathUser(c)
	}
	if e == nil && mem.role != protocol.ConvRoleOwner {
		e = forbidden("只有群主可以设置群管理员")
	}
	if e == nil {
		e = s.convCheckTarget(cv, target, u.id)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	tm := cv.members[target]
	if set == (tm.role == protocol.ConvRoleAdmin) {
		c.Status(http.StatusNoContent) // 没有变化，不生成事件
		return
	}
	event := protocol.SysEventAdminsRemoved
	tm.role = protocol.ConvRoleMember
	if set {
		event, tm.role = protocol.SysEventAdminsAdded, protocol.ConvRoleAdmin
	}
	s.convSystem(cv, protocol.SystemContent{Event: event, ActorID: u.id, UserIDs: []int64{target}})
	c.Status(http.StatusNoContent)
}

// convCheckTarget 检查群管理员、新群主的人选：在群里、账号没有停用、不是群主（也就不是本人）。
func (s *Server) convCheckTarget(cv *conv, target, self int64) *apiError {
	tm := cv.members[target]
	switch {
	case target == self:
		return badField("user_id", "self")
	case tm == nil || !convActive(tm):
		return badField("user_id", "not_member")
	case tm.role == protocol.ConvRoleOwner:
		return badField("user_id", "owner")
	case s.users[target] == nil || s.users[target].disabled:
		return badField("user_id", "disabled")
	}
	return nil
}

func (s *Server) convTransferOwner(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil {
		e = convGroupOp(cv, mem, "部门群没有群主")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.ConvTransferOwnerRequest
	if !bindJSON(c, &req) {
		return
	}
	switch {
	case mem.role != protocol.ConvRoleOwner:
		e = forbidden("只有群主可以转让群主")
	case req.UserID <= 0:
		e = badField("user_id", "required")
	default:
		e = s.convCheckTarget(cv, req.UserID, u.id)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	mem.role, cv.members[req.UserID].role, cv.ownerID = protocol.ConvRoleMember, protocol.ConvRoleOwner, req.UserID
	s.convSystem(cv, protocol.SystemContent{Event: protocol.SysEventOwnerTransferred, ActorID: u.id, UserIDs: []int64{req.UserID}})
	c.Status(http.StatusNoContent)
}

func (s *Server) convLeave(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil {
		e = convGroupOp(cv, mem, "部门群不能退出，离开部门后会自动移出")
	}
	if e == nil && mem.role == protocol.ConvRoleOwner {
		e = fail(http.StatusConflict, protocol.CodeConvOwnerMustTransfer, "你是群主，请先转让群主再退出", nil)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	s.convDepart(cv, []int64{u.id}, protocol.ConvStatusLeft, protocol.SystemContent{Event: protocol.SysEventMemberLeft, ActorID: u.id})
	c.Status(http.StatusNoContent)
}

func (s *Server) convDissolve(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil {
		e = convGroupOp(cv, mem, "部门群不能手动解散")
	}
	if e == nil && mem.role != protocol.ConvRoleOwner {
		e = forbidden("只有群主可以解散群聊")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	cv.dissolved = true
	s.convDepart(cv, convActiveIDs(cv), protocol.ConvStatusDissolved, protocol.SystemContent{Event: protocol.SysEventGroupDissolved, ActorID: u.id})
	c.Status(http.StatusNoContent)
}

// convTransfer 是停用账号时转让出去的一个群，写进后台的操作日志。
type convTransfer struct {
	ConvID     int64 `json:"conv_id"`
	NewOwnerID int64 `json:"new_owner_id"`
}

// convUserDisabled 是账号停用时的群主转让（docs/api/http/convs.md「账号停用时的群主转让」），由后台停用账号的接口调用：
// 被停用的人担任群主的、没有解散的群，转给入群最早的群管理员，没有时转给入群最早的普通成员；都没有时不转。
// 返回转让了的群和没能转让的群，都按群 ID 从小到大。调用方持有 mu。
func (s *Server) convUserDisabled(userID int64) (transferred []convTransfer, untransferred []int64) {
	transferred, untransferred = []convTransfer{}, []int64{}
	ids := make([]int64, 0, len(s.convs))
	for id := range s.convs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		cv := s.convs[id]
		owner := cv.members[userID]
		if cv.typ != protocol.ConvTypeGroup || cv.deptID != 0 || cv.ownerID != userID || owner == nil || !convActive(owner) {
			continue
		}
		var pick int64
		for _, role := range []string{protocol.ConvRoleAdmin, protocol.ConvRoleMember} {
			var best *member
			for id, m := range cv.members {
				if id == userID || !convActive(m) || m.role != role || s.users[id] == nil || s.users[id].disabled {
					continue
				}
				if best == nil || m.joinedSeq < best.joinedSeq || (m.joinedSeq == best.joinedSeq && id < pick) {
					best, pick = m, id
				}
			}
			if best != nil {
				break
			}
		}
		if pick == 0 {
			untransferred = append(untransferred, cv.id)
			continue
		}
		owner.role, cv.members[pick].role, cv.ownerID = protocol.ConvRoleMember, protocol.ConvRoleOwner, pick
		s.convSystem(cv, protocol.SystemContent{Event: protocol.SysEventOwnerTransferred, UserIDs: []int64{pick}})
		transferred = append(transferred, convTransfer{ConvID: cv.id, NewOwnerID: pick})
	}
	return transferred, untransferred
}

// ---- 个人设置 ----

func (s *Server) convSettings(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.ConvSettingsRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.Pinned == nil && req.Muted == nil && req.Hidden == nil {
		reply(c, 0, nil, badField("body", "empty"))
		return
	}
	if req.Pinned != nil {
		mem.pinned = *req.Pinned
	}
	if req.Muted != nil {
		mem.muted = *req.Muted
	}
	if req.Hidden != nil {
		mem.hiddenSeq = 0
		if *req.Hidden {
			mem.hiddenSeq = convMaxSeq(cv, mem)
		}
	}
	s.pushEvent([]int64{u.id}, protocol.ConvSettingsEvent{Kind: protocol.EventConvSettings, ConvID: cv.id,
		Pinned: mem.pinned, Muted: mem.muted, HiddenSeq: mem.hiddenSeq})
	reply(c, http.StatusOK, protocol.ConvSettings{Pinned: mem.pinned, Muted: mem.muted, HiddenSeq: mem.hiddenSeq}, nil)
}

// ---- 历史消息、已读位置、会话文件、共同群组 ----

func (s *Server) convHistory(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	ids, before, limitStr := c.Query("msg_ids"), c.Query("before_seq"), c.Query("limit")
	fields := map[string]any{}
	var list []string
	if ids != "" {
		list = strings.Split(ids, ",")
		switch {
		case before != "" || limitStr != "":
			fields["msg_ids"] = "exclusive" // 不能和 before_seq、limit 一起传
		case len(list) > convHistoryMaxIDs:
			fields["msg_ids"] = "too_many"
		}
		for _, id := range list {
			if !convUUID.MatchString(id) {
				fields["msg_ids"] = "invalid"
			}
		}
	}
	limit := convHistoryLimit
	if limitStr != "" {
		n, err := strconv.Atoi(limitStr)
		switch {
		case err != nil || n < 1:
			fields["limit"] = "invalid"
		case n > pageMaxLimit:
			fields["limit"] = "out_of_range"
		}
		limit = n
	}
	var beforeSeq int64
	if before != "" {
		n, err := strconv.ParseInt(before, 10, 64)
		if err != nil || n < 1 {
			fields["before_seq"] = "invalid"
		}
		beforeSeq = n
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	resp := protocol.ConvHistoryResponse{Items: []protocol.Message{}}
	if list != nil { // 按 ID 取：不在本会话或不在可见范围的略过
		for _, id := range convUniqueStrings(list) {
			if ref, ok := s.msgByID[id]; ok && ref.convID == cv.id && convVisible(cv, mem, ref.seq) {
				resp.Items = append(resp.Items, cv.msgs[ref.seq-1])
			}
		}
		sort.Slice(resp.Items, func(i, j int) bool { return resp.Items[i].Seq < resp.Items[j].Seq })
		reply(c, http.StatusOK, resp, nil)
		return
	}
	end := convMaxSeq(cv, mem)
	if beforeSeq > 0 {
		end = min(end, beforeSeq-1)
	}
	end = max(end, mem.joinedSeq)
	start := max(mem.joinedSeq, end-int64(limit))
	resp.Items = append(resp.Items, cv.msgs[start:end]...)
	resp.HasMore = start > mem.joinedSeq
	reply(c, http.StatusOK, resp, nil)
}

func convUniqueStrings(list []string) []string {
	out := []string{}
	for _, v := range list {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) convReads(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil {
		e = convNotMember(mem)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	items := []protocol.ConvMemberRead{}
	for _, id := range convActiveIDs(cv) {
		m := cv.members[id]
		items = append(items, protocol.ConvMemberRead{UserID: id, ReadSeq: m.readSeq, JoinedSeq: m.joinedSeq})
	}
	reply(c, http.StatusOK, protocol.ConvReadsResponse{Items: items}, nil)
}

func (s *Server) convFiles(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	items := []protocol.ConvFileItem{}
	for seq := convMaxSeq(cv, mem); seq > mem.joinedSeq; seq-- { // 按时间倒序
		m := cv.msgs[seq-1]
		if m.Kind != protocol.MsgKindFile || m.Recalled != nil {
			continue
		}
		var fc protocol.FileContent
		_ = json.Unmarshal(m.Content, &fc)
		items = append(items, protocol.ConvFileItem{MsgID: m.ID, Seq: m.Seq, SenderKind: m.SenderKind, SenderID: m.SenderID,
			File: fc.File, CreatedAt: m.CreatedAt})
	}
	pg, next, e := page(c, items)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.ConvFilesResponse{Items: pg, NextCursor: next}, nil)
}

func (s *Server) convCommonGroups(c *gin.Context) {
	u := s.curUser(c)
	other, err := strconv.ParseInt(c.Query("user_id"), 10, 64)
	if err != nil || other <= 0 {
		reply(c, 0, nil, badField("user_id", "required"))
		return
	}
	items := []protocol.ConvBrief{}
	for _, cv := range s.convs {
		a, b := cv.members[u.id], cv.members[other]
		if cv.typ == protocol.ConvTypeGroup && a != nil && b != nil && convActive(a) && convActive(b) {
			items = append(items, protocol.ConvBrief{ID: cv.id, Name: cv.name, MemberCount: len(convActiveIDs(cv))})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
	reply(c, http.StatusOK, protocol.ConvCommonGroupsResponse{Items: items}, nil)
}

// ---- 提醒未读 ----

func (s *Server) convRemind(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e == nil && cv.typ != protocol.ConvTypeGroup {
		e = badField("conv_id", "not_group")
	}
	if e == nil {
		e = convNotMember(mem)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.MsgRemindRequest
	if !convBindOptional(c, &req) {
		return
	}
	ref, ok := s.msgByID[c.Param("msg_id")]
	if !ok || ref.convID != cv.id || !convVisible(cv, mem, ref.seq) {
		reply(c, 0, nil, notFoundMsg("消息不存在"))
		return
	}
	m := cv.msgs[ref.seq-1]
	now := s.now()
	st := convMod(s)
	last, reminded := st.reminds[m.ID]
	switch {
	case m.Kind == protocol.MsgKindSystem:
		e = badField("msg_id", "system")
	case m.Recalled != nil:
		e = badField("msg_id", "recalled")
	case m.SenderKind != protocol.SenderUser || m.SenderID != u.id:
		e = forbidden("只能提醒自己发的消息")
	case now.Sub(convHLCTime(m.HLC)) > protocol.ConvRemindMaxAge*time.Second:
		e = fail(http.StatusForbidden, protocol.CodeConvRemindExpired, "只能提醒 3 天内的消息",
			map[string]any{"limit_seconds": protocol.ConvRemindMaxAge})
	case reminded && now.Sub(last) < protocol.ConvRemindInterval*time.Second:
		wait := int((protocol.ConvRemindInterval*time.Second - now.Sub(last) + time.Second - 1) / time.Second)
		c.Header("Retry-After", strconv.Itoa(wait))
		e = fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "这条消息 30 分钟内已经提醒过", map[string]any{"retry_after": wait})
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	resp := protocol.MsgRemindResponse{UserIDs: []int64{}}
	for _, id := range convActiveIDs(cv) {
		mm := cv.members[id]
		if id == u.id || mm.joinedSeq >= m.Seq || mm.readSeq >= m.Seq || s.users[id] == nil || s.users[id].disabled {
			continue
		}
		if len(req.UserIDs) == 0 || slices.Contains(req.UserIDs, id) {
			resp.UserIDs = append(resp.UserIDs, id)
		}
	}
	if len(resp.UserIDs) > 0 { // 没有需要提醒的人时不计入 30 分钟
		st.reminds[m.ID] = now
		for _, id := range resp.UserIDs {
			if len(s.connsOf(id)) > 0 {
				resp.OnlineCount++
			}
		}
		s.pushEvent(resp.UserIDs, protocol.MsgRemindEvent{Kind: protocol.EventMsgRemind, ConvID: cv.id, MsgID: m.ID, Seq: m.Seq,
			Sender: s.userRef(u.id), Summary: summary(m)})
	}
	reply(c, http.StatusOK, resp, nil)
}

// ---- 转发 ----

func (s *Server) convForward(c *gin.Context) {
	u := s.curUser(c)
	cv, mem, e := s.convFromPath(c, u.id)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.ConvForwardRequest
	if !bindJSON(c, &req) {
		return
	}
	if fields := convForwardFields(req); len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	st := convMod(s)
	key := fmt.Sprintf("%d/%s", u.id, req.ID)
	sorted := slices.Clone(req.MsgIDs)
	slices.Sort(sorted)
	fp := string(mustJSON([]any{sorted, req.Mode, req.TargetConvIDs}))
	now := s.now()
	if rec := st.forwards[key]; rec != nil && now.Sub(rec.at) < convForwardKeep {
		if rec.fingerprint != fp {
			reply(c, 0, nil, conflictMsg("这个请求 ID 已用于另一次转发"))
			return
		}
		reply(c, http.StatusOK, rec.resp, nil)
		return
	}
	recent := slices.DeleteFunc(st.forwardAt[u.id], func(t time.Time) bool { return now.Sub(t) >= time.Minute })
	st.forwardAt[u.id] = recent
	if len(recent) >= convForwardPerMinute {
		wait := int((time.Minute - now.Sub(recent[0]) + time.Second - 1) / time.Second)
		c.Header("Retry-After", strconv.Itoa(wait))
		reply(c, 0, nil, fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "转发太频繁，请稍后再试", map[string]any{"retry_after": wait}))
		return
	}
	st.forwardAt[u.id] = append(recent, now) // 重试（同一 id）不计次数，其余请求都计
	var msgs []protocol.Message
	missing, bad := []string{}, []string{}
	for _, id := range convUniqueStrings(req.MsgIDs) {
		ref, ok := s.msgByID[id]
		if !ok || ref.convID != cv.id || !convVisible(cv, mem, ref.seq) {
			missing = append(missing, id)
			continue
		}
		m := cv.msgs[ref.seq-1]
		if !s.convForwardable(m, req.Mode) {
			bad = append(bad, id)
			continue
		}
		msgs = append(msgs, m)
	}
	if len(missing) > 0 {
		reply(c, 0, nil, fail(http.StatusNotFound, protocol.CodeNotFound, "有消息不存在或不在你的可见范围内", map[string]any{"msg_ids": missing}))
		return
	}
	if len(bad) > 0 {
		reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "有消息不能转发", map[string]any{"msg_ids": bad}))
		return
	}
	sort.Slice(msgs, func(i, j int) bool { // 按原来的显示顺序 (hlc, id)
		a, _ := strconv.ParseUint(msgs[i].HLC, 10, 64)
		b, _ := strconv.ParseUint(msgs[j].HLC, 10, 64)
		if a != b {
			return a < b
		}
		return msgs[i].ID < msgs[j].ID
	})
	if convForwardTooLarge(msgs, req.Mode) {
		reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "内容太多，请分几次转发",
			map[string]any{"fields": map[string]any{"msg_ids": "too_large"}}))
		return
	}
	resp := protocol.ConvForwardResponse{Items: []protocol.ConvForwardResult{}}
	for _, tid := range req.TargetConvIDs {
		item := protocol.ConvForwardResult{ConvID: tid}
		tc, tm, e := s.member(tid, u.id)
		if e == nil && tc.typ == protocol.ConvTypeApp {
			e = forbidden("不能转发到应用会话") // 含 AI 对话
		}
		if e == nil {
			e = s.convCanSend(tc, tm, u.id)
		}
		switch {
		case e != nil:
			item.Err = &e.Error
		case req.Mode == protocol.ConvForwardEach:
			for _, m := range msgs {
				item.MsgIDs = append(item.MsgIDs, s.convForwardOne(tc, u.id, m).ID)
			}
		default:
			item.MsgIDs = []string{s.convForwardMerged(tc, cv, u, msgs).ID}
		}
		resp.Items = append(resp.Items, item)
	}
	st.forwards[key] = &convForwardRec{fingerprint: fp, at: now, resp: resp}
	reply(c, http.StatusOK, resp, nil)
}

// convForwardFields 校验转发请求的字段，返回出错的字段。
func convForwardFields(req protocol.ConvForwardRequest) map[string]any {
	fields := map[string]any{}
	if !uuidV7.MatchString(req.ID) {
		fields["id"] = "invalid"
	}
	switch {
	case len(req.MsgIDs) == 0:
		fields["msg_ids"] = "required"
	case len(req.MsgIDs) > protocol.ConvForwardMaxMsgs:
		fields["msg_ids"] = "too_many"
	}
	if req.Mode != protocol.ConvForwardEach && req.Mode != protocol.ConvForwardMerged {
		fields["mode"] = "invalid"
	}
	switch {
	case len(req.TargetConvIDs) == 0:
		fields["target_conv_ids"] = "required"
	case len(req.TargetConvIDs) > protocol.ConvForwardMaxTargets:
		fields["target_conv_ids"] = "too_many"
	case len(convUniqueIDs(req.TargetConvIDs, 0)) != len(req.TargetConvIDs):
		fields["target_conv_ids"] = "duplicate"
	}
	return fields
}

// convForwardTooLarge 判断转发的内容是不是太大：合成一条的超过 256 KB，逐条的合计超过 1 MB。按原消息估算，和真实接口差一点。
func convForwardTooLarge(msgs []protocol.Message, mode string) bool {
	total := 0
	for _, m := range msgs {
		if mode == protocol.ConvForwardMerged && m.Kind == protocol.MsgKindChatRecord {
			continue // 只留标题
		}
		total += len(mustJSON(protocol.Message{Kind: m.Kind, Content: m.Content, AI: m.AI}))
	}
	return mode == protocol.ConvForwardMerged && total > 256<<10 || total > 1<<20
}

// convForwardable 判断消息能否按 mode 转发：system、已撤回、文件还没补传的不能；逐条转发时应用和机器人发的
// markdown、link、card 不能（AI 回答除外）。调用方持有 mu。
func (s *Server) convForwardable(m protocol.Message, mode string) bool {
	if m.Kind == protocol.MsgKindSystem || m.Recalled != nil {
		return false
	}
	switch m.Kind {
	case protocol.MsgKindImage, protocol.MsgKindFile, protocol.MsgKindSticker:
		ids := convMsgFileIDs(m.Kind, m.Content)
		if len(ids) == 0 || s.files[ids[0]] == nil {
			return false
		}
	}
	if mode == protocol.ConvForwardMerged {
		return true
	}
	switch m.Kind {
	case protocol.MsgKindText, protocol.MsgKindImage, protocol.MsgKindFile, protocol.MsgKindSticker, protocol.MsgKindChatRecord:
		return true
	}
	return m.AI != nil
}

// convForwardContent 复制转发的内容：文字只留正文，图片、文件、表情、链接配图、聊天记录里的文件为目标会话新建文件记录，
// 引用回复去掉。调用方持有 mu。
func (s *Server) convForwardContent(target *conv, uploader int64, kind string, content json.RawMessage) json.RawMessage {
	switch kind {
	case protocol.MsgKindText:
		var t protocol.TextContent
		_ = json.Unmarshal(content, &t)
		return mustJSON(protocol.TextContent{Text: t.Text})
	case protocol.MsgKindImage:
		var ic protocol.ImageContent
		_ = json.Unmarshal(content, &ic)
		ic.File, ic.Quote = s.convCopyFile(ic.File, target, uploader), nil
		return mustJSON(ic)
	case protocol.MsgKindFile:
		var fc protocol.FileContent
		_ = json.Unmarshal(content, &fc)
		fc.File, fc.Quote = s.convCopyFile(fc.File, target, uploader), nil
		return mustJSON(fc)
	case protocol.MsgKindSticker:
		var sc protocol.StickerContent
		_ = json.Unmarshal(content, &sc)
		sc.File = s.convCopyFile(sc.File, target, uploader)
		return mustJSON(sc)
	case protocol.MsgKindLink:
		var l protocol.LinkContent
		_ = json.Unmarshal(content, &l)
		if l.Image != nil {
			img := s.convCopyFile(*l.Image, target, uploader)
			l.Image = &img
		}
		return mustJSON(l)
	case protocol.MsgKindChatRecord:
		var cr protocol.ChatRecordContent
		_ = json.Unmarshal(content, &cr)
		for i := range cr.Items {
			cr.Items[i].Content = s.convForwardContent(target, uploader, cr.Items[i].Kind, cr.Items[i].Content)
		}
		return mustJSON(cr)
	}
	return content // markdown、card 照原样
}

// convForwardOne 逐条转发一条消息到目标会话，类型照旧（AI 的回答是 markdown，转发来的会话总结是 text）；ai 标为转发、去掉 reply_to。调用方持有 mu。
func (s *Server) convForwardOne(target *conv, sender int64, m protocol.Message) protocol.Message {
	nm := s.newMsg(target, sender, m.Kind, s.convForwardContent(target, sender, m.Kind, m.Content))
	nm.AI = convForwardAI(m.AI)
	s.appendMsg(target, nm, nil, nil)
	return nm
}

// convForwardAI 是转发出去的内容带的 AI 标识。
func convForwardAI(a *protocol.AIMessageMeta) *protocol.AIMessageMeta {
	if a == nil {
		return nil
	}
	c := *a
	c.Forwarded, c.ReplyTo = true, nil
	return &c
}

// convForwardMerged 把消息合并成一条聊天记录写入目标会话。调用方持有 mu。
func (s *Server) convForwardMerged(target, src *conv, u *user, msgs []protocol.Message) protocol.Message {
	items := make([]protocol.ChatRecordItem, 0, len(msgs))
	for _, m := range msgs {
		it := protocol.ChatRecordItem{SenderKind: m.SenderKind, SenderName: s.convSenderName(m), Kind: m.Kind,
			SentAt: convHLCTime(m.HLC), AI: convForwardAI(m.AI)}
		if m.Kind == protocol.MsgKindChatRecord { // 嵌套的聊天记录只保留标题
			var cr protocol.ChatRecordContent
			_ = json.Unmarshal(m.Content, &cr)
			it.Content = mustJSON(protocol.ChatRecordContent{Title: cr.Title})
		} else {
			it.Content = s.convForwardContent(target, u.id, m.Kind, m.Content)
		}
		items = append(items, it)
	}
	nm := s.newMsg(target, u.id, protocol.MsgKindChatRecord, mustJSON(protocol.ChatRecordContent{Title: s.convRecordTitle(src, u), Items: items}))
	s.appendMsg(target, nm, nil, nil)
	return nm
}

// convRecordTitle 是聊天记录的标题，见 docs/api/messages.md「chat_record」。
func (s *Server) convRecordTitle(src *conv, u *user) string {
	var title string
	switch src.typ {
	case protocol.ConvTypeGroup:
		title = convNameSeen(src, src.members[u.id]) + "的聊天记录"
	case protocol.ConvTypeDirect:
		title = u.name + "和" + s.users[convPeer(src, u.id)].name + "的聊天记录"
	case protocol.ConvTypeSelf:
		title = u.name + "的聊天记录"
	default:
		title = convAppName(src.peerAppID) + "的聊天记录"
	}
	return truncate(title, convRecordTitleMax)
}

// convSenderName 是聊天记录条目里原发送者的名字；接口桩只知道自带应用的名称，其他应用和机器人用“应用”“机器人”代替。
func (s *Server) convSenderName(m protocol.Message) string {
	switch m.SenderKind {
	case protocol.SenderApp:
		return convAppName(m.SenderID)
	case protocol.SenderRobot:
		return "机器人"
	}
	if u := s.users[m.SenderID]; u != nil {
		return u.name
	}
	return ""
}

// ---- WebSocket：msg.recall、conv.watch ----

func convRecallFrame(s *Server, conn *wsConn, raw json.RawMessage) (any, *apiError) {
	var req protocol.MsgRecallRequest
	if json.Unmarshal(raw, &req) != nil {
		return nil, badField("d", "invalid_json")
	}
	fields := map[string]any{}
	if req.ConvID <= 0 {
		fields["conv_id"] = "required"
	}
	if req.MsgID == "" {
		fields["msg_id"] = "required"
	}
	if len(fields) > 0 {
		return nil, invalidRequest(fields)
	}
	c, mem, e := s.member(req.ConvID, conn.userID)
	if e != nil {
		return nil, e
	}
	if e := convNotMember(mem); e != nil {
		return nil, e
	}
	ref, ok := s.msgByID[req.MsgID]
	if !ok || ref.convID != c.id || !convVisible(c, mem, ref.seq) {
		return nil, notFoundMsg("消息不存在")
	}
	msg := &c.msgs[ref.seq-1]
	if msg.Kind == protocol.MsgKindSystem {
		return nil, badField("msg_id", "system")
	}
	if msg.Recalled != nil { // 撤回过的再撤回，返回原来的结果，不再追加事件
		return protocol.MsgRecallResponse{Recalled: *msg.Recalled}, nil
	}
	own := msg.SenderKind == protocol.SenderUser && msg.SenderID == conn.userID
	manager := c.typ == protocol.ConvTypeGroup && mem.role != protocol.ConvRoleMember
	window := s.recallWindow()
	switch {
	case !own && !manager:
		return nil, forbidden("只能撤回自己发的消息")
	case !manager && s.now().Sub(convHLCTime(msg.HLC)) > window:
		return nil, fail(http.StatusForbidden, protocol.CodeRecallExpired,
			fmt.Sprintf("已超过 %d 分钟，不能撤回", int(window/time.Minute)),
			map[string]any{"limit_seconds": int(window / time.Second)})
	}
	st := convMod(s)
	for _, id := range convMsgFileIDs(msg.Kind, msg.Content) {
		st.goneFiles[id] = ref // 消息里的文件不能再下载、再引用
	}
	msg.Recalled, msg.Content, msg.AI = &protocol.MsgRecalled{By: conn.userID, At: s.convNow()}, nil, nil // 出处里有文件的摘录
	convHideQuotes(c, msg.ID)
	ev := protocol.SystemContent{Event: protocol.SysEventRecall, ActorID: conn.userID, MsgID: msg.ID, MsgSenderID: msg.SenderID}
	if msg.SenderKind != protocol.SenderUser {
		ev.MsgSenderKind = msg.SenderKind // 群主、群管理员撤回应用、机器人或 AI 助手的消息
	}
	s.convSystem(c, ev)
	s.aiQuestionRecalled(msg.ID)
	return protocol.MsgRecallResponse{Recalled: *msg.Recalled}, nil
}

// convWatchFrame 处理 conv.watch：记下本连接打开的会话，read.mark 时据此推成员已读变化。调用方持有 mu。
func (s *Server) convWatchFrame(conn *wsConn, raw json.RawMessage) (any, *apiError) {
	var req protocol.ConvWatchRequest
	if json.Unmarshal(raw, &req) != nil || req.ConvID == nil || *req.ConvID < 0 {
		return nil, badField("conv_id", "required")
	}
	if *req.ConvID == 0 {
		conn.convWatch = 0
		return struct{}{}, nil
	}
	_, mem, e := s.member(*req.ConvID, conn.userID)
	if e == nil {
		e = convNotMember(mem)
	}
	if e != nil {
		return nil, e
	}
	conn.convWatch = *req.ConvID
	return struct{}{}, nil
}
