package im

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"im/server/internal/protocol"
)

// ForwardAI 把一条 AI 消息或一份会话总结转发到各目标会话，保留“由 AI 生成”的标识（docs/api/http/ai.md「POST /api/v1/ai/forward」）。
// 目标全部能发才写；写库中途出错时客户端用同样的消息 ID 重试，写好的不会再写。
func (s *Service) ForwardAI(ctx context.Context, userID int64, req protocol.AIForwardRequest) (*protocol.AIForwardResponse, error) {
	switch {
	case (req.TaskID == "") == (req.MsgID == ""):
		return nil, invalid("task_id", "one_of_task_id_msg_id")
	case len(req.Targets) == 0:
		return nil, invalid("targets", "required")
	case len(req.Targets) > protocol.ConvForwardMaxTargets:
		return nil, invalid("targets", "too_many")
	}
	ids := make([]MsgID, len(req.Targets))
	for i, t := range req.Targets {
		if t.ConvID <= 0 {
			return nil, invalid(fmt.Sprintf("targets[%d].conv_id", i), "required")
		}
		var ok bool
		if ids[i], ok = ParseMsgID(t.MsgID); !ok {
			return nil, invalid(fmt.Sprintf("targets[%d].msg_id", i), "invalid")
		}
		if slices.Contains(ids[:i], ids[i]) { // 写到一半才发现就晚了：前面的已经发出去
			return nil, invalid(fmt.Sprintf("targets[%d].msg_id", i), "duplicate")
		}
		if slices.ContainsFunc(req.Targets[:i], func(x protocol.AIForwardTarget) bool { return x.ConvID == t.ConvID }) {
			return nil, invalid(fmt.Sprintf("targets[%d].conv_id", i), "duplicate")
		}
	}
	if err := s.rateLimit(ctx, "ai.forward", strconv.FormatInt(userID, 10), limitForward, "转发得太快了，请稍后再试"); err != nil {
		return nil, err
	}
	tmpl, err := s.aiContent(ctx, userID, req)
	if err != nil {
		return nil, err
	}
	for i, t := range req.Targets {
		if err := s.checkAITarget(ctx, userID, t.ConvID, ids[i], i); err != nil {
			return nil, err
		}
	}
	resp := &protocol.AIForwardResponse{Items: make([]protocol.Message, len(req.Targets))}
	for i, t := range req.Targets {
		m := tmpl
		m.ID, m.SenderKind, m.SenderID, m.Origin = ids[i], protocol.SenderUser, userID, protocol.MsgOriginOnline
		stored, err := s.writeForwarded(ctx, t.ConvID, []Message{m})
		if err != nil {
			return nil, err
		}
		resp.Items[i] = messageView(stored[0])
	}
	return resp, nil
}

// aiContent 取要转发的内容：本人能看到的一条 AI 消息，或本人的一份总结。
func (s *Service) aiContent(ctx context.Context, userID int64, req protocol.AIForwardRequest) (Message, error) {
	if req.TaskID != "" {
		if s.ai == nil {
			return Message{}, fail(http.StatusNotFound, protocol.CodeNotFound, "总结不存在或已过保留时间", nil)
		}
		text, meta, err := s.ai.Summary(ctx, userID, req.TaskID)
		if err != nil {
			return Message{}, moduleErr(err)
		}
		content, err := json.Marshal(protocol.TextContent{Text: text})
		return Message{Kind: protocol.MsgKindText, Content: content, ContentText: searchText(text), AI: forwardedAI(meta)}, err
	}
	gone := fail(http.StatusNotFound, protocol.CodeNotFound, "消息不存在", nil)
	id, ok := ParseMsgID(req.MsgID)
	if !ok {
		return Message{}, gone
	}
	m, err := s.store.MessageByID(ctx, id)
	var me Member
	if err == nil {
		me, err = s.store.Member(ctx, m.ConvID, userID)
	}
	if errors.Is(err, ErrNotFound) || err == nil && (m.AI == nil || m.RecalledAt != nil || !visible(me, m.Seq)) {
		return Message{}, gone
	}
	return Message{Kind: m.Kind, Content: m.Content, ContentText: m.ContentText, AI: forwardedAI(m.AI)}, err
}

// checkAITarget 检查本人能不能用消息 ID id 在第 i 个目标会话发言。
func (s *Service) checkAITarget(ctx context.Context, userID, convID int64, id MsgID, i int) error {
	conv, me, err := s.membership(ctx, convID, userID)
	var e *Error
	switch {
	case errors.As(err, &e): // 没有这个会话和不在里面不作区分
		return fail(http.StatusForbidden, protocol.CodeNotMember, "你不是该会话的成员", nil)
	case err != nil:
		return err
	case me.Status != protocol.ConvStatusActive:
		return errNotMember(me.Status)
	case conv.Type == protocol.ConvTypeApp:
		return invalid(fmt.Sprintf("targets[%d].conv_id", i), "app_conv")
	}
	if err := s.checkConv(ctx, conv, me); err != nil {
		return err
	}
	old, err := s.store.MessageByID(ctx, id)
	if err == nil && (old.ConvID != convID || old.SenderKind != protocol.SenderUser || old.SenderID != userID) {
		return fail(http.StatusConflict, protocol.CodeConflict, "消息 ID 已被使用", nil)
	} else if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
