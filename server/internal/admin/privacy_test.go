package admin

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/protocol"
	"im/server/internal/search"
	"im/server/internal/settings"
)

// 验收：系统管理员调用任何读消息内容的接口都被拒绝。
// 会话和文件的接口按路由表逐个调用，以后新加的读接口也会被查到。
func TestSysadminCannotReadMessages(t *testing.T) {
	e := newEnv(t)
	const msgText, fileName, msgID = "投标底价", "底价明细.pdf", "01890a5d-ac96-774b-bcce-b302099a8057"
	conv := e.group(t, wang, zhang)
	if _, err := e.im.Send(t.Context(), gateway.Identity{UserID: wang}, protocol.MsgSendRequest{ID: msgID, ConvID: conv, Kind: "text",
		Content: json.RawMessage(`{"text":"` + msgText + `"}`)}, nil); err != nil {
		t.Fatal(err)
	}
	kek, err := file.NewKEK(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	disk, err := file.NewDisk(t.TempDir(), kek)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("%PDF-1.4 " + msgText)
	blob, wrapped, err := disk.PutBlob(data)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, created_at) VALUES (?, ?, ?, ?)", blob[:], len(data), wrapped, t0)
	e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at)
		VALUES (?, 2, 'aaaaaaaaaaaaaaaa', 'user', ?, 'file', '{}', ?, 0, ?)`, conv, wang, fileName, t0)
	e.exec(t, "UPDATE conversations SET max_seq = 2 WHERE id = ?", conv)
	fileID := e.exec(t, `INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, conv_id, msg_id, bound_at, created_at)
		VALUES (?, ?, 'application/pdf', 'user', ?, 'chat', ?, 'aaaaaaaaaaaaaaaa', ?, ?)`, blob[:], fileName, wang, conv, t0, t0)

	var user int64
	login, who := func(*gin.Context) {}, func(*gin.Context) int64 { return user }
	r := gin.New()
	im.NewHandler(e.im, login, who).Register(r)
	file.NewHandler(file.New(file.Config{DB: e.conn, Disk: disk, Settings: settings.New(e.conn)}), login, func(*gin.Context) (int64, string, []byte) { return user, "dv", nil }).Register(r)
	search.NewHandler(search.NewService(e.conn, nil, im.NewStore(e.conn), nil), login, who).Register(r)
	do := func(u int64, method, path string, body any) (int, string) {
		t.Helper()
		raw, _ := json.Marshal(body)
		user = u
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(raw))))
		return w.Code, w.Body.String()
	}
	leaks := func(name, body string) {
		t.Helper()
		if strings.Contains(body, msgText) || strings.Contains(body, fileName) {
			t.Errorf("%s 泄露了内容：%s", name, body)
		}
	}
	ids := strings.NewReplacer(":conv_id", fmt.Sprint(conv), ":file_id", fmt.Sprint(fileID), ":msg_id", msgID, ":user_id", fmt.Sprint(zhang))
	n := 0
	for _, rt := range r.Routes() {
		if !strings.Contains(rt.Path, ":conv_id") && !strings.Contains(rt.Path, ":file_id") {
			continue
		}
		code, body := do(root, rt.Method, ids.Replace(rt.Path), nil)
		leaks(rt.Method+" "+rt.Path, body)
		if rt.Method != "GET" && !strings.HasSuffix(rt.Path, "/download-ticket") {
			continue // 写操作没带请求体，只看有没有泄露
		}
		if n++; code != 403 && code != 404 {
			t.Errorf("系统管理员 %s %s = %d %s", rt.Method, rt.Path, code, body)
		}
	}
	if n < 11 {
		t.Errorf("只查到 %d 个读接口", n)
	}
	own := e.group(t, root, li)
	for _, c := range []struct {
		method, path string
		body         any
		member, root int // 会话成员和系统管理员各应得到的状态；0 是不查（会改数据，或要 Redis）
	}{
		{"GET", fmt.Sprintf("/api/v1/convs/%d/messages", conv), nil, 200, 404},
		{"GET", fmt.Sprintf("/api/v1/convs/%d/files", conv), nil, 200, 404},
		{"GET", fmt.Sprintf("/api/v1/files/%d", fileID), nil, 200, 404},
		{"POST", fmt.Sprintf("/api/v1/files/%d/download-ticket", fileID), nil, 0, 404},
		{"GET", fmt.Sprintf("/api/v1/files/%d/download", fileID), nil, 200, 404},
		{"GET", fmt.Sprintf("/api/v1/search/messages?q=底价&conv_id=%d", conv), nil, 200, 403},
		{"POST", fmt.Sprintf("/api/v1/convs/%d/forward", conv), protocol.ConvForwardRequest{ID: "01890a5d-ac96-774b-bcce-b302099a8058", MsgIDs: []string{msgID}, Mode: "each",
			TargetConvIDs: []int64{own}}, 0, 404},
	} {
		if c.member != 0 {
			if code, body := do(wang, c.method, c.path, c.body); code != c.member {
				t.Errorf("会话成员 %s %s = %d %s", c.method, c.path, code, body)
			}
		}
		code, body := do(root, c.method, c.path, c.body)
		leaks(c.path, body)
		if code != c.root {
			t.Errorf("系统管理员 %s %s = %d %s，应为 %d", c.method, c.path, code, body, c.root)
		}
	}

	// 长连接上的帧
	ctx := t.Context()
	if list, err := e.im.SyncConvs(ctx, root); err != nil || len(list.Items) != 1 || list.Items[0].ID != own {
		t.Errorf("系统管理员的会话列表 = %+v %v", list, err)
	}
	_, e1 := e.im.SyncMsgs(ctx, root, protocol.SyncMsgsRequest{ConvID: conv})
	_, e2 := e.im.ReadMark(ctx, root, protocol.ReadMarkRequest{ConvID: conv, ReadSeq: 1}, nil)
	_, e3 := e.im.Recall(ctx, root, protocol.MsgRecallRequest{ConvID: conv, MsgID: msgID})
	for name, err := range map[string]error{"sync.msgs": e1, "read.mark": e2, "msg.recall": e3, "conv.watch": e.im.CanWatch(ctx, root, conv)} {
		if err == nil {
			t.Errorf("系统管理员 %s 应被拒绝", name)
		}
	}

	// 后台接口都不返回消息正文、文件内容和文件名。
	for _, rt := range e.h.routes() {
		if rt.method == "GET" {
			_, w := e.send(t, root, httptest.NewRequest("GET", prefix+strings.NewReplacer(":user_id", "9", ":dept_id", "3").Replace(rt.path), nil))
			leaks(rt.path, w.Body.String())
		}
	}
	e.audits = nil
}
