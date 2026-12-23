package im

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/protocol"
)

// 群管理（docs/api/http/convs.md「角色与权限」「写操作与 system 事件」「部门群」和各群管理接口）。
// 每次变化都在同一事务里改资料、追加 system 消息，提交后推给在会话中的成员；值没变时不生成事件。

// systemMsg 是服务端生成的一条 system 消息。
func systemMsg(now time.Time, c protocol.SystemContent) (Message, error) {
	content, err := json.Marshal(c)
	return Message{ID: NewMsgID(now), SenderKind: protocol.SenderSystem, Kind: protocol.MsgKindSystem, Content: content,
		Origin: protocol.MsgOriginOnline}, err
}

// pushEvents 在提交后把 system 消息按顺序推给在会话中的成员的全部在线终端（含操作人的），extra 是另外要推的人
// （例如被移出的人）。取成员失败时只记日志：离线终端本来就靠 sync.msgs 补齐。
func (s *Service) pushEvents(ctx context.Context, convID int64, msgs []Message, extra ...int64) {
	if len(msgs) == 0 {
		return
	}
	if slices.ContainsFunc(msgs, membersChanged) {
		s.groupMembers(convID)
	}
	members, err := s.store.ActiveMembers(ctx, convID)
	if err != nil {
		s.log.Warn("取会话成员失败，system 消息不推送", "conv_id", convID, "err", err)
		return
	}
	members = append(members, extra...)
	for _, m := range msgs {
		s.pusher.Push(members, protocol.FrameMsgPush, messageView(m), nil)
	}
	if s.spaces == nil {
		return
	}
	var changed []int64
	for _, m := range msgs {
		changed = append(changed, spaceChanged(m, members)...)
	}
	if len(changed) > 0 {
		s.spaces.GroupChanged(ctx, convID, changed)
	}
}

// membersChanged 报告这条事件有没有改变在会话中的成员。
func membersChanged(m Message) bool {
	var c protocol.SystemContent
	if m.Kind != protocol.MsgKindSystem || json.Unmarshal(m.Content, &c) != nil {
		return false
	}
	switch c.Event {
	case protocol.SysEventMembersAdded, protocol.SysEventMemberRemoved, protocol.SysEventMemberLeft, protocol.SysEventGroupDissolved:
		return true
	}
	return false
}

// spaceChanged 返回这条事件后群空间本身或自己在其中的权限有变化的人；members 是收到这条事件的人。
func spaceChanged(m Message, members []int64) []int64 {
	var c protocol.SystemContent
	if m.Kind != protocol.MsgKindSystem || json.Unmarshal(m.Content, &c) != nil {
		return nil
	}
	switch c.Event {
	case protocol.SysEventGroupRenamed, protocol.SysEventGroupDissolved:
		return members
	case protocol.SysEventMembersAdded, protocol.SysEventMemberRemoved:
		return c.UserIDs
	case protocol.SysEventMemberLeft:
		return []int64{c.ActorID}
	case protocol.SysEventOwnerTransferred: // 系统自动转让时原群主已停用，没有在线终端
		if c.ActorID != 0 {
			return append(c.UserIDs, c.ActorID)
		}
		return c.UserIDs
	}
	return nil
}

func errForbidden(msg string) *Error {
	return fail(http.StatusForbidden, protocol.CodeForbidden, msg, nil)
}

// manager 返回本人能管理的群：必须是群聊（否则 invalid_request）、本人是群主或群管理员（否则 forbidden）。
func (s *Service) manager(ctx context.Context, convID, userID int64) (Conv, Member, error) {
	conv, me, err := s.activeMember(ctx, convID, userID)
	switch {
	case err != nil:
		return conv, me, err
	case conv.Type != protocol.ConvTypeGroup:
		return conv, me, invalid("conv_id", "not_group")
	case me.Role == protocol.ConvRoleMember:
		return conv, me, errForbidden("只有群主和群管理员能做这个操作")
	}
	return conv, me, nil
}

// UpdateGroup 改群名、群公告，开关全员禁言，只改出现的字段；按群名、群公告、全员禁言的顺序生成事件。
func (s *Service) UpdateGroup(ctx context.Context, userID, convID int64, req protocol.ConvUpdateRequest) (*protocol.Conv, error) {
	fields := map[string]string{}
	var name, notice *string
	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		if n := utf8.RuneCountInString(v); n == 0 {
			fields["name"] = "required"
		} else if n > protocol.ConvNameMaxLen {
			fields["name"] = "too_long"
		}
		name = &v
	}
	if req.Notice != nil {
		v := strings.TrimSpace(*req.Notice)
		if utf8.RuneCountInString(v) > protocol.ConvNoticeMaxLen {
			fields["notice"] = "too_long"
		}
		notice = &v
	}
	if req.Name == nil && req.Notice == nil && req.MuteAll == nil {
		fields["body"] = "empty"
	}
	if len(fields) > 0 {
		return nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
	}
	conv, _, err := s.manager(ctx, convID, userID)
	if err != nil {
		return nil, err
	}
	if name != nil && conv.DeptID != 0 {
		return nil, errForbidden("部门群的群名跟随部门名称，不能修改")
	}
	now := s.now()
	msgs, err := s.store.UpdateGroup(ctx, conv.ID, func(c Conv) (GroupChange, []Message, error) {
		ch := GroupChange{By: userID, At: now.UTC().Truncate(time.Millisecond)}
		var evs []protocol.SystemContent
		if name != nil && *name != c.Name {
			ch.Name = name
			evs = append(evs, protocol.SystemContent{Event: protocol.SysEventGroupRenamed, ActorID: userID, Name: *name})
		}
		if notice != nil && *notice != c.NoticeText {
			ch.Notice = notice
			evs = append(evs, protocol.SystemContent{Event: protocol.SysEventGroupNotice, ActorID: userID, Text: *notice})
		}
		if req.MuteAll != nil && *req.MuteAll != c.MuteAll {
			ch.MuteAll = req.MuteAll
			evs = append(evs, protocol.SystemContent{Event: protocol.SysEventGroupMuteAll, ActorID: userID, MuteAll: *req.MuteAll})
		}
		msgs := make([]Message, len(evs))
		for i, ev := range evs {
			var err error
			if msgs[i], err = systemMsg(now, ev); err != nil {
				return ch, nil, err
			}
		}
		return ch, msgs, nil
	}, s.stamp)
	if err != nil {
		return nil, err
	}
	s.pushEvents(ctx, conv.ID, msgs)
	return s.Conv(ctx, userID, conv.ID)
}

// Members 返回在会话中的成员：群主在前，然后是群管理员、普通成员；姓名不受通讯录可见性限制。
func (s *Service) Members(ctx context.Context, userID, convID int64) (*protocol.ConvMembersResponse, error) {
	if _, _, err := s.activeMember(ctx, convID, userID); err != nil {
		return nil, err
	}
	rows, err := s.store.MemberList(ctx, convID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.UserID
	}
	people, err := s.dir.Users(ctx, ids)
	if err != nil {
		return nil, err
	}
	items := make([]protocol.ConvMember, len(rows))
	for i, r := range rows {
		p, ok := people[r.UserID]
		items[i] = protocol.ConvMember{User: protocol.UserRef{ID: r.UserID, DisplayName: p.Name}, Role: r.Role,
			Disabled: !ok || p.Disabled}
	}
	return &protocol.ConvMembersResponse{Items: items}, nil
}
