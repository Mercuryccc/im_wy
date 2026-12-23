package notice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 每页条数（docs/api/README.md「分页」）。
const (
	pageDefault = 50
	pageMax     = 200
)

func pageSize(limit int) (int, error) {
	switch {
	case limit == 0:
		return pageDefault, nil
	case limit < 0 || limit > pageMax:
		return 0, invalid(map[string]string{"limit": "out_of_range"})
	}
	return limit, nil
}

// 游标是上一页最后一项的排序键。
func encodeCursor(v any) string { return base64.RawURLEncoding.EncodeToString(marshal(v)) }

func decodeCursor(s string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(raw, v) != nil {
		return invalid(map[string]string{"cursor": "invalid"})
	}
	return nil
}

// page 检查分页参数；公告按 ID 倒序翻页，before 是上一页最后一条的 ID，首页是最大值。多取一条，看还有没有下一页。
func page(limit int, cursor string) (n int, before int64, err error) {
	if n, err = pageSize(limit); err != nil {
		return 0, 0, err
	}
	before = math.MaxInt64
	if cursor != "" {
		err = decodeCursor(cursor, &before)
	}
	return n, before, err
}

// Unread 是本人的未读公告数，工作台的公告角标用。
func (s *Service) Unread(ctx context.Context, userID int64) (int, error) {
	n, err := s.q.CountUnreadNotices(ctx, userID)
	return int(n), err
}

// List 是本人收到的公告（notices.md「GET /api/v1/notices」），不含已撤回的。
func (s *Service) List(ctx context.Context, userID int64, req protocol.NoticeListQuery) (*protocol.NoticeListResponse, error) {
	n, before, err := page(req.Limit, req.Cursor)
	if err != nil {
		return nil, err
	}
	var ids []int64
	switch more := int32(n + 1); req.Filter { //nolint:gosec // 不超过 pageMax 加 1
	case "", protocol.NoticeFilterAll:
		ids, err = s.q.MyNotices(ctx, db.MyNoticesParams{UserID: userID, BeforeID: before, Limit: more})
	case protocol.NoticeFilterUnread:
		ids, err = s.q.MyUnreadNotices(ctx, db.MyUnreadNoticesParams{UserID: userID, BeforeID: before, Limit: more})
	case protocol.NoticeFilterUnacked:
		ids, err = s.q.MyUnackedNotices(ctx, db.MyUnackedNoticesParams{UserID: userID, BeforeID: before, Limit: more})
	default:
		err = invalid(map[string]string{"filter": "invalid"})
	}
	if err != nil {
		return nil, err
	}
	resp := &protocol.NoticeListResponse{Items: []protocol.NoticeSummary{}}
	if len(ids) > n {
		ids = ids[:n]
		resp.NextCursor = encodeCursor(ids[n-1])
	}
	if unread, err := s.q.CountUnreadNotices(ctx, userID); err != nil {
		return nil, err
	} else if unacked, err := s.q.CountUnackedNotices(ctx, userID); err != nil {
		return nil, err
	} else {
		resp.UnreadCount, resp.UnackedCount = int(unread), int(unacked)
	}
	if len(ids) == 0 {
		return resp, nil
	}
	rows, err := s.q.NoticeSummaries(ctx, db.NoticeSummariesParams{UserID: userID, Ids: ids})
	if err != nil {
		return nil, err
	}
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		resp.Items = append(resp.Items, protocol.NoticeSummary{ID: r.ID, Title: r.Title, Summary: r.Summary, Important: r.Important,
			ScopeKind: r.ScopeKind, PublishDept: deptRef(snap, r.PublishDeptID), Publisher: userRef(snap, r.PublisherID),
			PublishedAt: r.PublishedAt.UTC(), AttachmentCount: int(r.Attachments), ReadAt: timePtr(r.ReadAt), AckedAt: timePtr(r.AckedAt)})
	}
	return resp, nil
}

// Published 是本人发布的公告（notices.md「GET /api/v1/notices/published」），含已撤回的。
func (s *Service) Published(ctx context.Context, userID int64, req protocol.NoticePublishedQuery) (*protocol.NoticePublishedResponse, error) {
	p, err := s.publisher(ctx, userID)
	if err != nil {
		return nil, err
	}
	n, before, err := page(req.Limit, req.Cursor)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.PublishedNotices(ctx, db.PublishedNoticesParams{PublisherID: userID, BeforeID: before, Limit: int32(n + 1)}) //nolint:gosec // 不超过 pageMax 加 1
	if err != nil {
		return nil, err
	}
	resp := &protocol.NoticePublishedResponse{Items: []protocol.NoticePublishedItem{}}
	if len(rows) > n {
		rows = rows[:n]
		resp.NextCursor = encodeCursor(rows[n-1].ID)
	}
	if len(rows) == 0 {
		return resp, nil
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	counts, err := s.q.NoticeReadCounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]db.NoticeReadCountsRow, len(counts))
	for _, c := range counts {
		byID[c.AnnID] = c
	}
	for _, r := range rows {
		resp.Items = append(resp.Items, protocol.NoticePublishedItem{ID: r.ID, Title: r.Title, Important: r.Important, ScopeKind: r.ScopeKind,
			PublishDept: deptRef(p.snap, r.PublishDeptID), PublishedAt: r.PublishedAt.UTC(), RecalledAt: timePtr(r.RecalledAt),
			RecipientCount: int(r.RecipientCount), ReadCount: int(byID[r.ID].ReadCount), AckedCount: int(byID[r.ID].AckedCount)})
	}
	return resp, nil
}
