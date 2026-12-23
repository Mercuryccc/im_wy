package notice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	maxDrafts     = 20
	auditMergeTTL = 10 * time.Minute // 同一草稿 10 分钟内的多次保存只记一条操作日志
	auditMergeKey = "notice:draft_save:"
)

func errNoDraft() error { return errNotFound("草稿不存在，可能已经发布或删除") }

// Drafts 是本人的草稿（notices.md「草稿」）：只有起草人能看到，系统管理员也看不到别人的。
func (s *Service) Drafts(ctx context.Context, userID int64) (*protocol.NoticeDraftListResponse, error) {
	if _, err := s.publisher(ctx, userID); err != nil {
		return nil, err
	}
	rows, err := s.q.NoticeDrafts(ctx, userID)
	if err != nil {
		return nil, err
	}
	resp := &protocol.NoticeDraftListResponse{Items: make([]protocol.NoticeDraftSummary, len(rows))}
	for i, d := range rows {
		sc, err := draftScope(d.Scope)
		if err != nil {
			return nil, err
		}
		ids, err := fileIDs(d.Attachments)
		if err != nil {
			return nil, err
		}
		it := protocol.NoticeDraftSummary{ID: d.ID, Title: d.Title, Summary: summaryOf(plainText(d.Body, "")), Important: d.Important,
			AttachmentCount: len(ids), UpdatedAt: d.UpdatedAt.UTC()}
		if sc != nil {
			it.ScopeKind = sc.Kind
		}
		resp.Items[i] = it
	}
	return resp, nil
}

// Draft 是一份草稿的内容。
func (s *Service) Draft(ctx context.Context, userID, id int64) (*protocol.NoticeDraft, error) {
	p, err := s.publisher(ctx, userID)
	if err != nil {
		return nil, err
	}
	d, err := s.q.GetNoticeDraft(ctx, db.GetNoticeDraftParams{ID: id, AuthorID: userID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNoDraft()
	} else if err != nil {
		return nil, err
	}
	return draftView(ctx, s.q, p, d)
}

// SaveDraft 新建草稿（id 为 0）或整体替换草稿 id。
func (s *Service) SaveDraft(ctx context.Context, a Actor, id int64, req protocol.NoticeDraftSaveRequest) (*protocol.NoticeDraft, error) {
	p, err := s.publisher(ctx, a.UserID)
	if err != nil {
		return nil, err
	}
	if id != 0 { // 草稿不在时先回 not_found，不检查内容
		if _, err := s.Draft(ctx, a.UserID, id); err != nil {
			return nil, err
		}
	}
	c, err := s.check(ctx, p, req, false)
	if err != nil {
		return nil, err
	}
	created, now := id == 0, s.now()
	var out *protocol.NoticeDraft
	err = s.inTx(ctx, func(_ *sql.Tx, q *db.Queries) error {
		var have []int64
		if created {
			if err := q.LockNoticeAuthor(ctx, a.UserID); err != nil {
				return err
			}
			if n, err := q.CountNoticeDrafts(ctx, a.UserID); err != nil {
				return err
			} else if n >= maxDrafts {
				return fail(http.StatusConflict, protocol.CodeConflict, fmt.Sprintf("最多保存 %d 份草稿，请先发布或删除一些", maxDrafts),
					map[string]any{"limit": maxDrafts})
			}
		} else if have, err = lockDraft(ctx, q, a.UserID, id); err != nil {
			return err
		}
		ids, err := attach(ctx, q, a.UserID, 0, c.files, have, now)
		if err != nil {
			return err
		}
		if err := release(ctx, q, have, ids); err != nil {
			return err
		}
		files, scope := marshal(ids), marshal(c.scope)
		if created {
			id, err = q.InsertNoticeDraft(ctx, db.InsertNoticeDraftParams{AuthorID: a.UserID, Title: c.title, Body: c.body, Attachments: files,
				Scope: scope, Important: c.important, PublishDeptID: c.dept, CreatedAt: now, UpdatedAt: now})
		} else {
			err = q.UpdateNoticeDraft(ctx, db.UpdateNoticeDraftParams{Title: c.title, Body: c.body, Attachments: files, Scope: scope,
				Important: c.important, PublishDeptID: c.dept, UpdatedAt: now, ID: id})
		}
		if err != nil {
			return err
		}
		d, err := q.GetNoticeDraft(ctx, db.GetNoticeDraftParams{ID: id, AuthorID: a.UserID})
		if err != nil {
			return err
		}
		out, err = draftView(ctx, q, p, d)
		return err
	})
	if err != nil {
		return nil, err
	}
	if s.kv != nil { // Redis 不可用时照记
		if first, err := s.kv.SetNX(ctx, auditMergeKey+strconv.FormatInt(id, 10), "1", auditMergeTTL); err == nil && !first {
			return out, nil
		}
	}
	s.record(ctx, a, "notice.draft_save", "notice_draft", id, c.title, "保存公告草稿", map[string]any{"draft_id": id, "title": c.title, "created": created})
	return out, nil
}

// DeleteDraft 删除草稿；不存在、不是本人的当作已经删了。
func (s *Service) DeleteDraft(ctx context.Context, a Actor, id int64) error {
	if _, err := s.publisher(ctx, a.UserID); err != nil {
		return err
	}
	var d db.AnnouncementDraft
	err := s.inTx(ctx, func(_ *sql.Tx, q *db.Queries) error {
		var err error
		if d, err = q.LockNoticeDraft(ctx, db.LockNoticeDraftParams{ID: id, AuthorID: a.UserID}); err != nil {
			return err
		}
		return dropDraft(ctx, q, d)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err == nil {
		s.record(ctx, a, "notice.draft_delete", "notice_draft", id, d.Title, "删除公告草稿", map[string]any{"draft_id": id, "title": d.Title})
	}
	return err
}

// dropDraft 删除草稿，没发布的附件之后按无人引用清理。
func dropDraft(ctx context.Context, q *db.Queries, d db.AnnouncementDraft) error {
	ids, err := fileIDs(d.Attachments)
	if err != nil {
		return err
	}
	if err := release(ctx, q, ids, nil); err != nil {
		return err
	}
	return q.DeleteNoticeDraft(ctx, d.ID)
}

// lockDraft 锁住本人的草稿，返回它现有的附件。
func lockDraft(ctx context.Context, q *db.Queries, userID, id int64) ([]int64, error) {
	d, err := q.LockNoticeDraft(ctx, db.LockNoticeDraftParams{ID: id, AuthorID: userID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNoDraft()
	} else if err != nil {
		return nil, err
	}
	return fileIDs(d.Attachments)
}

// release 把 have 里不再用（不在 keep 里）的草稿附件改回没用掉。
func release(ctx context.Context, q *db.Queries, have, keep []int64) error {
	gone := slices.DeleteFunc(slices.Clone(have), func(id int64) bool { return slices.Contains(keep, id) })
	if len(gone) == 0 {
		return nil
	}
	return q.ReleaseNoticeFiles(ctx, gone)
}

// draftScope 是草稿里选的范围，没选时为 nil。
func draftScope(raw json.RawMessage) (sc *protocol.NoticeScope, err error) {
	err = json.Unmarshal(raw, &sc)
	return sc, err
}

func draftView(ctx context.Context, q *db.Queries, p *publisher, d db.AnnouncementDraft) (*protocol.NoticeDraft, error) {
	out := &protocol.NoticeDraft{ID: d.ID, Title: d.Title, BodyHTML: d.Body, Important: d.Important, CreatedAt: d.CreatedAt.UTC(), UpdatedAt: d.UpdatedAt.UTC()}
	sc, err := draftScope(d.Scope)
	if err != nil {
		return nil, err
	}
	if sc != nil {
		out.Scope = scopeDetail(p.snap, *sc)
	}
	if d.PublishDeptID != 0 {
		ref := deptRef(p.snap, d.PublishDeptID)
		out.PublishDept = &ref
	}
	out.Attachments, err = attachments(ctx, q, d.Attachments)
	return out, err
}

// record 写一条公告（kind 为 notice）或草稿（notice_draft）的操作日志，摘要是“what“标题””；不带正文。
func (s *Service) record(ctx context.Context, a Actor, action, kind string, id int64, title, what string, detail map[string]any) {
	s.auditor.Record(ctx, auth.AuditEntry{Action: action, ActorID: a.UserID, Target: kind + ":" + strconv.FormatInt(id, 10), TargetLabel: title,
		Summary: what + "“" + title + "”", IP: a.IP, Detail: detail})
}
