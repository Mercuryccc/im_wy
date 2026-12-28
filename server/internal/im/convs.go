package im

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

// 会话列表和会话对象（docs/api/ws.md「sync.convs」，docs/api/http/convs.md「会话对象」）。

func (s *Service) handleSyncConvs(ctx context.Context, c *gateway.Conn, _ json.RawMessage) (any, error) {
	return s.SyncConvs(ctx, c.Identity().UserID)
}

// SyncConvs 返回本人的会话，按置顶优先、最后一条消息时间倒序。含已离开的群；不含还没有消息的单聊、应用会话和
// 文件传输助手，也不含从列表移除后没有新消息的会话。
func (s *Service) SyncConvs(ctx context.Context, userID int64) (*protocol.SyncConvsResponse, error) {
	if err := s.rateLimit(ctx, "sync.convs", strconv.FormatInt(userID, 10), limitSyncConvs, "请求得太快了，请稍后再试"); err != nil {
		return nil, err
	}
	items, err := s.store.UserConvs(ctx, userID)
	if err != nil {
		return nil, err
	}
	items = slices.DeleteFunc(items, func(it ConvItem) bool { return !it.listed() })
	slices.SortFunc(items, func(a, b ConvItem) int {
		if a.Member.Pinned != b.Member.Pinned {
			if a.Member.Pinned {
				return -1
			}
			return 1
		}
		if c := lastActive(b).Compare(lastActive(a)); c != 0 {
			return c
		}
		return cmp.Compare(b.Conv.ID, a.Conv.ID)
	})
	views, err := s.convViews(ctx, userID, items)
	if err != nil {
		return nil, err
	}
	return &protocol.SyncConvsResponse{Items: views}, nil
}

// listed 报告会话在不在本人的列表里。
func (it ConvItem) listed() bool {
	maxSeq := it.VisibleMax()
	return (it.Conv.Type == protocol.ConvTypeGroup || maxSeq > 0) && (it.Member.HiddenSeq == 0 || maxSeq > it.Member.HiddenSeq)
}

// lastActive 是会话列表排序用的时间：最后一条消息的时间，没有消息时是建会话的时间。
func lastActive(it ConvItem) time.Time {
	if it.Last != nil {
		return it.Last.CreatedAt
	}
	return it.Conv.CreatedAt
}

// Conv 返回本人的一个会话（GET /api/v1/convs/{conv_id}），已离开、从列表移除的也能取；从没加入过回 not_found。
func (s *Service) Conv(ctx context.Context, userID, convID int64) (*protocol.Conv, error) {
	it, err := s.store.ConvItem(ctx, convID, userID)
	if errors.Is(err, ErrNotFound) {
		return nil, errConvNotFound()
	}
	if err != nil {
		return nil, err
	}
	views, err := s.convViews(ctx, userID, []ConvItem{it})
	if err != nil {
		return nil, err
	}
	return &views[0], nil
}

// convViews 把会话转成会话对象：群的成员数、单聊对方的姓名和停用状态、最后一条引用的消息有没有撤回各查一次，未读数逐个会话数。
func (s *Service) convViews(ctx context.Context, userID int64, items []ConvItem) ([]protocol.Conv, error) {
	var groups, peers []int64
	for _, it := range items {
		switch it.Conv.Type {
		case protocol.ConvTypeGroup:
			groups = append(groups, it.Conv.ID)
			if it.Conv.NoticeBy != 0 {
				peers = append(peers, it.Conv.NoticeBy) // 公告的最后修改人
			}
		case protocol.ConvTypeDirect:
			peers = append(peers, directPeer(it.Conv.DirectKey, userID))
		}
	}
	counts, err := s.store.MemberCounts(ctx, groups)
	if err != nil {
		return nil, err
	}
	people, err := s.dir.Users(ctx, peers)
	if err != nil {
		return nil, err
	}
	var last []Message
	for _, it := range items {
		if it.Last != nil {
			last = append(last, *it.Last)
		}
	}
	views, err := s.store.Views(ctx, last...)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.Conv, 0, len(items))
	for _, it := range items {
		v, err := s.convView(ctx, it, counts, people)
		if err != nil {
			return nil, err
		}
		if it.Last != nil {
			v.LastMsg, views = &views[0], views[1:]
		}
		out = append(out, v)
	}
	return out, nil
}

// nameSeen 是成员看到的群名：离开以后一直是离开时的。
func nameSeen(c Conv, m Member) string {
	if m.Status != protocol.ConvStatusActive {
		return cmp.Or(m.LeftName, c.Name)
	}
	return c.Name
}

func (s *Service) convView(ctx context.Context, it ConvItem, counts map[int64]int, people map[int64]Person) (protocol.Conv, error) {
	c, m := it.Conv, it.Member
	v := protocol.Conv{ID: c.ID, Type: c.Type, CreatedAt: c.CreatedAt, MaxSeq: it.VisibleMax(), Role: m.Role,
		Status: m.Status, JoinedSeq: m.JoinedSeq, LeftSeq: m.LeftSeq, ReadSeq: m.ReadSeq, MentionSeq: m.MentionSeq,
		Pinned: m.Pinned, Muted: m.Muted, HiddenSeq: m.HiddenSeq, MemberCount: 1}
	switch c.Type {
	case protocol.ConvTypeGroup:
		v.Name, v.DeptID, v.MemberCount = nameSeen(c, m), c.DeptID, 0
		if m.Status != protocol.ConvStatusActive { // 离开以后换群主、禁言、人数和公告都看不到
			break
		}
		v.OwnerID, v.MuteAll, v.MemberCount = c.OwnerID, c.MuteAll, counts[c.ID]
		if c.MuteAll && m.Role == protocol.ConvRoleMember {
			v.ReadonlyReason = protocol.ConvReadonlyMuted
		}
		if c.NoticeText != "" && c.NoticeAt != nil {
			v.Notice = &protocol.ConvNotice{Text: c.NoticeText, UpdatedAt: *c.NoticeAt,
				UpdatedBy: protocol.UserRef{ID: c.NoticeBy, DisplayName: people[c.NoticeBy].Name}}
		}
	case protocol.ConvTypeDirect:
		id := directPeer(c.DirectKey, m.UserID)
		p, ok := people[id]
		v.PeerUser, v.MemberCount = &protocol.UserRef{ID: id, DisplayName: p.Name}, 2
		if !ok || p.Disabled {
			v.ReadonlyReason = protocol.ConvReadonlyPeerDisabled
		}
	case protocol.ConvTypeApp:
		v.PeerAppID, v.Title = c.PeerAppID, c.Title
		if c.PeerAppID != protocol.AppIDAIAssistant {
			v.ReadonlyReason = protocol.ConvReadonlyAppNotice
		}
	}
	if m.Status != protocol.ConvStatusActive { // left、removed、dissolved 和同名的 readonly_reason 一致
		v.ReadonlyReason = m.Status
	}
	if from := max(m.ReadSeq, m.JoinedSeq); v.MaxSeq > from {
		n, err := s.store.CountUnread(ctx, c.ID, m.UserID, from, v.MaxSeq)
		if err != nil {
			return v, err
		}
		v.Unread = n
	}
	if v.MentionSeq > m.ReadSeq && v.Unread == 0 { // 所指的消息过了保留期被删掉，没有东西可读，这个提示就再也消不掉
		if _, err := s.store.Message(ctx, c.ID, v.MentionSeq); errors.Is(err, ErrNotFound) {
			v.MentionSeq = 0
		} else if err != nil {
			return v, err
		}
	}
	return v, nil
}
