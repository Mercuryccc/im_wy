package im

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// 单聊和建群（docs/api/http/convs.md「POST /api/v1/convs/direct」「POST /api/v1/convs/groups」）。

// Direct 返回本人和 peerID 的单聊，没有时新建（created 为 true）。新建的单聊没有消息，不推送。
// 已有的单聊直接返回，不再判断对方是否停用、是否看得到（和接口桩一致，convs.md 待确认）；只有新建时判断。
func (s *Service) Direct(ctx context.Context, me, peerID int64) (conv *protocol.Conv, created bool, err error) {
	switch {
	case peerID <= 0:
		return nil, false, invalid("user_id", "required")
	case peerID == me:
		return nil, false, invalid("user_id", "self")
	}
	key := directKey(me, peerID)
	id, err := s.store.DirectConv(ctx, key)
	if errors.Is(err, ErrNotFound) {
		id, created, err = s.createDirect(ctx, me, peerID, key)
	}
	if err != nil {
		return nil, false, err
	}
	conv, err = s.Conv(ctx, me, id)
	return conv, created, err
}

// createDirect 判断对方存在、没停用、看得到后新建单聊；两边同时发起时返回先建好的那个（created 为 false）。
func (s *Service) createDirect(ctx context.Context, me, peerID int64, key string) (id int64, created bool, err error) {
	bad, err := s.unusable(ctx, me, []int64{peerID})
	if err != nil {
		return 0, false, err
	}
	if len(bad) > 0 {
		return 0, false, fail(http.StatusNotFound, protocol.CodeNotFound, "用户不存在或你看不到他", nil)
	}
	now := s.now().UTC().Truncate(time.Millisecond)
	id, err = s.store.CreateConv(ctx, Conv{Type: protocol.ConvTypeDirect, DirectKey: key, CreatedAt: now}, []Member{
		{UserID: me, Role: protocol.ConvRoleMember, JoinedAt: now},
		{UserID: peerID, Role: protocol.ConvRoleMember, JoinedAt: now},
	})
	if errors.Is(err, ErrDuplicate) {
		id, err = s.store.DirectConv(ctx, key)
		return id, false, err
	}
	return id, err == nil, err
}

var limitCreate = kv.Limit{Count: 20, Per: time.Minute} // 每人每分钟建 20 个群

// CreateGroup 建群：建群人是群主，生成 group_created 并推送给全部初始成员。
func (s *Service) CreateGroup(ctx context.Context, me int64, req protocol.ConvCreateGroupRequest) (*protocol.Conv, error) {
	ids := make([]int64, 0, len(req.UserIDs))
	for _, id := range req.UserIDs {
		if id != me && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	name := strings.TrimSpace(req.Name)
	fields := map[string]string{}
	if len(ids) == 0 {
		fields["user_ids"] = "required"
	}
	if utf8.RuneCountInString(name) > protocol.ConvNameMaxLen {
		fields["name"] = "too_long"
	}
	if len(fields) > 0 {
		return nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
	}
	if err := s.rateLimit(ctx, "conv.create", strconv.FormatInt(me, 10), limitCreate, "建群太快了，请稍后再试"); err != nil {
		return nil, err
	}
	st, err := s.settings.MessageSettings(ctx)
	if err != nil {
		return nil, err
	}
	if n := len(ids) + 1; n > st.GroupMaxMembers {
		return nil, fail(http.StatusConflict, protocol.CodeConvGroupFull, "群成员超过上限",
			map[string]any{"max_members": st.GroupMaxMembers, "member_count": n})
	}
	bad, err := s.unusable(ctx, me, ids)
	if err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "有成员不存在、已停用或你看不到", map[string]any{"user_ids": bad})
	}
	if name == "" { // 不填时用建群人和前两位成员的姓名
		people, err := s.dir.Users(ctx, append([]int64{me}, ids[:min(2, len(ids))]...))
		if err != nil {
			return nil, err
		}
		names := []string{people[me].Name}
		for _, id := range ids[:min(2, len(ids))] {
			names = append(names, people[id].Name)
		}
		name = truncate(strings.Join(names, "、"), protocol.ConvNameMaxLen)
	}

	now := s.now().UTC().Truncate(time.Millisecond)
	members := []Member{{UserID: me, Role: protocol.ConvRoleOwner, JoinedAt: now}}
	for _, id := range ids {
		members = append(members, Member{UserID: id, Role: protocol.ConvRoleMember, JoinedAt: now})
	}
	content, err := json.Marshal(protocol.SystemContent{Event: protocol.SysEventGroupCreated, ActorID: me, UserIDs: ids})
	if err != nil {
		return nil, err
	}
	msg, err := s.store.CreateConvWith(ctx, Conv{Type: protocol.ConvTypeGroup, Name: name, OwnerID: me, CreatedAt: now}, members,
		Message{ID: NewMsgID(now), SenderKind: protocol.SenderSystem, Kind: protocol.MsgKindSystem, Content: content,
			Origin: protocol.MsgOriginOnline}, s.stamp)
	if err != nil {
		return nil, err
	}
	s.pusher.Push(append([]int64{me}, ids...), protocol.FrameMsgPush, messageView(msg), nil)
	s.groupMembers(msg.ConvID)
	return s.Conv(ctx, me, msg.ConvID)
}

// unusable 返回 ids 里不存在、已停用或 me 在通讯录里看不到的人，按 ids 的顺序。
func (s *Service) unusable(ctx context.Context, me int64, ids []int64) ([]int64, error) {
	people, err := s.dir.Users(ctx, ids)
	if err != nil {
		return nil, err
	}
	var bad []int64
	for _, id := range ids {
		usable := false
		if p, ok := people[id]; ok && !p.Disabled {
			if usable, err = s.dir.CanSee(ctx, me, id); err != nil {
				return nil, err
			}
		}
		if !usable {
			bad = append(bad, id)
		}
	}
	return bad, nil
}
