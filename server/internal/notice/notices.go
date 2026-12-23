package notice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

func errNoNotice() error { return errNotFound("公告不存在，或你不在接收范围内") }

func errRecalled() error {
	return fail(http.StatusGone, protocol.CodeNoticeRecalled, "公告已撤回", nil)
}

// Notice 是公告详情（notices.md「GET /api/v1/notices/{notice_id}」）：接收人在撤回后得到 notice_recalled，发布人一直能看，
// 并带完整的发布范围；其他人（含系统管理员）一律 not_found。
func (s *Service) Notice(ctx context.Context, userID, id int64) (*protocol.NoticeDetail, error) {
	n, err := s.q.GetNotice(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNoNotice()
	} else if err != nil {
		return nil, err
	}
	me, err := s.q.NoticeRecipient(ctx, db.NoticeRecipientParams{AnnID: id, UserID: userID})
	recipient, mine := err == nil, n.PublisherID == userID
	switch {
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return nil, err
	case !recipient && !mine:
		return nil, errNoNotice()
	case !mine && n.RecalledAt.Valid:
		return nil, errRecalled()
	}
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := &protocol.NoticeDetail{ID: n.ID, Title: n.Title, Summary: n.Summary, BodyHTML: n.Body, Important: n.Important, ScopeKind: n.ScopeKind,
		RecipientCount: int(n.RecipientCount), PublishDept: deptRef(snap, n.PublishDeptID), Publisher: userRef(snap, n.PublisherID),
		PublishedAt: n.PublishedAt.UTC(), IsRecipient: recipient, ReadAt: timePtr(me.ReadAt), AckedAt: timePtr(me.AckedAt), PublishedByMe: mine}
	if mine {
		var sc protocol.NoticeScope
		if err := json.Unmarshal(n.Scope, &sc); err != nil {
			return nil, err
		}
		out.RecalledAt, out.Scope = timePtr(n.RecalledAt), scopeDetail(snap, sc)
	}
	out.Attachments, err = attachments(ctx, s.q, n.Attachments)
	return out, err
}

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	at := t.Time.UTC()
	return &at
}
