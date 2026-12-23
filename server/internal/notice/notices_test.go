package notice

import (
	"fmt"
	"testing"

	"im/server/internal/protocol"
)

// ann 直接写一条 li 发布的公告，接收人是 to；返回公告 ID。
func (e *env) ann(t *testing.T, status string, important bool, to ...int64) int64 {
	t.Helper()
	id := e.exec(t, `INSERT INTO announcements (title, summary, body, attachments, scope, scope_kind, important, publisher_id, publish_dept_id,
		request_id, status, recipient_count, published_at) VALUES ('标题', '正文', '<p>正文</p>', '[]', '{"kind":"depts","dept_ids":[32]}', 'depts', ?, ?, 3, ?, ?, ?, ?)`,
		important, li, fmt.Sprint("r", e.now.UnixNano()), status, len(to), e.now)
	for _, u := range to {
		e.exec(t, "INSERT INTO announcement_recipients (ann_id, user_id, need_ack) VALUES (?, ?, ?)", id, u, important)
	}
	return id
}

func TestNoticeDetail(t *testing.T) {
	e := newEnv(t)
	path := fmt.Sprintf("/%d", e.ann(t, "published", true, wang))
	var n protocol.NoticeDetail
	e.call(t, wang, "GET", path, nil, 200, &n)
	if n.BodyHTML != "<p>正文</p>" || !n.IsRecipient || n.PublishedByMe || n.Scope != nil || n.RecipientCount != 1 || n.PublishDept.Name != "信息技术部" ||
		n.Publisher.DisplayName != "李娜" || n.Attachments == nil || n.ReadAt != nil {
		t.Errorf("接收人看到 %+v", n)
	}
	n = protocol.NoticeDetail{}
	if e.call(t, li, "GET", path, nil, 200, &n); n.IsRecipient || !n.PublishedByMe || n.Scope == nil || n.Scope.Depts[0].Name != "运维组" {
		t.Errorf("发布人看到 %+v", n)
	}
	for _, user := range []int64{zhang, qian, admin, root} { // 范围外的人，含系统管理员和同部门的部门管理员
		wantCode(t, e.call(t, user, "GET", path, nil, 404, nil), protocol.CodeNotFound, "")
	}
	wantCode(t, e.call(t, wang, "GET", "/999", nil, 404, nil), protocol.CodeNotFound, "")
	wantCode(t, e.call(t, wang, "GET", "/x", nil, 404, nil), protocol.CodeNotFound, "")

	e.exec(t, "UPDATE announcements SET recalled_at = ?", t0)
	wantCode(t, e.call(t, wang, "GET", path, nil, 410, nil), protocol.CodeNoticeRecalled, "")
	wantCode(t, e.call(t, zhang, "GET", path, nil, 404, nil), protocol.CodeNotFound, "")
	if e.call(t, li, "GET", path, nil, 200, &n); n.RecalledAt == nil {
		t.Errorf("撤回后发布人看到 %+v", n)
	}
	e.exec(t, "UPDATE announcements SET recalled_at = NULL, status = 'publishing'") // 还在写接收人
	for _, user := range []int64{wang, li} {
		wantCode(t, e.call(t, user, "GET", path, nil, 404, nil), protocol.CodeNotFound, "")
	}
}
