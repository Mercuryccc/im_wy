package open

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/im"
	"im/server/internal/kv"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 以应用身份发消息、撤回和更新卡片（docs/api/open.md「POST /open/v1/messages」）。消息由 im.AppSender 写，推送由 RunPushes 做。

const idemTTL = 24 * time.Hour // 幂等键保存多久

var (
	requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	limitReceiver    = kv.Limit{Count: 20, Per: time.Minute} // 同一个人、同一个群收到同一应用的消息
)

func (s *Service) send(x *call) (int, any, error) {
	var req protocol.OpenSendRequest
	if err := x.bind(&req); err != nil {
		return 0, nil, err
	}
	if req.To.Type == protocol.OpenReceiverGroup {
		x.event, x.summary = protocol.OpenCallEventSendGroup, "发消息给群"
	}
	if !requestIDPattern.MatchString(req.RequestID) {
		return 0, nil, invalidFields(map[string]string{"request_id": "invalid"})
	}
	am := im.AppMessage{AppID: x.app.ID, Kind: req.Kind}
	key := fmt.Sprintf("open:idem:%d:%s", x.app.ID, req.RequestID)
	if m, err := s.sentBefore(x, key, &am.ID); err != nil {
		return 0, nil, err
	} else if m != nil {
		return x.sent(*m, true)
	}

	fields := map[string]string{}
	if req.To.Type != protocol.OpenReceiverUser && req.To.Type != protocol.OpenReceiverGroup {
		fields["to.type"] = "invalid"
	}
	if req.To.ID <= 0 {
		fields["to.id"] = "required"
	}
	content, text := checkContent(req.Kind, req.Content, fields)
	if len(fields) > 0 {
		return 0, nil, invalidFields(fields)
	}
	if err := s.receiver(x, req.To, &am); err != nil {
		return 0, nil, err
	}
	if hasFile(content) {
		return 0, nil, fail(http.StatusNotFound, protocol.CodeNotFound, "引用的文件不存在，或不是本应用上传的", nil)
	}
	if ok, wait, err := s.Limiter.Window(x.ctx, "open.receiver", strconv.FormatInt(x.app.ID, 10)+":"+x.target, limitReceiver, s.Now()); err != nil {
		slog.WarnContext(x.ctx, "频率限制不可用，放行", "rule", "open.receiver", "err", err)
	} else if !ok {
		return 0, nil, x.limited(protocol.CodeOpenReceiverRateLimited, fmt.Sprintf("同一接收方 1 分钟内最多收到本应用 %d 条消息，请稍后再发", limitReceiver.Count), wait)
	}

	var err error
	if am.Content, err = json.Marshal(content); err != nil {
		return 0, nil, err
	}
	am.Text = text
	s.claim(x, key, &am.ID)
	written := false
	am.With = func(context.Context, *db.Queries, im.Message) error { written = true; return nil }
	m, err := s.Sender.Send(x.ctx, am)
	if err != nil {
		return 0, nil, err
	}
	if err := s.KV.Set(x.ctx, key, m.ID.String(), idemTTL); err != nil { // 从发出时起算 24 小时
		slog.WarnContext(x.ctx, "没能记下幂等键，重试时可能重复发", "app_id", x.app.ID, "err", err)
	}
	return x.sent(m, !written)
}

// 幂等：键的值是消息 ID，写消息之前就定好，同一 ID 只会写进一条。所以同时来的两个相同请求只发一条；第一次没写成的，重试时接着用这个 ID。

// sentBefore 查这个幂等键发过没有。发过时返回那条消息；定了 ID 但没写成的，把 ID 放进 id。
func (s *Service) sentBefore(x *call, key string, id *im.MsgID) (*im.Message, error) {
	v, ok, err := s.KV.Get(x.ctx, key)
	if err != nil {
		slog.WarnContext(x.ctx, "查不了幂等键，重试的请求可能重复发", "app_id", x.app.ID, "err", err)
		return nil, nil
	}
	if !ok {
		return nil, nil
	}
	if *id, ok = im.ParseMsgID(v); !ok {
		return nil, fmt.Errorf("幂等键 %s 的值不对", key)
	}
	m, err := s.Sender.Message(x.ctx, x.app.ID, *id)
	if errors.Is(err, im.ErrNotFound) {
		return nil, nil
	}
	return &m, err
}

// claim 定下消息 ID；别的相同请求先定了时用它的。
func (s *Service) claim(x *call, key string, id *im.MsgID) {
	if *id != (im.MsgID{}) {
		return
	}
	*id = im.NewMsgID(s.Now())
	if first, err := s.KV.SetNX(x.ctx, key, id.String(), idemTTL); err != nil || first {
		return
	}
	if v, ok, err := s.KV.Get(x.ctx, key); err == nil && ok {
		if other, ok := im.ParseMsgID(v); ok {
			*id = other
		}
	}
}

// receiver 检查能不能发给 to，填进 am，并写好日志的对象。不能发时不说是不存在还是没有权限。
func (s *Service) receiver(x *call, to protocol.OpenReceiver, am *im.AppMessage) error {
	if to.Type == protocol.OpenReceiverUser {
		snap, err := s.Org.Snapshot(x.ctx)
		if err != nil {
			return err
		}
		x.target = fmt.Sprintf("user:%d", to.ID)
		if !snap.Active(to.ID) || !inScope(snap, &x.app.VisibleScope, to.ID) {
			return fail(http.StatusForbidden, protocol.CodeOpenReceiverNotAllowed, "接收人不存在、已停用或不在应用的可见范围内", nil)
		}
		am.UserID, x.label = to.ID, userRef(snap, to.ID).DisplayName
	} else {
		x.target = fmt.Sprintf("conv:%d", to.ID)
		groups, err := s.groups(x.ctx, []int64{to.ID})
		if err != nil {
			return err
		}
		if !groups[to.ID].live || !slices.Contains(x.app.GroupIDs, to.ID) {
			return fail(http.StatusForbidden, protocol.CodeOpenReceiverNotAllowed, "群不在应用可发消息的群里，或已解散", nil)
		}
		am.GroupID, x.label = to.ID, groups[to.ID].name
	}
	x.summary += " · " + x.label
	return nil
}

// inScope 报告这个人在不在应用的可见范围里：部门含它的下级，属于多个部门时有一个在就算。系统内置管理员不进通讯录，应用也看不到。
func inScope(snap *org.Snapshot, v *protocol.OpenVisibleScope, userID int64) bool {
	if u, ok := snap.User(userID); !ok || u.Builtin {
		return false
	}
	return v.All || slices.Contains(v.UserIDs, userID) ||
		slices.ContainsFunc(snap.DeptsOf(userID), func(id int64) bool { return slices.Contains(v.DeptIDs, id) })
}

// ownMsg 按路径里的消息 ID 取本应用发的消息。
func (s *Service) ownMsg(x *call) (im.Message, error) {
	x.detail["msg_id"] = x.Param("id")
	missing := fail(http.StatusNotFound, protocol.CodeNotFound, "消息不存在，或不是本应用发出的", nil)
	id, ok := im.ParseMsgID(x.Param("id"))
	if !ok {
		delete(x.detail, "msg_id") // 不是消息 ID 的不写进日志
		return im.Message{}, missing
	}
	m, err := s.Sender.Message(x.ctx, x.app.ID, id)
	if errors.Is(err, im.ErrNotFound) {
		return im.Message{}, missing
	} else if err != nil {
		return im.Message{}, err
	}
	x.target = fmt.Sprintf("msg:%d:%d", m.ConvID, m.Seq)
	return m, nil
}

// recall 撤回本应用发的消息，时限和用户撤回自己的消息相同；已经撤回的按成功返回原来的撤回时间。
func (s *Service) recall(x *call) (int, any, error) {
	m, err := s.ownMsg(x)
	if err != nil {
		return 0, nil, err
	}
	if m.RecalledAt == nil {
		st, err := s.Settings.MessageSettings(x.ctx)
		if err != nil {
			return 0, nil, err
		}
		if window := time.Duration(st.RecallWindow) * time.Second; s.Now().Sub(m.CreatedAt) > window {
			return 0, nil, fail(http.StatusForbidden, protocol.CodeRecallExpired, fmt.Sprintf("发出已超过 %d 分钟，不能撤回", st.RecallWindow/60), nil)
		}
		if err := s.Sender.Recall(x.ctx, x.app.ID, m.ID); err != nil {
			return 0, nil, err
		}
		if m, err = s.Sender.Message(x.ctx, x.app.ID, m.ID); err != nil {
			return 0, nil, err
		}
	}
	return http.StatusOK, protocol.OpenRecallResponse{MessageID: m.ID.String(), RecalledAt: *m.RecalledAt}, nil
}

// updateCard 换掉已发出的卡片，推给会话成员的在线终端。推送丢了也没关系：客户端打开会话时会重新取卡片。
func (s *Service) updateCard(x *call) (int, any, error) {
	var req protocol.OpenCardUpdateRequest
	if err := x.bind(&req); err != nil {
		return 0, nil, err
	}
	fields := map[string]string{}
	if checkCard(&req.Card, "card", fields); len(fields) > 0 {
		return 0, nil, invalidFields(fields)
	}
	m, err := s.ownMsg(x)
	if err != nil {
		return 0, nil, err
	}
	now := s.now()
	m, members, err := s.Sender.UpdateCard(x.ctx, x.app.ID, m.ID, req.Card)
	switch {
	case errors.Is(err, im.ErrNotCard):
		return 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "这条消息不是卡片", nil)
	case errors.Is(err, im.ErrRecalled):
		return 0, nil, fail(http.StatusConflict, protocol.CodeOpenMessageRecalled, "卡片已撤回，不能再更新", nil)
	case err != nil:
		return 0, nil, err
	}
	s.Pusher.Push(members, protocol.FrameEventPush, protocol.OpenCardUpdatedEvent{Kind: protocol.EventCardUpdated, ConvID: m.ConvID, MsgID: m.ID.String(), Seq: m.Seq,
		Content: req.Card, UpdatedAt: now}, nil)
	return http.StatusOK, protocol.OpenCardUpdateResponse{MessageID: m.ID.String(), UpdatedAt: now}, nil
}

func hasFile(content any) bool {
	switch c := content.(type) {
	case *protocol.ImageContent, *protocol.FileContent:
		return true
	case *protocol.LinkContent:
		return c.Image != nil
	}
	return false
}

func (x *call) sent(m im.Message, duplicate bool) (int, any, error) {
	x.detail["msg_id"], x.detail["conv_id"], x.detail["duplicate"] = m.ID.String(), m.ConvID, duplicate
	status := http.StatusCreated
	if duplicate {
		status = http.StatusOK
	}
	return status, protocol.OpenSendResponse{MessageID: m.ID.String(), ConvID: m.ConvID, Seq: m.Seq, CreatedAt: m.CreatedAt, Duplicate: duplicate}, nil
}
