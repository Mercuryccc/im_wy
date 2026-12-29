package file

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// memKV 是测试用的 KV，不过期。
type memKV map[string]string

func (k memKV) PutOnce(_ context.Context, kind, code, v string, _ time.Duration) error {
	k[kind+":"+code] = v
	return nil
}

func (k memKV) TakeOnce(_ context.Context, kind, code string) (string, bool, error) {
	v, ok := k[kind+":"+code]
	delete(k, kind+":"+code)
	return v, ok, nil
}

func (k memKV) SetNX(_ context.Context, key, v string, _ time.Duration) (bool, error) {
	if _, ok := k[key]; ok {
		return false, nil
	}
	k[key] = v
	return true, nil
}

func (k memKV) Get(_ context.Context, key string) (string, bool, error) {
	v, ok := k[key]
	return v, ok, nil
}

func (k memKV) AddWithin(_ context.Context, key string, delta int64, _ time.Duration) error {
	n, _ := strconv.ParseInt(k[key], 10, 64)
	k[key] = strconv.FormatInt(n+delta, 10)
	return nil
}

type recAuditor struct{ got []auth.AuditEntry }

func (a *recAuditor) Record(_ context.Context, e auth.AuditEntry) { a.got = append(a.got, e) }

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
	expired := e.file(t, 1, "chat", conv, data)
	e.bind(t, expired, conv, 11, false)
	e.exec(t, "INSERT INTO expired_files (id, conv_id, msg_id, created_at) SELECT id, conv_id, msg_id, ? FROM files WHERE id = ?", t0, expired)
	e.exec(t, "DELETE FROM files WHERE id = ?", expired)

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
		{"过了保留期", 2, expired, protocol.CodeFileGone, protocol.FileGoneExpired},
		{"过了保留期：退了群", 3, expired, protocol.CodeNotFound, ""},
		{"过了保留期：不是成员", 9, expired, protocol.CodeNotFound, ""},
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

// 验收：撤回、不是成员的不能下载；Range 续传；票据只能用一次；操作日志合并。
func TestDownload(t *testing.T) {
	e := newEnv(t)
	kv, audit := memKV{}, &recAuditor{}
	e.svc.kv, e.svc.auditor = kv, audit
	h := e.router()
	conv := e.group(t, map[int64]string{1: "active"})
	data := randBytes(3*SegmentSize + 5)
	id := e.file(t, 1, "chat", conv, data)
	e.bind(t, id, conv, 1, false)
	url := "/api/v1/files/" + strconv.FormatInt(id, 10)

	w := do(t, h, "GET", url+"/download", nil, nil)
	hd := w.Header()
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) || hd.Get("Content-Length") != strconv.Itoa(len(data)) ||
		hd.Get("Content-Disposition") != `attachment; filename="____.pdf"; filename*=UTF-8''%E5%AD%A3%E5%BA%A6%E6%8A%A5%E5%91%8A.pdf` ||
		hd.Get("X-Content-Type-Options") != "nosniff" || hd.Get("Cache-Control") != "no-store" ||
		hd.Get("Accept-Ranges") != "bytes" || hd.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("下载 = %d %v", w.Code, hd)
	}
	etag := hd.Get("ETag")
	from := SegmentSize - 3
	w = do(t, h, "GET", url+"/download", nil, map[string]string{"Range": "bytes=" + strconv.Itoa(from) + "-" + strconv.Itoa(2*SegmentSize+1),
		"If-Range": etag})
	if w.Code != 206 || !bytes.Equal(w.Body.Bytes(), data[from:2*SegmentSize+2]) ||
		w.Header().Get("Content-Range") != "bytes "+strconv.Itoa(from)+"-"+strconv.Itoa(2*SegmentSize+1)+"/"+strconv.Itoa(len(data)) {
		t.Fatalf("Range = %d %v", w.Code, w.Header())
	}
	if w = do(t, h, "GET", url+"/download", nil, map[string]string{"Range": "bytes=5-", "If-Range": `"旧的"`}); w.Code != 200 {
		t.Fatalf("If-Range 对不上应返回整个文件，得到 %d", w.Code)
	}
	w = do(t, h, "GET", url+"/download", nil, map[string]string{"Range": "bytes=" + strconv.Itoa(len(data)) + "-"})
	if w.Code != 416 || w.Header().Get("Content-Range") != "bytes */"+strconv.Itoa(len(data)) {
		t.Fatalf("超出大小 = %d %v", w.Code, w.Header())
	}
	if len(audit.got) != 1 || audit.got[0].Action != "file.download" || audit.got[0].Detail["ticket"] != false ||
		audit.got[0].Target != "file:"+strconv.FormatInt(id, 10) || audit.got[0].Summary != "下载“季度报告.pdf”" ||
		audit.got[0].Detail["device_id"] != "dev-1" || audit.got[0].Detail["conv_id"] != conv {
		t.Fatalf("操作日志 = %+v，同一终端 10 分钟内只记一条", audit.got)
	}
	noLogin := map[string]string{"X-User": ""}
	if w = do(t, h, "GET", url+"/download", nil, noLogin); w.Code != 401 {
		t.Fatalf("没登录也没票据 = %d", w.Code)
	}
	if w = do(t, h, "GET", url+"/download", nil, map[string]string{"X-User": "2"}); w.Code != 404 {
		t.Fatalf("不是成员 = %d", w.Code)
	}

	e.signIn(t, 1)
	// 票据：免登录、只能用一次、只能下载签发时的文件
	var tk protocol.FileDownloadTicketResponse
	w = do(t, h, "POST", url+"/download-ticket", nil, map[string]string{"X-User": "1"})
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &tk) != nil || tk.URL != url+"/download?ticket="+tk.Ticket ||
		!tk.ExpiresAt.Equal(t0.Add(5*time.Minute)) {
		t.Fatalf("票据 = %d %s", w.Code, w.Body)
	}
	if w = do(t, h, "GET", tk.URL, nil, noLogin); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatalf("用票据下载 = %d", w.Code)
	}
	if w = do(t, h, "GET", tk.URL, nil, noLogin); w.Code != 403 {
		t.Fatalf("票据用第二次 = %d", w.Code)
	}
	_ = json.Unmarshal(do(t, h, "POST", url+"/download-ticket", nil, nil).Body.Bytes(), &tk)
	if w = do(t, h, "GET", "/api/v1/files/"+strconv.FormatInt(id+1, 10)+"/download?ticket="+tk.Ticket, nil, noLogin); w.Code != 403 {
		t.Fatalf("别的文件用这个票据 = %d", w.Code)
	}

	// 签发以后那次登录结束了、账号停用了，票据作废；恢复了也不能再用
	for _, c := range []struct{ name, end, back string }{
		{"下线", "UPDATE sessions SET revoked_at = expires_at", "UPDATE sessions SET revoked_at = NULL"},
		{"登录过期", "UPDATE sessions SET expires_at = created_at", "UPDATE sessions SET expires_at = '2100-01-01'"},
		{"账号停用", "UPDATE users SET status = 'disabled'", "UPDATE users SET status = 'active'"},
	} {
		_ = json.Unmarshal(do(t, h, "POST", url+"/download-ticket", nil, nil).Body.Bytes(), &tk)
		e.exec(t, c.end)
		if w = do(t, h, "GET", tk.URL, nil, noLogin); w.Code != 403 || !strings.Contains(w.Body.String(), "download_ticket_invalid") {
			t.Errorf("%s以后 = %d %.200s", c.name, w.Code, w.Body)
		}
		e.exec(t, c.back)
		if w = do(t, h, "GET", tk.URL, nil, noLogin); w.Code != 403 {
			t.Errorf("%s又恢复以后 = %d", c.name, w.Code)
		}
	}
	_ = json.Unmarshal(do(t, h, "POST", url+"/download-ticket", nil, nil).Body.Bytes(), &tk)
	if w = do(t, h, "GET", tk.URL, nil, noLogin); w.Code != 200 {
		t.Errorf("还登录着 = %d", w.Code)
	}

	// 撤回后谁都不能下载，原本有权访问的人得到 410
	e.exec(t, "UPDATE messages SET recalled_at = ? WHERE conv_id = ?", t0, conv)
	if w = do(t, h, "GET", url+"/download", nil, nil); w.Code != 410 {
		t.Fatalf("撤回后下载 = %d", w.Code)
	}
	if w = do(t, h, "POST", url+"/download-ticket", nil, nil); w.Code != 410 {
		t.Fatalf("撤回后申请票据 = %d", w.Code)
	}
	if w = do(t, h, "GET", "/api/v1/files/x", nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("坏 ID = %d", w.Code)
	}
}

func TestParseRange(t *testing.T) {
	const etag = `"ab"`
	cases := []struct {
		rng, ifRange   string
		start, n       int64
		partial, valid bool
	}{
		{"", "", 0, 100, false, true},
		{"bytes=0-9", etag, 0, 10, true, true},
		{"bytes=90-", "", 90, 10, true, true},
		{"bytes=95-200", "", 95, 5, true, true},
		{"bytes=-10", "", 90, 10, true, true},
		{"bytes=-200", "", 0, 100, true, true},
		{"bytes=100-", "", 0, 0, false, false},
		{"bytes=-0", "", 0, 0, false, false},
		{"bytes=5-3", "", 0, 100, false, true},
		{"bytes=0-1,3-4", "", 0, 100, false, true},
		{"items=0-1", "", 0, 100, false, true},
		{"bytes=5", "", 0, 100, false, true},
		{"bytes=a-b", "", 0, 100, false, true},
		{"bytes=0-9", `"cd"`, 0, 100, false, true},
	}
	for _, c := range cases {
		start, n, partial, ok := parseRange(c.rng, c.ifRange, etag, 100)
		if start != c.start || n != c.n || partial != c.partial || ok != c.valid {
			t.Errorf("parseRange(%q, %q) = %d %d %v %v", c.rng, c.ifRange, start, n, partial, ok)
		}
	}
}

// downKV 是连不上的 Redis。
type downKV struct{ memKV }

func (downKV) SetNX(context.Context, string, string, time.Duration) (bool, error) {
	return false, errors.New("连不上 Redis")
}

// 桌面端下载每 8 MB 发一个请求，Redis 停着时也不能每次都记。
func TestAuditWithoutRedis(t *testing.T) {
	now, audit := t0, &recAuditor{}
	s := &Service{kv: downKV{}, auditor: audit, now: func() time.Time { return now }}
	record := func(action, device string, file int64) {
		s.audit(context.Background(), action, 1, device, "192.0.2.1", db.GetFileRow{ID: file, Name: "安装包.zip"}, false)
	}
	want := func(n int, why string) {
		t.Helper()
		if len(audit.got) != n {
			t.Fatalf("%s：记了 %d 条，应为 %d 条", why, len(audit.got), n)
		}
	}
	for range 512 {
		record(auditDownload, "dev-1", 7)
	}
	want(1, "同一终端下载同一文件")
	record(auditDownload, "dev-2", 7)
	record(auditDownload, "dev-1", 8)
	record(auditPreview, "dev-1", 7)
	want(4, "别的终端、别的文件、预览各记各的")
	now = now.Add(auditMergeTTL - time.Second)
	record(auditDownload, "dev-1", 7)
	want(4, "还没到 10 分钟")
	now = now.Add(time.Second)
	record(auditDownload, "dev-1", 7)
	want(5, "过了 10 分钟")
	if len(s.audited.until) != 1 {
		t.Errorf("到期的没有清掉：%v", s.audited.until)
	}
}
