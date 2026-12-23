package notice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/protocol"
)

// file 存一个用途为 purpose 的文件，没有绑定到任何地方。
func (e *env) file(t *testing.T, user int64, purpose, name string) int64 {
	t.Helper()
	data := fmt.Sprintf("%s %d", name, user)
	id, wrapped, err := e.disk.PutBlob([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, created_at) VALUES (?, ?, ?, ?)", id[:], len(data), wrapped, t0)
	return e.exec(t, `INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, created_at)
		VALUES (?, ?, 'text/plain', 'user', ?, ?, ?)`, id[:], name, user, purpose, t0)
}

// spaceFile 在 user 的个人空间的目录 dir 里放一个文件，返回文件记录 ID。
func (e *env) spaceFile(t *testing.T, user int64, dir, name string) int64 {
	t.Helper()
	list, err := e.spaces.List(context.Background(), user, protocol.SpaceListQuery{Kind: "personal"})
	if err != nil {
		t.Fatal(err)
	}
	sp := list.Items[0].ID
	parent := e.exec(t, `INSERT INTO space_entries (space_id, parent_id, path, is_dir, name, name_key, updated_by, updated_at)
		VALUES (?, 0, '/', TRUE, ?, ?, ?, ?)`, sp, dir, dir, user, t0)
	id := e.file(t, user, "space", name)
	e.exec(t, "UPDATE files SET space_id = ?, bound_at = ? WHERE id = ?", sp, t0, id)
	entry := e.exec(t, `INSERT INTO space_entries (space_id, parent_id, path, is_dir, name, name_key, file_id, version, size, updated_by, updated_at)
		VALUES (?, ?, ?, FALSE, ?, ?, ?, 1, 1, ?, ?)`, sp, parent, fmt.Sprintf("/%d/", parent), name, name, id, user, t0)
	e.exec(t, "INSERT INTO space_file_versions (entry_id, version, file_id, size, created_by, created_at) VALUES (?, 1, ?, 1, ?, ?)", entry, id, user, t0)
	return id
}

func TestCheckContent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, err := e.svc.publisher(ctx, li)
	if err != nil {
		t.Fatal(err)
	}
	all := &protocol.NoticeScope{Kind: "depts", DeptIDs: []int64{3}}
	for _, c := range []struct {
		req     protocol.NoticeDraftSaveRequest
		publish bool
		want    string // 出错的字段或错误码，空表示通过
	}{
		{protocol.NoticeDraftSaveRequest{}, false, ""},
		{protocol.NoticeDraftSaveRequest{}, true, "map[body_html:required title:required]"},
		{protocol.NoticeDraftSaveRequest{Title: " ", BodyHTML: "<p>&nbsp;</p><script>a</script>", Scope: all}, true, "map[body_html:required title:required]"},
		{protocol.NoticeDraftSaveRequest{Title: strings.Repeat("字", 60), BodyHTML: strings.Repeat("字", maxBody), Scope: all}, true, ""},
		{protocol.NoticeDraftSaveRequest{Title: strings.Repeat("字", 61), BodyHTML: strings.Repeat("字", maxBody+1)}, false, "map[body_html:too_long title:too_long]"},
		{protocol.NoticeDraftSaveRequest{BodyHTML: strings.Repeat("字", maxBody) + `<img src="x">`}, false, ""}, // 按净化后的长度算
		{protocol.NoticeDraftSaveRequest{Scope: &protocol.NoticeScope{Kind: "x"}, PublishDeptID: -1}, false, "map[publish_dept_id:invalid scope.kind:invalid]"},
		{protocol.NoticeDraftSaveRequest{Scope: &protocol.NoticeScope{Kind: "all"}}, false, protocol.CodeNoticeScopeNotAllowed},
		{protocol.NoticeDraftSaveRequest{PublishDeptID: 4}, false, protocol.CodeNoticeScopeNotAllowed},
		{protocol.NoticeDraftSaveRequest{PublishDeptID: 5}, false, protocol.CodeNotFound},
		{protocol.NoticeDraftSaveRequest{AttachmentFileIDs: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}}, false, "map[attachment_file_ids:too_many]"},
		{protocol.NoticeDraftSaveRequest{AttachmentFileIDs: []int64{999}}, false, protocol.CodeNotFound},
	} {
		_, err := e.svc.check(ctx, p, c.req, c.publish)
		got := ""
		var fe *file.Error
		if errors.As(err, &fe) {
			if got = fe.Body.Code; got == protocol.CodeInvalidRequest {
				got = fmt.Sprint(fe.Body.Details["fields"])
			}
		} else if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%.80s：%s，应为 %s", fmt.Sprint(c.req), got, c.want)
		}
	}
	c, err := e.svc.check(ctx, p, protocol.NoticeDraftSaveRequest{Title: " 标题 ", BodyHTML: "<p>正文</p>", Scope: all}, true)
	if err != nil || c.title != "标题" || c.plain != "正文" || c.dept != 3 {
		t.Errorf("内容 = %+v %v", c, err)
	}
}

// 附件的来源：本人上传的、文件库里能访问的可以用，别人的不行；用在第二处时新建记录。
func TestAttach(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, err := e.svc.publisher(ctx, li)
	if err != nil {
		t.Fatal(err)
	}
	mine, lib := e.file(t, li, "notice", "a.txt"), e.spaceFile(t, li, "值班安排", "b.txt")
	for _, id := range []int64{e.file(t, admin, "notice", "c.txt"), e.file(t, li, "chat", "d.txt"), e.spaceFile(t, wang, "私人", "e.txt")} {
		var fe *file.Error
		if _, err := e.svc.check(ctx, p, protocol.NoticeDraftSaveRequest{AttachmentFileIDs: []int64{id}}, false); !errors.As(err, &fe) ||
			!strings.Contains(fmt.Sprint(fe.Body.Details), "not_allowed") {
			t.Errorf("文件 %d 不能用作附件：%v", id, err)
		}
	}
	c, err := e.svc.check(ctx, p, protocol.NoticeDraftSaveRequest{AttachmentFileIDs: []int64{lib, mine, lib}}, false)
	if err != nil {
		t.Fatal(err)
	}
	put := func(ann int64, files []attachment, have ...int64) (ids []int64) {
		t.Helper()
		if err := e.svc.inTx(ctx, func(_ *sql.Tx, q *db.Queries) (err error) {
			ids, err = attach(ctx, q, li, ann, files, have, t0)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	draft := put(0, c.files)
	if len(draft) != 2 || draft[1] != mine || draft[0] == lib {
		t.Fatalf("草稿的附件 = %v", draft)
	}
	got, err := attachments(ctx, e.svc.q, marshal(draft))
	if err != nil || got[0].File.Name != "b.txt" || got[0].Source != "李娜的个人空间 / 值班安排" || got[1].File.Name != "a.txt" || got[1].Source != "" {
		t.Errorf("附件 = %+v %v", got, err)
	}
	own := []attachment{{id: draft[0]}, {id: draft[1]}}
	if again := put(0, own, draft...); !slices.Equal(again, draft) {
		t.Errorf("再存同一份草稿 = %v", again)
	}
	if other := put(0, own); other[0] == draft[0] || other[1] == draft[1] {
		t.Errorf("放进另一份草稿应新建记录：%v", other)
	}
	if ann := put(7, own); !slices.Equal(ann, draft) {
		t.Errorf("草稿的附件应直接绑定到公告：%v", ann)
	}
	second := put(8, own)
	if got, _ := attachments(ctx, e.svc.q, marshal(second)); second[0] == draft[0] || got[0].Source == "" {
		t.Errorf("用到第二条公告应新建记录并带上位置：%v %+v", second, got)
	}
}
