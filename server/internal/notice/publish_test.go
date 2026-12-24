package notice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// denyLimiter 总是说超过了，记下按什么限的。
type denyLimiter struct{ got string }

func (l *denyLimiter) Allow(_ context.Context, name, subject string, lim kv.Limit, _ time.Time) (bool, time.Duration, error) {
	l.got = fmt.Sprintf("%s %s %d 次 / %v", name, subject, lim.Count, lim.Per)
	return false, 1500 * time.Millisecond, nil
}

// recipients 是公告的接收人。
func (e *env) recipients(t *testing.T, id int64) (users []int64) {
	t.Helper()
	rows, err := e.conn.QueryContext(context.Background(), "SELECT user_id FROM announcement_recipients WHERE ann_id = ? ORDER BY user_id", id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var u int64
		if err := rows.Scan(&u); err != nil {
			t.Fatal(err)
		}
		users = append(users, u)
	}
	return users
}

func (e *env) count(t *testing.T, table string) (n int) {
	t.Helper()
	if err := e.conn.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func depts(ids ...int64) protocol.NoticeScope {
	return protocol.NoticeScope{Kind: "depts", DeptIDs: ids}
}

func TestPublish(t *testing.T) {
	e := newEnv(t)
	mine, lib := e.file(t, li, "notice", "a.txt"), e.spaceFile(t, li, "值班安排", "b.txt")
	unused := e.file(t, li, "notice", "c.txt")
	var d protocol.NoticeDraft
	e.call(t, li, "POST", "/drafts", protocol.NoticeDraftSaveRequest{Title: "草稿", AttachmentFileIDs: []int64{lib, mine, unused}}, 201, &d)
	e.audits = nil
	req := protocol.NoticeCreateRequest{Title: "元旦值班", BodyHTML: "<p>各位同事：</p><p onclick=x>安排如下</p>", Important: true, Scope: depts(32, 3),
		AttachmentFileIDs: []int64{d.Attachments[0].File.ID, mine}, DraftID: d.ID}
	var n protocol.NoticeDetail
	e.call(t, li, "POST", "", req, 201, &n)
	want := []int64{wang, zhang, li, qian}
	if n.BodyHTML != "<p>各位同事：</p><p>安排如下</p>" || n.Summary != "各位同事：安排如下" || !n.Important || n.RecipientCount != 4 || n.PublishDept.ID != 3 ||
		!n.IsRecipient || !n.PublishedByMe || len(n.Scope.Depts) != 2 || len(n.Attachments) != 2 || n.Attachments[1].File.ID != mine ||
		n.Attachments[0].Source != "李娜的个人空间 / 值班安排" || !n.PublishedAt.Equal(t0) {
		t.Errorf("公告 = %+v", n)
	}
	if got := e.recipients(t, n.ID); !slices.Equal(got, want) {
		t.Errorf("接收人 = %v，应为 %v", got, want)
	}
	if len(e.pushes) != 1 || !slices.Equal(e.pushes[0].users, want) {
		t.Fatalf("推送 = %+v", e.pushes)
	}
	raw, _ := json.Marshal(e.pushes[0].d)
	if s := string(raw); !strings.Contains(s, `"kind":"notice_new"`) || !strings.Contains(s, `"attachment_count":2`) || !strings.Contains(s, `"publisher":{"id":21,"display_name":"李娜"}`) {
		t.Errorf("推送的内容 = %s", s)
	}
	// 草稿没有了，没用上的附件改回没用掉
	wantCode(t, e.call(t, li, "GET", fmt.Sprintf("/drafts/%d", d.ID), nil, 404, nil), protocol.CodeNotFound, "")
	if e.bound(t, unused) || !e.bound(t, mine) {
		t.Error("附件的状态不对")
	}
	if len(e.audits) != 1 || e.audits[0].Action != "notice.publish" || !strings.HasPrefix(e.audits[0].Target, "notice:") || !strings.HasPrefix(e.audits[0].Summary, "发布公告“") || strings.Contains(fmt.Sprint(e.audits[0].Detail), "安排如下") || e.audits[0].Detail["draft_id"] != d.ID {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	// 附件：接收人能访问，范围外的人不能
	for user, ok := range map[int64]bool{li: true, wang: true, admin: false, zhou: false} {
		for _, a := range n.Attachments {
			if _, err := e.files.Info(context.Background(), user, a.File.ID); (err == nil) != ok {
				t.Errorf("用户 %d 访问附件：%v", user, err)
			}
		}
	}
	// 发布后调进部门的收不到，调走的仍能看到
	e.org(t, "UPDATE user_departments SET dept_id = 32 WHERE user_id = ?", zhou)
	e.org(t, "UPDATE user_departments SET dept_id = 4 WHERE user_id = ?", wang)
	e.call(t, zhou, "GET", fmt.Sprintf("/%d", n.ID), nil, 404, nil)
	e.call(t, wang, "GET", fmt.Sprintf("/%d", n.ID), nil, 200, nil)
}

func TestPublishRefused(t *testing.T) {
	e := newEnv(t)
	ok := protocol.NoticeCreateRequest{Title: "a", BodyHTML: "b", Scope: depts(3)}
	with := func(f func(r *protocol.NoticeCreateRequest)) protocol.NoticeCreateRequest {
		r := ok
		f(&r)
		return r
	}
	for _, c := range []struct {
		user          int64
		req           protocol.NoticeCreateRequest
		status        int
		code, details string
	}{
		{wang, ok, 403, protocol.CodeForbidden, ""},
		{li, with(func(r *protocol.NoticeCreateRequest) { r.Scope = protocol.NoticeScope{Kind: "all"} }), 403, protocol.CodeNoticeScopeNotAllowed, ""},
		{li, with(func(r *protocol.NoticeCreateRequest) { r.Scope = depts(3, 4) }), 403, protocol.CodeNoticeScopeNotAllowed, "[4]"},
		{li, with(func(r *protocol.NoticeCreateRequest) { r.PublishDeptID = 1 }), 403, protocol.CodeNoticeScopeNotAllowed, "[1]"},
		{li, with(func(r *protocol.NoticeCreateRequest) { r.Scope = protocol.NoticeScope{} }), 400, protocol.CodeInvalidRequest, `"scope.kind":"required"`},
		{li, with(func(r *protocol.NoticeCreateRequest) {
			r.Scope = protocol.NoticeScope{Kind: "users", UserIDs: []int64{chen}}
		}), 400, protocol.CodeInvalidRequest, `"scope":"no_recipients"`},
		{root, with(func(r *protocol.NoticeCreateRequest) {}), 400, protocol.CodeInvalidRequest, `"publish_dept_id":"required"`},
		{li, with(func(r *protocol.NoticeCreateRequest) { r.DraftID = 99 }), 404, protocol.CodeNotFound, ""},
		{li, with(func(r *protocol.NoticeCreateRequest) { r.RequestID = strings.Repeat("a", 65) }), 400, protocol.CodeInvalidRequest, "request_id"},
	} {
		wantCode(t, e.call(t, c.user, "POST", "", c.req, c.status, nil), c.code, c.details)
	}
	// 不能拿别人的草稿和草稿里的附件来发布，系统管理员也不行；草稿原样留着
	file := e.file(t, li, "notice", "a.txt")
	var d, kept protocol.NoticeDraft
	e.call(t, li, "POST", "/drafts", protocol.NoticeDraftSaveRequest{Title: "草稿", AttachmentFileIDs: []int64{file}}, 201, &d)
	wantCode(t, e.call(t, admin, "POST", "", with(func(r *protocol.NoticeCreateRequest) { r.DraftID = d.ID }), 404, nil), protocol.CodeNotFound, "")
	wantCode(t, e.call(t, admin, "POST", "", with(func(r *protocol.NoticeCreateRequest) { r.AttachmentFileIDs = []int64{file} }), 400, nil), protocol.CodeInvalidRequest, "attachment_file_ids")
	if e.call(t, li, "GET", fmt.Sprintf("/drafts/%d", d.ID), nil, 200, &kept); len(kept.Attachments) != 1 {
		t.Errorf("别人试过之后的草稿 = %+v", kept)
	}
	e.audits = nil
	deny := &denyLimiter{}
	e.svc.limiter = deny
	wantCode(t, e.call(t, li, "POST", "", ok, 429, nil), protocol.CodeRateLimited, `"retry_after":2`)
	if deny.got != fmt.Sprintf("notice.publish %d 5 次 / 1m0s", li) {
		t.Errorf("发布的限额 = %s", deny.got)
	}
	if n := e.count(t, "announcements") + e.count(t, "announcement_recipients"); n != 0 || len(e.pushes)+len(e.audits) != 0 {
		t.Errorf("没发布成功却写了 %d 行，推送 %v，日志 %v", n, e.pushes, e.audits)
	}
}

// 只有一条数据库连接也能做完：事务里不再要第二条。同一条公告反复提交的排着队，都拿到第一次的结果。上传公告附件、文件库的文件也一样。
func TestOneConnection(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.conn.SetMaxOpenConns(1)
	list, err := e.spaces.List(ctx, li, protocol.SpaceListQuery{Kind: "personal"})
	if err != nil {
		t.Fatal(err)
	}
	var files []int64
	for _, req := range []protocol.UploadCreateRequest{{Name: "a.txt", Purpose: "notice"}, {Name: "b.txt", Purpose: "space", SpaceID: list.Items[0].ID}} {
		sum := sha256.Sum256([]byte(req.Name))
		req.Size, req.SHA256 = int64(len(req.Name)), hex.EncodeToString(sum[:])
		up, _, err := e.files.CreateUpload(ctx, li, req)
		if err == nil {
			_, err = e.files.UploadChunk(ctx, li, up.UploadID, 0, req.SHA256, req.Size, strings.NewReader(req.Name))
		}
		if err == nil {
			up, err = e.files.CompleteUpload(ctx, li, up.UploadID)
		}
		if err != nil {
			t.Fatalf("上传 %s：%v", req.Purpose, err)
		}
		files = append(files, up.File.ID)
	}
	req := protocol.NoticeCreateRequest{Title: "a", BodyHTML: "b", Scope: depts(32), RequestID: "r1", AttachmentFileIDs: files[:1]}
	p, err := e.svc.publisher(ctx, li)
	if err != nil || p == nil {
		t.Fatal(err)
	}
	ids, failed := make([]int64, 8), make([]error, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			n, err := e.svc.Publish(ctx, Actor{UserID: li}, req)
			if failed[i] = err; err == nil {
				ids[i] = n.ID
			}
		})
	}
	wg.Wait()
	if err := errors.Join(failed...); err != nil || len(slices.Compact(ids)) != 1 || len(e.pushes) != 1 {
		t.Errorf("同时提交 = %v %v，推送 %d 次", ids, err, len(e.pushes))
	}
}

// 同一个 request_id 只发布一次；中途断开的，重试时接着做完。
func TestPublishOnce(t *testing.T) {
	e := newEnv(t)
	req := protocol.NoticeCreateRequest{Title: "a", BodyHTML: "b", Scope: depts(32), RequestID: "r1"}
	ids := make(chan int64, 6)
	for range 6 {
		go func() {
			n, err := e.svc.Publish(context.Background(), Actor{UserID: li}, req)
			if err != nil {
				t.Error(err)
				ids <- 0
				return
			}
			ids <- n.ID
		}()
	}
	first := <-ids
	for range 5 {
		if id := <-ids; id != first {
			t.Errorf("重复提交得到 %d 和 %d", first, id)
		}
	}
	e.svc.limiter = &denyLimiter{} // 重试不受限频影响，也不重新检查内容
	var again protocol.NoticeDetail
	if e.call(t, li, "POST", "", protocol.NoticeCreateRequest{RequestID: "r1"}, 201, &again); again.ID != first || again.Title != "a" {
		t.Errorf("重试得到 %+v", again)
	}
	e.svc.limiter = nil
	if len(e.pushes) != 1 || len(e.audits) != 1 || e.count(t, "announcements") != 1 {
		t.Errorf("推送 %d 次，日志 %d 条", len(e.pushes), len(e.audits))
	}
	var other protocol.NoticeDetail // 别人用同一个 request_id 不受影响
	if e.call(t, admin, "POST", "", req, 201, &other); other.ID == first || other.Publisher.ID != admin {
		t.Errorf("别人的公告 = %+v", other)
	}

	// 写接收人写到一半断开：没人看得到；重试时去掉上次写的，重新展开
	e.now = t0.Add(time.Second)
	half := e.ann(t, "publishing", false, wang, zhou)
	e.exec(t, "UPDATE announcements SET request_id = 'r2' WHERE id = ?", half)
	var n protocol.NoticeDetail
	if e.call(t, li, "POST", "", protocol.NoticeCreateRequest{RequestID: "r2"}, 201, &n); n.ID != half || n.RecipientCount != 2 {
		t.Errorf("接着发布 = %+v", n)
	}
	if got := e.recipients(t, half); !slices.Equal(got, []int64{wang, qian}) {
		t.Errorf("接着发布的接收人 = %v", got)
	}
}

// 几千人时分批写，一个不漏。
func TestPublishMany(t *testing.T) {
	e := newEnv(t)
	e.org(t, `INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at)
		WITH RECURSIVE s (n) AS (SELECT 1000 UNION ALL SELECT n + 1 FROM s WHERE n < 1999) SELECT n, CONCAT('M', n), '张三', 'x', 'active', 'manual', ?, ? FROM s`, t0, t0)
	var n protocol.NoticeDetail
	e.call(t, admin, "POST", "", protocol.NoticeCreateRequest{Title: "a", BodyHTML: "b", Scope: protocol.NoticeScope{Kind: "all"}}, 201, &n)
	if got := e.recipients(t, n.ID); n.RecipientCount != 1008 || len(got) != 1008 || len(e.pushes[0].users) != 1008 {
		t.Errorf("接收人 %d，写了 %d，推送 %d", n.RecipientCount, len(got), len(e.pushes[0].users))
	}
}
