package file

import (
	"context"
	"testing"

	"im/server/internal/protocol"
)

type fakeNotices struct{ publisher int64 }

func (f fakeNotices) CheckUpload(_ context.Context, userID int64) error {
	if userID != f.publisher {
		return fail(403, protocol.CodeForbidden, "", nil)
	}
	return nil
}

func TestNoticeUpload(t *testing.T) {
	e := newEnv(t)
	e.svc.SetNotices(fakeNotices{1})
	req := protocol.UploadCreateRequest{Name: "a.txt", Size: 1, SHA256: sha(1), Purpose: "notice"}
	if _, _, err := e.svc.CreateUpload(context.Background(), 1, req); err != nil {
		t.Error(err)
	}
	_, _, err := e.svc.CreateUpload(context.Background(), 2, req)
	wantCode(t, err, protocol.CodeForbidden)
}

// 公告附件：发布人和接收人能访问；没发布、还在写接收人、撤回后只有发布人；其他人一律 not_found。
func TestNoticeAccess(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	add := func(ann int64, status string, recalled any) int64 {
		id := e.file(t, 1, "notice", 0, []byte("x"))
		if ann != 0 {
			e.exec(t, `INSERT INTO announcements (id, title, summary, body, attachments, scope, scope_kind, important, publisher_id,
				publish_dept_id, status, published_at, recalled_at) VALUES (?, '', '', '', '[]', '{}', 'all', FALSE, 1, 1, ?, ?, ?)`, ann, status, t0, recalled)
			e.exec(t, "INSERT INTO announcement_recipients (ann_id, user_id, need_ack) VALUES (?, 2, FALSE)", ann)
			e.exec(t, "UPDATE files SET ann_id = ?, bound_at = ? WHERE id = ?", ann, t0, id)
		}
		return id
	}
	for _, c := range []struct {
		name      string
		file      int64
		recipient bool
	}{
		{"没发布", add(0, "", nil), false},
		{"已发布", add(1, "published", nil), true},
		{"还在写接收人", add(2, "publishing", nil), false},
		{"已撤回", add(3, "published", t0), false},
	} {
		for user, want := range map[int64]bool{1: true, 2: c.recipient, 3: false} {
			_, err := e.svc.Info(ctx, user, c.file)
			if want && err != nil {
				t.Errorf("%s，用户 %d：%v", c.name, user, err)
			} else if !want {
				wantCode(t, err, protocol.CodeNotFound)
			}
			if _, err := e.svc.Preview(ctx, user, c.file); (err == nil) != want {
				t.Errorf("%s，用户 %d 预览：%v", c.name, user, err)
			}
		}
	}
}

func TestNoticeSource(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, map[int64]string{1: "active"})
	chat := e.file(t, 1, "chat", conv, []byte("x"))
	mine, other := e.file(t, 1, "notice", 0, []byte("x")), e.file(t, 2, "notice", 0, []byte("x"))
	for id, code := range map[int64]string{mine: "", other: protocol.CodeInvalidRequest, chat: protocol.CodeInvalidRequest, 999: protocol.CodeNotFound} {
		fromSpace, err := e.svc.NoticeSource(context.Background(), 1, id)
		if code == "" {
			if err != nil || fromSpace {
				t.Errorf("本人上传的：%v %v", fromSpace, err)
			}
			continue
		}
		wantCode(t, err, code)
	}
}
