package notice

import (
	"context"
	"database/sql"
	"errors"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// Read 标记已读；ack 时点“已阅”，没读的同时记为已读（notices.md「read」「ack」）。都保留第一次的时间。
// 状态有变化时推 notice_state 给本人的其他终端。
func (s *Service) Read(ctx context.Context, a Actor, id int64, ack bool) (*protocol.NoticeReadResponse, error) {
	var me db.LockNoticeRecipientRow
	changed := false
	err := s.inTx(ctx, func(_ *sql.Tx, q *db.Queries) error {
		n, err := q.ShareNotice(ctx, id)
		if err == nil {
			me, err = q.LockNoticeRecipient(ctx, db.LockNoticeRecipientParams{AnnID: id, UserID: a.UserID})
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return errNoNotice()
		case err != nil:
			return err
		case n.RecalledAt.Valid:
			return errRecalled()
		case ack && !n.Important:
			return invalid(map[string]string{"notice_id": "not_important"})
		}
		now := sql.NullTime{Time: s.now(), Valid: true}
		if !me.ReadAt.Valid {
			me.ReadAt, changed = now, true
		}
		if ack && !me.AckedAt.Valid {
			me.AckedAt, changed = now, true
		}
		if !changed {
			return nil
		}
		return q.MarkNoticeRead(ctx, db.MarkNoticeReadParams{ReadAt: me.ReadAt, AckedAt: me.AckedAt,
			NeedAck: n.Important && !me.AckedAt.Valid, AnnID: id, UserID: a.UserID})
	})
	if err != nil {
		return nil, err
	}
	resp := &protocol.NoticeReadResponse{ReadAt: me.ReadAt.Time.UTC(), AckedAt: timePtr(me.AckedAt)}
	if changed && s.pusher != nil {
		s.pusher.PushOthers(a.UserID, a.DeviceID, protocol.FrameEventPush, protocol.NoticeStateEvent{Kind: protocol.EventNoticeState,
			NoticeID: id, ReadAt: &resp.ReadAt, AckedAt: resp.AckedAt})
	}
	return resp, nil
}
