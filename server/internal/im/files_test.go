package im

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/file"
	"im/server/internal/protocol"
	"im/server/internal/settings"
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

// addPNG 登记一个收藏表情，图片是真的。
func (e *sendEnv) addPNG(t *testing.T, uploader int64, name string, w, h int) int64 {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	id := e.addFile(t, uploader, protocol.FilePurposeSticker, 0, name, int64(b.Len()))
	blob, wrapped, err := e.disk.PutBlob(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, created_at) VALUES (?, ?, ?, ?)", blob[:], b.Len(), wrapped, t0)
	e.exec(t, "UPDATE files SET blob_id = ? WHERE id = ?", blob[:], id)
	return id
}

// noOffice 只让 Office 文件能排上转换，这里不会真的去转。
type noOffice struct{ file.Converter }

// withFiles 接上真实的文件模块。
func (e *sendEnv) withFiles(t *testing.T) *file.Service {
	t.Helper()
	kek, _ := file.NewKEK(make([]byte, 32))
	disk, err := file.NewDisk(t.TempDir(), kek)
	if err != nil {
		t.Fatal(err)
	}
	fs := file.New(file.Config{DB: e.conn, Disk: disk, Settings: settings.New(e.conn), Office: noOffice{}})
	e.svc.files, e.disk = fs, disk
	return fs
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
	e.withFiles(t)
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
	wide := e.addPNG(t, 1, "很宽.png", 2049, 1)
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
		{1, "sticker", `{"file":{"id":` + id(wide) + `},"width":1,"height":1}`, protocol.CodeInvalidRequest, `"content.file.id":"too_large_dimensions"`},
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
	gif := e.addPNG(t, 1, "赞.png", 1, 2048)
	rs, err := e.send(1, conv, 4, "sticker", `{"file":{"id":`+id(gif)+`},"width":5,"height":5}`)
	if err != nil || e.fileOf(t, rs).ID == gif {
		t.Fatalf("发表情 = %+v, %v", rs, err)
	}
	var sent protocol.StickerContent
	if err := json.Unmarshal(rs.Content, &sent); err != nil || sent.Width != 1 || sent.Height != 2048 {
		t.Errorf("表情的宽高应是图片自己的 = %+v %v", sent, err)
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

// 不连数据库：改写内容里的文件引用，转发时去掉引用回复；聊天记录改各条目的，嵌套的不动。
func TestMapFiles(t *testing.T) {
	add := func(_ string, ref *protocol.FileRef) error { ref.ID += 100; return nil }
	for _, c := range []struct {
		kind, in, want string
		drop           bool
	}{
		{"image", `{"file":{"id":1,"name":"a.png"},"width":2,"height":3,"quote":{"msg_id":"x"}}`,
			`{"file":{"id":101,"name":"a.png"},"width":2,"height":3}`, true},
		{"file", `{"file":{"id":1},"quote":{"msg_id":"x"}}`, `{"file":{"id":101},"quote":{"msg_id":"x"}}`, false},
		{"sticker", `{"file":{"id":7},"width":1,"height":1}`, `{"file":{"id":107},"width":1,"height":1}`, false},
		{"text", `{"text":"x"}`, `{"text":"x"}`, false},
		{"link", `{"title":"t","url":"u","image":{"id":3}}`, `{"title":"t","url":"u","image":{"id":103}}`, false},
		{"link", `{"title":"t","url":"u"}`, `{"title":"t","url":"u"}`, false},
		{"chat_record", `{"title":"t","items":[{"sender_kind":"user","sender_name":"a","kind":"file","content":{"file":{"id":5}},"sent_at":"2027-01-11T01:20:00Z"},` +
			`{"sender_kind":"user","sender_name":"b","kind":"chat_record","content":{"title":"n"},"sent_at":"2027-01-11T01:20:00Z"}]}`,
			`{"title":"t","items":[{"sender_kind":"user","sender_name":"a","kind":"file","content":{"file":{"id":105}},"sent_at":"2027-01-11T01:20:00Z"},` +
				`{"sender_kind":"user","sender_name":"b","kind":"chat_record","content":{"title":"n"},"sent_at":"2027-01-11T01:20:00Z"}]}`, false},
	} {
		got, err := mapFiles(c.kind, json.RawMessage(c.in), c.drop, add)
		if err != nil || string(got) != c.want {
			t.Errorf("%s:\n got %s, %v\nwant %s", c.kind, got, err, c.want)
		}
	}
}

// 验收（convs.md「能转发哪些消息」）：图片、文件和带文件的聊天记录能转发，文件在目标会话里是新记录、目标成员能访问；
// 已退群的人不能再转发其中的文件。
func TestForwardFiles(t *testing.T) {
	e := newSendEnv(t)
	fs := e.withFiles(t)
	ctx := context.Background()
	a, b := newGroup(t, e.svc.store, 1, 2), newGroup(t, e.svc.store, 1, 3)
	photo, doc := e.addFile(t, 1, "chat", a, "图.png", 100), e.addFile(t, 2, "chat", a, "方案.docx", 100)
	if _, err := e.send(1, a, 1, "image", `{"file":{"id":`+strconv.FormatInt(photo, 10)+`},"width":1,"height":1}`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.send(2, a, 2, "file", `{"file":{"id":`+strconv.FormatInt(doc, 10)+`},"quote":{"msg_id":"`+testID(1).String()+`"}}`); err != nil {
		t.Fatal(err)
	}
	fwd := func(uid, from int64, req int, mode string, target int64, msgs ...string) ([]protocol.Message, error) {
		n := len(e.push.pushes)
		r, err := e.svc.Forward(ctx, uid, from, protocol.ConvForwardRequest{ID: testID(200 + req).String(), MsgIDs: msgs,
			Mode: mode, TargetConvIDs: []int64{target}})
		if err == nil && r.Items[0].Err != nil {
			err = &Error{Body: *r.Items[0].Err}
		}
		var out []protocol.Message
		for _, p := range e.push.pushes[n:] {
			out = append(out, p.msg)
		}
		return out, err
	}
	canSee := func(user int64, ref protocol.FileRef) bool {
		_, err := fs.Info(ctx, user, ref.ID)
		return err == nil
	}

	got, err := fwd(1, a, 1, "each", b, testID(1).String(), testID(2).String())
	if err != nil || len(got) != 2 || strings.Contains(string(got[1].Content), "quote") {
		t.Fatalf("逐条转发 = %+v, %v", got, err)
	}
	img := e.fileOf(t, &protocol.MsgSendResponse{Content: got[0].Content})
	if img.ID == photo || img.Name != "图.png" || !canSee(3, img) || canSee(2, img) {
		t.Errorf("转发后的图片 %+v：目标成员应能访问，来源会话的人不能", img)
	}

	got, err = fwd(1, a, 2, "merged", b, testID(1).String(), testID(2).String())
	var rc protocol.ChatRecordContent
	if err != nil || json.Unmarshal(got[0].Content, &rc) != nil || len(rc.Items) != 2 {
		t.Fatalf("合并转发 = %+v, %v", got, err)
	}
	var item protocol.FileContent
	if json.Unmarshal(rc.Items[1].Content, &item) != nil || item.File.ID == doc || item.Quote != nil || !canSee(3, item.File) {
		t.Errorf("聊天记录里的文件 = %s", rc.Items[1].Content)
	}
	// 再把这条聊天记录逐条转发回 a：条目里的文件再为 a 新建记录
	got, err = fwd(1, b, 3, "each", a, got[0].ID)
	if err != nil || json.Unmarshal(got[0].Content, &rc) != nil || json.Unmarshal(rc.Items[1].Content, &item) != nil || !canSee(2, item.File) {
		t.Fatalf("转发聊天记录 = %+v, %v", got, err)
	}

	c := newGroup(t, e.svc.store, 2, 4)
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 2 WHERE conv_id = ? AND user_id = 2", a)
	_, err = fwd(2, a, 4, "each", c, testID(2).String())
	wantCode(t, err, protocol.CodeInvalidRequest)
}
