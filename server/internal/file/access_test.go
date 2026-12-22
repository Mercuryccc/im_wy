package file

import (
	"context"
	"errors"
	"testing"

	"im/server/internal/protocol"
)

// file 存一个内容为 data 的文件并登记文件记录（不经上传流程）。
func (e *env) file(t *testing.T, uploader int64, purpose string, conv int64, data []byte) int64 {
	t.Helper()
	id, wrapped, err := e.disk.PutBlob(data)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, created_at) VALUES (?, ?, ?, ?)", id[:], len(data), wrapped, t0)
	res, err := e.conn.Exec(`INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, conv_id, created_at)
		VALUES (?, '季度报告.pdf', 'application/pdf', 'user', ?, ?, NULLIF(?, 0), ?)`, id[:], uploader, purpose, conv, t0)
	if err != nil {
		t.Fatal(err)
	}
	fid, _ := res.LastInsertId()
	return fid
}

// bind 把文件放进会话 conv 里序号为 seq 的消息。
func (e *env) bind(t *testing.T, fileID, conv, seq int64, recalled bool) {
	t.Helper()
	msg := randBytes(16)
	var at any
	if recalled {
		at = t0
	}
	e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at, recalled_at)
		VALUES (?, ?, ?, 'user', 1, 'file', '{}', '', 0, ?, ?)`, conv, seq, msg, t0, at)
	e.exec(t, "UPDATE files SET msg_id = ?, bound_at = ? WHERE id = ?", msg, t0, fileID)
}

func TestAccess(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active", 2: "active", 3: "left"})
	e.exec(t, "UPDATE conversation_members SET joined_seq = 10 WHERE user_id = 2")
	e.exec(t, "UPDATE conversation_members SET left_seq = 8 WHERE user_id = 3")
	gone := e.group(t, map[int64]string{5: "dissolved"})
	e.exec(t, "UPDATE conversation_members SET left_seq = 6 WHERE conv_id = ?", gone)

	data := []byte("x")
	unbound := e.file(t, 1, "chat", conv, data)
	old := e.file(t, 1, "chat", conv, data)
	e.bind(t, old, conv, 5, false)
	recalled := e.file(t, 1, "chat", conv, data)
	e.bind(t, recalled, conv, 12, true)
	before := e.file(t, 5, "chat", gone, data)
	e.bind(t, before, gone, 5, false)
	after := e.file(t, 5, "chat", gone, data)
	e.bind(t, after, gone, 7, false)
	sticker := e.file(t, 1, "sticker", 0, data)
	avatar := e.file(t, 1, "avatar", 0, data)

	cases := []struct {
		name         string
		user, file   int64
		code, reason string
	}{
		{"没被引用：上传人", 1, unbound, "", ""},
		{"没被引用：别人", 2, unbound, protocol.CodeNotFound, ""},
		{"成员", 1, old, "", ""},
		{"入群前的消息", 2, old, protocol.CodeNotFound, ""},
		{"退了群", 3, old, protocol.CodeNotFound, ""},
		{"不是成员", 9, old, protocol.CodeNotFound, ""},
		{"已撤回", 1, recalled, protocol.CodeFileGone, protocol.FileGoneRecalled},
		{"已撤回：入群后的成员", 2, recalled, protocol.CodeFileGone, protocol.FileGoneRecalled},
		{"已撤回：不是成员", 9, recalled, protocol.CodeNotFound, ""},
		{"解散前的消息", 5, before, "", ""},
		{"解散后的序号", 5, after, protocol.CodeNotFound, ""},
		{"收藏的表情：本人", 1, sticker, "", ""},
		{"收藏的表情：别人", 2, sticker, protocol.CodeNotFound, ""},
		{"头像不经本模块", 1, avatar, protocol.CodeNotFound, ""},
		{"不存在", 1, avatar + 100, protocol.CodeNotFound, ""},
	}
	for _, c := range cases {
		f, err := e.svc.Info(ctx, c.user, c.file)
		if c.code == "" {
			if err != nil || f.ID != c.file {
				t.Errorf("%s：%+v, %v", c.name, f, err)
			}
			continue
		}
		var got *Error
		if !errors.As(err, &got) || got.Body.Code != c.code || (c.reason != "" && got.Body.Details["reason"] != c.reason) {
			t.Errorf("%s：err = %v，应为 %s %s", c.name, err, c.code, c.reason)
		}
	}
}
