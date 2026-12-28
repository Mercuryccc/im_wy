package im

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// msg.send（docs/api/ws.md「msg.send」）。

const (
	textMaxLen = 5000 // 文字最多 5000 字
	summaryLen = 50   // 摘要取前 50 字
)

// limitSend 是每人每秒 20 条，同一账号的全部终端合计（技术设计「页面安全」）。
var limitSend = kv.Limit{Count: 20, Per: time.Second}

func (s *Service) handleSend(ctx context.Context, c *gateway.Conn, d json.RawMessage) (any, error) {
	var req protocol.MsgSendRequest
	if json.Unmarshal(d, &req) != nil {
		return nil, invalid("d", "invalid")
	}
	return s.Send(ctx, c.Identity(), req, c)
}

// Send 发一条消息：校验、在一个事务里写库，提交后推给会话里在会话中的成员的在线终端（跳过 except 这条连接）。
func (s *Service) Send(ctx context.Context, from gateway.Identity, req protocol.MsgSendRequest, except *gateway.Conn) (*protocol.MsgSendResponse, error) {
	return s.send(ctx, from, req, except, func(ctx context.Context, text string) (func(*Message), error) {
		return s.ai.Ask(ctx, from.UserID, req.ModelID, text)
	})
}

// send 同 Send。ask 在写入 AI 对话里的提问以前调用，约定同 Assistant.Ask。
func (s *Service) send(ctx context.Context, from gateway.Identity, req protocol.MsgSendRequest, except *gateway.Conn,
	ask func(ctx context.Context, text string) (func(*Message), error)) (*protocol.MsgSendResponse, error) {
	if err := s.checkRate(ctx, from.UserID); err != nil {
		return nil, err
	}
	id, ok := ParseMsgID(req.ID)
	switch {
	case req.ID == "":
		return nil, invalid("id", "required")
	case !ok:
		return nil, invalid("id", "invalid")
	case req.ConvID <= 0:
		return nil, invalid("conv_id", "required")
	}
	// 重发：同一发送者在同一会话里的同一 ID 直接返回第一次的结果，不再校验、不再推送。
	if old, err := s.store.MessageByID(ctx, id); err == nil {
		return resent(old, from.UserID, req.ConvID)
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	conv, err := s.store.Conv(ctx, req.ConvID)
	if errors.Is(err, ErrNotFound) {
		return nil, errConvNotFound()
	}
	if err != nil {
		return nil, err
	}
	me, err := s.store.Member(ctx, conv.ID, from.UserID)
	if errors.Is(err, ErrNotFound) {
		return nil, errConvNotFound()
	}
	if err != nil {
		return nil, err
	}
	if me.Status != protocol.ConvStatusActive {
		return nil, errNotMember(me.Status)
	}
	chat := s.ai != nil && isAIChat(conv)
	if chat && req.Kind != protocol.MsgKindText {
		return nil, invalid("kind", "ai_text_only")
	}
	if !chat {
		if err := s.checkConv(ctx, conv, me); err != nil {
			return nil, err
		}
	}
	members, err := s.store.ActiveMembers(ctx, conv.ID)
	if err != nil {
		return nil, err
	}
	var content json.RawMessage
	var text string
	var mentions []int64
	var prepare prepareFunc
	switch req.Kind {
	case protocol.MsgKindImage, protocol.MsgKindFile, protocol.MsgKindSticker:
		content, text, prepare, err = s.fileContent(ctx, conv, me, req)
	default:
		content, text, mentions, err = s.buildContent(ctx, conv, me, members, req)
	}
	if err != nil {
		return nil, err
	}
	if chat && strings.TrimSpace(text) == "" {
		return nil, invalid("content.text", "required")
	}
	var asked *Message // AI 对话里写好的提问
	var title string
	if chat {
		begin, err := ask(ctx, text)
		if err != nil {
			return nil, err
		}
		defer func() { begin(asked) }()
		prepare = s.autoTitle(conv.ID, &title)
	}

	m := Message{ConvID: conv.ID, ID: id, SenderKind: protocol.SenderUser, SenderID: from.UserID,
		SenderDeviceID: from.DeviceID, Kind: req.Kind, Content: content, ContentText: text, Origin: protocol.MsgOriginOnline,
		prepare: prepare}
	stored, dup, err := s.store.Append(ctx, m, mentions, s.stamp)
	if errors.Is(err, ErrNotFound) {
		return nil, errConvNotFound()
	}
	if err != nil {
		return nil, err
	}
	if dup { // 并发的重发
		return resent(stored, from.UserID, req.ConvID)
	}
	s.pusher.Push(members, protocol.FrameMsgPush, messageView(stored), except)
	if title != "" {
		s.pushChatTitle(from.UserID, conv.ID, title)
	}
	if chat {
		asked = &stored
	} else if conv.Type == protocol.ConvTypeGroup && s.ai != nil && mentionsApp(stored) {
		s.ai.AskInGroup(&stored, me)
	}
	return sendResponse(stored), nil
}

// mentionsApp 报告文字消息有没有 @ 应用。
func mentionsApp(m Message) bool {
	var c protocol.TextContent
	return m.Kind == protocol.MsgKindText && json.Unmarshal(m.Content, &c) == nil && len(c.MentionApps) > 0
}

// checkRate 按每人每秒 20 条限频；Redis 不可用时放行并记日志。
func (s *Service) checkRate(ctx context.Context, userID int64) error {
	return s.rateLimit(ctx, "msg.send", strconv.FormatInt(userID, 10), limitSend, "发得太快了，请稍后再试")
}

// rateLimit 按令牌桶限频，超出时回 rate_limited 和 retry_after；Redis 出错时放行（计数是可丢失的数据）。
func (s *Service) rateLimit(ctx context.Context, name, subject string, lim kv.Limit, msg string) error {
	return s.rateLimitN(ctx, name, subject, lim, 1, msg)
}

// rateLimitN 和 rateLimit 一样，一次算 n 个。
func (s *Service) rateLimitN(ctx context.Context, name, subject string, lim kv.Limit, n int, msg string) error {
	if s.limiter == nil {
		return nil
	}
	ok, wait, err := s.limiter.AllowN(ctx, name, subject, lim, n, s.now())
	if err != nil {
		s.log.WarnContext(ctx, "限频出错，放行", "name", name, "err", err)
		return nil
	}
	if ok {
		return nil
	}
	return fail(http.StatusTooManyRequests, protocol.CodeRateLimited, msg,
		map[string]any{"retry_after": max(1, int(math.Ceil(wait.Seconds())))})
}

// resent 处理已存在的消息 ID：同一发送者、同一会话是重发，返回第一次的结果；否则是借用别人的 ID。
func resent(old Message, userID, convID int64) (*protocol.MsgSendResponse, error) {
	if old.SenderKind != protocol.SenderUser || old.SenderID != userID || old.ConvID != convID {
		return nil, fail(http.StatusConflict, protocol.CodeConflict, "消息 ID 已被使用", nil)
	}
	return sendResponse(old), nil
}

// checkConv 按会话类型检查能不能发：应用会话、全员禁言、单聊对方停用或互相看不到。
func (s *Service) checkConv(ctx context.Context, conv Conv, me Member) error {
	switch conv.Type {
	case protocol.ConvTypeApp: // AI 对话里提问不走这里
		return fail(http.StatusForbidden, protocol.CodeForbidden, "这个会话不能回复", nil)
	case protocol.ConvTypeGroup:
		if conv.MuteAll && me.Role == protocol.ConvRoleMember {
			return fail(http.StatusForbidden, protocol.CodeConvMuted, "全员禁言中，只有群主和群管理员可以发言", nil)
		}
	case protocol.ConvTypeDirect:
		peer := directPeer(conv.DirectKey, me.UserID)
		people, err := s.dir.Users(ctx, []int64{peer})
		if err != nil {
			return err
		}
		if p, ok := people[peer]; !ok || p.Disabled {
			return fail(http.StatusForbidden, protocol.CodeConvPeerDisabled, "对方账号已停用", nil)
		}
		see, err := s.dir.CanSee(ctx, me.UserID, peer)
		if err == nil && !see {
			see, err = s.dir.CanSee(ctx, peer, me.UserID)
		}
		if err != nil {
			return err
		}
		if !see {
			return fail(http.StatusForbidden, protocol.CodeForbidden, "你们在通讯录里互相看不到，不能发消息", nil)
		}
	}
	return nil
}

// directPeer 从单聊的 direct_key（较小 ID:较大 ID）取出对方。
// stamp 在拿到会话行锁、分配序号之后给消息打上服务端 HLC 和写库时间，同一会话里 HLC 的顺序和序号一致。
func (s *Service) stamp(m *Message) {
	now := s.now()
	m.HLC = s.clock.next(now)
	m.CreatedAt = now.UTC().Truncate(time.Millisecond)
}

func directPeer(key string, me int64) int64 {
	a, b, _ := strings.Cut(key, ":")
	x, _ := strconv.ParseInt(a, 10, 64)
	y, _ := strconv.ParseInt(b, 10, 64)
	if x == me {
		return y
	}
	return x
}

// buildContent 校验并补全内容，返回存库的内容、搜索用的纯文本和要记 mention_seq 的人（不含发送者本人）。
func (s *Service) buildContent(ctx context.Context, conv Conv, me Member, members []int64,
	req protocol.MsgSendRequest) (json.RawMessage, string, []int64, error) {
	switch req.Kind {
	case "":
		return nil, "", nil, invalid("kind", "required")
	case protocol.MsgKindText:
	default:
		return nil, "", nil, invalid("kind", "invalid")
	}
	var tc protocol.TextContent
	if len(req.Content) == 0 || json.Unmarshal(req.Content, &tc) != nil {
		return nil, "", nil, invalid("content", "invalid")
	}
	switch n := utf8.RuneCountInString(tc.Text); {
	case n == 0:
		return nil, "", nil, invalid("content.text", "required")
	case n > textMaxLen:
		return nil, "", nil, invalid("content.text", "too_long")
	}
	if len(tc.MentionApps) > 0 { // 现在只能 @ AI 助手
		switch tc.MentionApps = slices.Compact(tc.MentionApps); {
		case s.ai == nil:
			return nil, "", nil, invalid("content.mention_apps", "unsupported")
		case len(tc.MentionApps) != 1 || tc.MentionApps[0] != protocol.AppIDAIAssistant:
			return nil, "", nil, invalid("content.mention_apps", "not_found")
		case conv.Type != protocol.ConvTypeGroup:
			return nil, "", nil, invalid("content.mention_apps", "not_group")
		}
	}
	var mentions []int64
	if len(tc.Mentions) > 0 || tc.MentionAll {
		if conv.Type != protocol.ConvTypeGroup {
			return nil, "", nil, invalid("content.mentions", "not_allowed")
		}
		if tc.MentionAll && me.Role == protocol.ConvRoleMember {
			return nil, "", nil, fail(http.StatusForbidden, protocol.CodeForbidden, "只有群主和群管理员能 @所有人", nil)
		}
		slices.Sort(tc.Mentions)
		tc.Mentions = slices.Compact(tc.Mentions)
		for _, u := range tc.Mentions {
			if _, ok := slices.BinarySearch(members, u); !ok {
				return nil, "", nil, invalid("content.mentions", "not_member")
			}
		}
		mentions = tc.Mentions
		if tc.MentionAll {
			mentions = members
		}
		mentions = slices.DeleteFunc(slices.Clone(mentions), func(u int64) bool { return u == me.UserID })
	}
	if tc.Quote != nil {
		q, err := s.quote(ctx, conv.ID, me, tc.Quote.MsgID)
		if err != nil {
			return nil, "", nil, err
		}
		tc.Quote = q
	}
	content, err := json.Marshal(tc)
	return content, tc.Text, mentions, err
}

// quote 按被引用消息补全引用：必须在本会话里、本人能看到（在本人加入之后、离开之前）。
func (s *Service) quote(ctx context.Context, convID int64, me Member, raw string) (*protocol.MsgQuote, error) {
	id, ok := ParseMsgID(raw)
	if !ok {
		return nil, invalid("content.quote.msg_id", "invalid")
	}
	q, err := s.store.MessageByID(ctx, id)
	if errors.Is(err, ErrNotFound) || err == nil && (q.ConvID != convID || !visible(me, q.Seq)) {
		return nil, invalid("content.quote.msg_id", "not_found")
	}
	if err != nil {
		return nil, err
	}
	return &protocol.MsgQuote{MsgID: q.ID.String(), Seq: q.Seq, SenderKind: q.SenderKind, SenderID: q.SenderID,
		Kind: q.Kind, Summary: summary(q)}, nil
}

// visible 报告成员能否看到序号为 seq 的消息：可见范围是 (joined_seq, left_seq]。
func visible(m Member, seq int64) bool {
	return seq > m.JoinedSeq && (m.LeftSeq == 0 || seq <= m.LeftSeq)
}

// summary 是消息摘要（docs/api/messages.md「消息类型」表的会话列表摘要）；已撤回的为空。
func summary(m Message) string {
	if m.RecalledAt != nil {
		return ""
	}
	switch m.Kind {
	case protocol.MsgKindImage:
		return "[图片]"
	case protocol.MsgKindSticker:
		return "[表情]"
	case protocol.MsgKindFile:
		var fc struct {
			File protocol.FileRef `json:"file"`
		}
		_ = json.Unmarshal(m.Content, &fc)
		return "[文件] " + fc.File.Name
	case protocol.MsgKindChatRecord:
		var rc protocol.ChatRecordContent
		_ = json.Unmarshal(m.Content, &rc)
		return "[聊天记录] " + rc.Title
	case protocol.MsgKindLink:
		return "[链接] " + m.ContentText
	case protocol.MsgKindCard:
		return "[卡片] " + m.ContentText
	case protocol.MsgKindMarkdown:
		var mc protocol.MarkdownContent
		if _ = json.Unmarshal(m.Content, &mc); mc.Title != "" {
			return mc.Title
		}
	}
	return truncate(m.ContentText, summaryLen)
}

func truncate(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// View 是消息对象，给 AI 推送它写的回答用；可能带引用的用 Store.Views。
func (m Message) View() protocol.Message { return messageView(m) }

// messageView 是消息对象（docs/api/messages.md「消息对象」）；已撤回的不带内容。只直接用于刚写好的和不带引用的，从库里取出来返回的用 Store.Views。
func messageView(m Message) protocol.Message {
	v := protocol.Message{ConvID: m.ConvID, Seq: m.Seq, ID: m.ID.String(), SenderKind: m.SenderKind, SenderID: m.SenderID,
		Kind: m.Kind, Content: m.Content, HLC: strconv.FormatInt(m.HLC, 10), CreatedAt: m.CreatedAt, Origin: m.Origin, AI: m.AI}
	if m.RecalledAt != nil {
		v.Content, v.AI = nil, nil // 出处里有文件的摘录
		v.Recalled = &protocol.MsgRecalled{ByKind: m.RecalledByKind, By: m.RecalledBy, At: *m.RecalledAt}
	}
	return v
}

func sendResponse(m Message) *protocol.MsgSendResponse {
	return &protocol.MsgSendResponse{Seq: m.Seq, HLC: strconv.FormatInt(m.HLC, 10), CreatedAt: m.CreatedAt, Content: m.Content}
}
