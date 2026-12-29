package im

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/ca"
	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/protocol"
	"im/server/internal/signedmsg"
)

// fakeCerts 是内存里的设备证书，只有 windows 参与降级。
type fakeCerts map[string]*ca.Cert

func (fakeCerts) Allow(platform string) error {
	if platform != protocol.PlatformWindows {
		return fail(403, protocol.CodeCAP2PNotAllowed, "", nil)
	}
	return nil
}

func (f fakeCerts) Cert(_ context.Context, serial string) (*ca.Cert, error) { return f[serial], nil }

type offlineEnv struct {
	*sendEnv
	certs fakeCerts
	keys  map[string]*ecdsa.PrivateKey
	now   time.Time
}

// newOfflineEnv 给用户 1～4 各发一张证书（序列号 c1～c4，设备 dv_1～dv_4），现在是 t0 之后一小时。
func newOfflineEnv(t *testing.T) *offlineEnv {
	e := &offlineEnv{sendEnv: newSendEnv(t), certs: fakeCerts{}, keys: map[string]*ecdsa.PrivateKey{}, now: t0.Add(time.Hour)}
	for i := int64(1); i <= 4; i++ {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		serial := fmt.Sprintf("c%d", i)
		e.keys[serial] = k
		e.certs[serial] = &ca.Cert{UserID: i, DeviceID: fmt.Sprintf("dv_%d", i), PublicKey: &k.PublicKey,
			NotBefore: t0.Add(-24 * time.Hour), NotAfter: t0.Add(6 * 24 * time.Hour)}
	}
	e.svc.certs, e.svc.now = e.certs, func() time.Time { return e.now }
	return e
}

func hlcAt(at time.Time) string { return strconv.FormatInt(at.UnixMilli()<<16, 10) }

// text 是用户 uid 在 at 发的一条文字消息。
func text(uid, conv int64, n int, at time.Time, s string) protocol.OfflineSignedMessage {
	b, _ := json.Marshal(protocol.TextContent{Text: s})
	return protocol.OfflineSignedMessage{V: 1, ID: testID(n).String(), ConvID: conv, SenderID: uid, DeviceID: fmt.Sprintf("dv_%d", uid),
		CertSerial: fmt.Sprintf("c%d", uid), Kind: protocol.MsgKindText, Content: b, HLC: hlcAt(at)}
}

// signRaw 用证书 serial 的私钥签名。
func (e *offlineEnv) signRaw(t *testing.T, serial string, raw []byte) protocol.OfflineSyncItem {
	t.Helper()
	sum := sha256.Sum256(raw)
	sig, err := ecdsa.SignASN1(rand.Reader, e.keys[serial], sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return protocol.OfflineSyncItem{Raw: base64.StdEncoding.EncodeToString(raw), Sig: base64.StdEncoding.EncodeToString(sig)}
}

func (e *offlineEnv) sign(t *testing.T, m protocol.OfflineSignedMessage) protocol.OfflineSyncItem {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return e.signRaw(t, fmt.Sprintf("c%d", m.SenderID), raw)
}

func (e *offlineEnv) sync(t *testing.T, uid int64, items ...protocol.OfflineSyncItem) []protocol.OfflineSyncResult {
	t.Helper()
	r, err := e.svc.SyncOffline(context.Background(), gateway.Identity{UserID: uid, DeviceID: fmt.Sprintf("dv_%d", uid),
		Platform: protocol.PlatformWindows}, protocol.OfflineSyncRequest{Items: items})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Results) != len(items) {
		t.Fatalf("%d 条返回 %d 个结果", len(items), len(r.Results))
	}
	return r.Results
}

func (e *offlineEnv) count(t *testing.T, conv int64) (n int) {
	t.Helper()
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM messages WHERE conv_id = ?", conv).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// 验收：伪造签名、用他人证书签名、吊销后才产生的消息都被拒绝，不入库。
func TestOfflineRejected(t *testing.T) {
	e := newOfflineEnv(t)
	conv := newGroup(t, e.svc.store, 1, 2, 3)
	at := t0.Add(30 * time.Minute)
	revoked := t0.Add(20 * time.Minute)
	e.certs["c3"].RevokedAt = &revoked
	ok := text(2, conv, 1, at, "你好")
	with := func(m protocol.OfflineSignedMessage, f func(*protocol.OfflineSignedMessage)) protocol.OfflineSyncItem {
		f(&m)
		return e.sign(t, m)
	}
	tampered := e.sign(t, ok)
	raw, _ := json.Marshal(text(2, conv, 1, at, "改过的内容"))
	tampered.Raw = base64.StdEncoding.EncodeToString(raw)
	raw, _ = json.Marshal(ok)
	otherKey := e.signRaw(t, "c1", raw) // 用户 1 的私钥，冒充用户 2
	big, _ := json.Marshal(text(2, conv, 1, at, strings.Repeat("a", signedmsg.MaxRaw)))
	type M = protocol.OfflineSignedMessage
	for _, tc := range []struct {
		name string
		it   protocol.OfflineSyncItem
		want string
	}{
		{"伪造签名", tampered, protocol.OfflineRejectBadSignature},
		{"他人私钥签名", otherKey, protocol.OfflineRejectBadSignature},
		{"签名不是 Base64", protocol.OfflineSyncItem{Raw: otherKey.Raw, Sig: "!"}, protocol.OfflineRejectBadSignature},
		{"用他人证书", with(ok, func(m *M) { m.CertSerial = "c1" }), protocol.OfflineRejectCertUnknown},
		{"别的设备的证书", with(ok, func(m *M) { m.DeviceID = "dv_9" }), protocol.OfflineRejectCertUnknown},
		{"没有这张证书", with(ok, func(m *M) { m.CertSerial = "ff" }), protocol.OfflineRejectCertUnknown},
		{"吊销之后产生", e.sign(t, text(3, conv, 1, at, "x")), protocol.OfflineRejectCertRevoked},
		{"吊销的同一刻", e.sign(t, text(3, conv, 1, revoked, "x")), protocol.OfflineRejectCertRevoked},
		{"时间填到将来也按现在算", e.sign(t, text(3, conv, 1, t0.Add(9000*time.Hour), "x")), protocol.OfflineRejectCertRevoked},
		{"证书生效之前", e.sign(t, text(2, conv, 1, t0.Add(-25*time.Hour), "x")), protocol.OfflineRejectCertExpired},
		{"不是 Base64", protocol.OfflineSyncItem{Raw: "!"}, protocol.OfflineRejectBadFormat},
		{"不是 JSON", e.signRaw(t, "c2", []byte("abc")), protocol.OfflineRejectBadFormat},
		{"带 BOM", e.signRaw(t, "c2", append([]byte("\xef\xbb\xbf"), raw...)), protocol.OfflineRejectBadFormat},
		{"写法有歧义", e.signRaw(t, "c2", bytes.Replace(raw, []byte(`"content":`), []byte(`"Content":{"text":"改过"},"content":`), 1)), protocol.OfflineRejectBadFormat},
		{"太大", e.signRaw(t, "c2", big), protocol.OfflineRejectBadFormat},
		{"版本不对", with(ok, func(m *M) { m.V = 2 }), protocol.OfflineRejectBadFormat},
		{"类型不允许", with(ok, func(m *M) { m.Kind = protocol.MsgKindSticker }), protocol.OfflineRejectBadFormat},
		{"没有 HLC", with(ok, func(m *M) { m.HLC = "" }), protocol.OfflineRejectBadFormat},
		{"ID 不对", with(ok, func(m *M) { m.ID = "abc" }), protocol.OfflineRejectBadFormat},
		{"内容不是对象", with(ok, func(m *M) { m.Content = json.RawMessage("null") }), protocol.OfflineRejectBadFormat},
		{"没有这个会话", with(ok, func(m *M) { m.ConvID = 999 }), protocol.OfflineRejectConvNotFound},
		{"不是成员", e.sign(t, text(4, conv, 1, at, "x")), protocol.OfflineRejectNotMember},
		{"入群之前", e.sign(t, text(2, conv, 1, t0.Add(-time.Hour), "x")), protocol.OfflineRejectNotMember},
		{"空内容", e.sign(t, text(2, conv, 1, at, "")), protocol.OfflineRejectInvalidContent},
		{"太长", e.sign(t, text(2, conv, 1, at, strings.Repeat("长", 5001))), protocol.OfflineRejectInvalidContent},
		{"普通成员 @所有人", with(ok, func(m *M) { m.Content = json.RawMessage(`{"text":"x","mention_all":true}`) }), protocol.OfflineRejectInvalidContent},
		{"@AI 助手", with(ok, func(m *M) { m.Content = json.RawMessage(`{"text":"x","mention_apps":[1]}`) }), protocol.OfflineRejectBadFormat},
		{"@ 的不是成员", with(ok, func(m *M) { m.Content = json.RawMessage(`{"text":"x","mentions":[4]}`) }), protocol.OfflineRejectInvalidContent},
	} {
		if r := e.sync(t, 2, tc.it)[0]; r.Result != protocol.OfflineResultRejected || r.Reason != tc.want || r.Seq != 0 {
			t.Errorf("%s：%+v，应该是 %s", tc.name, r, tc.want)
		}
	}
	if r := e.sync(t, 4, e.sign(t, ok))[0]; r.Reason != protocol.OfflineRejectSubmitterNotMember {
		t.Errorf("提交者不是成员：%+v", r)
	}
	e.exec(t, "UPDATE conversations SET mute_all = TRUE WHERE id = ?", conv)
	if r := e.sync(t, 2, e.sign(t, ok))[0]; r.Reason != protocol.OfflineRejectInvalidContent {
		t.Errorf("全员禁言：%+v", r)
	}
	e.set(t, func(v *protocol.AdminMessageSettings) {
		v.MessageRetention = protocol.AdminRetention{Enabled: true, KeepYears: 1}
	})
	now := e.svc.now
	e.svc.now = func() time.Time { return at.AddDate(1, 0, 1) }
	if r := e.sync(t, 2, e.sign(t, ok))[0]; r.Reason != protocol.OfflineRejectRetentionExpired {
		t.Errorf("早于保留期：%+v", r)
	}
	e.svc.now = now
	if r := e.sync(t, 2, e.sign(t, ok))[0]; r.Reason != protocol.OfflineRejectInvalidContent {
		t.Errorf("没到保留期：%+v", r)
	}
	if n := e.count(t, conv); n != 0 || len(e.push.pushes) != 0 {
		t.Errorf("被拒绝的入库了 %d 条，推送了 %d 次", n, len(e.push.pushes))
	}
	// 同样的消息，吊销之前产生的能通过；同一批里被拒绝的不影响别的。
	e.exec(t, "UPDATE conversations SET mute_all = FALSE WHERE id = ?", conv)
	rs := e.sync(t, 2, tampered, e.sign(t, text(3, conv, 2, revoked.Add(-time.Millisecond), "x")), e.sign(t, ok))
	if rs[0].Result != protocol.OfflineResultRejected || rs[1].Result != protocol.OfflineResultCreated || rs[2].Result != protocol.OfflineResultCreated {
		t.Errorf("混合的一批 = %+v", rs)
	}
	if err := e.svc.Dissolve(context.Background(), 1, conv); err != nil {
		t.Fatal(err)
	}
	if r := e.sync(t, 2, e.sign(t, text(2, conv, 3, at, "x")))[0]; r.Reason != protocol.OfflineRejectConvNotFound {
		t.Errorf("群已解散：%+v", r)
	}
}

// 验收：发送方和接收方各补传一次，同一条消息只入库一条、只推一次；原始字节串和签名原样保存。
func TestOfflineDedupe(t *testing.T) {
	e := newOfflineEnv(t)
	conv := newGroup(t, e.svc.store, 1, 2, 3)
	at := t0.Add(30 * time.Minute)
	raw := []byte(fmt.Sprintf(` {"hlc":%q, "kind":"text","content":{"text":"降级消息","mentions":[3],"quote":{"msg_id":%q}},"v":1,
		"id":%q,"conv_id":%d,"sender_id":2,"device_id":"dv_2","cert_serial":"c2"}`, hlcAt(at), testID(99), testID(1), conv))
	it := e.signRaw(t, "c2", raw)
	first, second := e.sync(t, 2, it)[0], e.sync(t, 3, it)[0]
	if first.Result != protocol.OfflineResultCreated || first.Seq != 1 || first.HLC != hlcAt(at) || first.ID != testID(1).String() || first.ConvID != conv {
		t.Errorf("发送方 = %+v", first)
	}
	if second.Result != protocol.OfflineResultExists || second.Seq != 1 || second.HLC != first.HLC {
		t.Errorf("接收方 = %+v", second)
	}
	if n := e.count(t, conv); n != 1 || len(e.push.pushes) != 1 {
		t.Fatalf("入库 %d 条，推送 %d 次", n, len(e.push.pushes))
	}
	p := e.push.pushes[0]
	if !slices.Equal(p.users, []int64{1, 2, 3}) || p.except != nil || p.msg.Origin != protocol.MsgOriginP2P || !p.msg.CreatedAt.Equal(e.now) ||
		string(p.msg.Content) != `{"text":"降级消息","mentions":[3]}` || p.msg.SenderID != 2 {
		t.Errorf("推送 = %+v %s", p, p.msg.Content)
	}
	src, err := e.svc.store.q.GetMessageP2P(context.Background(), idBytes(1))
	if err != nil || string(src.Raw) != string(raw) || base64.StdEncoding.EncodeToString(src.Sig) != it.Sig || src.CertSerial != "c2" {
		t.Errorf("保存的来源 = %+v %v", src, err)
	}
	m, err := e.svc.store.MessageByID(context.Background(), testID(1))
	if err != nil || m.SenderDeviceID != "dv_2" || m.ContentText != "降级消息" {
		t.Errorf("消息 = %+v %v", m, err)
	}
	if x, err := e.svc.store.Member(context.Background(), conv, 3); err != nil || x.MentionSeq != 1 {
		t.Errorf("被 @ 的人 = %+v %v", x, err)
	}

	// 两方同时补传也只入库一条。
	it = e.sign(t, text(2, conv, 2, at, "同时"))
	got := make(chan string, 2)
	for _, uid := range []int64{2, 3} {
		go func() {
			r, err := e.svc.SyncOffline(context.Background(), gateway.Identity{UserID: uid, Platform: protocol.PlatformWindows},
				protocol.OfflineSyncRequest{Items: []protocol.OfflineSyncItem{it}})
			if err != nil {
				got <- err.Error()
				return
			}
			got <- r.Results[0].Result
		}()
	}
	if rs := []string{<-got, <-got}; !slices.Contains(rs, protocol.OfflineResultCreated) || !slices.Contains(rs, protocol.OfflineResultExists) || e.count(t, conv) != 2 {
		t.Errorf("同时补传 = %v，共 %d 条", rs, e.count(t, conv))
	}
}

// 签名里的引用带了发送者的，和查到的那条不是同一个人就去掉引用，消息照收；没带的不核对。
func TestOfflineQuoteSender(t *testing.T) {
	e := newOfflineEnv(t)
	conv := newGroup(t, e.svc.store, 1, 2, 3)
	if _, err := e.send(1, conv, 1, "text", `{"text":"原来的"}`); err != nil {
		t.Fatal(err)
	}
	at := t0.Add(30 * time.Minute)
	for i, c := range []struct {
		name, kind, quote string
		want              bool
	}{
		{"同一个人", "text", `"sender_id":1`, true},
		{"没带", "text", "", true},
		{"别人", "text", `"sender_id":3`, false},
		{"图片，别人", "image", `"sender_id":3`, false},
		{"图片，同一个人", "image", `"sender_id":1`, true},
	} {
		m := text(2, conv, 10+i, at, "同意")
		if c.kind == "image" {
			m = fileMsg(2, conv, 10+i, "a.png", "x", 4)
		}
		q := fmt.Sprintf(`"quote":{"msg_id":%q`, testID(1))
		if c.quote != "" {
			q += "," + c.quote
		}
		m.Content = append([]byte("{"+q+"},"), m.Content[1:]...)
		if r := e.sync(t, 3, e.sign(t, m))[0]; r.Result != protocol.OfflineResultCreated {
			t.Fatalf("%s = %+v", c.name, r)
		}
		got, err := e.svc.store.MessageByID(context.Background(), testID(10+i))
		if err != nil || strings.Contains(string(got.Content), `"summary": "原来的"`) != c.want || strings.Contains(string(got.Content), `"quote"`) != c.want {
			t.Errorf("%s：存下 %s %v", c.name, got.Content, err)
		}
	}
}

// countLimiter 每个对象放行 left 次。
type countLimiter struct {
	left int
	got  []string
}

func (l *countLimiter) Allow(_ context.Context, name, subject string, lim kv.Limit, _ time.Time) (bool, time.Duration, error) {
	l.got = append(l.got, fmt.Sprintf("%s %s %d/%v", name, subject, lim.Count, lim.Per))
	l.left--
	return l.left >= 0, 3 * time.Second, nil
}

func (l *countLimiter) AllowN(ctx context.Context, name, subject string, lim kv.Limit, _ int, now time.Time) (bool, time.Duration, error) {
	return l.Allow(ctx, name, subject, lim, now)
}

func (l *countLimiter) Refund(_ context.Context, name, subject string, lim kv.Limit, _ time.Time) error {
	l.got = append(l.got, fmt.Sprintf("还 %s %s %d/%v", name, subject, lim.Count, lim.Per))
	l.left++
	return nil
}

// 新入库的按签名里的发送者限频，已存在的、被拒绝的不计；超出时整帧返回 rate_limited，已入库的留着，重传时算已存在。
func TestOfflineRateLimit(t *testing.T) {
	e := newOfflineEnv(t)
	conv := newGroup(t, e.svc.store, 1, 2, 3)
	at := t0.Add(30 * time.Minute)
	one, two := e.sign(t, text(2, conv, 1, at, "一")), e.sign(t, text(1, conv, 2, at, "二"))
	three := e.sign(t, text(2, conv, 3, at, "三"))
	bad := e.sign(t, text(4, conv, 4, at, "不是成员"))
	lim := &countLimiter{left: 2}
	e.svc.limiter = lim
	from := gateway.Identity{UserID: 3, DeviceID: "dv_3", Platform: protocol.PlatformWindows}
	batch := protocol.OfflineSyncRequest{Items: []protocol.OfflineSyncItem{one, bad, one, two, three}}
	_, err := e.svc.SyncOffline(context.Background(), from, batch)
	var me *Error
	if !errors.As(err, &me) || me.Status != 429 || me.Body.Code != protocol.CodeRateLimited || me.Body.Details["retry_after"] != 3 || me.Body.Details["sender_id"] != int64(2) {
		t.Fatalf("超出限额 = %v", err)
	}
	if n := e.count(t, conv); n != 2 || !slices.Equal(lim.got, []string{"sync.offline 2 1000/50s", "sync.offline 1 1000/50s", "sync.offline 2 1000/50s"}) {
		t.Errorf("入库 %d 条，计数 %q", n, lim.got)
	}
	*lim = countLimiter{left: 1}
	r, err := e.svc.SyncOffline(context.Background(), from, batch)
	if err != nil || r.Results[0].Result != protocol.OfflineResultExists || r.Results[3].Result != protocol.OfflineResultExists ||
		r.Results[4].Result != protocol.OfflineResultCreated || len(lim.got) != 1 {
		t.Errorf("重传 = %+v %v，计数 %q", r, err, lim.got)
	}
}

// 几台终端同时补传同一条：都查到还没有、都算了一次，只有入库的那台算数，别的还回去；写库出错的也还。
func TestOfflineRefund(t *testing.T) {
	e := newOfflineEnv(t)
	conv := newGroup(t, e.svc.store, 1, 2, 3)
	it := e.sign(t, text(2, conv, 1, t0.Add(30*time.Minute), "一"))
	lim := &countLimiter{left: 9}
	e.svc.limiter = lim
	certs := e.svc.certs
	e.svc.certs = takenCerts{e.certs, func() {
		e.svc.certs = certs
		if r := e.sync(t, 3, it)[0]; r.Result != protocol.OfflineResultCreated {
			t.Errorf("先到的 = %+v", r)
		}
	}}
	took := "sync.offline 2 1000/50s"
	if r := e.sync(t, 1, it)[0]; r.Result != protocol.OfflineResultExists || lim.left != 8 || !slices.Equal(lim.got, []string{took, took, "还 " + took}) {
		t.Errorf("后到的 = %+v，还剩 %d，%q", r, lim.left, lim.got)
	}
	e.svc.store.OnChange = func(context.Context, *db.Queries, Message) error { return errors.New("写库出错") }
	it = e.sign(t, text(2, conv, 2, t0.Add(30*time.Minute), "二"))
	from := gateway.Identity{UserID: 1, DeviceID: "dv_1", Platform: protocol.PlatformWindows}
	if _, err := e.svc.SyncOffline(context.Background(), from, protocol.OfflineSyncRequest{Items: []protocol.OfflineSyncItem{it}}); err == nil || lim.left != 8 {
		t.Errorf("写库出错 = %v，还剩 %d", err, lim.left)
	}
}

// takenCerts 在取证书时先跑一遍 before：模拟查完消息 ID 以后、入库以前，这个 ID 被别人占用。
type takenCerts struct {
	fakeCerts
	before func()
}

func (c takenCerts) Cert(ctx context.Context, serial string) (*ca.Cert, error) {
	c.before()
	return c.fakeCerts.Cert(ctx, serial)
}

// 消息 ID 被别的会话、别的人占用时返回 id_conflict，不说已有的那条在哪里；同一个人在同一个会话里在线发过的算已存在。
func TestOfflineIDConflict(t *testing.T) {
	e := newOfflineEnv(t)
	conv, other := newGroup(t, e.svc.store, 1, 2, 3), newGroup(t, e.svc.store, 2, 3)
	at := t0.Add(30 * time.Minute)
	put := func(uid, conv int64, n int) {
		t.Helper()
		if _, err := e.send(uid, conv, n, protocol.MsgKindText, `{"text":"占用"}`); err != nil {
			t.Fatal(err)
		}
	}
	put(3, other, 1)
	put(3, conv, 2)
	put(2, other, 3)
	put(2, conv, 4)
	put(2, conv, 5)
	e.exec(t, "UPDATE messages SET sender_kind = 'app' WHERE id = ?", idBytes(5))
	conflict := func(name string, uid int64, r protocol.OfflineSyncResult, n int) {
		t.Helper()
		want := protocol.OfflineSyncResult{ID: testID(n).String(), Result: protocol.OfflineResultRejected, ConvID: conv, Reason: protocol.OfflineRejectIDConflict}
		if r != want {
			t.Errorf("%s，%d 提交 = %+v", name, uid, r)
		}
	}
	for n, name := range map[int]string{1: "别人在别的会话", 2: "别人在同一个会话", 3: "本人在别的会话", 5: "应用发的"} {
		for _, uid := range []int64{2, 1} {
			conflict(name, uid, e.sync(t, uid, e.sign(t, text(2, conv, n, at, "原文")))[0], n)
		}
	}
	if r := e.sync(t, 1, e.sign(t, text(2, conv, 4, at, "原文")))[0]; r.Result != protocol.OfflineResultExists || r.Seq != 2 || r.ConvID != conv {
		t.Errorf("在线发过的 = %+v", r)
	}
	// 查的时候还没有、入库时才撞上的也一样。
	for n, where := range map[int]int64{6: other, 7: conv} {
		e.svc.certs = takenCerts{e.certs, func() { put(3, where, n) }}
		conflict("入库时撞上", 2, e.sync(t, 2, e.sign(t, text(2, conv, n, at, "原文")))[0], n)
	}
	if n := e.count(t, conv); n != 4 {
		t.Errorf("会话里 %d 条，应为 4 条", n)
	}
}

func idBytes(n int) []byte { id := testID(n); return id[:] }
