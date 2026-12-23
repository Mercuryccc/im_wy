package notice

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func TestStats(t *testing.T) {
	e := newEnv(t)
	id := e.ann(t, "published", true, wang, zhang, li, qian, sun, zhou, admin, chen)
	path := fmt.Sprintf("/%d", id)
	read := func(user int64, minute int, ack bool) {
		e.exec(t, "UPDATE announcement_recipients SET read_at = ?, acked_at = IF(?, ?, NULL) WHERE ann_id = ? AND user_id = ?",
			t0.Add(time.Duration(minute)*time.Minute), ack, t0, id, user)
	}
	read(li, 3, true)
	read(wang, 2, false)
	var st protocol.NoticeStats
	e.call(t, li, "GET", path+"/stats", nil, 200, &st)
	if st.NoticeID != id || st.RecipientCount != 8 || st.ReadCount != 2 || st.UnreadCount != 6 || st.AckedCount != 1 || !st.UpdatedAt.Equal(t0) || st.LastRemindedAt != nil {
		t.Errorf("统计 = %+v", st)
	}
	var got []string
	for _, d := range st.UnreadByDept {
		s := fmt.Sprintf("%d%s %d", d.Dept.ID, d.Dept.Name, d.Count)
		for _, u := range d.Users {
			s += " " + u.DisplayName
		}
		got = append(got, s)
	}
	if want := []string{"4财务部 3 钱敏 赵磊 周婷", "3信息技术部 2 陈静 张伟", "0未分配部门 1 孙悦"}; !slices.Equal(got, want) {
		t.Errorf("按部门 = %q，应为 %q", got, want)
	}

	names := func(query string, limit int) (out []string) {
		cursor := ""
		for {
			var r protocol.NoticeRecipientsResponse
			e.call(t, li, "GET", fmt.Sprintf("%s/recipients?%s&limit=%d&cursor=%s", path, query, limit, cursor), nil, 200, &r)
			for _, it := range r.Items {
				out = append(out, it.User.DisplayName)
				if (it.Dept == nil) != (it.User.ID == sun) {
					t.Errorf("部门 = %+v", it)
				}
			}
			if cursor = r.NextCursor; cursor == "" {
				return out
			}
		}
	}
	for q, want := range map[string][]string{
		"status=read":              {"王强", "李娜"}, // 按阅读时间
		"status=unread":            {"陈静", "张伟", "钱敏", "赵磊", "周婷", "孙悦"},
		"status=unacked":           {"陈静", "张伟", "王强", "钱敏", "赵磊", "周婷", "孙悦"},
		"status=unread&dept_id=4":  {"钱敏", "赵磊", "周婷"},
		"status=unread&dept_id=0":  {"孙悦"},
		"status=read&dept_id=32":   {"王强"},
		"status=unread&dept_id=32": nil,
	} {
		for _, limit := range []int{1, 3, 200} {
			if got := names(q, limit); !slices.Equal(got, want) {
				t.Errorf("%s 每页 %d = %v，应为 %v", q, limit, got, want)
			}
		}
	}
	for q, field := range map[string]string{"": "status", "status=x": "status", "status=read&limit=201": "limit", "status=read&cursor=x": "cursor", "status=read&dept_id=x": "query"} {
		wantCode(t, e.call(t, li, "GET", path+"/recipients?"+q, nil, 400, nil), protocol.CodeInvalidRequest, field)
	}
	for _, user := range []int64{wang, qian, admin, root} { // 只有发布人能看，接收人、系统管理员都不行
		for _, p := range []string{"/stats", "/recipients?status=read"} {
			wantCode(t, e.call(t, user, "GET", path+p, nil, 404, nil), protocol.CodeNotFound, "")
		}
	}

	e.exec(t, "UPDATE announcements SET recalled_at = ?, reminded_at = ?", t0.Add(time.Hour), t0.Add(time.Minute))
	e.now = t0.Add(2 * time.Hour)
	if e.call(t, li, "GET", path+"/stats", nil, 200, &st); !st.UpdatedAt.Equal(t0.Add(time.Hour)) || st.RecalledAt == nil || st.LastRemindedAt == nil || st.ReadCount != 2 {
		t.Errorf("撤回后 = %+v", st)
	}
	e.now = t0.Add(3 * time.Hour)
	path = fmt.Sprintf("/%d", e.ann(t, "published", false, wang)) // 普通公告没有“已阅”
	if got := names("status=unacked", 50); got != nil {
		t.Errorf("普通公告的未阅名单 = %v", got)
	}
	if got := names("status=unread", 50); !slices.Equal(got, []string{"王强"}) {
		t.Errorf("普通公告的未读名单 = %v", got)
	}
}
