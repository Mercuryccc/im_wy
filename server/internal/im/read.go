package im

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

// 已读（docs/api/ws.md「read.mark」「read.push」「conv.watch」，docs/api/http/convs.md「GET /api/v1/convs/{conv_id}/reads」）。
// 已读是成员表里的指针 read_seq，只增不减；不建回执表，客户端用全部成员的 read_seq 自己算已读人数。

// ReadPushWindow 是成员已读变化的合并窗口：打开会话的终端每 2 秒最多收到一次 read.push 的 members。
const ReadPushWindow = 2 * time.Second

func (s *Service) handleReadMark(ctx context.Context, c *gateway.Conn, d json.RawMessage) (any, error) {
	var req struct {
		ConvID  int64  `json:"conv_id"`
		ReadSeq *int64 `json:"read_seq"` // 区分没传和 0
	}
	if json.Unmarshal(d, &req) != nil {
		return nil, invalid("d", "invalid")
	}
	if req.ReadSeq == nil {
		return nil, invalid("read_seq", "required")
	}
	return s.ReadMark(ctx, c.Identity().UserID, protocol.ReadMarkRequest{ConvID: req.ConvID, ReadSeq: *req.ReadSeq}, c)
}

// ReadMark 记下本人在会话里已读到的序号：只增不减，超过本人可见的最大序号时按最大序号记；已离开的会话也能记。
// 有变化时立即推给本人的其他终端（不推给 from）；在会话中的成员再合并进打开该会话的终端的成员已读推送。
func (s *Service) ReadMark(ctx context.Context, userID int64, req protocol.ReadMarkRequest, from *gateway.Conn) (*protocol.ReadMarkResponse, error) {
	switch {
	case req.ConvID <= 0:
		return nil, invalid("conv_id", "required")
	case req.ReadSeq < 0:
		return nil, invalid("read_seq", "invalid")
	}
	conv, me, err := s.membership(ctx, req.ConvID, userID)
	if err != nil {
		return nil, err
	}
	changed, err := s.store.MarkRead(ctx, conv.ID, userID, min(req.ReadSeq, visibleMax(conv, me)))
	if err != nil {
		return nil, err
	}
	if me, err = s.store.Member(ctx, conv.ID, userID); err != nil { // 取并发上报后的值
		return nil, err
	}
	resp := &protocol.ReadMarkResponse{ReadSeq: me.ReadSeq, MaxSeq: max(me.ReadSeq, visibleMax(conv, me))}
	if from := max(me.ReadSeq, me.JoinedSeq); resp.MaxSeq > from {
		if resp.Unread, err = s.store.CountUnread(ctx, conv.ID, userID, from, resp.MaxSeq); err != nil {
			return nil, err
		}
	}
	if changed {
		s.pusher.Push([]int64{userID}, protocol.FrameReadPush, protocol.ReadPush{ConvID: conv.ID,
			Self: &protocol.ReadSelf{ReadSeq: resp.ReadSeq, Unread: resp.Unread, MaxSeq: resp.MaxSeq}}, from)
		if me.Status == protocol.ConvStatusActive {
			s.reads.add(conv.ID, userID, me.ReadSeq)
		}
	}
	return resp, nil
}

func (s *Service) handleConvWatch(ctx context.Context, c *gateway.Conn, d json.RawMessage) (any, error) {
	var req protocol.ConvWatchRequest
	if json.Unmarshal(d, &req) != nil {
		return nil, invalid("d", "invalid")
	}
	if req.ConvID == nil {
		return nil, invalid("conv_id", "required")
	}
	if err := s.CanWatch(ctx, c.Identity().UserID, *req.ConvID); err != nil {
		return nil, err
	}
	c.Watch(*req.ConvID)
	return struct{}{}, nil
}

// CanWatch 检查本人能不能用 conv.watch 打开这个会话：0（不再看）总是可以，其他要在会话中。
func (s *Service) CanWatch(ctx context.Context, userID, convID int64) error {
	if convID < 0 {
		return invalid("conv_id", "invalid")
	}
	if convID == 0 {
		return nil
	}
	_, _, err := s.activeMember(ctx, convID, userID)
	return err
}

// activeMember 返回会话和本人的成员记录：从没加入过时 not_found，已退出、被移出、群已解散时 not_member。
func (s *Service) activeMember(ctx context.Context, convID, userID int64) (Conv, Member, error) {
	conv, me, err := s.membership(ctx, convID, userID)
	if err == nil && me.Status != protocol.ConvStatusActive {
		err = errNotMember(me.Status)
	}
	return conv, me, err
}

// Reads 返回在会话中的成员的已读位置；只有在会话中的成员能取。
func (s *Service) Reads(ctx context.Context, userID, convID int64) (*protocol.ConvReadsResponse, error) {
	if _, _, err := s.activeMember(ctx, convID, userID); err != nil {
		return nil, err
	}
	items, err := s.store.MemberReads(ctx, convID)
	if err != nil {
		return nil, err
	}
	return &protocol.ConvReadsResponse{Items: items}, nil
}

// readBatch 把成员已读变化按会话合并：会话的第一个变化开始计时，窗口结束时一次推出。
type readBatch struct {
	mu      sync.Mutex
	window  time.Duration
	pending map[int64]map[int64]int64 // 会话 → 用户 → 已读序号
	flush   func(convID int64, reads map[int64]int64)
}

func (b *readBatch) add(convID, userID, seq int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.pending[convID]
	if m == nil {
		m = map[int64]int64{}
		b.pending[convID] = m
		time.AfterFunc(b.window, func() {
			b.mu.Lock()
			reads := b.pending[convID]
			delete(b.pending, convID)
			b.mu.Unlock()
			b.flush(convID, reads)
		})
	}
	m[userID] = max(m[userID], seq)
}

// pushMemberReads 把一个会话合并后的成员已读变化推给打开它的终端：不含收件人本人的变化，
// 收件人已不在会话中时不推（conv.watch 只在声明时检查成员身份）。
func (s *Service) pushMemberReads(convID int64, reads map[int64]int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	active, err := s.store.ActiveMembers(ctx, convID)
	if err != nil {
		s.log.Warn("取会话成员失败，本次成员已读变化不推送", "conv_id", convID, "err", err)
		return
	}
	all := make([]protocol.ReadMember, 0, len(reads))
	for uid, seq := range reads {
		all = append(all, protocol.ReadMember{UserID: uid, ReadSeq: seq})
	}
	slices.SortFunc(all, func(a, b protocol.ReadMember) int { return cmp.Compare(a.UserID, b.UserID) })
	s.pusher.PushWatchers(convID, protocol.FrameReadPush, func(uid int64) (any, bool) {
		if _, ok := slices.BinarySearch(active, uid); !ok {
			return nil, false
		}
		members := all
		if _, mine := reads[uid]; mine {
			members = slices.DeleteFunc(slices.Clone(all), func(m protocol.ReadMember) bool { return m.UserID == uid })
		}
		return protocol.ReadPush{ConvID: convID, Members: members}, len(members) > 0
	})
}
