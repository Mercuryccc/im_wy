package im

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

// 撤回（docs/api/ws.md「msg.recall」，docs/api/messages.md「system」「撤回后的消息」）。

// DefaultRecallWindow 是发送者本人撤回自己消息的时限，系统管理员能改（消息与文件设置的 recall_window）。
const DefaultRecallWindow = 2 * time.Minute

func (s *Service) handleRecall(ctx context.Context, c *gateway.Conn, d json.RawMessage) (any, error) {
	var req protocol.MsgRecallRequest
	if json.Unmarshal(d, &req) != nil {
		return nil, invalid("d", "invalid")
	}
	return s.Recall(ctx, c.Identity().UserID, req)
}

// Recall 撤回一条消息：发送者本人在时限内可以撤回；群里的群主、群管理员随时可以撤回任何人的。
// 把原消息标为已撤回，在同一事务里追加 recall 事件，提交后推给在会话中的成员的全部在线终端（含撤回人自己的）。
// 已经撤回过的返回原来的撤回信息，不再追加事件。
func (s *Service) Recall(ctx context.Context, userID int64, req protocol.MsgRecallRequest) (*protocol.MsgRecallResponse, error) {
	if req.ConvID <= 0 {
		return nil, invalid("conv_id", "required")
	}
	id, ok := ParseMsgID(req.MsgID)
	if !ok {
		return nil, invalid("msg_id", "invalid")
	}
	conv, me, err := s.activeMember(ctx, req.ConvID, userID)
	if err != nil {
		return nil, err
	}
	m, err := s.store.MessageByID(ctx, id)
	if errors.Is(err, ErrNotFound) || err == nil && (m.ConvID != conv.ID || !visible(me, m.Seq)) {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "消息不存在", nil)
	}
	if err != nil {
		return nil, err
	}
	if m.Kind == protocol.MsgKindSystem {
		return nil, invalid("msg_id", "system")
	}
	mine := m.SenderKind == protocol.SenderUser && m.SenderID == userID
	manager := conv.Type == protocol.ConvTypeGroup && me.Role != protocol.ConvRoleMember
	if !mine && !manager {
		return nil, fail(http.StatusForbidden, protocol.CodeForbidden, "只能撤回自己发的消息", nil)
	}
	if m.RecalledAt != nil {
		return &protocol.MsgRecallResponse{Recalled: *messageView(m).Recalled}, nil
	}
	now := s.now()
	if sent := time.UnixMilli(m.HLC >> 16); !manager && now.Sub(sent) > s.recallWindow {
		return nil, fail(http.StatusForbidden, protocol.CodeRecallExpired, "已超过"+durationText(s.recallWindow)+"，不能撤回",
			map[string]any{"limit_seconds": int64(s.recallWindow / time.Second)})
	}

	content, err := json.Marshal(protocol.SystemContent{Event: protocol.SysEventRecall, ActorID: userID, MsgID: m.ID.String(),
		MsgSenderID: m.SenderID, MsgSenderKind: senderKindOmitUser(m.SenderKind)})
	if err != nil {
		return nil, err
	}
	at := now.UTC().Truncate(time.Millisecond)
	ev, done, err := s.store.Recall(ctx, m, protocol.SenderUser, userID, at, Message{ID: NewMsgID(now),
		SenderKind: protocol.SenderSystem, Kind: protocol.MsgKindSystem, Content: content, Origin: protocol.MsgOriginOnline}, s.stamp)
	if err != nil {
		return nil, err
	}
	if !done { // 并发撤回，别人先撤回了
		if m, err = s.store.MessageByID(ctx, id); err != nil {
			return nil, err
		}
		return &protocol.MsgRecallResponse{Recalled: *messageView(m).Recalled}, nil
	}
	members, err := s.store.ActiveMembers(ctx, conv.ID)
	if err != nil {
		s.log.Warn("取会话成员失败，撤回事件不推送", "conv_id", conv.ID, "err", err)
	} else {
		s.pusher.Push(members, protocol.FrameMsgPush, messageView(ev), nil)
	}
	return &protocol.MsgRecallResponse{Recalled: protocol.MsgRecalled{ByKind: protocol.SenderUser, By: userID, At: at}}, nil
}

// senderKindOmitUser 是 recall 事件的 msg_sender_kind：缺省为 user，所以 user 时不写。
func senderKindOmitUser(kind string) string {
	if kind == protocol.SenderUser {
		return ""
	}
	return kind
}

// durationText 把时限写成“ 2 分钟”“ 90 秒”。
func durationText(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf(" %d 分钟", d/time.Minute)
	}
	return fmt.Sprintf(" %d 秒", d/time.Second)
}
