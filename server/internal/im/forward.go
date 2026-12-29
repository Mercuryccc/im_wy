package im

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// 转发（docs/api/http/convs.md「POST /api/v1/convs/{conv_id}/forward」，docs/api/messages.md「chat_record」）。

const (
	forwardTTL     = 24 * time.Hour // 同一请求 ID 24 小时内只执行一次
	recordTitleMax = 64             // 聊天记录标题最多 64 字
	searchTextMax  = 60000          // 检索文字的字节数：content_text 列最多 65535
	messageBytes   = 256 << 10      // 一条消息编码后最多 256 KB；别的类型按字数、个数限制，到不了
	forwardBytes   = 1 << 20        // 逐条转发到一个会话的合计
)

var (
	limitForward = kv.Limit{Count: 20, Per: time.Minute} // 每人每分钟 20 次
	// limitForwardBytes 是每人每分钟转发的字节数，每个目标都算。一次最多 9 份 1 MB，总能放得下；
	// 连着转发时也到不了网关的写队列上限，正常在读的终端不会因为它断开。
	limitForwardBytes = kv.Limit{Count: 10 << 20, Per: time.Minute}
	// limitForwardFiles 是每人逐条转发的文件和图片，每个目标都算：每分钟 300 个，最多攒 900 个，够一次转发满 100 条、9 个目标。
	// 每一个都要连同文件的正文写一次搜索索引。
	limitForwardFiles = kv.Limit{Count: 900, Per: 3 * time.Minute}
)

// Forward 把本会话里本人可见的消息转发到各目标会话：逐条转发每条一条新消息，合并转发每个目标一条 chat_record。
// 每个目标单独校验和写入（规则同 msg.send），一个目标的消息在一个事务里写完；新消息的 ID 由请求 ID 算出，
// 中途出错重试时已写好的目标不会再写一遍。
func (s *Service) Forward(ctx context.Context, userID, convID int64, req protocol.ConvForwardRequest) (*protocol.ConvForwardResponse, error) {
	reqID, ids, err := checkForward(req)
	if err != nil {
		return nil, err
	}
	conv, me, err := s.membership(ctx, convID, userID)
	if err != nil {
		return nil, err
	}
	digest := forwardDigest(conv.ID, req.Mode, ids, req.TargetConvIDs)
	if old, err := s.store.Forwarded(ctx, userID, reqID, s.now().Add(-forwardTTL)); err == nil {
		return replayForward(old.Digest, old.Response, digest)
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	who := strconv.FormatInt(userID, 10)
	if err := s.rateLimit(ctx, "conv.forward", who, limitForward, "转发得太快了，请稍后再试"); err != nil {
		return nil, err
	}

	var msgs []Message
	if req.Mode == protocol.ConvForwardMerged {
		msgs, err = s.store.BriefMessagesByIDs(ctx, conv.ID, ids) // 嵌套的聊天记录只留标题，不用取里面的各条
	} else {
		from, upto := me.JoinedSeq, visibleMax(conv, me) // 看不到的不取出来
		n, sizeErr := s.store.RecordBytes(ctx, conv.ID, from, upto, ids)
		if sizeErr != nil {
			return nil, sizeErr
		}
		if n > 2*forwardBytes { // 明显放不下的不取出来。MySQL 给的 JSON 多一些空格，在两倍以内的取出来再按编码后的算
			return nil, errForwardTooLarge()
		}
		msgs, err = s.store.MessagesByIDsIn(ctx, conv.ID, from, upto, ids)
	}
	if err != nil {
		return nil, err
	}
	msgs = slices.DeleteFunc(msgs, func(m Message) bool { return !visible(me, m.Seq) })
	if len(msgs) != len(ids) {
		var missing []string
		for _, id := range ids {
			if !slices.ContainsFunc(msgs, func(m Message) bool { return m.ID == id }) {
				missing = append(missing, id.String())
			}
		}
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "消息不存在", map[string]any{"msg_ids": missing})
	}
	var bad []string
	for _, m := range msgs {
		ok := s.forwardable(m, req.Mode)
		if ok && (req.Mode == protocol.ConvForwardEach || m.Kind != protocol.MsgKindChatRecord) { // 合并时嵌套的只留标题
			if ok, err = s.forwardFilesOK(ctx, userID, conv.ID, m); err != nil {
				return nil, err
			}
		}
		if !ok {
			bad = append(bad, m.ID.String())
		}
	}
	if len(bad) > 0 {
		return nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "有消息不能转发", map[string]any{"msg_ids": bad})
	}
	conv.Name = nameSeen(conv, me)
	tmpl, err := s.forwardContents(ctx, conv, me.UserID, msgs, req.Mode)
	if err != nil {
		return nil, err
	}

	size, err := checkForwardSize(tmpl)
	if err != nil {
		return nil, err
	}
	files := 0
	for _, m := range tmpl {
		if m.Kind == protocol.MsgKindFile || m.Kind == protocol.MsgKindImage {
			files += len(req.TargetConvIDs)
		}
	}
	if files > 0 {
		if err := s.rateLimitN(ctx, "conv.forward_files", who, limitForwardFiles, files, "转发的文件太多，请稍后再试"); err != nil {
			return nil, err
		}
	}
	if err := s.rateLimitN(ctx, "conv.forward_bytes", who, limitForwardBytes, size*len(req.TargetConvIDs), "转发的内容太多，请稍后再试"); err != nil {
		return nil, err
	}

	resp := &protocol.ConvForwardResponse{Items: make([]protocol.ConvForwardResult, 0, len(req.TargetConvIDs))}
	for _, target := range req.TargetConvIDs {
		r := protocol.ConvForwardResult{ConvID: target}
		r.MsgIDs, err = s.forwardTo(ctx, userID, reqID, target, tmpl)
		var e *Error
		if errors.As(err, &e) {
			r.Err = &e.Body
		} else if err != nil { // 写库出错：整个请求失败，客户端用同一个 ID 重试
			return nil, err
		}
		resp.Items = append(resp.Items, r)
	}
	body, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	if err := s.store.SaveForward(ctx, userID, reqID, digest, body, s.now()); errors.Is(err, ErrDuplicate) { // 并发的重试先记下了
		old, err := s.store.Forwarded(ctx, userID, reqID, s.now().Add(-forwardTTL))
		if err != nil {
			return nil, err
		}
		return replayForward(old.Digest, old.Response, digest)
	} else if err != nil {
		return nil, err
	}
	return resp, nil
}

// checkForwardSize 检查要写进一个会话的内容编码后有没有超过大小上限，返回合计的字节数。
func checkForwardSize(msgs []Message) (int, error) {
	total := 0
	for _, m := range msgs {
		b, err := json.Marshal(protocol.Message{Kind: m.Kind, Content: m.Content, AI: m.AI})
		if err != nil {
			return 0, err
		}
		if total += len(b); len(b) > messageBytes || total > forwardBytes {
			return 0, errForwardTooLarge()
		}
	}
	return total, nil
}

func errForwardTooLarge() *Error {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "内容太多，请分几次转发",
		map[string]any{"fields": map[string]string{"msg_ids": "too_large"}})
}

// checkForward 校验请求字段，返回请求 ID 和按字节排好的消息 ID。
func checkForward(req protocol.ConvForwardRequest) (MsgID, []MsgID, error) {
	reqID, ok := ParseMsgID(req.ID)
	switch {
	case req.ID == "":
		return reqID, nil, invalid("id", "required")
	case !ok:
		return reqID, nil, invalid("id", "invalid")
	case len(req.MsgIDs) == 0:
		return reqID, nil, invalid("msg_ids", "required")
	case len(req.MsgIDs) > protocol.ConvForwardMaxMsgs:
		return reqID, nil, invalid("msg_ids", "too_many")
	case req.Mode == "":
		return reqID, nil, invalid("mode", "required")
	case req.Mode != protocol.ConvForwardEach && req.Mode != protocol.ConvForwardMerged:
		return reqID, nil, invalid("mode", "invalid")
	case len(req.TargetConvIDs) == 0:
		return reqID, nil, invalid("target_conv_ids", "required")
	case len(req.TargetConvIDs) > protocol.ConvForwardMaxTargets:
		return reqID, nil, invalid("target_conv_ids", "too_many")
	}
	ids := make([]MsgID, len(req.MsgIDs))
	for i, raw := range req.MsgIDs {
		if ids[i], ok = ParseMsgID(raw); !ok {
			return reqID, nil, invalid("msg_ids", "invalid")
		}
	}
	slices.SortFunc(ids, func(a, b MsgID) int { return bytes.Compare(a[:], b[:]) })
	if len(slices.Compact(slices.Clone(ids))) != len(ids) {
		return reqID, nil, invalid("msg_ids", "duplicate")
	}
	for i, t := range req.TargetConvIDs {
		if t <= 0 {
			return reqID, nil, invalid("target_conv_ids", "invalid")
		}
		if slices.Contains(req.TargetConvIDs[:i], t) {
			return reqID, nil, invalid("target_conv_ids", "duplicate")
		}
	}
	return reqID, ids, nil
}

// forwardDigest 是请求内容的摘要：同一请求 ID 再来时内容不同就是冲突。消息 ID 不计顺序，目标计顺序（响应按目标的顺序）。
func forwardDigest(convID int64, mode string, ids []MsgID, targets []int64) []byte {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%s|", convID, mode)
	for _, id := range ids {
		_, _ = h.Write(id[:])
	}
	for _, t := range targets {
		_, _ = fmt.Fprintf(h, "|%d", t)
	}
	return h.Sum(nil)
}

func replayForward(oldDigest []byte, body json.RawMessage, digest []byte) (*protocol.ConvForwardResponse, error) {
	if !bytes.Equal(oldDigest, digest) {
		return nil, fail(http.StatusConflict, protocol.CodeConflict, "这个请求 ID 已用于另一次转发", nil)
	}
	var resp protocol.ConvForwardResponse
	return &resp, json.Unmarshal(body, &resp)
}

// forwardMsgID 是转发写入的第 i 条新消息的 ID：时间部分取请求 ID 的，其余由转发人、请求 ID、目标会话和 i 算出，
// 同一请求重试时得到同一个 ID。
func forwardMsgID(userID int64, reqID MsgID, target int64, i int) MsgID {
	return keyedMsgID(reqID[:6], fmt.Appendf(nil, "%d|%x|%d|%d", userID, reqID[:], target, i))
}

// forwardable 报告消息能否按 mode 转发（文件另由 forwardFilesOK 查）：链接、卡片和 Markdown 换成转发人发出会丢掉来源，只能合并转发；
// AI 的回答带着“由 AI 生成”的标识，可以逐条转发。
func (s *Service) forwardable(m Message, mode string) bool {
	known := m.SenderKind == protocol.SenderUser || s.apps != nil && (m.SenderKind == protocol.SenderRobot || m.SenderKind == protocol.SenderApp)
	if m.RecalledAt != nil || !known {
		return false
	}
	switch m.Kind {
	case protocol.MsgKindText, protocol.MsgKindImage, protocol.MsgKindFile, protocol.MsgKindSticker, protocol.MsgKindChatRecord:
		return true
	case protocol.MsgKindLink, protocol.MsgKindCard, protocol.MsgKindMarkdown:
		return mode == protocol.ConvForwardMerged || m.AI != nil
	}
	return false
}

// forwardContents 生成要写进每个目标会话的消息（只有类型、内容、搜索文字和 AI 标识）。文字只留正文，去掉 @ 和引用；
// 图片、文件去掉引用，链接、卡片、Markdown 照原内容；其中的文件 ID 还是原来的，写入目标会话时由 copyFiles 换成新记录。
func (s *Service) forwardContents(ctx context.Context, conv Conv, me int64, msgs []Message, mode string) ([]Message, error) {
	text := func(m Message) json.RawMessage {
		if hasFile(m.Kind) {
			b, _ := mapFiles(m.Kind, m.Content, true, func(string, *protocol.FileRef) error { return nil })
			return b
		}
		if m.Kind != protocol.MsgKindText {
			return m.Content
		}
		var tc protocol.TextContent
		_ = json.Unmarshal(m.Content, &tc)
		b, _ := json.Marshal(protocol.TextContent{Text: tc.Text})
		return b
	}
	if mode == protocol.ConvForwardEach {
		out := make([]Message, len(msgs))
		for i, m := range msgs {
			out[i] = Message{Kind: m.Kind, Content: m.Content, ContentText: m.ContentText, AI: forwardedAI(m.AI)}
			if m.Kind != protocol.MsgKindChatRecord {
				out[i].Content = text(m)
			}
		}
		return out, nil
	}

	ids := []int64{me}
	if conv.Type == protocol.ConvTypeDirect {
		ids = append(ids, directPeer(conv.DirectKey, me))
	}
	var appIDs []int64
	if conv.Type == protocol.ConvTypeApp {
		appIDs = append(appIDs, conv.PeerAppID)
	}
	who, err := senderNames(ctx, s.dir, s.apps, msgs, slices.Clone(ids), appIDs)
	if err != nil {
		return nil, err
	}
	title := conv.Name + "的聊天记录" // 群聊
	switch conv.Type {
	case protocol.ConvTypeApp:
		title = who.apps[conv.PeerAppID] + "的聊天记录"
	case protocol.ConvTypeDirect:
		title = who.people[me].Name + "和" + who.people[ids[1]].Name + "的聊天记录"
	case protocol.ConvTypeSelf:
		title = who.people[me].Name + "的聊天记录"
	}
	rec := protocol.ChatRecordContent{Title: truncate(title, recordTitleMax), Items: make([]protocol.ChatRecordItem, len(msgs))}
	texts := []string{rec.Title}
	for i, m := range msgs {
		it := protocol.ChatRecordItem{SenderKind: m.SenderKind, SenderName: who.of(m), Kind: m.Kind,
			Content: text(m), SentAt: time.UnixMilli(m.HLC >> 16).UTC(), AI: forwardedAI(m.AI)}
		line := m.ContentText
		if m.Kind == protocol.MsgKindChatRecord { // 嵌套的聊天记录只留标题
			var rc protocol.ChatRecordContent
			_ = json.Unmarshal(m.Content, &rc)
			it.Content, _ = json.Marshal(protocol.ChatRecordContent{Title: rc.Title})
			line = rc.Title
		}
		rec.Items[i] = it
		texts = append(texts, line)
	}
	content, err := json.Marshal(rec)
	return []Message{{Kind: protocol.MsgKindChatRecord, Content: content, ContentText: searchText(strings.Join(texts, "\n"))}}, err
}

// forwardedAI 是转发出去的内容带的 AI 标识：和原来的一样，只是标明转发的，不再指向原来的提问。
func forwardedAI(a *protocol.AIMessageMeta) *protocol.AIMessageMeta {
	if a == nil {
		return nil
	}
	c := *a
	c.Forwarded, c.ReplyTo = true, nil
	return &c
}

// searchText 把检索文字截到 content_text 列放得下的长度，截在完整的字符处。
func searchText(s string) string {
	return strings.ToValidUTF8(s[:min(len(s), searchTextMax)], "")
}

// forwardTo 按 msg.send 的规则检查本人能不能在目标会话发言，再写入 tmpl。
func (s *Service) forwardTo(ctx context.Context, userID int64, reqID MsgID, target int64, tmpl []Message) ([]string, error) {
	conv, me, err := s.membership(ctx, target, userID)
	if err != nil {
		return nil, err
	}
	if me.Status != protocol.ConvStatusActive {
		return nil, errNotMember(me.Status)
	}
	if err := s.checkConv(ctx, conv, me); err != nil {
		return nil, err
	}
	msgs := make([]Message, len(tmpl))
	for i, m := range tmpl {
		m.ID, m.SenderKind, m.SenderID, m.Origin = forwardMsgID(userID, reqID, conv.ID, i), protocol.SenderUser, userID, protocol.MsgOriginOnline
		if s.files != nil && (hasFile(m.Kind) || m.Kind == protocol.MsgKindChatRecord) {
			m.prepare = s.copyFiles(userID)
		}
		msgs[i] = m
	}
	stored, err := s.writeForwarded(ctx, conv.ID, msgs)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(stored))
	for i, m := range stored {
		out[i] = m.ID.String()
	}
	return out, nil
}

// writeForwarded 在一个事务里把 msgs 写进会话，推给它的成员（含本人的全部终端）；重试时返回已经写好的，不再推送。
func (s *Service) writeForwarded(ctx context.Context, convID int64, msgs []Message) ([]Message, error) {
	members, err := s.store.ActiveMembers(ctx, convID)
	if err != nil {
		return nil, err
	}
	stored, dup, err := s.store.AppendAll(ctx, convID, msgs, s.stamp)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, errConvNotFound()
	case errors.Is(err, ErrDuplicate):
		return nil, fail(http.StatusConflict, protocol.CodeConflict, "消息 ID 已被使用", nil)
	case err != nil:
		return nil, err
	}
	for _, m := range stored {
		if !dup {
			s.pusher.Push(members, protocol.FrameMsgPush, messageView(m), nil)
		}
	}
	return stored, nil
}
