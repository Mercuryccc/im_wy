package im

import (
	"context"
	"errors"
	"net/http"
	"time"

	"im/server/internal/protocol"
)

// 本人对会话的设置、文件传输助手和共同群组（docs/api/http/convs.md「PATCH …/settings」「从列表移除」
// 「POST /api/v1/convs/self」「GET /api/v1/convs/common-groups」，docs/api/ws.md「conv_settings」）。

// SetSettings 改本人对会话的置顶、免打扰、从列表移除，只改请求里出现的字段；已离开的会话也能改。
// 改完推 conv_settings 给本人的全部在线终端，含发起修改的终端。
func (s *Service) SetSettings(ctx context.Context, userID, convID int64, req protocol.ConvSettingsRequest) (*protocol.ConvSettings, error) {
	if req.Pinned == nil && req.Muted == nil && req.Hidden == nil {
		return nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", nil)
	}
	conv, me, err := s.membership(ctx, convID, userID)
	if err != nil {
		return nil, err
	}
	var hidden *int64
	if req.Hidden != nil {
		v := int64(0)
		if *req.Hidden {
			v = visibleMax(conv, me)
		}
		hidden = &v
	}
	if err := s.store.SetSettings(ctx, conv.ID, userID, req.Pinned, req.Muted, hidden); err != nil {
		return nil, err
	}
	if me, err = s.store.Member(ctx, conv.ID, userID); err != nil { // 取并发修改后的值
		return nil, err
	}
	resp := &protocol.ConvSettings{Pinned: me.Pinned, Muted: me.Muted, HiddenSeq: me.HiddenSeq}
	s.pusher.Push([]int64{userID}, protocol.FrameEventPush, protocol.ConvSettingsEvent{Kind: protocol.EventConvSettings,
		ConvID: conv.ID, Pinned: resp.Pinned, Muted: resp.Muted, HiddenSeq: resp.HiddenSeq}, nil)
	return resp, nil
}

// SelfConv 返回本人的文件传输助手，没有时新建（created 为 true）。新建时没有消息，不生成 system 事件、不推送。
func (s *Service) SelfConv(ctx context.Context, me int64) (conv *protocol.Conv, created bool, err error) {
	key := directKey(me, me)
	id, err := s.store.DirectConv(ctx, key)
	if errors.Is(err, ErrNotFound) {
		now := s.now().UTC().Truncate(time.Millisecond)
		id, err = s.store.CreateConv(ctx, Conv{Type: protocol.ConvTypeSelf, DirectKey: key, CreatedAt: now},
			[]Member{{UserID: me, Role: protocol.ConvRoleMember, JoinedAt: now}})
		created = err == nil
		if errors.Is(err, ErrDuplicate) { // 两个终端同时第一次打开
			id, err = s.store.DirectConv(ctx, key)
		}
	}
	if err != nil {
		return nil, false, err
	}
	conv, err = s.Conv(ctx, me, id)
	return conv, created, err
}

// CommonGroups 返回本人和对方都在其中的群，含部门群，按群名排序。
func (s *Service) CommonGroups(ctx context.Context, me, other int64) (*protocol.ConvCommonGroupsResponse, error) {
	if other <= 0 {
		return nil, invalid("user_id", "required")
	}
	rows, err := s.store.CommonGroups(ctx, me, other)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	counts, err := s.store.MemberCounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	items := make([]protocol.ConvBrief, len(rows))
	for i, r := range rows {
		items[i] = protocol.ConvBrief{ID: r.ID, Name: r.Name, MemberCount: counts[r.ID]}
	}
	return &protocol.ConvCommonGroupsResponse{Items: items}, nil
}
