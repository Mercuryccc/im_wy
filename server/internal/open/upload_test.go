package open

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

const uploader = `{"name":"上传","scopes":["msg:send","file:upload"],"visible_scope":{"all":true},"group_ids":[1031],"ip_allowlist":["10.10.2.15"]}`

// upload 上传一个文件；fields 是依次写进表单的字段：file:名称 是文件，其他是普通字段。
func (e *env) upload(t *testing.T, token string, want int, code string, fields ...[2]string) protocol.OpenFileUploadResponse {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, f := range fields {
		w, err := form.CreateFormField(f[0])
		if name, ok := strings.CutPrefix(f[0], "file:"); ok {
			w, err = form.CreateFormFile("file", name)
		}
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(f[1]))
	}
	_ = form.Close()
	w, r := httptest.NewRecorder(), httptest.NewRequest("POST", "/open/v1/files", &body)
	r.RemoteAddr = "10.10.2.15:4000"
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", form.FormDataContentType())
	e.h.ServeHTTP(w, r)
	var got struct {
		protocol.OpenFileUploadResponse
		protocol.OpenError
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != want || got.Code != code {
		t.Fatalf("上传 %v = %d %s，应为 %d %s", fields, w.Code, w.Body, want, code)
	}
	return got.OpenFileUploadResponse
}

func TestUploadAndSend(t *testing.T) {
	e := newEnv(t)
	_, token := e.register(t, uploader)
	_, other := e.register(t, strings.Replace(uploader, "上传", "别的", 1))
	var pic bytes.Buffer
	_ = png.Encode(&pic, image.NewGray(image.Rect(0, 0, 40, 30)))
	e.audits = nil
	shot := e.upload(t, token, 201, "", [2]string{"file:screen.png", pic.String()}, [2]string{"name", "巡检截图.png"}) // name 可以在 file 后面
	if shot.FileID == 0 || shot.Name != "巡检截图.png" || shot.Size != int64(pic.Len()) || shot.Mime != "image/png" {
		t.Fatalf("上传 = %+v", shot)
	}
	if l := e.audits[0]; l.Action != "open.file.upload" || l.Target != fmt.Sprintf("file:%d", shot.FileID) || l.TargetLabel != "巡检截图.png" || l.Summary != "上传文件 · 巡检截图.png" || l.Detail["size"] != shot.Size {
		t.Errorf("操作日志 = %+v", l)
	}
	report := e.upload(t, token, 201, "", [2]string{"other", "忽略"}, [2]string{"file:夜间备份报告.txt", "正常"})

	first := e.sendTo(t, token, "1", toAlarm, "image", fmt.Sprintf(`{"file":{"id":%d,"name":"伪造"}}`, shot.FileID), 201, "")
	second := e.sendTo(t, token, "2", toWang, "image", fmt.Sprintf(`{"file":{"id":%d},"width":400,"height":300}`, shot.FileID), 201, "")
	third := e.sendTo(t, token, "3", toAlarm, "file", fmt.Sprintf(`{"file":{"id":%d}}`, report.FileID), 201, "")
	link := e.sendTo(t, token, "4", toAlarm, "link", fmt.Sprintf(`{"title":"周报","url":"https://a.local/","image":{"id":%d}}`, shot.FileID), 201, "")
	files := map[int64]bool{shot.FileID: true, report.FileID: true}
	for _, c := range []struct {
		m             protocol.OpenSendResponse
		name, text    string
		width, height int
	}{{first, "巡检截图.png", "巡检截图.png", 40, 30}, {second, "巡检截图.png", "巡检截图.png", 400, 300}, {third, "夜间备份报告.txt", "夜间备份报告.txt", 0, 0}, {link, "巡检截图.png", "周报", 0, 0}} {
		var raw, text string
		if err := e.conn.QueryRow("SELECT content, content_text FROM messages WHERE conv_id = ? AND seq = ?", c.m.ConvID, c.m.Seq).Scan(&raw, &text); err != nil {
			t.Fatal(err)
		}
		var got struct {
			File, Image   protocol.FileRef
			Width, Height int
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		ref := got.File
		if ref.ID == 0 {
			ref = got.Image
		}
		if ref.Name != c.name || text != c.text || got.Width != c.width || got.Height != c.height || files[ref.ID] {
			t.Errorf("消息 = %s，检索文字 %s", raw, text)
		}
		files[ref.ID] = true // 每条消息各有自己的文件记录
		var ok bool
		if err := e.conn.QueryRow("SELECT f.purpose = 'chat' AND f.uploader_kind = 'app' AND f.uploader_id = 1001 AND f.conv_id = m.conv_id FROM files f JOIN messages m ON m.id = f.msg_id WHERE f.id = ? AND m.seq = ? AND m.conv_id = ?",
			ref.ID, c.m.Seq, c.m.ConvID).Scan(&ok); err != nil || !ok {
			t.Errorf("文件记录 %d 不对：%v", ref.ID, err)
		}
	}
	e.sendTo(t, token, "5", toAlarm, "image", fmt.Sprintf(`{"file":{"id":%d}}`, report.FileID), 400, "invalid_request")
	e.sendTo(t, other, "6", toAlarm, "file", fmt.Sprintf(`{"file":{"id":%d}}`, report.FileID), 404, "not_found")
	for id := range files { // 消息里的文件是聊天文件，不能再拿来引用
		if id != shot.FileID && id != report.FileID {
			e.sendTo(t, token, "7", toAlarm, "file", fmt.Sprintf(`{"file":{"id":%d}}`, id), 404, "not_found")
		}
	}
	e.now = t0.Add(time.Hour)
	if dup := e.sendTo(t, token, "1", toAlarm, "text", hello, 200, ""); dup.MessageID != first.MessageID {
		t.Errorf("重发 = %+v", dup)
	}
	var chats int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM files WHERE purpose = 'chat'").Scan(&chats); err != nil || chats != 4 {
		t.Errorf("聊天文件 %d 条 %v", chats, err)
	}
}

func TestUploadRejected(t *testing.T) {
	e := newEnv(t)
	_, token := e.register(t, uploader)
	e.upload(t, token, 400, "invalid_request", [2]string{"name", "a.txt"})
	e.upload(t, token, 400, "invalid_request", [2]string{"file:a.txt", ""})
	e.upload(t, token, 400, "invalid_request", [2]string{"file:a.txt", "a"}, [2]string{"file:b.txt", "b"})
	e.upload(t, token, 400, "invalid_request", [2]string{"file:a.txt", "a"}, [2]string{"name", "a:b.txt"})
	e.upload(t, token, 400, "invalid_request", [2]string{"file:a.txt", "a"}, [2]string{"name", strings.Repeat("长", 256)})
	w := e.open(t, "POST", "/files", token, `{}`, 400, "invalid_request", nil)
	if !strings.Contains(w.Body.String(), "multipart/form-data") {
		t.Errorf("不是表单 = %s", w.Body)
	}
	e.call(t, "PATCH", "/1001", `{"scopes":["msg:send"]}`, 200, nil)
	e.upload(t, token, 403, "scope_required", [2]string{"file:a.txt", "a"})
}

// 上传被拒绝时，先把内容发完再看响应的客户端也看得到原因，不是连接中断；说了先等答复（Expect: 100-continue）的，不等它发内容就答复。
func TestUploadRefusedLarge(t *testing.T) {
	e := newEnv(t)
	limits := settings.DefaultMessages()
	limits.MaxFileSize = 1 << 20
	if _, err := settings.New(e.conn).SetMessages(t.Context(), li, limits); err != nil {
		t.Fatal(err)
	}
	_, token := e.register(t, strings.Replace(uploader, `"10.10.2.15"`, `"10.10.2.15","127.0.0.1"`, 1))
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	content := "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.bin\"\r\n\r\n" + strings.Repeat("a", 30<<20) + "\r\n--x--\r\n"
	size := len(content)
	send := func(header, content string, want int, code string) {
		t.Helper()
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
		_, _ = fmt.Fprintf(conn, "POST /open/v1/files HTTP/1.1\r\nHost: im\r\nAuthorization: Bearer %s\r\nContent-Type: multipart/form-data; boundary=x\r\nContent-Length: %d\r\n%s\r\n", token, size, header)
		if _, err = io.Copy(conn, struct{ io.Reader }{strings.NewReader(content)}); err != nil { // 分成小块发：一次交给系统的话，断开了也不报错
			t.Fatalf("%s 没有发完：%v", code, err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("%s 没有响应：%v", code, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if body, err := io.ReadAll(resp.Body); err != nil || resp.StatusCode != want || !strings.Contains(string(body), code) {
			t.Errorf("响应 %d %s %v，应为 %d %s", resp.StatusCode, body, err, want, code)
		}
	}
	send("Connection: close\r\n", content, 413, "file_too_large")
	e.call(t, "PATCH", "/1001", `{"scopes":["msg:send"]}`, 200, nil)
	send("Connection: close\r\n", content, 403, "scope_required")
	send("Expect: 100-continue\r\n", "", 403, "scope_required")

	// HTTP/2 提前答复不断开连接：不用收完，客户端马上看到原因。
	h2 := httptest.NewUnstartedServer(e.h)
	h2.EnableHTTP2 = true
	h2.StartTLS()
	defer h2.Close()
	body := &counted{Reader: strings.NewReader(content)}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h2.URL+"/open/v1/files", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	resp, err := h2.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got, err := io.ReadAll(resp.Body); err != nil || resp.ProtoMajor != 2 || resp.StatusCode != 403 || !strings.Contains(string(got), "scope_required") || body.n.Load() > int64(size/2) {
		t.Errorf("HTTP/%d 响应 %d %s %v，发了 %d 字节", resp.ProtoMajor, resp.StatusCode, got, err, body.n.Load())
	}
}

// counted 记下读走了多少。
type counted struct {
	io.Reader
	n atomic.Int64
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// leaving 是收文件时调用方断开了的 Files。
type leaving struct {
	Files
	cancel context.CancelFunc
}

func (l leaving) Receive(context.Context, io.Reader) (*file.Received, error) {
	l.cancel()
	return nil, errors.New("存到一半被取消")
}

// 处理到一半调用方断开：调用记录里的状态是 499，不是 500。
func TestCallClientGone(t *testing.T) {
	e := newEnv(t)
	_, token := e.register(t, uploader)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.svc.Files, e.audits = leaving{e.svc.Files, cancel}, nil
	r := httptest.NewRequest("POST", "/open/v1/files", strings.NewReader("--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.bin\"\r\n\r\na\r\n--x--\r\n")).WithContext(ctx)
	r.RemoteAddr = "10.10.2.15:4000"
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	e.h.ServeHTTP(httptest.NewRecorder(), r)
	if len(e.audits) != 1 || e.audits[0].Detail["http_status"] != httpapi.StatusClientGone || e.audits[0].Detail["result"] != protocol.OpenCallResultFailed {
		t.Errorf("调用记录 = %+v", e.audits)
	}
}
