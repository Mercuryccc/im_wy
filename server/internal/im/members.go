package im

import (
	"context"
	"net/http"
	"slices"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 加人和移人（docs/api/http/convs.md「POST …/members」「DELETE …/members/{user_id}」「可见范围」）。
// 权限和人数在锁住会话行后按最新的成员和角色再判断一次，并发加人、移人不会超员或重复生成事件。

// roleOf 返回 id 在成员里的角色；不在会话中时为空。
func roleOf(members []db.MemberListRow, id int64) string {
	for _, m := range members {
		if m.UserID == id {
			return m.Role
		}
	}
	return ""
}

// AddMembers 加人：在群里的成员都能拉人，已在群里的跳过；实际加入了人时生成一条 members_added，
// 新成员的 joined_seq 是这条事件的序号减 1。部门群不能手动加人。
func (s *Service) AddMembers(ctx context.Context, userID, convID int64, req protocol.ConvAddMembersRequest) (*protocol.Conv, error) {
	var ids []int64
	for _, id := range req.UserIDs {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, invalid("user_ids", "required")
	}
	conv, _, err := s.activeMember(ctx, convID, userID)
	switch {
	case err != nil:
		return nil, err
	case conv.Type != protocol.ConvTypeGroup:
		return nil, invalid("conv_id", "not_group")
	case conv.DeptID != 0:
		return nil, errForbidden("部门群的成员由组织架构决定，不能手动加人")
	}
	active, err := s.store.ActiveMembers(ctx, conv.ID)
	if err != nil {
		return nil, err
	}
	ids = slices.DeleteFunc(ids, func(id int64) bool { _, in := slices.BinarySearch(active, id); return in })
	bad, err := s.unusable(ctx, userID, ids) // 已在群里的不论看不看得到都跳过
	if err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "有成员不存在、已停用或你看不到", map[string]any{"user_ids": bad})
	}
	st, err := s.settings.MessageSettings(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	msgs, err := s.store.InGroupTx(ctx, conv.ID, s.stamp, func(t *GroupTx) error {
		members, err := t.Members()
		if err != nil {
			return err
		}
		add := slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return roleOf(members, id) != "" })
		if len(add) == 0 {
			return nil
		}
		if len(members)+len(add) > st.GroupMaxMembers {
			return fail(http.StatusConflict, protocol.CodeConvGroupFull, "群人数已达上限",
				map[string]any{"max_members": st.GroupMaxMembers, "member_count": len(members)})
		}
		ev, err := systemMsg(now, protocol.SystemContent{Event: protocol.SysEventMembersAdded, ActorID: userID, UserIDs: add})
		if err != nil {
			return err
		}
		seq, err := t.Append(ev)
		if err != nil {
			return err
		}
		return t.Join(add, seq-1, now.UTC().Truncate(time.Millisecond))
	})
	if err != nil {
		return nil, err
	}
	s.pushEvents(ctx, conv.ID, msgs)
	return s.Conv(ctx, userID, conv.ID)
}

// RemoveMember 移出一名成员：群主能移出群管理员和普通成员，群管理员只能移出普通成员；不能移出自己和群主。
// 对方已不在群里时什么也不做。被移出的人也收到 member_removed。
func (s *Service) RemoveMember(ctx context.Context, userID, convID, target int64) error {
	switch {
	case target <= 0:
		return invalid("user_id", "invalid")
	case target == userID:
		return invalid("user_id", "self")
	}
	conv, me, err := s.activeMember(ctx, convID, userID)
	switch {
	case err != nil:
		return err
	case conv.Type != protocol.ConvTypeGroup:
		return invalid("conv_id", "not_group")
	case conv.DeptID != 0:
		return errForbidden("部门群的成员由组织架构决定，不能手动移人")
	case me.Role == protocol.ConvRoleMember:
		return errForbidden("只有群主和群管理员能移出成员")
	}
	now := s.now()
	msgs, err := s.store.InGroupTx(ctx, conv.ID, s.stamp, func(t *GroupTx) error {
		members, err := t.Members()
		if err != nil {
			return err
		}
		mine, theirs := roleOf(members, userID), roleOf(members, target)
		switch {
		case mine == "" || mine == protocol.ConvRoleMember:
			return errForbidden("只有群主和群管理员能移出成员")
		case theirs == "":
			return nil
		case theirs == protocol.ConvRoleOwner:
			return errForbidden("不能移出群主")
		case theirs == protocol.ConvRoleAdmin && mine != protocol.ConvRoleOwner:
			return errForbidden("只有群主能移出群管理员")
		}
		ev, err := systemMsg(now, protocol.SystemContent{Event: protocol.SysEventMemberRemoved, ActorID: userID, UserIDs: []int64{target}})
		if err != nil {
			return err
		}
		seq, err := t.Append(ev)
		if err != nil {
			return err
		}
		return t.Leave([]int64{target}, protocol.ConvStatusRemoved, seq, now.UTC().Truncate(time.Millisecond))
	})
	if err == nil {
		s.pushEvents(ctx, conv.ID, msgs, target)
	}
	return err
}
