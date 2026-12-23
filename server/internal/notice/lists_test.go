package notice

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// list 翻完全部页，返回公告 ID；limit 是每页条数。
func (e *env) list(t *testing.T, user int64, filter string, limit int) (ids []int64, last protocol.NoticeListResponse) {
	t.Helper()
	cursor := ""
	for {
		last = protocol.NoticeListResponse{}
		e.call(t, user, "GET", fmt.Sprintf("?filter=%s&limit=%d&cursor=%s", filter, limit, cursor), nil, 200, &last)
		if len(last.Items) > limit {
			t.Fatalf("一页 %d 条", len(last.Items))
		}
		for _, it := range last.Items {
			ids = append(ids, it.ID)
		}
		if cursor = last.NextCursor; cursor == "" {
			return ids, last
		}
	}
}

func TestNoticeList(t *testing.T) {
	e := newEnv(t)
	var a []int64
	for i, n := range []struct {
		status    string
		important bool
		to        []int64
	}{{"published", false, []int64{wang}}, {"published", true, []int64{wang, qian}}, {"published", false, []int64{qian}}, // 0、1、2
		{"publishing", true, []int64{wang}}, {"published", true, []int64{wang}}, {"published", true, []int64{wang, li}}} { // 3、4、5
		e.now = t0.Add(time.Duration(i) * time.Minute)
		a = append(a, e.ann(t, n.status, n.important, n.to...))
	}
	e.exec(t, "UPDATE announcements SET recalled_at = ? WHERE id = ?", t0, a[4])
	e.exec(t, "UPDATE announcement_recipients SET read_at = ? WHERE ann_id = ? AND user_id = ?", t0, a[1], wang)
	for _, c := range []struct {
		user            int64
		filter          string
		want            []int64
		unread, unacked int
	}{
		{wang, "all", []int64{a[5], a[1], a[0]}, 2, 2}, // 撤回的、没发布完的、没发给我的都不在
		{wang, "", []int64{a[5], a[1], a[0]}, 2, 2},
		{wang, "unread", []int64{a[5], a[0]}, 2, 2},
		{wang, "unacked", []int64{a[5], a[1]}, 2, 2}, // 读了但没点“已阅”的仍在
		{qian, "unacked", []int64{a[1]}, 2, 1},
		{li, "all", []int64{a[5]}, 1, 1}, // 本人发布的，只有发给自己的才在
		{zhang, "all", nil, 0, 0},
		{admin, "all", nil, 0, 0},
	} {
		for _, limit := range []int{1, 2, 50} {
			got, last := e.list(t, c.user, c.filter, limit)
			if !slices.Equal(got, c.want) || last.UnreadCount != c.unread || last.UnackedCount != c.unacked || last.Items == nil {
				t.Errorf("用户 %d %q 每页 %d：%v 未读 %d 未阅 %d，应为 %+v", c.user, c.filter, limit, got, last.UnreadCount, last.UnackedCount, c)
			}
			if n, err := e.svc.Unread(t.Context(), c.user); err != nil || n != c.unread {
				t.Errorf("用户 %d 的公告角标 = %d，%v", c.user, n, err)
			}
		}
	}
	_, last := e.list(t, wang, "unread", 50)
	if it := last.Items[0]; it.Title != "标题" || it.Summary != "正文" || !it.Important || it.ScopeKind != "depts" || it.Publisher.DisplayName != "李娜" ||
		it.PublishDept.Name != "信息技术部" || !it.PublishedAt.Equal(e.now) || it.ReadAt != nil {
		t.Errorf("摘要 = %+v", it)
	}
	for q, field := range map[string]string{"filter=x": "filter", "limit=201": "limit", "limit=-1": "limit", "limit=x": "query", "cursor=%21": "cursor", "cursor=e30": "cursor"} {
		wantCode(t, e.call(t, wang, "GET", "?"+q, nil, 400, nil), protocol.CodeInvalidRequest, field)
	}
}

func TestPublishedList(t *testing.T) {
	e := newEnv(t)
	first := e.ann(t, "published", true, wang, qian, zhang)
	e.now = t0.Add(time.Minute)
	second := e.ann(t, "published", false, wang)
	e.now = t0.Add(2 * time.Minute)
	e.ann(t, "publishing", false, wang)
	e.exec(t, "UPDATE announcement_recipients SET read_at = ? WHERE ann_id = ? AND user_id <> ?", t0, first, zhang)
	e.exec(t, "UPDATE announcement_recipients SET acked_at = ? WHERE ann_id = ? AND user_id = ?", t0, first, wang)
	e.exec(t, "UPDATE announcements SET recalled_at = ? WHERE id = ?", t0, first)
	var all, one, two, none protocol.NoticePublishedResponse
	e.call(t, li, "GET", "/published", nil, 200, &all)
	if len(all.Items) != 2 || all.Items[0].ID != second || all.Items[0].ReadCount != 0 || all.Items[0].RecalledAt != nil || all.NextCursor != "" {
		t.Fatalf("我发布的 = %+v", all)
	}
	if it := all.Items[1]; it.ID != first || it.RecipientCount != 3 || it.ReadCount != 2 || it.AckedCount != 1 || it.RecalledAt == nil || it.PublishDept.ID != 3 {
		t.Errorf("已撤回的 = %+v", it)
	}
	e.call(t, li, "GET", "/published?limit=1", nil, 200, &one)
	e.call(t, li, "GET", "/published?limit=1&cursor="+one.NextCursor, nil, 200, &two)
	if len(one.Items) != 1 || len(two.Items) != 1 || two.Items[0].ID != first || two.NextCursor != "" {
		t.Errorf("翻页 = %+v %+v", one, two)
	}
	if e.call(t, admin, "GET", "/published", nil, 200, &none); len(none.Items) != 0 || none.Items == nil { // 别人发布的看不到
		t.Errorf("管理员 = %+v", none)
	}
	wantCode(t, e.call(t, wang, "GET", "/published", nil, 403, nil), protocol.CodeForbidden, "")
}
