package im

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// 提醒未读和会话文件（docs/api/http/convs.md「POST …/messages/{msg_id}/remind」「GET …/files」，docs/api/ws.md「msg_remind」）。

const (
	remindWindow = 3 * 24 * time.Hour // 只能提醒 3 天内的消息
	filesDefault = 50                 // 会话文件每页默认 50 条
	filesMax     = 200                // 会话文件每页最多 200 条
)

// limitRemind 是同一条消息 30 分钟只能提醒一次。
var limitRemind = kv.Limit{Count: 1, Per: 30 * time.Minute}

// Remind 提醒还没读这条消息的人：只有发送者能提醒，限群聊、3 天内、不是 system 也没撤回的消息。
// 未读的人是在会话中、joined_seq 和 read_seq 都小于这条消息的序号、不是发送者、没有停用的成员，再按 user_ids 筛。
// 没有要提醒的人时直接返回，不计入 30 分钟；只推给在线的终端，不产生聊天消息。
func (s *Service) Remind(ctx context.Context, userID, convID int64, msgID string, req protocol.MsgRemindRequest) (*protocol.MsgRemindResponse, error) {
	id, ok := ParseMsgID(msgID)
	if !ok {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "消息不存在", nil)
	}
	conv, me, err := s.activeMember(ctx, convID, userID)
	if err != nil {
		return nil, err
	}
	if conv.Type != protocol.ConvTypeGroup {
		return nil, invalid("conv_id", "not_group")
	}
	m, err := s.store.MessageByID(ctx, id)
	if errors.Is(err, ErrNotFound) || err == nil && (m.ConvID != conv.ID || !visible(me, m.Seq)) {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "消息不存在", nil)
	}
	switch {
	case err != nil:
		return nil, err
	case m.Kind == protocol.MsgKindSystem:
		return nil, invalid("msg_id", "system")
	case m.RecalledAt != nil:
		return nil, invalid("msg_id", "recalled")
	case m.SenderKind != protocol.SenderUser || m.SenderID != userID:
		return nil, errForbidden("只能提醒自己发的消息")
	case s.now().Sub(time.UnixMilli(m.HLC>>16)) > remindWindow:
		return nil, fail(http.StatusForbidden, protocol.CodeConvRemindExpired, "只能提醒 3 天内的消息",
			map[string]any{"limit_seconds": int64(remindWindow / time.Second)})
	}

	reads, err := s.store.MemberReads(ctx, conv.ID)
	if err != nil {
		return nil, err
	}
	var targets []int64
	for _, r := range reads {
		if r.JoinedSeq < m.Seq && r.ReadSeq < m.Seq && r.UserID != userID && (len(req.UserIDs) == 0 || slices.Contains(req.UserIDs, r.UserID)) {
			targets = append(targets, r.UserID)
		}
	}
	people, err := s.dir.Users(ctx, append(slices.Clone(targets), userID))
	if err != nil {
		return nil, err
	}
	targets = slices.DeleteFunc(targets, func(u int64) bool { p, ok := people[u]; return !ok || p.Disabled })
	if len(targets) == 0 {
		return &protocol.MsgRemindResponse{UserIDs: []int64{}}, nil
	}
	if err := s.rateLimit(ctx, "msg.remind", m.ID.String(), limitRemind, "这条消息 30 分钟内已经提醒过"); err != nil {
		return nil, err
	}
	n := s.pusher.Push(targets, protocol.FrameEventPush, protocol.MsgRemindEvent{Kind: protocol.EventMsgRemind, ConvID: conv.ID,
		MsgID: m.ID.String(), Seq: m.Seq, Sender: protocol.UserRef{ID: userID, DisplayName: people[userID].Name}, Summary: summary(m)}, nil)
	return &protocol.MsgRemindResponse{UserIDs: targets, OnlineCount: n}, nil
}

// Files 返回会话里本人可见范围内、没有撤回的文件消息，按时间倒序；游标是上一页最后一条的序号。
func (s *Service) Files(ctx context.Context, userID, convID int64, q protocol.ConvFilesQuery) (*protocol.ConvFilesResponse, error) {
	if q.Limit < 0 || q.Limit > filesMax {
		return nil, invalid("limit", "invalid")
	}
	before, err := strconv.ParseInt(q.Cursor, 10, 64)
	if q.Cursor != "" && (err != nil || before <= 0) {
		return nil, invalid("cursor", "invalid")
	}
	conv, me, err := s.membership(ctx, convID, userID)
	if err != nil {
		return nil, err
	}
	if upper := visibleMax(conv, me) + 1; before == 0 || before > upper {
		before = upper
	}
	limit := q.Limit
	if limit == 0 {
		limit = filesDefault
	}
	rows, err := s.store.FileMessages(ctx, conv.ID, me.JoinedSeq, before, limit+1)
	if err != nil {
		return nil, err
	}
	resp := &protocol.ConvFilesResponse{Items: []protocol.ConvFileItem{}}
	if len(rows) > limit {
		rows = rows[:limit]
		resp.NextCursor = strconv.FormatInt(rows[limit-1].Seq, 10)
	}
	for _, r := range rows {
		var c protocol.FileContent
		if err := json.Unmarshal(r.Content, &c); err != nil {
			return nil, err
		}
		var mid MsgID
		copy(mid[:], r.ID)
		resp.Items = append(resp.Items, protocol.ConvFileItem{MsgID: mid.String(), Seq: r.Seq, SenderKind: r.SenderKind,
			SenderID: r.SenderID, File: c.File, CreatedAt: r.CreatedAt.UTC()})
	}
	return resp, nil
}
