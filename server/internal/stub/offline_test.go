package stub

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// offlineCSR 生成密钥对和 PEM 格式的证书请求。
func offlineCSR(t *testing.T, curve elliptic.Curve) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "会被忽略"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

// offlineIssue 为登录的终端申请设备证书。
func offlineIssue(t *testing.T, srv *httptest.Server, token string) (*ecdsa.PrivateKey, protocol.CADeviceCertResponse) {
	t.Helper()
	key, csr := offlineCSR(t, elliptic.P256())
	r := call(t, srv, http.MethodPost, "/api/v1/ca/device-cert", token, "", protocol.CADeviceCertRequest{CSR: csr})
	return key, convOK[protocol.CADeviceCertResponse](t, r, http.StatusOK)
}

// offlineConnect 以参与降级的终端建连：auth 时上报局域网地址。
func offlineConnect(t *testing.T, srv *httptest.Server, l protocol.AuthLoginResponse, addrs ...string) *client {
	t.Helper()
	c := dial(t, srv)
	ok[protocol.WSAuthResponse](t, c.request(protocol.FrameAuth, protocol.WSAuthRequest{Token: l.AccessToken, DeviceID: l.DeviceID,
		ClientVersion: "1.0.0", LanAddrs: addrs}))
	return c
}

func offlineHLC(at time.Time) string {
	return strconv.FormatUint(uint64(at.UnixMilli())<<16, 10) //nolint:gosec // 测试时间在 1970 年之后
}

// offlineSign 按 docs/api/offline.md「签名格式」签名。
func offlineSign(t *testing.T, key *ecdsa.PrivateKey, m protocol.OfflineSignedMessage) protocol.OfflineSyncItem {
	t.Helper()
	m.V = protocol.OfflineSignedVersion
	raw := mustJSON(m)
	sum := sha256.Sum256(raw)
	sig, err := ecdsa.SignASN1(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return protocol.OfflineSyncItem{Raw: base64.StdEncoding.EncodeToString(raw), Sig: base64.StdEncoding.EncodeToString(sig)}
}

func offlineMsgID(n int) string { return fmt.Sprintf("0194a3b2-0000-7000-8000-%012x", n) }

func TestOfflineCerts(t *testing.T) {
	_, srv := newTestServer(t)
	r := convOK[protocol.CACertsResponse](t, call(t, srv, http.MethodGet, "/api/v1/ca/certs", "", "", nil), http.StatusOK)
	block, _ := pem.Decode([]byte(r.RootPEM))
	root, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !root.IsCA {
		t.Fatalf("root: %v", err)
	}
	sum := sha256.Sum256(root.Raw)
	if r.RootSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("root_sha256 = %s", r.RootSHA256)
	}
	block, _ = pem.Decode([]byte(r.DeviceCAPEM))
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil || ca.CheckSignatureFrom(root) != nil || !ca.NotAfter.Equal(r.DeviceCANotAfter) {
		t.Fatalf("device ca: %v", err)
	}

	page := call(t, srv, http.MethodGet, "/ca", "", "", nil)
	if page.status != http.StatusOK || !strings.Contains(string(page.body), r.RootSHA256) {
		t.Fatalf("/ca = %d", page.status)
	}
	if crt := call(t, srv, http.MethodGet, "/ca/root.crt", "", "", nil); crt.status != http.StatusOK || string(crt.body) != string(root.Raw) {
		t.Fatalf("/ca/root.crt = %d", crt.status)
	}
	if p := call(t, srv, http.MethodGet, "/ca/root.pem", "", "", nil); string(p.body) != r.RootPEM {
		t.Fatalf("/ca/root.pem = %s", p.body)
	}
}

func TestOfflineDeviceCert(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	key, resp := offlineIssue(t, srv, l.AccessToken)

	certs := convOK[protocol.CACertsResponse](t, call(t, srv, http.MethodGet, "/api/v1/ca/certs", "", "", nil), http.StatusOK)
	roots, inter := x509.NewCertPool(), x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(certs.RootPEM))
	inter.AppendCertsFromPEM([]byte(resp.Chain[0]))
	block, _ := pem.Decode([]byte(resp.Cert))
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if len(cert.URIs) != 2 || cert.URIs[0].String() != "urn:im:user:9" || cert.URIs[1].String() != "urn:im:device:"+l.DeviceID ||
		cert.Subject.CommonName != "9/"+l.DeviceID || fmt.Sprintf("%032x", cert.SerialNumber) != resp.Serial || !key.PublicKey.Equal(cert.PublicKey) {
		t.Fatalf("cert: uris %v, cn %s, serial %s", cert.URIs, cert.Subject.CommonName, resp.Serial)
	}
	if resp.NotAfter.Sub(resp.NotBefore) != 7*24*time.Hour+5*time.Minute || resp.RenewAfter.Sub(resp.NotBefore) != 24*time.Hour+5*time.Minute ||
		!resp.NotAfter.Equal(cert.NotAfter) {
		t.Fatalf("validity = %+v", resp)
	}

	mobile := login(t, srv, "IT0021", protocol.PlatformAndroid)
	_, csr := offlineCSR(t, elliptic.P256())
	e := apiErr(t, call(t, srv, http.MethodPost, "/api/v1/ca/device-cert", mobile.AccessToken, "", protocol.CADeviceCertRequest{CSR: csr}),
		http.StatusForbidden, protocol.CodeCAP2PNotAllowed)
	if e.Details["platform"] != protocol.PlatformAndroid {
		t.Fatalf("details = %v", e.Details)
	}
	post := func(csr string) result {
		return call(t, srv, http.MethodPost, "/api/v1/ca/device-cert", l.AccessToken, "", protocol.CADeviceCertRequest{CSR: csr})
	}
	apiErr(t, post(""), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, post("not a csr"), http.StatusBadRequest, protocol.CodeCAInvalidCSR)
	_, p384 := offlineCSR(t, elliptic.P384())
	apiErr(t, post(p384), http.StatusBadRequest, protocol.CodeCAInvalidCSR)

	// 每个终端每小时 10 次：上面计了 3 次。
	for i := 0; i < 7; i++ {
		offlineIssue(t, srv, l.AccessToken)
	}
	apiErr(t, post(csr), http.StatusTooManyRequests, protocol.CodeRateLimited)
}

func TestOfflineCRLAndPeers(t *testing.T) {
	s, srv := newTestServer(t)
	wl := login(t, srv, "IT0021", protocol.PlatformWindows)
	_, wc := offlineIssue(t, srv, wl.AccessToken)
	a := offlineConnect(t, srv, wl, "10.1.20.41")
	f := a.read()
	if ev := decode[protocol.CACRLEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventCACRL || ev.CRLNumber != 1 ||
		ev.Revoked == nil || len(ev.Revoked) != 0 {
		t.Fatalf("ca_crl = %+v", f)
	}
	f = a.read()
	if p := decode[protocol.P2PPeersPush](t, f.D); f.T != protocol.FrameP2PPeers || !p.Full || p.Part != 1 || p.Parts != 1 || len(p.Peers) != 0 {
		t.Fatalf("p2p.peers = %+v", f)
	}

	zl := login(t, srv, "IT0012", protocol.PlatformWindows)
	_, zc := offlineIssue(t, srv, zl.AccessToken)
	b := offlineConnect(t, srv, zl, "10.1.20.52")
	b.read() // ca_crl
	f = b.read()
	if p := decode[protocol.P2PPeersPush](t, f.D); !p.Full || len(p.Peers) != 1 || p.Peers[0].UserID != 9 || p.Peers[0].DeviceID != wl.DeviceID ||
		p.Peers[0].P2PPort != offlineDefaultPort || p.Peers[0].CertSerial != wc.Serial || p.Peers[0].LANAddrs[0] != "10.1.20.41" {
		t.Fatalf("full peers = %+v", p)
	}
	f = a.read()
	if p := decode[protocol.P2PPeersPush](t, f.D); f.T != protocol.FrameP2PPeers || p.Full || len(p.Peers) != 1 || p.Peers[0].CertSerial != zc.Serial {
		t.Fatalf("incremental peers = %+v", p)
	}

	crl := convOK[protocol.CACRLResponse](t, call(t, srv, http.MethodGet, "/api/v1/ca/crl", wl.AccessToken, "", nil), http.StatusOK)
	if crl.CRLNumber != 1 || len(crl.Revoked) != 0 {
		t.Fatalf("crl = %+v", crl)
	}
	// 张伟退出登录：他的证书按 logged_out 吊销，推 ca_crl 和地址表增量。
	if r := call(t, srv, http.MethodPost, "/api/v1/auth/logout", zl.AccessToken, "", nil); r.status != http.StatusNoContent {
		t.Fatalf("logout = %d", r.status)
	}
	crl = convOK[protocol.CACRLResponse](t, call(t, srv, http.MethodGet, "/api/v1/ca/crl", wl.AccessToken, "", nil), http.StatusOK)
	if crl.CRLNumber != 2 || len(crl.Revoked) != 1 || crl.Revoked[0].Serial != zc.Serial {
		t.Fatalf("crl after logout = %+v", crl)
	}
	if ev := decode[protocol.CACRLEvent](t, a.read().D); ev.CRLNumber != 2 || len(ev.Revoked) != 1 {
		t.Fatalf("ca_crl push = %+v", ev)
	}
	if p := decode[protocol.P2PPeersPush](t, a.read().D); p.Full || len(p.Removed) != 1 || p.Removed[0].DeviceID != zl.DeviceID {
		t.Fatalf("removed = %+v", p)
	}
	mobile := login(t, srv, "IT0021", protocol.PlatformAndroid)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/ca/crl", mobile.AccessToken, "", nil), http.StatusForbidden, protocol.CodeCAP2PNotAllowed)

	// 证书 24 小时内到期：重新认证后推 ca_renew。
	s.mu.Lock()
	offlineMod(s).certs[wc.Serial].notAfter = time.Now().Add(time.Hour)
	s.mu.Unlock()
	a2 := offlineConnect(t, srv, wl, "10.1.20.41")
	a2.read() // ca_crl
	if p := decode[protocol.P2PPeersPush](t, a2.read().D); len(p.Peers) != 0 {
		t.Fatalf("revoked peer still listed: %+v", p)
	}
	f = a2.read()
	if ev := decode[protocol.CARenewEvent](t, f.D); ev.Kind != protocol.EventCARenew || ev.Reason != protocol.CARenewExpiring {
		t.Fatalf("ca_renew = %+v", f)
	}
}

// 没有上报能用的地址的 Windows 终端照常收吊销列表和地址表，只是不出现在别人的地址表里（offline.md「实现说明」）。
func TestOfflinePeersWithoutAddr(t *testing.T) {
	_, srv := newTestServer(t)
	al, bl := login(t, srv, "IT0021", protocol.PlatformWindows), login(t, srv, "IT0012", protocol.PlatformWindows)
	offlineIssue(t, srv, al.AccessToken)
	offlineIssue(t, srv, bl.AccessToken)
	full := func(c *client, want int) {
		t.Helper()
		if ev := decode[protocol.CACRLEvent](t, c.read().D); ev.Kind != protocol.EventCACRL {
			t.Fatalf("先推吊销列表：%+v", ev)
		}
		if p := decode[protocol.P2PPeersPush](t, c.read().D); !p.Full || len(p.Peers) != want {
			t.Fatalf("全量地址表 = %+v，应有 %d 个", p, want)
		}
	}
	a := offlineConnect(t, srv, al, "10.1.20.41")
	full(a, 0)
	full(offlineConnect(t, srv, bl), 1) // 没报地址：自己收得到别人的，别人那边没有变化

	full(offlineConnect(t, srv, bl, "127.0.0.1", "fe80::1", "10.1.20.52", "10.1.20.52"), 1)
	if p := decode[protocol.P2PPeersPush](t, a.read().D); len(p.Peers) != 1 || len(p.Peers[0].LANAddrs) != 1 || p.Peers[0].LANAddrs[0] != "10.1.20.52" {
		t.Fatalf("增量只留能直连的地址：%+v", p)
	}
	full(offlineConnect(t, srv, bl, "169.254.1.2", "不是地址"), 1)
	if p := decode[protocol.P2PPeersPush](t, a.read().D); len(p.Peers) != 0 || len(p.Removed) != 1 || p.Removed[0].DeviceID != bl.DeviceID {
		t.Fatalf("地址都不能用时从别人的表里删掉：%+v", p)
	}
}

func TestOfflineSync(t *testing.T) {
	s, srv := newTestServer(t)
	wl := login(t, srv, "IT0021", protocol.PlatformWindows)
	wKey, wc := offlineIssue(t, srv, wl.AccessToken)
	ll := login(t, srv, "IT0002", protocol.PlatformWindows)
	lKey, lc := offlineIssue(t, srv, ll.AccessToken)
	s.mu.Lock()
	s.offlineRevokeDevice(ll.DeviceID, protocol.CARevokeDeviceRemoved)
	revokedAt := offlineMod(s).certs[lc.Serial].revokedAt
	zip := s.files[5204].info
	s.mu.Unlock()

	now := time.Now()
	wq := func(n int, convID int64, kind string, content any, at time.Time) protocol.OfflineSignedMessage {
		return protocol.OfflineSignedMessage{ID: offlineMsgID(n), ConvID: convID, SenderID: 9, DeviceID: wl.DeviceID, CertSerial: wc.Serial,
			Kind: kind, Content: mustJSON(content), HLC: offlineHLC(at)}
	}
	text := func(s string) protocol.TextContent { return protocol.TextContent{Text: s} }
	desc := protocol.OfflineFileDesc{Name: zip.Name, Size: zip.Size, Mime: zip.Mime, SHA256: zip.SHA256}

	// 提交者不在会话里；手机端不参与降级。
	z := connect(t, srv, "IT0012", protocol.PlatformWindows)
	res := ok[protocol.OfflineSyncResponse](t, z.request(protocol.FrameSyncOffline, protocol.OfflineSyncRequest{Items: []protocol.OfflineSyncItem{
		offlineSign(t, wKey, wq(90, 2049, protocol.MsgKindText, text("在吗"), now))}}))
	if res.Results[0].Reason != protocol.OfflineRejectSubmitterNotMember {
		t.Fatalf("submitter = %+v", res)
	}
	if f := connect(t, srv, "IT0012", protocol.PlatformAndroid).request(protocol.FrameSyncOffline, protocol.OfflineSyncRequest{}); errCode(f) != protocol.CodeCAP2PNotAllowed {
		t.Fatalf("android: %+v", f)
	}

	c := authed(t, srv, wl)
	if f := c.request(protocol.FrameSyncOffline, protocol.OfflineSyncRequest{}); errCode(f) != protocol.CodeInvalidRequest {
		t.Fatalf("empty items: %+v", f)
	}
	good := offlineSign(t, wKey, wq(1, 2048, protocol.MsgKindText, text("现在走直连"), now.Add(-time.Minute)))
	badSig := offlineSign(t, wKey, wq(3, 2048, protocol.MsgKindText, text("x"), now))
	badSig.Sig = good.Sig
	unknown := wq(4, 2048, protocol.MsgKindText, text("x"), now)
	unknown.CertSerial = "00"
	mention := protocol.TextContent{Text: "@刘洋", Mentions: []int64{31}}
	lnMsg := func(n int, at time.Time) protocol.OfflineSignedMessage {
		return protocol.OfflineSignedMessage{ID: offlineMsgID(n), ConvID: 2049, SenderID: 21, DeviceID: ll.DeviceID, CertSerial: lc.Serial,
			Kind: protocol.MsgKindText, Content: mustJSON(text("李娜降级时发的")), HLC: offlineHLC(at)}
	}
	turned := desc
	turned.Name = "工资表\u202excod.docx" // 改变文字方向的字符
	mismatch := offlineSign(t, wKey, wq(11, 1101, protocol.MsgKindFile, map[string]any{"file": desc}, now))
	mismatch.FileID = 5203
	fileItem := offlineSign(t, wKey, wq(12, 1101, protocol.MsgKindFile, map[string]any{"file": desc}, now))
	items := []protocol.OfflineSyncItem{
		good, good, {Raw: "!!!", Sig: "x"}, badSig, offlineSign(t, wKey, unknown),
		offlineSign(t, wKey, wq(5, 2050, protocol.MsgKindText, text("x"), now)),
		offlineSign(t, wKey, wq(6, 1102, protocol.MsgKindText, text("全员禁言"), now)),
		offlineSign(t, wKey, wq(7, 9999, protocol.MsgKindText, text("x"), now)),
		offlineSign(t, wKey, wq(8, 2048, protocol.MsgKindText, text("证书生效前"), now.Add(-time.Hour))),
		offlineSign(t, lKey, lnMsg(9, now.Add(time.Minute))),
		offlineSign(t, lKey, lnMsg(10, revokedAt.Add(-time.Minute))),
		mismatch, fileItem,
		offlineSign(t, wKey, wq(13, 2048, protocol.MsgKindText, mention, now)),
		offlineSign(t, lKey, lnMsg(1, revokedAt.Add(-time.Minute))), // ID 已被王强在另一个会话里用了
		offlineSign(t, wKey, wq(14, 1101, protocol.MsgKindFile, map[string]any{"file": turned}, now)),
	}
	res = ok[protocol.OfflineSyncResponse](t, c.request(protocol.FrameSyncOffline, protocol.OfflineSyncRequest{Items: items}))
	var got []string
	for _, r := range res.Results {
		got = append(got, r.Result+":"+r.Reason)
	}
	want := "[created: exists: rejected:bad_format rejected:bad_signature rejected:cert_unknown rejected:not_member rejected:invalid_content " +
		"rejected:conv_not_found rejected:cert_expired rejected:cert_revoked created: rejected:file_mismatch created: rejected:invalid_content rejected:id_conflict rejected:invalid_content]"
	if fmt.Sprint(got) != want {
		t.Fatalf("results = %v", got)
	}
	first := res.Results[0]
	if first.ID != offlineMsgID(1) || first.ConvID != 2048 || first.Seq != 89 || first.HLC != offlineHLC(now.Add(-time.Minute)) ||
		res.Results[1].Seq != 89 || res.Results[2].ID != "" {
		t.Fatalf("created = %+v, exists = %+v", first, res.Results[1])
	}
	for _, id := range []string{offlineMsgID(1), offlineMsgID(10), offlineMsgID(12)} { // 提交者自己的终端也收到 msg.push
		f := c.read()
		if m := decode[protocol.Message](t, f.D); f.T != protocol.FrameMsgPush || m.ID != id || m.Origin != protocol.MsgOriginP2P {
			t.Fatalf("push = %+v", m)
		}
	}

	// 文件还没补传的消息，之后带上 file_id 再传一次时补上文件。
	fileItem.FileID = 5204
	res = ok[protocol.OfflineSyncResponse](t, c.request(protocol.FrameSyncOffline, protocol.OfflineSyncRequest{Items: []protocol.OfflineSyncItem{fileItem}}))
	if r := res.Results[0]; r.Result != protocol.OfflineResultExists || !r.FileAttached {
		t.Fatalf("attach = %+v", r)
	}
	h := convOK[protocol.ConvHistoryResponse](t, convDo(t, srv, wl.AccessToken, http.MethodGet, "/1101/messages?msg_ids="+offlineMsgID(12), nil), http.StatusOK)
	if fc := decode[protocol.FileContent](t, h.Items[0].Content); fc.File.ID != 5204 || fc.File.Name != "现场照片.zip" {
		t.Fatalf("file = %+v", fc)
	}

	// 引用的消息不是签名里写的那个人发的，去掉引用。
	quote := func(n int, sender int64) protocol.OfflineSyncItem {
		return offlineSign(t, wKey, wq(n, 2048, protocol.MsgKindText, protocol.TextContent{Text: "同意", Quote: &protocol.MsgQuote{MsgID: offlineMsgID(1), SenderID: sender}}, now))
	}
	ok[protocol.OfflineSyncResponse](t, c.request(protocol.FrameSyncOffline, protocol.OfflineSyncRequest{Items: []protocol.OfflineSyncItem{quote(40, 9), quote(41, 0), quote(42, 21)}}))
	h = convOK[protocol.ConvHistoryResponse](t, convDo(t, srv, wl.AccessToken, http.MethodGet, "/2048/messages?msg_ids="+offlineMsgID(40)+","+offlineMsgID(41)+","+offlineMsgID(42), nil), http.StatusOK)
	quoted := map[string]bool{}
	for _, m := range h.Items {
		quoted[m.ID] = decode[protocol.TextContent](t, m.Content).Quote != nil
	}
	if len(quoted) != 3 || !quoted[offlineMsgID(40)] || !quoted[offlineMsgID(41)] || quoted[offlineMsgID(42)] {
		t.Fatalf("带引用的 = %v", quoted)
	}

	// 文件名用签名里的，不允许的类型不收；发送者离开以后只收仍在会话里的人代交的。
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fileSt().extensions = []string{"exe"}
	use := func(submitter int64, n int, kind, name string, fileID int64) protocol.OfflineSyncResult {
		d := desc
		d.Name = name
		content := map[string]any{"file": d}
		if kind == protocol.MsgKindImage {
			content["width"], content["height"] = 640, 480
		}
		it := offlineSign(t, wKey, wq(n, 1101, kind, content, now))
		it.FileID = fileID
		return s.offlineSyncOne(submitter, it)
	}
	one := func(submitter int64, n int, name string) protocol.OfflineSyncResult {
		return use(submitter, n, protocol.MsgKindFile, name, 5204)
	}
	if r := one(9, 20, "照片.exe"); r.Reason != protocol.OfflineRejectFileMismatch {
		t.Errorf("不允许的类型 = %+v", r)
	}
	if r := one(9, 21, "照片.7z"); !r.FileAttached || !strings.Contains(string(s.convs[1101].msgs[r.Seq-1].Content), `"name":"照片.7z"`) {
		t.Errorf("改名 = %+v", r)
	}
	// 图片消息的文件要是图片，上传时的名称也是。
	s.fileSt().extensions = nil
	for _, name := range []string{"现场照片.zip", "现场照片.png"} {
		if r := use(9, 23, protocol.MsgKindImage, name, 5204); r.Reason != protocol.OfflineRejectFileMismatch {
			t.Errorf("图片消息 %s = %+v", name, r)
		}
	}
	if r := use(9, 23, protocol.MsgKindImage, "现场照片.zip", 0); r.Result != protocol.OfflineResultCreated {
		t.Errorf("不带文件的图片消息 = %+v", r)
	}
	members := s.convs[1101].members
	var others []int64
	for id, m := range members {
		if id != 9 && convActive(m) {
			others = append(others, id)
		}
	}
	for _, id := range []int64{9, others[0]} {
		members[id].status, members[id].leftAt = protocol.ConvStatusLeft, now.Add(time.Minute)
	}
	if a, b, c := s.offlineSyncOne(9, offlineSign(t, wKey, wq(22, 1101, protocol.MsgKindText, text("x"), now))).Reason,
		s.offlineSyncOne(others[0], offlineSign(t, wKey, wq(22, 1101, protocol.MsgKindText, text("x"), now))).Reason,
		s.offlineSyncOne(others[1], offlineSign(t, wKey, wq(22, 1101, protocol.MsgKindText, text("x"), now))).Result; a != protocol.OfflineRejectNotMember ||
		b != protocol.OfflineRejectSubmitterNotMember || c != protocol.OfflineResultCreated {
		t.Errorf("发送者已离开：本人 %q，也离开了的 %q，仍在的 %q", a, b, c)
	}
}
