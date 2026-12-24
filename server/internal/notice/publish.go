package notice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"im/server/internal/db"
	"im/server/internal/kv"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

const (
	maxRequestID  = 64
	batchSize     = 500 // 写接收人每批的人数，每批单独提交
	finishTimeout = time.Minute
	statusDone    = "published"
)

var limitPublish = kv.Limit{Count: 5, Per: time.Minute} // 发布：每人每分钟 5 条

// Publish 发布公告（notices.md「POST /api/v1/notices」）。先写公告和附件，状态是 publishing，谁都看不到；再由 finish 写接收人、
// 改为 published。同一发布人用同一个 request_id 重试时，已经发布的返回第一次的结果，中途断开的接着做完。
func (s *Service) Publish(ctx context.Context, a Actor, req protocol.NoticeCreateRequest) (*protocol.NoticeDetail, error) {
	p, err := s.publisher(ctx, a.UserID)
	if err != nil {
		return nil, err
	}
	if len(req.RequestID) > maxRequestID {
		return nil, invalid(map[string]string{"request_id": "too_long"})
	}
	reqID := sql.NullString{String: req.RequestID, Valid: req.RequestID != ""}
	if reqID.Valid {
		id, err := s.q.NoticeByRequest(ctx, db.NoticeByRequestParams{PublisherID: a.UserID, RequestID: reqID})
		if err == nil {
			return s.finish(ctx, a, p, id, req.DraftID)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	c, err := s.check(ctx, p, protocol.NoticeDraftSaveRequest{Title: req.Title, BodyHTML: req.BodyHTML, Important: req.Important,
		Scope: &req.Scope, PublishDeptID: req.PublishDeptID, AttachmentFileIDs: req.AttachmentFileIDs}, true)
	if err != nil {
		return nil, err
	}
	if len(expand(p.snap, *c.scope)) == 0 {
		return nil, invalid(map[string]string{"scope": "no_recipients"})
	}
	if err := s.rateLimit(ctx, a.UserID); err != nil {
		return nil, err
	}
	var id int64
	now := s.now()
	err = s.inTx(ctx, func(_ *sql.Tx, q *db.Queries) error {
		if req.DraftID != 0 {
			if _, err := lockDraft(ctx, q, a.UserID, req.DraftID); err != nil {
				return err
			}
		}
		if id, err = q.InsertNotice(ctx, db.InsertNoticeParams{Title: c.title, Summary: summaryOf(c.plain), Body: c.body, Scope: marshal(c.scope),
			ScopeKind: c.scope.Kind, Important: c.important, PublisherID: a.UserID, PublishDeptID: c.dept, RequestID: reqID, PublishedAt: now}); err != nil {
			return err
		}
		ids, err := attach(ctx, q, a.UserID, id, c.files, nil, now)
		if err != nil {
			return err
		}
		return q.SetNoticeAttachments(ctx, db.SetNoticeAttachmentsParams{Attachments: marshal(ids), ID: id})
	})
	if reqID.Valid && mysql.IsDuplicateKey(err) { // 同时提交了两次
		id, err = s.q.NoticeByRequest(ctx, db.NoticeByRequestParams{PublisherID: a.UserID, RequestID: reqID})
	}
	if err != nil {
		return nil, err
	}
	return s.finish(ctx, a, p, id, req.DraftID)
}

// finish 写接收人并改为已发布；已经发布过的直接返回。全程锁住公告这一行（发布前没有别人用它），重复提交的在这里排队；
// 接收人每批单独提交，不占着大量行锁。客户端断开后照常做完。
func (s *Service) finish(ctx context.Context, a Actor, p *publisher, id, draftID int64) (*protocol.NoticeDetail, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer cancel()
	select {
	case s.publishing <- struct{}{}:
		defer func() { <-s.publishing }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var n db.Announcement
	var users []int64
	err := s.inTx(ctx, func(_ *sql.Tx, q *db.Queries) error {
		var err error
		if n, err = q.LockNotice(ctx, id); err != nil || n.Status == statusDone {
			return err
		}
		if users, err = s.writeRecipients(ctx, p, &n); err != nil {
			return err
		}
		if err := q.MarkNoticePublished(ctx, db.MarkNoticePublishedParams{RecipientCount: n.RecipientCount, ID: id}); err != nil {
			return err
		}
		if err := s.onChange(ctx, q, id); err != nil {
			return err
		}
		if err := enqueueCards(ctx, q, a.Server, id, users, false, n.PublishedAt.UTC()); err != nil {
			return err
		}
		if draftID == 0 {
			return nil
		}
		d, err := q.LockNoticeDraft(ctx, db.LockNoticeDraftParams{ID: draftID, AuthorID: a.UserID})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		return dropDraft(ctx, q, d)
	})
	if err != nil {
		return nil, err
	}
	if users != nil {
		s.published(ctx, a, p, n, users, draftID)
	}
	return s.Notice(ctx, a.UserID, id)
}

// writeRecipients 按保存的范围展开，分批写接收人；先清掉上次中途断开留下的。
func (s *Service) writeRecipients(ctx context.Context, p *publisher, n *db.Announcement) ([]int64, error) {
	for {
		gone, err := s.q.ClearNoticeRecipients(ctx, db.ClearNoticeRecipientsParams{AnnID: n.ID, Limit: batchSize})
		if err != nil {
			return nil, err
		} else if gone < batchSize {
			break
		}
	}
	var sc protocol.NoticeScope
	if err := json.Unmarshal(n.Scope, &sc); err != nil {
		return nil, err
	}
	n.RecipientCount = 0
	users := expand(p.snap, sc)
	for part := range slices.Chunk(users, batchSize) {
		added, err := s.q.InsertNoticeRecipients(ctx, db.InsertNoticeRecipientsParams{AnnID: n.ID, NeedAck: n.Important, UserIds: part})
		if err != nil {
			return nil, err
		}
		n.RecipientCount += int32(added) //nolint:gosec // 每批不超过 batchSize
	}
	return users, nil
}

// published 在发布提交后写操作日志、推给接收人的在线终端。
func (s *Service) published(ctx context.Context, a Actor, p *publisher, n db.Announcement, users []int64, draftID int64) {
	detail := map[string]any{"notice_id": n.ID, "title": n.Title, "important": n.Important, "scope_kind": n.ScopeKind,
		"recipient_count": n.RecipientCount, "publish_dept_id": n.PublishDeptID}
	if draftID != 0 {
		detail["draft_id"] = draftID
	}
	s.record(ctx, a, "notice.publish", "notice", n.ID, n.Title, "发布公告", detail)
	files, err := fileIDs(n.Attachments)
	if err != nil {
		s.log.WarnContext(ctx, "公告的附件列表不对", "notice_id", n.ID, "err", err)
	}
	s.push(users, protocol.NoticeNewEvent{Kind: protocol.EventNoticeNew, Notice: protocol.NoticeSummary{ID: n.ID, Title: n.Title,
		Summary: n.Summary, Important: n.Important, ScopeKind: n.ScopeKind, PublishDept: deptRef(p.snap, n.PublishDeptID),
		Publisher: userRef(p.snap, n.PublisherID), PublishedAt: n.PublishedAt.UTC(), AttachmentCount: len(files)}})
}

func (s *Service) push(users []int64, event any) {
	if s.pusher != nil {
		s.pusher.Push(users, protocol.FrameEventPush, event, nil)
	}
}

// rateLimit 限制每人发布的频率；Redis 出错时放行。
func (s *Service) rateLimit(ctx context.Context, userID int64) error {
	if s.limiter == nil {
		return nil
	}
	ok, wait, err := s.limiter.Allow(ctx, "notice.publish", strconv.FormatInt(userID, 10), limitPublish, s.now())
	if err != nil {
		s.log.WarnContext(ctx, "限频出错，放行", "name", "notice.publish", "err", err)
		return nil
	} else if ok {
		return nil
	}
	return fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "发布太频繁，请稍后再试",
		map[string]any{"retry_after": max(1, int(math.Ceil(wait.Seconds())))})
}
