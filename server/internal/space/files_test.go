package space

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"

	"im/server/internal/file"
	"im/server/internal/protocol"
)

// upload 直接写一条 user 上传到空间、还没登记的文件记录。
func (e *env) upload(t *testing.T, user, space int64, name, data string) int64 {
	t.Helper()
	blob := e.blob(t, data)
	return e.exec(t, `INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, space_id, created_at)
		VALUES (?, ?, ?, 'user', ?, 'space', ?, ?)`, blob[:], name, file.MimeOf(name), user, space, t0)
}

// putFile 在目录里建一个有真实内容的文件，返回目录项和文件记录的 ID。
func (e *env) putFile(t *testing.T, user, space, parent int64, name, data string) (entry, fileID int64) {
	t.Helper()
	fileID = e.upload(t, user, space, name, data)
	entry = e.put(t, space, parent, name, int64(len(data)), 0)
	e.exec(t, "UPDATE space_entries SET file_id = ? WHERE id = ?", fileID, entry)
	e.exec(t, "INSERT INTO space_file_versions (entry_id, version, file_id, size, created_by, created_at) VALUES (?, 1, ?, ?, ?, ?)",
		entry, fileID, len(data), user, t0)
	e.exec(t, "UPDATE files SET bound_at = ? WHERE id = ?", t0, fileID)
	e.exec(t, "UPDATE spaces SET used_bytes = used_bytes + ? WHERE id = ?", len(data), space)
	return entry, fileID
}

// code 是业务错误的错误码；成功时为空。
func code(t *testing.T, err error) string {
	t.Helper()
	var fe *file.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &fe):
		return fe.Body.Code
	}
	t.Fatal(err)
	return ""
}

func (e *env) readers(t *testing.T, fileID int64) []int64 {
	t.Helper()
	out := []int64{}
	for _, u := range []int64{wang, zhang, wu, li, qian, chen, zhao, admin} {
		_, err := e.files.Info(context.Background(), u, fileID)
		// “发到会话”用同一个判断
		used, useErr := e.files.Use(context.Background(), u, 1, protocol.MsgKindFile, fileID)
		if c := code(t, useErr); c != code(t, err) || used.Bind {
			t.Errorf("%d 发到会话 = %s、%v", u, c, used.Bind)
		}
		switch c := code(t, err); c {
		case "":
			out = append(out, u)
		case protocol.CodeNotFound:
		default:
			t.Fatalf("%d 读文件 = %s", u, c)
		}
	}
	return out
}

// 文件（下载、预览、缩略图都经同一个判断）只有能访问所在目录项的人能读；没登记的只有上传人。
func TestFileAccess(t *testing.T) {
	e := newEnv(t)
	dept, mine := e.spaceID(t, wang, dept3), e.spaceID(t, li, personal)
	check := func(what string, fileID int64, want ...int64) {
		t.Helper()
		if got := e.readers(t, fileID); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s = %v，应为 %v", what, got, want)
		}
	}
	check("没登记的", e.upload(t, wang, dept, "a.txt", "a"), wang)

	entry, f := e.putFile(t, wang, dept, 0, "b.txt", "b")
	old := e.upload(t, wang, dept, "b0.txt", "b0") // 历史版本
	e.exec(t, "INSERT INTO space_file_versions (entry_id, version, file_id, size, created_by, created_at) VALUES (?, 2, ?, 2, ?, ?)", entry, old, wang, t0)
	e.exec(t, "INSERT INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?)", dept, wu, t0)
	members := []int64{wang, zhang, wu, li, zhao}
	check("部门空间的文件", f, members...)
	check("历史版本", old, members...)
	e.org(t, "UPDATE user_departments SET dept_id = 4 WHERE user_id = ?", wang) // 上传人调离部门后也不能再读
	check("上传人调离后", f, zhang, wu, li, zhao)
	e.call(t, li, "DELETE", fmt.Sprintf("/%d/entries/%d", dept, entry), "", 204, nil)
	check("回收站里的", f)
	check("回收站里的历史版本", old)

	a := e.mkdir(t, li, mine, 0, "资料")
	b := e.mkdir(t, li, mine, a, "内层")
	_, shared := e.putFile(t, li, mine, b, "c.txt", "c")
	check("个人空间的", shared, li)
	e.share(t, mine, a, qian, "view")
	check("共享后", shared, li, qian)
	e.exec(t, "DELETE FROM space_shares")
	check("取消共享后", shared, li)
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", li)
	check("主人停用后", shared)

	conv := e.group(t, "项目周会", wang, qian, zhang)
	g := e.exec(t, "INSERT INTO spaces (kind, owner_ref, quota_bytes, created_at) VALUES ('group', ?, 100, ?)", conv, t0)
	_, gf := e.putFile(t, qian, g, 0, "d.txt", "d")
	check("群空间的", gf, wang, zhang, qian)
	e.exec(t, "UPDATE conversation_members SET status = 'left' WHERE conv_id = ? AND user_id = ?", conv, qian)
	check("上传人退群后", gf, wang, zhang)
	e.exec(t, "UPDATE conversation_members SET status = 'dissolved' WHERE conv_id = ? AND status = 'active'", conv)
	check("群解散后", gf, wang)
}

// 上传到空间前检查写权限、目录和剩余容量，完成时再检查一次。
func TestUploadCheck(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	sp, mine := e.spaceID(t, wang, dept3), e.spaceID(t, li, personal)
	dir := e.mkdir(t, wang, sp, 0, "资料")
	inner := e.mkdir(t, li, mine, 0, "共享")
	e.share(t, mine, inner, qian, "edit")
	e.share(t, mine, inner, zhang, "view")
	e.exec(t, "INSERT INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?)", sp, wu, t0)
	e.exec(t, "UPDATE spaces SET quota_bytes = 100, used_bytes = 60")
	data := []byte("hello")
	sum := sha256.Sum256(data)
	create := func(user, space, parent, size int64) (*protocol.UploadSession, error) {
		up, _, err := e.files.CreateUpload(ctx, user, protocol.UploadCreateRequest{Name: "a.txt", Size: size, SHA256: hex.EncodeToString(sum[:]),
			Purpose: protocol.FilePurposeSpace, SpaceID: space, ParentID: &parent})
		return up, err
	}
	for _, c := range []struct {
		user, space, parent, size int64
		want                      string
	}{
		{wang, sp, 0, 40, ""}, {wang, sp, dir, 5, ""}, {qian, mine, inner, 5, ""},
		{wang, sp, 0, 41, protocol.CodeSpaceQuotaExceeded}, {wu, sp, dir, 5, protocol.CodeSpaceReadOnly}, {zhang, mine, inner, 5, protocol.CodeSpaceReadOnly},
		{qian, sp, 0, 5, protocol.CodeNotFound}, {qian, mine, 0, 5, protocol.CodeNotFound}, {wang, sp, 99999, 5, protocol.CodeNotFound},
		{wang, 99999, 0, 5, protocol.CodeNotFound},
	} {
		if _, err := create(c.user, c.space, c.parent, c.size); code(t, err) != c.want {
			t.Errorf("%+v = %v", c, err)
		}
	}
	err := e.svc.CheckUpload(ctx, wang, sp, 0, 50)
	var fe *file.Error
	if !errors.As(err, &fe) || fmt.Sprint(fe.Body.Details) != "map[need_bytes:50 quota_bytes:100 used_bytes:60]" {
		t.Errorf("容量不足的 details = %v", err)
	}

	up, err := create(wang, sp, dir, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.files.UploadChunk(ctx, wang, up.UploadID, 0, hex.EncodeToString(sum[:]), int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "UPDATE spaces SET used_bytes = 96")
	if _, err := e.files.CompleteUpload(ctx, wang, up.UploadID); code(t, err) != protocol.CodeSpaceQuotaExceeded {
		t.Errorf("完成时容量不足 = %v", err)
	}
	e.exec(t, "UPDATE spaces SET used_bytes = 0")
	done, err := e.files.CompleteUpload(ctx, wang, up.UploadID)
	if err != nil || done.File == nil || done.File.SpaceID != sp {
		t.Fatalf("完成 = %+v，%v", done, err)
	}
}

func TestLocation(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, li, personal)
	a := e.mkdir(t, li, sp, 0, "值班")
	b := e.mkdir(t, li, sp, a, "一月")
	entry, id := e.putFile(t, li, sp, b, "a.txt", "a")
	_, top := e.putFile(t, li, sp, 0, "b.txt", "b")
	e.share(t, sp, b, wang, "view")
	for _, c := range []struct {
		user, file int64
		want       string
	}{{li, id, "李娜的个人空间 / 值班 / 一月"}, {li, top, "李娜的个人空间"}, {wang, id, "李娜的个人空间 / 一月"}} {
		if got, err := e.svc.Location(context.Background(), c.user, c.file); err != nil || got != c.want {
			t.Errorf("用户 %d 看文件 %d：%q %v，应为 %q", c.user, c.file, got, err, c.want)
		}
	}
	for _, c := range [][2]int64{{wang, top}, {qian, id}, {li, 999}} {
		if got, err := e.svc.Location(context.Background(), c[0], c[1]); err == nil {
			t.Errorf("用户 %d 不能访问文件 %d，返回了 %q", c[0], c[1], got)
		}
	}
	e.del(t, li, sp, entry)
	if _, err := e.svc.Location(context.Background(), li, id); err == nil {
		t.Error("回收站里的文件不应返回位置")
	}
}
