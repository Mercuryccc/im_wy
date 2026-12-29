package space

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// add 经接口登记文件；want 是 HTTP 状态。
func (e *env) add(t *testing.T, user, space, parent, fileID int64, name string, want int) (protocol.SpaceEntry, protocol.Error) {
	t.Helper()
	var out protocol.SpaceEntry
	err := e.call(t, user, "POST", fmt.Sprintf("/%d/files", space), fmt.Sprintf(`{"parent_id": %d, "file_id": %d, "name": %q}`, parent, fileID, name), want, &out)
	return out, err
}

func (e *env) used(t *testing.T, space int64) (n int64) {
	t.Helper()
	e.one(t, &n, "SELECT used_bytes FROM spaces WHERE id = ?", space)
	return n
}

// chatFile 建一个 user 在会话里发出的文件。
func (e *env) chatFile(t *testing.T, user, conv, seq int64, name, data string) int64 {
	t.Helper()
	id := e.upload(t, user, 0, name, data)
	msg := fmt.Sprintf("%016d", conv*1000+seq)
	e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at)
		VALUES (?, ?, ?, 'user', ?, 'file', '{}', '', 0, ?)`, conv, seq, msg, user, t0)
	e.exec(t, "UPDATE files SET purpose = 'chat', space_id = NULL, conv_id = ?, msg_id = ?, bound_at = ? WHERE id = ?", conv, msg, t0, id)
	return id
}

func TestAddFile(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	dir := e.mkdir(t, wang, sp, 0, "资料")
	e.flush()

	// 上传到本空间的直接登记，名称可以改
	up := e.upload(t, wang, sp, "草稿.txt", "hello")
	got, _ := e.add(t, wang, sp, dir, up, "报告.txt", 201)
	if got.File == nil || got.File.ID != up || got.Name != "报告.txt" || got.File.Name != "报告.txt" || got.File.Size != 5 || got.Version != 1 || got.ParentID != dir {
		t.Errorf("登记 = %+v %+v", got, got.File)
	}
	if push := e.flush(); !slices.Equal(push, []string{fmt.Sprintf("[9 17 19 21 50] [%d]", dir)}) {
		t.Errorf("推送 = %v", push)
	}
	var text string
	if e.one(t, &text, "SELECT CONCAT(b.text_status, f.bound_at IS NOT NULL) FROM files f JOIN blobs b ON b.id = f.blob_id WHERE f.id = ?", up); text != "pending1" {
		t.Errorf("登记后的文件记录 = %s", text)
	}
	// 同名（不区分大小写）成为新版本，名称沿用原来的
	e.now = t0.Add(time.Hour)
	v2, _ := e.add(t, li, sp, dir, e.upload(t, li, sp, "报告.TXT", "hello!!"), "", 200)
	if v2.ID != got.ID || v2.Version != 2 || v2.Name != "报告.txt" || v2.File.Name != "报告.txt" || v2.File.Size != 7 || v2.UpdatedBy.ID != li || !v2.UpdatedAt.Equal(e.now) {
		t.Errorf("新版本 = %+v %+v", v2, v2.File)
	}
	if n := e.used(t, sp); n != 12 {
		t.Errorf("已用 = %d，应为 12", n)
	}
	if last := e.audits[len(e.audits)-1]; last.Action != "space.add_file" || last.Detail["version"] != int32(2) || last.Detail["entry_id"] != got.ID {
		t.Errorf("操作日志 = %+v", last)
	}
	// 已登记的再登记一次是复制
	again, _ := e.add(t, wang, sp, 0, up, "", 201)
	if again.File.ID == up || again.Name != "报告.txt" || e.used(t, sp) != 17 {
		t.Errorf("再次登记 = %+v，已用 %d", again.File, e.used(t, sp))
	}

	// 以前收下的名字里有改变文字方向的字符：没给新名字的去掉再存，自己给的不收
	turned := e.upload(t, wang, sp, "工资\u202e表\u200e.docx", "y")
	_, err := e.add(t, wang, sp, dir, turned, "工资\u202e表.docx", 400)
	wantCode(t, err, protocol.CodeInvalidRequest)
	if v, _ := e.add(t, wang, sp, dir, turned, "", 201); v.Name != "工资表.docx" || v.File.Name != "工资表.docx" {
		t.Errorf("去掉以后 = %+v", v)
	}
	e.exec(t, "UPDATE spaces SET used_bytes = 17 WHERE id = ?", sp)

	up = e.upload(t, wang, sp, "资料", "x")
	_, err = e.add(t, wang, sp, 0, up, "", 409)
	if wantCode(t, err, protocol.CodeSpaceNameExists); err.Details["suggested_name"] != "资料 (1)" {
		t.Errorf("同名目录 = %v", err.Details)
	}
	e.exec(t, "UPDATE spaces SET quota_bytes = 17 WHERE id = ?", sp)
	_, err = e.add(t, wang, sp, dir, up, "", 409)
	if wantCode(t, err, protocol.CodeSpaceQuotaExceeded); fmt.Sprint(err.Details) != "map[need_bytes:1 quota_bytes:17 used_bytes:17]" {
		t.Errorf("容量不足 = %v", err.Details)
	}
	e.exec(t, "UPDATE spaces SET quota_bytes = 1000 WHERE id = ?", sp)
	for _, c := range []struct {
		body, want string
	}{
		{`{"file_id": 1}`, "map[parent_id:required]"}, {`{"parent_id": 0, "file_id": 0}`, "map[file_id:invalid]"},
		{`{"parent_id": 0, "file_id": 1, "name": "a|b"}`, "map[name:invalid_char]"},
	} {
		if err := e.call(t, wang, "POST", fmt.Sprintf("/%d/files", sp), c.body, 400, nil); fmt.Sprint(err.Details["fields"]) != c.want {
			t.Errorf("%s = %v", c.body, err.Details)
		}
	}
	// 目标目录要能写；别人没登记的上传不能用
	e.exec(t, "INSERT INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?)", sp, wu, t0)
	_, err = e.add(t, wu, sp, 0, up, "", 403)
	wantCode(t, err, protocol.CodeSpaceReadOnly)
	for _, c := range [][3]int64{{li, 0, up}, {wang, 0, 99999}, {wang, 99999, up}, {qian, 0, up}} {
		_, err = e.add(t, c[0], sp, c[1], c[2], "", 404)
		wantCode(t, err, protocol.CodeNotFound)
	}
}

// 存入文件库：本人能下载的聊天文件、别的空间和共享给他的文件都能存，内容不重复存储；其他的一律不存在。
func TestAddFromElsewhere(t *testing.T) {
	e := newEnv(t)
	mine := e.spaceID(t, wang, personal)
	conv := e.group(t, "项目周会", wang, qian)
	chat := e.chatFile(t, qian, conv, 1, "纪要.docx", "minutes")
	got, _ := e.add(t, wang, mine, 0, chat, "", 201)
	var same bool
	if e.one(t, &same, "SELECT a.blob_id = b.blob_id AND b.purpose = 'space' AND b.uploader_id = ? AND b.space_id = ? AND b.conv_id IS NULL AND b.msg_id IS NULL FROM files a JOIN files b ON b.id = ? WHERE a.id = ?",
		wang, mine, got.File.ID, chat); !same || got.File.ID == chat || got.Name != "纪要.docx" {
		t.Errorf("存入的文件 = %+v", got.File)
	}
	if n := e.used(t, mine); n != 7 {
		t.Errorf("已用 = %d", n)
	}
	// 退群后聊天文件不能再存，存过的不受影响
	e.exec(t, "UPDATE conversation_members SET status = 'left' WHERE conv_id = ? AND user_id = ?", conv, wang)
	_, err := e.add(t, wang, mine, 0, chat, "x.docx", 404)
	wantCode(t, err, protocol.CodeNotFound)
	if r := e.readers(t, got.File.ID); !slices.Equal(r, []int64{wang}) {
		t.Errorf("存入后能读的人 = %v", r)
	}
	// 撤回的不能存
	e.exec(t, "UPDATE messages SET recalled_at = ? WHERE conv_id = ?", t0, conv)
	_, err = e.add(t, qian, e.spaceID(t, qian, personal), 0, chat, "", 404)
	wantCode(t, err, protocol.CodeNotFound)

	dept, his := e.spaceID(t, li, dept3), e.spaceID(t, li, personal)
	_, df := e.putFile(t, li, dept, 0, "制度.txt", "rules")
	inner := e.mkdir(t, li, his, 0, "共享")
	_, sf := e.putFile(t, li, his, inner, "共享.txt", "shared")
	_, hidden := e.putFile(t, li, his, 0, "私人.txt", "private")
	e.share(t, his, inner, wang, "view")
	e.share(t, his, inner, qian, "edit")
	e.add(t, wang, mine, 0, df, "", 201)
	e.add(t, wang, mine, 0, sf, "", 201)
	_, err = e.add(t, wang, mine, 0, hidden, "", 404)
	wantCode(t, err, protocol.CodeNotFound)
	_, err = e.add(t, qian, his, inner, df, "", 404)
	wantCode(t, err, protocol.CodeNotFound)
	// 存进别人共享给我的文件夹（edit），算主人的容量
	before := e.used(t, his)
	own := e.upload(t, qian, his, "补充.txt", "more")
	if got, _ := e.add(t, qian, his, inner, own, "", 201); got.File.ID != own || got.UpdatedBy.ID != qian || e.used(t, his) != before+4 {
		t.Errorf("存进共享的文件夹 = %+v", got)
	}
	_, err = e.add(t, wang, his, inner, sf, "", 403)
	wantCode(t, err, protocol.CodeSpaceReadOnly)
}

// 只保留最近 20 个版本，第 21 个把最早的连同文件记录删掉并腾出容量。
func TestTrimVersions(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, personal)
	var first int64
	var last protocol.SpaceEntry
	for i := range maxVersions + 2 {
		id := e.upload(t, wang, sp, "a.txt", fmt.Sprintf("%02d", i))
		if i == 0 {
			first = id
		}
		want := 200
		if i == 0 {
			want = 201
		}
		last, _ = e.add(t, wang, sp, 0, id, "", want)
	}
	var where string
	e.one(t, &where, `SELECT CONCAT_WS(',', COUNT(*), MIN(version), MAX(version), (SELECT COUNT(*) FROM files WHERE id = ?), (SELECT COUNT(*) FROM files))
		FROM space_file_versions`, first)
	if last.Version != 22 || where != "20,3,22,0,20" || e.used(t, sp) != 40 {
		t.Errorf("版本 = %d，%s，已用 %d", last.Version, where, e.used(t, sp))
	}
}

func TestVersions(t *testing.T) {
	e := newEnv(t)
	sp := e.spaceID(t, wang, dept3)
	first, _ := e.add(t, wang, sp, 0, e.upload(t, wang, sp, "初稿.txt", "one"), "方案.txt", 201)
	e.now = t0.Add(time.Hour)
	e.add(t, li, sp, 0, e.upload(t, li, sp, "方案.txt", "two two"), "", 200)
	e.call(t, li, "PATCH", fmt.Sprintf("/%d/entries/%d", sp, first.ID), `{"name": "定稿.txt"}`, 200, nil)
	path := fmt.Sprintf("/%d/entries/%d/versions", sp, first.ID)

	var out protocol.SpaceEntry
	e.call(t, zhang, "POST", path+"/1/restore", "", 200, &out)
	if out.Version != 3 || out.File.Size != 3 || out.Name != "定稿.txt" || out.File.Name != "定稿.txt" || out.UpdatedBy.ID != zhang || e.used(t, sp) != 13 {
		t.Errorf("恢复后 = %+v %+v，已用 %d", out, out.File, e.used(t, sp))
	}
	var list protocol.SpaceVersionsResponse
	e.call(t, wang, "GET", path, "", 200, &list)
	var got []string
	for _, v := range list.Items {
		got = append(got, fmt.Sprint(v.Version, v.File.Name, v.File.Size, v.CreatedBy.DisplayName, v.RestoredFrom, v.Current, v.CreatedAt.Hour()))
	}
	want := []string{"3定稿.txt3张伟1 true 2", "2定稿.txt7李娜0 false 2", "1方案.txt3王强0 false 1"}
	if fmt.Sprint(got) != fmt.Sprint(want) || list.Items[0].File.ID != out.File.ID {
		t.Errorf("历史版本 = %v，应为 %v", got, want)
	}
	if r := e.readers(t, list.Items[2].File.ID); !slices.Equal(r, []int64{wang, zhang, wu, li, zhao}) {
		t.Errorf("能读旧版本的人 = %v", r)
	}
	if last := e.audits[len(e.audits)-1]; last.Action != "space.restore_version" || last.Detail["from_version"] != int32(1) || last.Detail["version"] != int32(3) {
		t.Errorf("操作日志 = %+v", last)
	}

	wantCode(t, e.call(t, wang, "POST", path+"/3/restore", "", 409, nil), protocol.CodeConflict)
	for _, v := range []string{"4", "0", "x"} {
		wantCode(t, e.call(t, wang, "POST", path+"/"+v+"/restore", "", 404, nil), protocol.CodeNotFound)
	}
	e.exec(t, "UPDATE spaces SET quota_bytes = 14")
	wantCode(t, e.call(t, wang, "POST", path+"/1/restore", "", 409, nil), protocol.CodeSpaceQuotaExceeded)
	e.exec(t, "INSERT INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?)", sp, wu, t0)
	e.call(t, wu, "GET", path, "", 200, nil)
	wantCode(t, e.call(t, wu, "POST", path+"/1/restore", "", 403, nil), protocol.CodeSpaceReadOnly)
	wantCode(t, e.call(t, qian, "GET", path, "", 404, nil), protocol.CodeNotFound)
	wantCode(t, e.call(t, qian, "POST", path+"/1/restore", "", 404, nil), protocol.CodeNotFound)
	dir := e.mkdir(t, wang, sp, 0, "目录")
	wantCode(t, e.call(t, wang, "GET", fmt.Sprintf("/%d/entries/%d/versions", sp, dir), "", 400, nil), protocol.CodeInvalidRequest)
	wantCode(t, e.call(t, wang, "POST", fmt.Sprintf("/%d/entries/%d/versions/1/restore", sp, dir), "", 404, nil), protocol.CodeNotFound)
}
