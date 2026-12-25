package im

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 群管理员、转让群主、退群和解散（docs/api/http/convs.md 对应各节）。和加人、移人一样，锁住会话行后按最新的
// 角色再判断一次。部门群没有群主，这些操作都不能做（退群也不能）。

// groupOf 是这些操作共同的前置检查：在会话中、是群聊、不是部门群；ownerOnly 时还要是群主。
func (s *Service) groupOf(ctx context.Context, convID, userID int64, ownerOnly bool) (Conv, error) {
	conv, me, err := s.activeMember(ctx, convID, userID)
	switch {
	case err != nil:
		return conv, err
	case conv.Type != protocol.ConvTypeGroup:
		return conv, invalid("conv_id", "not_group")
	case conv.DeptID != 0:
		return conv, errForbidden("部门群不能做这个操作")
	case ownerOnly && me.Role != protocol.ConvRoleOwner:
		return conv, errForbidden("只有群主能做这个操作")
	}
	return conv, nil
}

// usableMember 检查 target 的账号存在、没有停用；不是时按 field 回 invalid_request。
func (s *Service) usableMember(ctx context.Context, target int64) error {
	people, err := s.dir.Users(ctx, []int64{target})
	if err != nil {
		return err
	}
	if p, ok := people[target]; !ok || p.Disabled {
		return invalid("user_id", "disabled")
	}
	return nil
}

// change 锁住会话行，按最新的角色调 fn（mine 是操作人的角色，theirs 是对方的，不在会话中时为空），
// 提交后把生成的事件推给在会话中的成员和 extra。
func (s *Service) change(ctx context.Context, convID, userID, target int64, extra []int64,
	fn func(t *GroupTx, mine, theirs string, now time.Time) error) error {
	now := s.now()
	msgs, err := s.store.InGroupTx(ctx, convID, s.stamp, func(t *GroupTx) error {
		members, err := t.Members()
		if err != nil {
			return err
		}
		return fn(t, roleOf(members, userID), roleOf(members, target), now)
	})
	if err == nil {
		s.pushEvents(ctx, convID, msgs, extra...)
	}
	return err
}

// appendEvent 追加一条 system 事件，返回它的序号。
func appendEvent(t *GroupTx, now time.Time, c protocol.SystemContent) (int64, error) {
	m, err := systemMsg(now, c)
	if err != nil {
		return 0, err
	}
	return t.Append(m)
}

// SetAdmin 设（on 为 true）或取消群管理员，只有群主能做；对方已经是（或已经不是）群管理员时什么也不做。
func (s *Service) SetAdmin(ctx context.Context, userID, convID, target int64, on bool) error {
	if target <= 0 {
		return invalid("user_id", "invalid")
	}
	conv, err := s.groupOf(ctx, convID, userID, true)
	if err != nil {
		return err
	}
	if on {
		if err := s.usableMember(ctx, target); err != nil {
			return err
		}
	}
	return s.change(ctx, conv.ID, userID, target, nil, func(t *GroupTx, mine, theirs string, now time.Time) error {
		ev, role := protocol.SysEventAdminsAdded, protocol.ConvRoleAdmin
		switch {
		case mine != protocol.ConvRoleOwner:
			return errForbidden("只有群主能设、取消群管理员")
		case on && theirs == "":
			return invalid("user_id", "not_member")
		case on && theirs == protocol.ConvRoleOwner:
			return invalid("user_id", "owner")
		case on && theirs == protocol.ConvRoleAdmin, !on && theirs != protocol.ConvRoleAdmin:
			return nil
		case !on:
			ev, role = protocol.SysEventAdminsRemoved, protocol.ConvRoleMember
		}
		if _, err := appendEvent(t, now, protocol.SystemContent{Event: ev, ActorID: userID, UserIDs: []int64{target}}); err != nil {
			return err
		}
		return t.SetRole([]int64{target}, role)
	})
}

// TransferOwner 把群主转给一名在群、没有停用的成员；原群主成为普通成员，新群主原来是群管理员的不再算群管理员。
func (s *Service) TransferOwner(ctx context.Context, userID, convID int64, req protocol.ConvTransferOwnerRequest) error {
	switch {
	case req.UserID <= 0:
		return invalid("user_id", "required")
	case req.UserID == userID:
		return invalid("user_id", "self")
	}
	conv, err := s.groupOf(ctx, convID, userID, true)
	if err != nil {
		return err
	}
	if err := s.usableMember(ctx, req.UserID); err != nil {
		return err
	}
	return s.change(ctx, conv.ID, userID, req.UserID, nil, func(t *GroupTx, mine, theirs string, now time.Time) error {
		switch {
		case mine != protocol.ConvRoleOwner:
			return errForbidden("只有群主能转让群主")
		case theirs == "":
			return invalid("user_id", "not_member")
		}
		if off, err := t.Disabled(req.UserID); err != nil || off { // 检查之后刚被停用
			return cmp.Or(err, error(invalid("user_id", "disabled")))
		}
		return transfer(t, now, userID, userID, req.UserID)
	})
}

// transfer 生成 owner_transferred（actor 为 0 表示系统自动转让），把 from 改为普通成员、to 改为群主。
func transfer(t *GroupTx, now time.Time, actor, from, to int64) error {
	if _, err := appendEvent(t, now, protocol.SystemContent{Event: protocol.SysEventOwnerTransferred, ActorID: actor,
		UserIDs: []int64{to}}); err != nil {
		return err
	}
	if err := t.SetRole([]int64{from}, protocol.ConvRoleMember); err != nil {
		return err
	}
	if err := t.SetRole([]int64{to}, protocol.ConvRoleOwner); err != nil {
		return err
	}
	return t.SetOwner(to, now.UTC().Truncate(time.Millisecond))
}

// Leave 退出群聊：群主要先转让群主；部门群不能退。退群的人自己的终端也收到 member_left。
func (s *Service) Leave(ctx context.Context, userID, convID int64) error {
	conv, err := s.groupOf(ctx, convID, userID, false)
	if err != nil {
		return err
	}
	return s.change(ctx, conv.ID, userID, userID, []int64{userID}, func(t *GroupTx, mine, _ string, now time.Time) error {
		switch mine {
		case "": // 并发退群、被移出：已经不在群里
			return nil
		case protocol.ConvRoleOwner:
			return fail(http.StatusConflict, protocol.CodeConvOwnerMustTransfer, "你是群主，要先转让群主才能退出", nil)
		}
		seq, err := appendEvent(t, now, protocol.SystemContent{Event: protocol.SysEventMemberLeft, ActorID: userID})
		if err != nil {
			return err
		}
		return t.Leave([]int64{userID}, protocol.ConvStatusLeft, seq, now.UTC().Truncate(time.Millisecond))
	})
}

// Dissolve 解散群聊，只有群主能做：全部成员的状态改为 dissolved，left_seq 是 group_dissolved 的序号；
// 历史照常能看，不能再发消息、改资料和成员。
func (s *Service) Dissolve(ctx context.Context, userID, convID int64) error {
	conv, err := s.groupOf(ctx, convID, userID, true)
	if err != nil {
		return err
	}
	now := s.now()
	var all []int64
	msgs, err := s.store.InGroupTx(ctx, conv.ID, s.stamp, func(t *GroupTx) error {
		members, err := t.Members()
		if err != nil {
			return err
		}
		if roleOf(members, userID) != protocol.ConvRoleOwner {
			return errForbidden("只有群主能解散群聊")
		}
		all, err = dissolve(t, now, userID, members)
		return err
	})
	if err == nil {
		s.pushEvents(ctx, conv.ID, msgs, all...) // 解散后已没有在会话中的成员
	}
	return err
}

// dissolve 生成 group_dissolved（actor 为 0 表示系统自动解散），把全部成员改为 dissolved，返回他们的 ID。
func dissolve(t *GroupTx, now time.Time, actor int64, members []db.MemberListRow) ([]int64, error) {
	all := make([]int64, len(members))
	for i, m := range members {
		all[i] = m.UserID
	}
	seq, err := appendEvent(t, now, protocol.SystemContent{Event: protocol.SysEventGroupDissolved, ActorID: actor})
	if err != nil {
		return nil, err
	}
	return all, t.Leave(all, protocol.ConvStatusDissolved, seq, now.UTC().Truncate(time.Millisecond))
}

// OwnerTransfer 是账号停用时自动转让了群主的一个群。
type OwnerTransfer struct {
	ConvID   int64
	NewOwner int64
}

// TransferOwnedGroups 是账号停用时的群主转让（docs/api/http/convs.md「账号停用时的群主转让」），内部服务，由停用账号的
// 操作在账号停用后调用：userID 担任群主的每个群，转给入群最早、没有停用的群管理员，没有时转给入群最早、没有停用的
// 普通成员，都没有时不转。每个群一个事务，生成一条 actor_id 为 0 的 owner_transferred。返回转让了的群 done 和没有转让的群 left，
// 供停用操作写日志；锁住群后发现他已经不是群主的（同时有别的请求在转让）两边都不算。有的群出错时继续转其他群，
// 出错的算在 left 里，错误最后一起返回。
func (s *Service) TransferOwnedGroups(ctx context.Context, userID int64) (done []OwnerTransfer, left []int64, err error) {
	ids, err := s.store.OwnedGroups(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	var errs []error
	for _, convID := range ids {
		people, err := s.membersOf(ctx, convID) // 开事务以前查：事务里不再向连接池要连接
		if err != nil {
			errs = append(errs, fmt.Errorf("群 %d：%w", convID, err))
			left = append(left, convID)
			continue
		}
		now, to, owner := s.now(), int64(0), false
		msgs, err := s.store.InGroupTx(ctx, convID, s.stamp, func(t *GroupTx) error {
			members, err := t.Members()
			if owner = roleOf(members, userID) == protocol.ConvRoleOwner; err != nil || !owner {
				return err
			}
			for _, m := range members { // 已按群主、群管理员、普通成员排好，同一角色内按入群先后
				if p, ok := people[m.UserID]; !ok || p.Disabled || m.UserID == userID {
					continue
				}
				off, err := t.Disabled(m.UserID)
				if err != nil {
					return err
				}
				if !off {
					to = m.UserID
					break
				}
			}
			if to == 0 {
				return nil
			}
			return transfer(t, now, 0, userID, to)
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("群 %d：%w", convID, err))
			left = append(left, convID)
			continue
		}
		s.pushEvents(ctx, convID, msgs)
		switch {
		case to != 0:
			done = append(done, OwnerTransfer{ConvID: convID, NewOwner: to})
		case owner:
			left = append(left, convID)
		}
	}
	return done, left, errors.Join(errs...)
}

// membersOf 是会话里的人。
func (s *Service) membersOf(ctx context.Context, convID int64) (map[int64]Person, error) {
	ids, err := s.store.ActiveMembers(ctx, convID)
	if err != nil {
		return nil, err
	}
	return s.dir.Users(ctx, ids)
}
