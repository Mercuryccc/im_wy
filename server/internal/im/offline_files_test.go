package im

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

// upload 登记 uploader 为会话 conv 上传的一个文件，返回文件 ID。
func (e *offlineEnv) upload(t *testing.T, uploader, conv int64, name, body string) int64 {
	t.Helper()
	id := e.addFile(t, uploader, "chat", conv, name, int64(len(body)))
	sum := sha256.Sum256([]byte(body))
	// 同一内容只有一个 blob：已经有了时改指向它。
	var blob []byte
	if e.conn.QueryRow("SELECT id FROM blobs WHERE sha256 = ?", sum[:]).Scan(&blob) == nil {
		e.exec(t, "UPDATE files SET blob_id = ? WHERE id = ?", blob, id)
	} else {
		e.exec(t, "UPDATE blobs b JOIN files f ON f.blob_id = b.id SET b.sha256 = ? WHERE f.id = ?", sum[:], id)
	}
	return id
}

// fileMsg 是用户 uid 发的一条文件（width 为 0）或图片消息。
func fileMsg(uid, conv int64, n int, name, body string, width int) protocol.OfflineSignedMessage {
	sum := sha256.Sum256([]byte(body))
	m := text(uid, conv, n, t0.Add(30*time.Minute), "x")
	m.Kind = protocol.MsgKindFile
	d := protocol.OfflineFileDesc{Name: name, Size: int64(len(body)), Mime: "text/html", SHA256: hex.EncodeToString(sum[:])}
	m.Content, _ = json.Marshal(protocol.OfflineFileContent{File: d})
	if width > 0 {
		m.Kind = protocol.MsgKindImage
		m.Content, _ = json.Marshal(protocol.OfflineImageContent{File: d, Width: width, Height: 480})
	}
	return m
}

func (e *offlineEnv) ref(t *testing.T, n int) protocol.FileRef {
	t.Helper()
	m, err := e.svc.store.MessageByID(context.Background(), testID(n))
	if err != nil {
		t.Fatal(err)
	}
	return e.fileOf(t, &protocol.MsgSendResponse{Content: m.Content})
}

func TestOfflineFiles(t *testing.T) {
	e := newOfflineEnv(t)
	e.withFiles(t)
	conv, other := newGroup(t, e.svc.store, 1, 2, 3), newGroup(t, e.svc.store, 1, 2, 3)
	changed := 0
	e.svc.store.OnChange = func(context.Context, *db.Queries, Message) error { changed++; return nil }
	with := func(m protocol.OfflineSignedMessage, id int64) protocol.OfflineSyncItem {
		it := e.sign(t, m)
		it.FileID = id
		return it
	}
	// 带着文件补传：直接绑定，文件名用签名里的。
	up := e.upload(t, 2, conv, "改名.png", "照片")
	r := e.sync(t, 2, with(fileMsg(2, conv, 1, "现场.png", "照片", 640), up))[0]
	if r.Result != protocol.OfflineResultCreated || !r.FileAttached || e.ref(t, 1) != (protocol.FileRef{ID: up, Name: "现场.png", Size: 6, Mime: "image/png"}) {
		t.Errorf("带文件 = %+v %+v", r, e.ref(t, 1))
	}
	// 没带文件：file.id 为 0，类型按文件名定，不信签名里的；之后收到的人带着文件补传，补到原来的消息上。
	m := fileMsg(2, conv, 2, "清单.pdf", "内容", 0)
	if r := e.sync(t, 2, with(m, 0))[0]; r.Result != protocol.OfflineResultCreated || r.FileAttached || e.ref(t, 2) != (protocol.FileRef{Name: "清单.pdf", Size: 6, Mime: "application/pdf"}) {
		t.Errorf("没带文件 = %+v %+v", r, e.ref(t, 2))
	}
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, joined_at) VALUES (?, 4, ?)", other, t0)
	wrong := map[string]int64{
		"别人上传的":     e.upload(t, 1, conv, "清单.pdf", "内容"),
		"为别的会话上传的":  e.upload(t, 3, other, "清单.pdf", "内容"),
		"内容不一样的":    e.upload(t, 3, conv, "清单.pdf", "内宾"),
		"没有这个文件":    99999,
		"文件 ID 是负数": -1,
	}
	n := e.count(t, conv)
	for name, id := range wrong {
		if r := e.sync(t, 3, with(m, id))[0]; r.Result != protocol.OfflineResultExists || r.FileAttached {
			t.Errorf("%s补绑 = %+v", name, r)
		}
		if r := e.sync(t, 3, with(fileMsg(3, conv, 3, "清单.pdf", "内容", 0), id))[0]; r.Reason != protocol.OfflineRejectFileMismatch {
			t.Errorf("%s新入库 = %+v", name, r)
		}
	}
	if r := e.sync(t, 4, with(m, e.upload(t, 4, conv, "清单.pdf", "内容")))[0]; r.FileAttached {
		t.Errorf("不是成员的人补绑 = %+v", r)
	}
	if e.count(t, conv) != n || e.ref(t, 2).ID != 0 {
		t.Errorf("不对的文件留下了痕迹：%d 条，%+v", e.count(t, conv), e.ref(t, 2))
	}
	late := e.upload(t, 3, conv, "清单.pdf", "内容")
	changed = 0
	if r := e.sync(t, 3, with(m, late))[0]; r.Result != protocol.OfflineResultExists || !r.FileAttached || e.ref(t, 2).ID != late || changed != 1 {
		t.Errorf("补绑 = %+v %+v，通知搜索 %d 次", r, e.ref(t, 2), changed)
	}
	if r := e.sync(t, 2, with(m, e.upload(t, 2, conv, "清单.pdf", "内容")))[0]; r.FileAttached || e.ref(t, 2).ID != late {
		t.Errorf("已经有文件了 = %+v %+v", r, e.ref(t, 2))
	}
	// 搜索和下载用的文件名也是签名里的；同一个文件再用一次时改的是新建的那条，原来的不动。
	names := func(n int) (s string) {
		_ = e.conn.QueryRow("SELECT GROUP_CONCAT(id = ?, name, ' ', mime) FROM files WHERE msg_id = ?", up, idBytes(n)).Scan(&s)
		return s
	}
	if r := e.sync(t, 2, with(fileMsg(2, conv, 6, "副本.pdf", "照片", 0), up))[0]; !r.FileAttached || names(6) != "0副本.pdf application/pdf" || names(1) != "1现场.png image/png" {
		t.Errorf("文件记录 = %q、%q，%+v", names(1), names(6), r)
	}
	renamed := e.upload(t, 3, conv, "随便写的.txt", "补的")
	if _, err := e.conn.Exec("UPDATE blobs b JOIN files f ON f.blob_id = b.id SET b.text_status = 'pending' WHERE f.id = ?", renamed); err != nil { // 真的上传时已经按纯文本排了抽取
		t.Fatal(err)
	}
	e.sync(t, 2, with(fileMsg(2, conv, 7, "原名.docx", "补的", 0), 0))
	if r := e.sync(t, 3, with(fileMsg(2, conv, 7, "原名.docx", "补的", 0), renamed))[0]; !r.FileAttached || names(7) != "0原名.docx "+file.MimeOf("a.docx") {
		t.Errorf("补绑的文件记录 = %q，%+v", names(7), r)
	}
	// 上传时换了扩展名的，改回签名里的名称以后按新的类型补排，都进慢队列。
	pdf := e.upload(t, 2, conv, "随便写的.md5", "PDF 的内容")
	photos := e.upload(t, 2, conv, "随便写的.md5", "图片的内容")
	e.sync(t, 2, with(fileMsg(2, conv, 9, "原名.pdf", "PDF 的内容", 0), pdf), with(fileMsg(2, conv, 10, "原图.png", "图片的内容", 0), photos))
	derived := func(id int64) (s string) {
		if err := e.conn.QueryRow(`SELECT CONCAT_WS(' ', b.thumb_status, b.text_status, IFNULL(b.preview_status, '-'),
			(SELECT GROUP_CONCAT(o.kind) FROM outbox o WHERE o.payload LIKE CONCAT('%', LOWER(HEX(b.id)), '%')))
			FROM files f JOIN blobs b ON b.id = f.blob_id WHERE f.id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if a, b, c := derived(renamed), derived(pdf), derived(photos); a != "none pending queued file.preview_slow" ||
		b != "none pending - file.extract_text_slow" || c != "pending none - file.thumbnail_slow" {
		t.Errorf("补排 = %q %q %q", a, b, c)
	}
	// 签名里的文件名也要符合文件策略，图片消息要是图片。
	e.set(t, func(v *protocol.AdminMessageSettings) { v.Extensions = []string{"exe"} })
	tool := e.upload(t, 2, conv, "工具.txt", "程序")
	photo := e.upload(t, 2, conv, "a.png", "图")
	rs := e.sync(t, 2, with(fileMsg(2, conv, 8, "工具.exe", "程序", 0), tool), with(fileMsg(2, conv, 8, "图.txt", "图", 640), photo),
		with(fileMsg(2, conv, 8, "工具.exe", "程序", 0), 0), with(fileMsg(2, conv, 8, "工具.exe", "程序", 0), tool))
	if mm := protocol.OfflineRejectFileMismatch; rs[0].Reason != mm || rs[1].Reason != mm || rs[2].Result != protocol.OfflineResultCreated || rs[3].FileAttached {
		t.Errorf("不允许的类型 = %+v", rs)
	}
	// 现在能按正常权限下载：绑定到了这条消息。
	if _, _, err := e.svc.files.Use(context.Background(), 1, conv, protocol.MsgKindFile, late); err != nil {
		t.Errorf("别的成员用不了补上的文件：%v", err)
	}

	bad := func(f func(*protocol.OfflineImageContent)) protocol.OfflineSyncItem {
		m := fileMsg(2, conv, 4, "a.png", "x", 640)
		var b protocol.OfflineImageContent
		_ = json.Unmarshal(m.Content, &b)
		f(&b)
		m.Content, _ = json.Marshal(b)
		return e.sign(t, m)
	}
	for i, r := range e.sync(t, 2, bad(func(b *protocol.OfflineImageContent) { b.File.Name = "a/b.png" }), bad(func(b *protocol.OfflineImageContent) { b.File.Size = 0 }),
		bad(func(b *protocol.OfflineImageContent) { b.File.SHA256 = strings.ToUpper(b.File.SHA256) }), bad(func(b *protocol.OfflineImageContent) { b.Width = 0 })) {
		if r.Reason != protocol.OfflineRejectInvalidContent {
			t.Errorf("第 %d 个不合格的描述 = %+v", i+1, r)
		}
	}

	// 引用补全摘要。
	q := fileMsg(2, conv, 5, "b.pdf", "y", 0)
	q.Content = bytes.Replace(q.Content, []byte(`{"file"`), fmt.Appendf(nil, `{"quote":{"msg_id":%q},"file"`, testID(2)), 1)
	e.sync(t, 2, with(q, 0))
	got, err := e.svc.store.MessageByID(context.Background(), testID(5))
	if err != nil || !strings.Contains(string(got.Content), "[文件] 清单.pdf") {
		t.Errorf("引用 = %s %v", got.Content, err)
	}

	// 已撤回的不补。
	if _, err := e.svc.Recall(context.Background(), 1, protocol.MsgRecallRequest{ConvID: conv, MsgID: testID(5).String()}); err != nil {
		t.Fatal(err)
	}
	if r := e.sync(t, 3, with(q, e.upload(t, 3, conv, "b.pdf", "y")))[0]; r.Result != protocol.OfflineResultExists || r.FileAttached {
		t.Errorf("已撤回 = %+v", r)
	}
}

// 验收：降级消息按 HLC 插在正确位置。HLC 保留发送端的值，只有晚于服务端当前的才改。
func TestOfflineOrder(t *testing.T) {
	e := newOfflineEnv(t)
	conv := newGroup(t, e.svc.store, 1, 2)
	online := func(n int, at time.Time) {
		e.now = at
		if _, err := e.send(1, conv, n, "text", `{"text":"在线"}`); err != nil {
			t.Fatal(err)
		}
	}
	online(1, t0.Add(10*time.Minute))
	online(2, t0.Add(40*time.Minute))
	e.now = t0.Add(time.Hour)
	rs := e.sync(t, 2, e.sign(t, text(2, conv, 3, t0.Add(20*time.Minute), "降级一")), e.sign(t, text(1, conv, 4, t0.Add(30*time.Minute), "降级二")),
		e.sign(t, text(2, conv, 5, t0.Add(3*time.Hour), "时钟快三小时")))
	if rs[2].Result != protocol.OfflineResultCreated || rs[2].HLC != hlcAt(e.now) {
		t.Errorf("时钟快的 = %+v，应该改成服务端当前的 %s", rs[2], hlcAt(e.now))
	}
	online(6, e.now)
	msgs, err := e.svc.store.MessagesByIDs(context.Background(), conv, []MsgID{testID(1), testID(2), testID(3), testID(4), testID(5), testID(6)})
	if err != nil || len(msgs) != 6 {
		t.Fatalf("%d 条 %v", len(msgs), err)
	}
	slices.SortFunc(msgs, func(a, b Message) int { return cmp.Compare(a.HLC, b.HLC) })
	var order []string
	for _, m := range msgs {
		order = append(order, strings.TrimPrefix(m.ID.String(), "0193f2c4-0000-7000-8000-00000000000"))
	}
	if !slices.Equal(order, []string{"1", "3", "4", "2", "5", "6"}) {
		t.Errorf("按 HLC 的顺序 = %v", order)
	}
}

func TestOfflineMembership(t *testing.T) {
	e := newOfflineEnv(t)
	conv := newGroup(t, e.svc.store, 1, 2, 3, 4)
	e.now = t0.Add(30 * time.Minute)
	for _, uid := range []int64{2, 4} {
		if err := e.svc.RemoveMember(context.Background(), 1, conv, uid); err != nil {
			t.Fatal(err)
		}
	}
	e.now = t0.Add(time.Hour)
	before, after := t0.Add(29*time.Minute), t0.Add(31*time.Minute)
	notMember, submitter := protocol.OfflineRejectNotMember, protocol.OfflineRejectSubmitterNotMember
	for _, c := range []struct {
		name   string
		by     int64 // 提交者
		sender int64
		at     time.Time
		want   string
	}{
		{"已离开的人自己交移出前的", 2, 2, before, notMember},
		{"已离开的人自己交移出后的", 2, 2, after, notMember},
		{"仍在群里的人代交已离开的人移出前的", 3, 2, before, ""},
		{"仍在群里的人代交已离开的人移出后的", 3, 2, after, notMember},
		{"也离开了的人代交已离开的人的", 4, 2, before, submitter},
		{"已离开的人交移出前收到的", 2, 3, before, ""},
		{"已离开的人交移出后的", 2, 3, after, submitter},
		{"自己交自己的", 3, 3, after, ""},
	} {
		n := e.count(t, conv) + 100
		if r := e.sync(t, c.by, e.sign(t, text(c.sender, conv, n, c.at, "x")))[0]; r.Reason != c.want {
			t.Errorf("%s = %+v，应该是 %q", c.name, r, c.want)
		}
	}
}

func TestOfflineFrameErrors(t *testing.T) {
	e := newOfflineEnv(t)
	win := gateway.Identity{UserID: 1, DeviceID: "dv_1", Platform: protocol.PlatformWindows}
	call := func(id gateway.Identity, n int) error {
		_, err := e.svc.SyncOffline(context.Background(), id, protocol.OfflineSyncRequest{Items: make([]protocol.OfflineSyncItem, n)})
		return err
	}
	wantCode(t, call(win, 0), protocol.CodeInvalidRequest)
	wantCode(t, call(win, 101), protocol.CodeInvalidRequest)
	wantCode(t, call(gateway.Identity{UserID: 1, Platform: protocol.PlatformWeb}, 1), protocol.CodeCAP2PNotAllowed)
	if err := call(win, 100); err != nil {
		t.Error(err)
	}
	c := &gateway.Conn{}
	e.svc.syncing.Store(c, true)
	_, err := e.svc.handleSyncOffline(context.Background(), c, json.RawMessage(`{"items":[]}`))
	wantCode(t, err, protocol.CodeRateLimited)
	var me *Error
	if !errors.As(err, &me) || me.Status != 429 {
		t.Errorf("状态 = %v", err)
	}
}
