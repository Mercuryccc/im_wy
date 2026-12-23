package notice

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"im/server/internal/protocol"
)

type memKV map[string]bool

func (k memKV) SetNX(_ context.Context, key, _ string, _ time.Duration) (bool, error) {
	had := k[key]
	k[key] = true
	return !had, nil
}

// bound 报告文件记录是不是标记为已用掉。
func (e *env) bound(t *testing.T, id int64) (yes bool) {
	t.Helper()
	if err := e.conn.QueryRowContext(context.Background(), "SELECT bound_at IS NOT NULL FROM files WHERE id = ?", id).Scan(&yes); err != nil {
		t.Fatal(err)
	}
	return yes
}

func TestDrafts(t *testing.T) {
	e := newEnv(t)
	e.svc.kv = memKV{}
	mine, lib := e.file(t, li, "notice", "a.txt"), e.spaceFile(t, li, "值班安排", "b.txt")

	var empty protocol.NoticeDraft
	e.call(t, li, "POST", "/drafts", "", 201, &empty)
	if empty.ID == 0 || empty.Title != "" || empty.Scope != nil || empty.PublishDept != nil || empty.Attachments == nil || !empty.CreatedAt.Equal(t0) {
		t.Errorf("空草稿 = %+v", empty)
	}
	e.now = t0.Add(time.Minute)
	req := protocol.NoticeDraftSaveRequest{Title: "值班", BodyHTML: `<p onclick="x()">正文</p><script>x()</script>`, Important: true,
		Scope: &protocol.NoticeScope{Kind: "users", UserIDs: []int64{wang, wang, li}}, PublishDeptID: 32, AttachmentFileIDs: []int64{lib, mine}}
	path := fmt.Sprintf("/drafts/%d", empty.ID)
	var d, got protocol.NoticeDraft
	e.call(t, li, "PUT", path, req, 200, &d)
	if d.BodyHTML != "<p>正文</p>" || !d.Important || len(d.Scope.Users) != 2 || d.Scope.Users[0].DisplayName != "王强" || d.PublishDept.Name != "运维组" ||
		len(d.Attachments) != 2 || d.Attachments[0].File.ID == lib || d.Attachments[0].Source == "" || d.Attachments[1].File.ID != mine ||
		!d.CreatedAt.Equal(t0) || !d.UpdatedAt.Equal(e.now) {
		t.Errorf("草稿 = %+v", d)
	}
	if e.call(t, li, "GET", path, nil, 200, &got); fmt.Sprint(got.Attachments) != fmt.Sprint(d.Attachments) || got.Title != "值班" {
		t.Errorf("取回 = %+v", got)
	}
	if !e.bound(t, mine) {
		t.Error("草稿里的附件应算已用掉")
	}

	// 只有起草人能看到、修改；系统管理员也不行。删除别人的返回 204，但不会删
	var list protocol.NoticeDraftListResponse
	if e.call(t, admin, "GET", "/drafts", nil, 200, &list); len(list.Items) != 0 {
		t.Errorf("别人的草稿列表 = %+v", list)
	}
	wantCode(t, e.call(t, admin, "GET", path, nil, 404, nil), protocol.CodeNotFound, "")
	wantCode(t, e.call(t, admin, "PUT", path, req, 404, nil), protocol.CodeNotFound, "")
	e.call(t, admin, "DELETE", path, nil, 204, nil)
	for _, c := range [][2]string{{"GET", "/drafts"}, {"POST", "/drafts"}, {"GET", path}, {"PUT", path}, {"DELETE", path}} {
		wantCode(t, e.call(t, wang, c[0], c[1], nil, 403, nil), protocol.CodeForbidden, "")
	}
	for _, user := range []int64{admin, wang} { // 起草人以外的人下载不了草稿里的附件
		if _, err := e.files.Info(context.Background(), user, mine); err == nil {
			t.Errorf("用户 %d 能看到草稿的附件", user)
		}
	}

	// 整体替换：没给的清空，去掉的附件改回没用掉
	e.now = t0.Add(2 * time.Minute)
	e.call(t, li, "POST", "/drafts", protocol.NoticeDraftSaveRequest{Title: "另一份", Scope: &protocol.NoticeScope{Kind: "depts", DeptIDs: []int64{3}}}, 201, nil)
	e.now = t0.Add(3 * time.Minute)
	e.call(t, li, "PUT", path, protocol.NoticeDraftSaveRequest{BodyHTML: "<p>新</p><p>正文</p>", AttachmentFileIDs: []int64{d.Attachments[0].File.ID}}, 200, &got)
	if got.Title != "" || got.Scope != nil || got.Important || len(got.Attachments) != 1 || e.bound(t, mine) {
		t.Errorf("替换后 = %+v，去掉的附件仍算已用掉 = %v", got, e.bound(t, mine))
	}
	e.call(t, li, "GET", "/drafts", nil, 200, &list)
	if len(list.Items) != 2 || list.Items[0].ID != empty.ID || list.Items[0].Summary != "新正文" || list.Items[0].AttachmentCount != 1 ||
		list.Items[0].ScopeKind != "" || list.Items[1].ScopeKind != "depts" {
		t.Errorf("列表 = %+v", list.Items)
	}

	kept := got.Attachments[0].File.ID
	e.call(t, li, "DELETE", path, nil, 204, nil)
	e.call(t, li, "DELETE", path, nil, 204, nil)
	if wantCode(t, e.call(t, li, "PUT", path, req, 404, nil), protocol.CodeNotFound, ""); e.bound(t, kept) {
		t.Error("草稿删除后附件应改回没用掉")
	}
	var actions []string
	for _, a := range e.audits {
		actions = append(actions, fmt.Sprint(a.Action, " ", a.Detail["created"]))
	}
	if want := []string{"notice.draft_save true", "notice.draft_save true", "notice.draft_delete <nil>"}; !slices.Equal(actions, want) {
		t.Errorf("操作日志 = %v，应为 %v", actions, want)
	}

	// 失去发布权限后不能用，恢复后还在
	e.exec(t, "DELETE FROM user_roles WHERE user_id = ?", li)
	wantCode(t, e.call(t, li, "GET", "/drafts", nil, 403, nil), protocol.CodeForbidden, "")
	e.exec(t, "INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, 'dept_admin', 32, ?)", li, t0)
	if e.call(t, li, "GET", "/drafts", nil, 200, &list); len(list.Items) != 1 {
		t.Errorf("恢复权限后 = %+v", list.Items)
	}
}

func TestDraftLimit(t *testing.T) {
	e := newEnv(t)
	errs := make(chan error, maxDrafts+5)
	for range maxDrafts + 5 { // 同时新建，也不会超过上限
		go func() {
			_, err := e.svc.SaveDraft(context.Background(), Actor{UserID: li}, 0, protocol.NoticeDraftSaveRequest{})
			errs <- err
		}()
	}
	failed := 0
	for range maxDrafts + 5 {
		if err := <-errs; err != nil {
			failed++
		}
	}
	if failed != 5 {
		t.Errorf("%d 份没存上，应为 5", failed)
	}
	wantCode(t, e.call(t, li, "POST", "/drafts", nil, 409, nil), protocol.CodeConflict, `{"limit":20}`)
}
