package im

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/file"
	"im/server/internal/protocol"
)

// addFile 登记一条文件记录（blob 只有元数据，发消息用不到内容）。
func (e *sendEnv) addFile(t *testing.T, uploader int64, purpose string, conv int64, name string, size int64) int64 {
	t.Helper()
	blob := make([]byte, 16)
	_, _ = rand.Read(blob)
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, created_at) VALUES (?, ?, ?, ?)", blob, size, blob, t0)
	res, err := e.conn.Exec(`INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, conv_id, created_at)
		VALUES (?, ?, 'application/octet-stream', 'user', ?, ?, NULLIF(?, 0), ?)`, blob, name, uploader, purpose, conv, t0)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (e *sendEnv) fileOf(t *testing.T, r *protocol.MsgSendResponse) protocol.FileRef {
	t.Helper()
	var c struct {
		File protocol.FileRef `json:"file"`
	}
	if err := json.Unmarshal(r.Content, &c); err != nil {
		t.Fatal(err)
	}
	return c.File
}

// 验收（files.md「在消息里使用文件」）：本会话还没被引用的文件直接绑定，其他情况新建记录；不能用别人的未发文件、
// 已撤回的文件；表情只收小图片；重发不多建记录。
func TestSendFiles(t *testing.T) {
	e := newSendEnv(t)
	kek, _ := file.NewKEK(make([]byte, 32))
	disk, err := file.NewDisk(t.TempDir(), kek)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.files = file.New(file.Config{DB: e.conn, Disk: disk})
	conv := newGroup(t, e.svc.store, 1, 2, 3)
	other := newGroup(t, e.svc.store, 2, 4)
	photo := e.addFile(t, 2, "chat", conv, "机房.png", 2048)
	count := func() (n int) {
		_ = e.conn.QueryRow("SELECT COUNT(*) FROM files").Scan(&n)
		return n
	}
	before := count()

	img := `{"file":{"id":` + strconv.FormatInt(photo, 10) + `,"name":"伪造.exe","size":1},"width":640,"height":480}`
	r, err := e.send(2, conv, 1, "image", img)
	if err != nil || e.fileOf(t, r) != (protocol.FileRef{ID: photo, Name: "机房.png", Size: 2048, Mime: "application/octet-stream"}) {
		t.Fatalf("发图片 = %+v, %v", r, err)
	}
	if p := e.push.pushes[0].msg; !strings.Contains(string(p.Content), `"id":`+strconv.FormatInt(photo, 10)) {
		t.Errorf("推送的内容 = %s", p.Content)
	}
	if again, err := e.send(2, conv, 1, "image", img); err != nil || again.Seq != r.Seq || count() != before {
		t.Fatalf("重发 = %+v, %v，文件记录 %d 条", again, err, count())
	}
	var text string
	_ = e.conn.QueryRow("SELECT content_text FROM messages WHERE conv_id = ? AND seq = ?", conv, r.Seq).Scan(&text)
	if text != "机房.png" {
		t.Errorf("检索文本 = %q", text)
	}

	// 同一文件别人再发一次、发到别的会话：都新建记录，上传人记为发送者
	f := `{"file":{"id":` + strconv.FormatInt(photo, 10) + `}}`
	r2, err := e.send(3, conv, 2, "file", f)
	if err != nil || e.fileOf(t, r2).ID == photo {
		t.Fatalf("再发一次 = %+v, %v", r2, err)
	}
	r3, err := e.send(2, other, 3, "file", f)
	if err != nil {
		t.Fatal(err)
	}
	var uploader, convID int64
	_ = e.conn.QueryRow("SELECT uploader_id, conv_id FROM files WHERE id = ?", e.fileOf(t, r2).ID).Scan(&uploader, &convID)
	if uploader != 3 || convID != conv {
		t.Errorf("再发一次的记录 uploader=%d conv=%d", uploader, convID)
	}
	_ = e.conn.QueryRow("SELECT conv_id FROM files WHERE id = ?", e.fileOf(t, r3).ID).Scan(&convID)
	if convID != other || count() != before+2 {
		t.Errorf("别的会话的记录 conv=%d，共 %d 条", convID, count())
	}

	draft := e.addFile(t, 2, "chat", conv, "草稿.docx", 10)
	big := e.addFile(t, 1, "chat", conv, "大.gif", protocol.StickerMaxBytes+1)
	zip := e.addFile(t, 1, "chat", conv, "包.zip", 10)
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	for _, c := range []struct {
		uid         int64
		kind, body  string
		code, field string
	}{
		{1, "file", `{"file":{"id":` + id(draft) + `}}`, protocol.CodeNotFound, ""}, // 别人还没发出的文件
		{1, "image", `{"file":{"id":` + id(zip) + `},"width":1,"height":1}`, protocol.CodeInvalidRequest, "not_image"},
		{1, "sticker", `{"file":{"id":` + id(zip) + `},"width":1,"height":1}`, protocol.CodeInvalidRequest, "not_image"},
		{1, "sticker", `{"file":{"id":` + id(big) + `},"width":1,"height":1}`, protocol.CodeInvalidRequest, "too_large"},
		{1, "sticker", `{"file":{"id":` + id(photo) + `},"width":1,"height":1,"quote":{"msg_id":"x"}}`, protocol.CodeInvalidRequest, "not_allowed"},
		{1, "image", `{"file":{"id":` + id(photo) + `}}`, protocol.CodeInvalidRequest, "content.width"},
		{1, "file", `{"file":{}}`, protocol.CodeInvalidRequest, "content.file.id"},
	} {
		_, err := e.send(c.uid, conv, 100, c.kind, c.body)
		var ae *Error
		if !errors.As(err, &ae) || ae.Body.Code != c.code || !strings.Contains(jsonString(ae.Body.Details), c.field) {
			t.Errorf("%s %s = %v", c.kind, c.body, err)
		}
	}

	// 发表情：新建记录；没有检索文本
	gif := e.addFile(t, 1, "sticker", 0, "赞.gif", 4096)
	rs, err := e.send(1, conv, 4, "sticker", `{"file":{"id":`+id(gif)+`},"width":120,"height":120}`)
	if err != nil || e.fileOf(t, rs).ID == gif {
		t.Fatalf("发表情 = %+v, %v", rs, err)
	}
	_ = e.conn.QueryRow("SELECT content_text FROM messages WHERE conv_id = ? AND seq = ?", conv, rs.Seq).Scan(&text)
	if text != "" {
		t.Errorf("表情的检索文本 = %q", text)
	}

	// 原消息撤回后，它的文件不能再拿来发
	e.exec(t, "UPDATE messages SET recalled_at = ? WHERE conv_id = ? AND seq = ?", t0, conv, r.Seq)
	_, err = e.send(3, conv, 5, "file", f)
	wantCode(t, err, protocol.CodeNotFound)
}
