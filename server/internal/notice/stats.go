package notice

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

const (
	statsUsers = 6 // 阅读统计里每个部门列出的人数
	noDeptName = "未分配部门"
)

// own 取本人发布的公告；不是本人发布的一律 not_found，系统管理员也一样。
func (s *Service) own(ctx context.Context, userID, id int64) (db.Announcement, error) {
	n, err := s.q.GetNotice(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && n.PublisherID != userID {
		err = errNoNotice()
	}
	return n, err
}

// reader 是一个接收人和排序要用的部门、姓名拼音。
type reader struct {
	db.NoticeRecipientsRow
	dept   int64 // 主部门；没有为 0
	rank   int   // 主部门在部门树里的位置，没有主部门的在最后
	pinyin string
}

// readers 返回公告的全部接收人，主部门按现在的组织数据。
func (s *Service) readers(ctx context.Context, snap *org.Snapshot, id int64) ([]reader, error) {
	rows, err := s.q.NoticeRecipients(ctx, id)
	if err != nil {
		return nil, err
	}
	ranks := map[int64]int{0: math.MaxInt}
	for i, d := range snap.LiveDepts() {
		ranks[d] = i
	}
	out := make([]reader, len(rows))
	for i, r := range rows {
		dept := primaryDept(snap, r.UserID)
		full, _ := snap.PinyinOf(r.UserID)
		out[i] = reader{r, dept, ranks[dept], full}
	}
	return out, nil
}

// Stats 是阅读统计（notices.md「GET /api/v1/notices/{notice_id}/stats」），只给发布人看。撤回后不能再标记已读，停在撤回时刻。
func (s *Service) Stats(ctx context.Context, userID, id int64) (*protocol.NoticeStats, error) {
	n, err := s.own(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.readers(ctx, snap, id)
	if err != nil {
		return nil, err
	}
	out := &protocol.NoticeStats{NoticeID: id, RecipientCount: len(all), UnreadByDept: []protocol.NoticeDeptUnread{},
		LastRemindedAt: timePtr(n.RemindedAt), RecalledAt: timePtr(n.RecalledAt), UpdatedAt: s.now()}
	if n.RecalledAt.Valid {
		out.UpdatedAt = *out.RecalledAt
	}
	slices.SortFunc(all, func(a, b reader) int { return keyOf(a, false).compare(keyOf(b, false)) })
	for _, r := range all { // 同一部门的人排在一起
		if r.AckedAt.Valid {
			out.AckedCount++
		}
		if r.ReadAt.Valid {
			out.ReadCount++
			continue
		}
		last := len(out.UnreadByDept) - 1
		if last < 0 || out.UnreadByDept[last].Dept.ID != r.dept {
			ref := protocol.DeptRef{Name: noDeptName}
			if r.dept != 0 {
				ref = deptRef(snap, r.dept)
			}
			out.UnreadByDept = append(out.UnreadByDept, protocol.NoticeDeptUnread{Dept: ref})
			last++
		}
		d := &out.UnreadByDept[last]
		if d.Count++; d.Count <= statsUsers {
			d.Users = append(d.Users, userRef(snap, r.UserID))
		}
	}
	out.UnreadCount = out.RecipientCount - out.ReadCount
	slices.SortStableFunc(out.UnreadByDept, func(a, b protocol.NoticeDeptUnread) int { return cmp.Compare(b.Count, a.Count) })
	return out, nil
}

// readerKey 是名单的排序键，也是游标：已读的按阅读时间，其他的按部门、姓名拼音。
type readerKey struct {
	At     int64  `json:"t,omitempty"`
	Rank   int    `json:"d,omitempty"`
	Pinyin string `json:"p,omitempty"`
	ID     int64  `json:"i"`
}

func keyOf(r reader, byTime bool) readerKey {
	if byTime {
		return readerKey{At: r.ReadAt.Time.UnixMilli(), ID: r.UserID}
	}
	return readerKey{Rank: r.rank, Pinyin: r.pinyin, ID: r.UserID}
}

func (k readerKey) compare(o readerKey) int {
	return cmp.Or(cmp.Compare(k.At, o.At), cmp.Compare(k.Rank, o.Rank), cmp.Compare(k.Pinyin, o.Pinyin), cmp.Compare(k.ID, o.ID))
}

// Recipients 是已读、未读名单（notices.md「GET /api/v1/notices/{notice_id}/recipients」），只给发布人看。
func (s *Service) Recipients(ctx context.Context, userID, id int64, req protocol.NoticeRecipientsQuery) (*protocol.NoticeRecipientsResponse, error) {
	n, err := s.own(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	byTime := req.Status == protocol.NoticeRecipientRead
	var want func(r reader) bool
	switch req.Status {
	case protocol.NoticeRecipientRead:
		want = func(r reader) bool { return r.ReadAt.Valid }
	case protocol.NoticeRecipientUnread:
		want = func(r reader) bool { return !r.ReadAt.Valid }
	case protocol.NoticeRecipientUnacked: // 普通公告没有“已阅”，名单是空的
		want = func(r reader) bool { return n.Important && !r.AckedAt.Valid }
	case "":
		return nil, invalid(map[string]string{"status": "required"})
	default:
		return nil, invalid(map[string]string{"status": "invalid"})
	}
	size, err := pageSize(req.Limit)
	if err != nil {
		return nil, err
	}
	var after readerKey
	if req.Cursor != "" {
		if err := decodeCursor(req.Cursor, &after); err != nil {
			return nil, err
		}
	}
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.readers(ctx, snap, id)
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(r reader) bool {
		return !want(r) || req.DeptID != nil && r.dept != *req.DeptID || req.Cursor != "" && keyOf(r, byTime).compare(after) <= 0
	})
	slices.SortFunc(all, func(a, b reader) int { return keyOf(a, byTime).compare(keyOf(b, byTime)) })
	resp := &protocol.NoticeRecipientsResponse{Items: []protocol.NoticeRecipient{}}
	if len(all) > size {
		all = all[:size]
		resp.NextCursor = encodeCursor(keyOf(all[size-1], byTime))
	}
	for _, r := range all {
		it := protocol.NoticeRecipient{User: userRef(snap, r.UserID), ReadAt: timePtr(r.ReadAt), AckedAt: timePtr(r.AckedAt)}
		if r.dept != 0 {
			ref := deptRef(snap, r.dept)
			it.Dept = &ref
		}
		resp.Items = append(resp.Items, it)
	}
	return resp, nil
}
