package notice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

const remindEvery = time.Hour // 同一条公告 1 小时内只能提醒一次

// lockOwn 锁住本人发布的公告；不是本人发布的为 not_found，已撤回的为 notice_recalled。
func lockOwn(ctx context.Context, q *db.Queries, userID, id int64) (db.Announcement, error) {
	n, err := q.LockNotice(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows) || err == nil && (n.PublisherID != userID || n.Status != statusDone):
		return n, errNoNotice()
	case err == nil && n.RecalledAt.Valid:
		return n, errRecalled()
	}
	return n, err
}

// Remind 提醒此刻未读的人（notices.md「POST /api/v1/notices/{notice_id}/remind」），由“公告助手”发卡片。
// 没有未读的人时不算提醒过。
func (s *Service) Remind(ctx context.Context, a Actor, id int64) (*protocol.NoticeRemindResponse, error) {
	resp := &protocol.NoticeRemindResponse{RemindedAt: s.now()}
	var title string
	err := s.inTx(ctx, func(_ *sql.Tx, q *db.Queries) error {
		n, err := lockOwn(ctx, q, a.UserID, id)
		if err != nil {
			return err
		}
		title = n.Title
		if wait := n.RemindedAt.Time.Add(remindEvery).Sub(resp.RemindedAt); n.RemindedAt.Valid && wait > 0 {
			return fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "1 小时内已经提醒过",
				map[string]any{"last_reminded_at": n.RemindedAt.Time.UTC(), "retry_after": int(math.Ceil(wait.Seconds()))})
		}
		users, err := q.UnreadRecipients(ctx, id)
		if err != nil || len(users) == 0 {
			return err
		}
		if err := enqueueCards(ctx, q, a.Server, id, users, true, resp.RemindedAt); err != nil {
			return err
		}
		resp.RemindedCount = len(users)
		return q.SetNoticeReminded(ctx, db.SetNoticeRemindedParams{RemindedAt: sql.NullTime{Time: resp.RemindedAt, Valid: true}, ID: id})
	})
	if err != nil {
		return nil, err
	}
	if resp.RemindedCount > 0 {
		s.record(ctx, a, "notice.remind", "notice", id, title, fmt.Sprintf("提醒 %d 个未读的人看公告", resp.RemindedCount), map[string]any{"notice_id": id, "count": resp.RemindedCount})
	}
	return resp, nil
}

// Recall 撤回公告（notices.md「POST /api/v1/notices/{notice_id}/recall」），没有时限。提交后接收人在列表、详情里都看不到，
// 附件也不能再下载；已读记录保留，统计停在撤回时刻。“公告助手”发过的卡片由 im-worker 一并撤回。
func (s *Service) Recall(ctx context.Context, a Actor, id int64) (*protocol.NoticeDetail, error) {
	var title string
	var read int64
	err := s.inTx(ctx, func(_ *sql.Tx, q *db.Queries) error {
		n, err := lockOwn(ctx, q, a.UserID, id)
		if err != nil {
			return err
		}
		title = n.Title
		if err := q.SetNoticeRecalled(ctx, db.SetNoticeRecalledParams{RecalledAt: sql.NullTime{Time: s.now(), Valid: true}, ID: id}); err != nil {
			return err
		}
		if err := s.onChange(ctx, q, id); err != nil {
			return err
		}
		if _, err := task.EnqueueTo(ctx, q, KindRecallCards, recallJob{Notice: id}, s.now()); err != nil {
			return err
		}
		counts, err := q.NoticeReadCounts(ctx, []int64{id})
		if len(counts) > 0 {
			read = counts[0].ReadCount
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	s.record(ctx, a, "notice.recall", "notice", id, title, "撤回公告", map[string]any{"notice_id": id, "title": title, "read_count": read})
	if users, err := s.q.NoticeRecipientIDs(ctx, id); err != nil { // 已经撤回了，没推到的在客户端下次取列表时去掉
		s.log.WarnContext(ctx, "取接收人失败，没有推送 notice_recalled", "notice_id", id, "err", err)
	} else {
		s.push(users, protocol.NoticeRecalledEvent{Kind: protocol.EventNoticeRecalled, NoticeID: id})
	}
	return s.Notice(ctx, a.UserID, id)
}
