package notice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

type fakeAssistant struct {
	got []string
	err error
}

func (f *fakeAssistant) Remind(_ context.Context, _ *sql.Tx, id int64, users []int64) error {
	f.got = append(f.got, fmt.Sprint(id, users))
	return f.err
}

func TestRemind(t *testing.T) {
	e := newEnv(t)
	id := e.ann(t, "published", true, wang, zhang, qian)
	path := fmt.Sprintf("/%d/remind", id)
	e.exec(t, "UPDATE announcement_recipients SET read_at = ? WHERE user_id = ?", t0, wang)
	for _, user := range []int64{wang, admin} {
		wantCode(t, e.call(t, user, "POST", path, nil, 404, nil), protocol.CodeNotFound, "")
	}
	wantCode(t, e.call(t, li, "POST", path, nil, 503, nil), protocol.CodeUnavailable, "") // “公告助手”没接上：不假装提醒了
	bot := &fakeAssistant{err: errors.New("x")}
	e.svc.assistant = bot
	e.call(t, li, "POST", path, nil, 500, nil)
	if bot.err = nil; len(e.audits) != 0 {
		t.Errorf("没提醒成却记了日志：%+v", e.audits)
	}
	bot.got = nil
	var r protocol.NoticeRemindResponse
	e.call(t, li, "POST", path, nil, 200, &r) // 前面没提醒成的不占 1 小时一次的名额
	if r.RemindedCount != 2 || !r.RemindedAt.Equal(t0) || !slices.Equal(bot.got, []string{fmt.Sprint(id, []int64{zhang, qian})}) {
		t.Errorf("提醒 = %+v %v", r, bot.got)
	}
	e.now = t0.Add(59 * time.Minute)
	wantCode(t, e.call(t, li, "POST", path, nil, 429, nil), protocol.CodeRateLimited, `{"last_reminded_at":"2027-01-11T01:20:00Z","retry_after":60}`)
	e.now = t0.Add(time.Hour)
	e.call(t, li, "POST", path, nil, 200, nil)
	if len(e.audits) != 2 || e.audits[0].Action != "notice.remind" || e.audits[0].Detail["count"] != 2 {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	e.now = t0.Add(3 * time.Hour)
	e.exec(t, "UPDATE announcement_recipients SET read_at = ?", t0)
	if e.call(t, li, "POST", path, nil, 200, &r); r.RemindedCount != 0 || len(bot.got) != 2 {
		t.Errorf("都读了 = %+v %v", r, bot.got)
	}
	e.exec(t, "UPDATE announcements SET recalled_at = ?", t0)
	wantCode(t, e.call(t, li, "POST", path, nil, 410, nil), protocol.CodeNoticeRecalled, "")
}

// 撤回后接收人在列表、详情、附件里都看不到；发布人仍能看，统计不再变。
func TestRecall(t *testing.T) {
	e := newEnv(t)
	file := e.file(t, li, "notice", "a.txt")
	var n, r protocol.NoticeDetail
	e.call(t, li, "POST", "", protocol.NoticeCreateRequest{Title: "停电", BodyHTML: "<p>周六停电</p>", Scope: depts(32), AttachmentFileIDs: []int64{file}}, 201, &n)
	path := fmt.Sprintf("/%d", n.ID)
	e.call(t, wang, "POST", path+"/read", nil, 200, nil)
	for _, user := range []int64{wang, admin, zhang} {
		wantCode(t, e.call(t, user, "POST", path+"/recall", nil, 404, nil), protocol.CodeNotFound, "")
	}
	e.audits, e.pushes, e.now = nil, nil, t0.Add(time.Hour)
	if e.call(t, li, "POST", path+"/recall", nil, 200, &r); r.RecalledAt == nil || !r.RecalledAt.Equal(e.now) || r.BodyHTML != "<p>周六停电</p>" {
		t.Errorf("撤回 = %+v", r)
	}
	if len(e.pushes) != 1 || !slices.Equal(e.pushes[0].users, []int64{wang, qian}) || e.pushes[0].d != any(protocol.NoticeRecalledEvent{Kind: "notice_recalled", NoticeID: n.ID}) {
		t.Errorf("推送 = %+v", e.pushes)
	}
	if len(e.audits) != 1 || e.audits[0].Action != "notice.recall" || e.audits[0].Detail["read_count"] != int64(1) || strings.Contains(fmt.Sprint(e.audits[0]), "周六") {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	for _, user := range []int64{wang, qian} {
		for _, filter := range []string{"all", "unread", "unacked"} {
			if ids, last := e.list(t, user, filter, 50); len(ids) != 0 || last.UnreadCount+last.UnackedCount != 0 {
				t.Errorf("用户 %d 的列表还有 %v %+v", user, ids, last)
			}
		}
		wantCode(t, e.call(t, user, "GET", path, nil, 410, nil), protocol.CodeNoticeRecalled, "")
		wantCode(t, e.call(t, user, "POST", path+"/read", nil, 410, nil), protocol.CodeNoticeRecalled, "")
		if _, err := e.files.Info(context.Background(), user, file); err == nil {
			t.Errorf("用户 %d 还能下载附件", user)
		}
	}
	if _, err := e.files.Info(context.Background(), li, file); err != nil {
		t.Errorf("发布人不能下载附件：%v", err)
	}
	wantCode(t, e.call(t, li, "POST", path+"/recall", nil, 410, nil), protocol.CodeNoticeRecalled, "")
	var st protocol.NoticeStats
	if e.call(t, li, "GET", path+"/stats", nil, 200, &st); st.ReadCount != 1 || st.UnreadCount != 1 {
		t.Errorf("统计 = %+v", st)
	}
	half := e.ann(t, "publishing", false, wang)
	wantCode(t, e.call(t, li, "POST", fmt.Sprintf("/%d/recall", half), nil, 404, nil), protocol.CodeNotFound, "")
}
