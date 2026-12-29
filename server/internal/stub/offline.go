package stub

// 降级模式：docs/api/offline.md 的接口桩。根证书和设备 CA（GET /api/v1/ca/certs、/ca、/ca/root.crt、/ca/root.pem），
// 设备证书（POST /api/v1/ca/device-cert），吊销列表（GET /api/v1/ca/crl 和 event.push 的 ca_crl），ca_renew，
// 地址表 p2p.peers，补传 sync.offline。根 CA、设备 CA 在启动时用标准库生成，证书和签名都是真的，只放在内存里。

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
	"im/server/internal/signedmsg"
)

const (
	offlineCertTTL      = 7 * 24 * time.Hour // 设备证书有效期
	offlineRenewAfter   = 24 * time.Hour     // 建议的续期间隔
	offlineBackdate     = 5 * time.Minute    // not_before 比签发时间早 5 分钟
	offlineGrace        = 3 * 24 * time.Hour // 证书过期后 3 天内仍可用于直连和补传
	offlineSyncMax      = 100                // sync.offline 每批最多 100 条
	offlinePeersPerPart = 500                // 全量地址表每帧最多 500 个终端
	offlineDefaultPort  = 47100              // 直连端口的默认值
	offlineIssuePerHour = 10                 // 每个终端每小时最多申请几次设备证书
)

var offlineSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

func init() {
	registerModule(module{
		name:   "offline",
		seed:   offlineSeed,
		routes: offlineRoutes,
		frames: map[string]frameHandler{protocol.FrameSyncOffline: offlineSyncFrame},
	})
}

// offlineState 是降级模式的状态：两级 CA、签发过的设备证书、地址表和吊销列表。
type offlineState struct {
	rootKey, caKey *ecdsa.PrivateKey
	root, ca       *x509.Certificate

	certs      map[string]*offlineCert             // 序列号 → 签发过的设备证书
	current    map[string]string                   // 设备 ID → 当前设备证书的序列号
	peers      map[string]*offlinePeer             // 设备 ID → 最近一次上报的地址
	crlNumber  int64                               // 吊销列表版本号
	crlUpdated time.Time                           // 吊销列表最近一次变化的时间
	files      map[string]protocol.OfflineFileDesc // 补传入库的图片、文件消息 ID → 签名对象里的文件描述，补绑文件时核对
	issuedAt   map[string][]time.Time              // 设备 ID → 最近一小时内申请证书的时间，算每小时 10 次
}

// offlineCert 是一张签发过的设备证书（相当于 device_certs 表的一行）。
type offlineCert struct {
	serial    string
	userID    int64
	deviceID  string
	pub       *ecdsa.PublicKey
	notBefore time.Time
	notAfter  time.Time
	revokedAt time.Time // 为零表示没有吊销
	reason    string
	sess      *session // 申请时的登录会话：它结束（退出、被下线、改密）后证书按吊销处理
}

// offlinePeer 是一个终端最近一次上报的局域网地址。
type offlinePeer struct {
	userID   int64
	platform string
	lanAddrs []string
	port     int
	lastSeen time.Time
}

func offlineMod(s *Server) *offlineState {
	return modState[offlineState](s, "offline")
}

// offlineSeed 生成根 CA（10 年）和设备 CA（5 年），密钥都是 ECDSA P-256。
func offlineSeed(s *Server) {
	st := offlineMod(s)
	now := s.now().UTC().Truncate(time.Second)
	st.rootKey, st.caKey = offlineNewKey(), offlineNewKey()
	rootTmpl := &x509.Certificate{
		SerialNumber:          offlineSerial(),
		Subject:               pkix.Name{CommonName: "IM Stub Root CA", Organization: []string{"IM stub"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	st.root = offlineCreate(rootTmpl, rootTmpl, &st.rootKey.PublicKey, st.rootKey)
	caTmpl := &x509.Certificate{
		SerialNumber:          offlineSerial(),
		Subject:               pkix.Name{CommonName: "IM Stub Device CA", Organization: []string{"IM stub"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(5, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	st.ca = offlineCreate(caTmpl, st.root, &st.caKey.PublicKey, st.rootKey)
	st.certs, st.current, st.peers = map[string]*offlineCert{}, map[string]string{}, map[string]*offlinePeer{}
	st.files, st.issuedAt = map[string]protocol.OfflineFileDesc{}, map[string][]time.Time{}
	st.crlNumber, st.crlUpdated = 1, now
}

func offlineNewKey() *ecdsa.PrivateKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return k
}

// offlineSerial 生成 128 位随机正整数序列号；最高位为 01，十六进制总是 32 位。
func offlineSerial() *big.Int {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[0] = b[0]&0x3f | 0x40
	return new(big.Int).SetBytes(b)
}

func offlineCreate(tmpl, parent *x509.Certificate, pub *ecdsa.PublicKey, key *ecdsa.PrivateKey) *x509.Certificate {
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, key)
	if err != nil {
		panic(err) // 模板是本包写死的，出错说明代码写错了
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	return cert
}

func offlinePEM(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func offlineRoutes(s *Server, pub, authed *gin.RouterGroup) {
	pub.GET("/api/v1/ca/certs", s.offlineCerts)
	pub.GET("/ca", s.offlineCAPage)
	pub.GET("/ca/root.crt", s.offlineRootFile)
	pub.GET("/ca/root.pem", s.offlineRootFile)
	authed.POST("/api/v1/ca/device-cert", s.offlineDeviceCert)
	authed.GET("/api/v1/ca/crl", s.offlineCRL)
}

// offlineAllowed 只让 Windows 终端使用降级接口：手机端以验证结论为准，结论出来前和浏览器端一样返回 p2p_not_allowed。
func offlineAllowed(platform string) *apiError {
	if platform == protocol.PlatformWindows {
		return nil
	}
	return fail(http.StatusForbidden, protocol.CodeCAP2PNotAllowed, "本终端不参与降级模式", map[string]any{"platform": platform})
}

// ---- 证书 ----

func (s *Server) offlineCerts(c *gin.Context) {
	st := offlineMod(s)
	sum := sha256.Sum256(st.root.Raw)
	reply(c, http.StatusOK, protocol.CACertsResponse{
		RootPEM:          offlinePEM(st.root.Raw),
		RootSHA256:       hex.EncodeToString(sum[:]),
		DeviceCAPEM:      offlinePEM(st.ca.Raw),
		DeviceCANotAfter: st.ca.NotAfter.UTC(),
	}, nil)
}

// offlineCAPage 是根证书下载页的占位：正式页面由 C 提供，接口桩只给出指纹和两个下载链接。
func (s *Server) offlineCAPage(c *gin.Context) {
	sum := sha256.Sum256(offlineMod(s).root.Raw)
	page := fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>下载根证书（接口桩）</title></head>
<body>
<h1>下载根证书</h1>
<p>这是接口桩的占位页面，正式页面由下载页交付项提供。</p>
<p>根证书 SHA-256 指纹：<code>%s</code>。导入前请与信息技术部门公布的指纹核对。</p>
<p><a href="/ca/root.crt">root.crt</a>（DER，Windows 上双击导入）　<a href="/ca/root.pem">root.pem</a></p>
</body></html>
`, hex.EncodeToString(sum[:]))
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(page))
}

func (s *Server) offlineRootFile(c *gin.Context) {
	root := offlineMod(s).root
	if strings.HasSuffix(c.Request.URL.Path, ".pem") {
		c.Data(http.StatusOK, "application/x-pem-file", []byte(offlinePEM(root.Raw)))
		return
	}
	c.Data(http.StatusOK, "application/x-x509-ca-cert", root.Raw)
}

func (s *Server) offlineDeviceCert(c *gin.Context) {
	sess := curSession(c)
	if e := offlineAllowed(sess.platform); e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.CADeviceCertRequest
	if !bindJSON(c, &req) {
		return
	}
	if strings.TrimSpace(req.CSR) == "" {
		reply(c, 0, nil, badField("csr", "required"))
		return
	}
	st := offlineMod(s)
	now := s.now()
	recent := slices.DeleteFunc(st.issuedAt[sess.deviceID], func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	st.issuedAt[sess.deviceID] = recent
	if len(recent) >= offlineIssuePerHour {
		reply(c, 0, nil, fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "申请过于频繁，请稍后再试", nil))
		return
	}
	st.issuedAt[sess.deviceID] = append(recent, now) // 校验失败的申请也计次数
	pub := offlineParseCSR(req.CSR)
	if pub == nil {
		reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeCAInvalidCSR, "证书请求无法解析、公钥不是 ECDSA P-256，或自签名无效", nil))
		return
	}
	s.offlineRefresh()
	resp := s.offlineIssue(sess, pub)
	s.offlinePeerChanged(sess.deviceID)
	reply(c, http.StatusOK, resp, nil)
}

// offlineParseCSR 解析 PEM 格式的 PKCS#10 证书请求，校验自签名和公钥类型；不合格时返回 nil。
func offlineParseCSR(s string) *ecdsa.PublicKey {
	block, _ := pem.Decode([]byte(s))
	if block == nil || (block.Type != "CERTIFICATE REQUEST" && block.Type != "NEW CERTIFICATE REQUEST") {
		return nil
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || csr.CheckSignature() != nil {
		return nil
	}
	pub, ok := csr.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil
	}
	return pub
}

// offlineIssue 用设备 CA 签发设备证书：身份取自登录会话，证书请求里的 Subject 和扩展一律忽略。调用方持有 mu。
func (s *Server) offlineIssue(sess *session, pub *ecdsa.PublicKey) protocol.CADeviceCertResponse {
	st := offlineMod(s)
	now := s.now().UTC().Truncate(time.Second)
	serial := offlineSerial()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: fmt.Sprintf("%d/%s", sess.userID, sess.deviceID)},
		NotBefore:    now.Add(-offlineBackdate),
		NotAfter:     now.Add(offlineCertTTL),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		URIs: []*url.URL{
			{Scheme: "urn", Opaque: fmt.Sprintf("im:user:%d", sess.userID)},
			{Scheme: "urn", Opaque: "im:device:" + sess.deviceID},
		},
		BasicConstraintsValid: true,
	}
	cert := offlineCreate(tmpl, st.ca, pub, st.caKey)
	hexSerial := fmt.Sprintf("%032x", serial)
	st.certs[hexSerial] = &offlineCert{serial: hexSerial, userID: sess.userID, deviceID: sess.deviceID, pub: pub,
		notBefore: cert.NotBefore.UTC(), notAfter: cert.NotAfter.UTC(), sess: sess}
	st.current[sess.deviceID] = hexSerial
	return protocol.CADeviceCertResponse{
		Cert:       offlinePEM(cert.Raw),
		Chain:      []string{offlinePEM(st.ca.Raw)},
		Serial:     hexSerial,
		NotBefore:  cert.NotBefore.UTC(),
		NotAfter:   cert.NotAfter.UTC(),
		RenewAfter: now.Add(offlineRenewAfter),
	}
}

// ---- 吊销列表 ----

func (s *Server) offlineCRL(c *gin.Context) {
	if e := offlineAllowed(curSession(c).platform); e != nil {
		reply(c, 0, nil, e)
		return
	}
	s.offlineRefresh()
	st := offlineMod(s)
	reply(c, http.StatusOK, protocol.CACRLResponse{CRLNumber: st.crlNumber, UpdatedAt: st.crlUpdated, Revoked: s.offlineRevoked()}, nil)
}

// offlineRevoked 是吊销列表：只含还没过期（含 3 天宽限）的证书，按吊销时间排序。调用方持有 mu。
func (s *Server) offlineRevoked() []protocol.CARevokedCert {
	now := s.now()
	list := []protocol.CARevokedCert{}
	for _, ct := range offlineMod(s).certs {
		if !ct.revokedAt.IsZero() && !now.After(ct.notAfter.Add(offlineGrace)) {
			list = append(list, protocol.CARevokedCert{Serial: ct.serial, UserID: ct.userID, DeviceID: ct.deviceID,
				RevokedAt: ct.revokedAt, Reason: ct.reason})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].RevokedAt.Equal(list[j].RevokedAt) {
			return list[i].RevokedAt.Before(list[j].RevokedAt)
		}
		return list[i].Serial < list[j].Serial
	})
	return list
}

func (s *Server) offlineCRLEvent() protocol.CACRLEvent {
	st := offlineMod(s)
	return protocol.CACRLEvent{Kind: protocol.EventCACRL, CRLNumber: st.crlNumber, UpdatedAt: st.crlUpdated, Revoked: s.offlineRevoked()}
}

// offlineRevoke 吊销 match 返回了原因的证书；有变化时吊销列表版本号加 1，向在线的参与降级的终端推 ca_crl，
// 并用 p2p.peers 增量删掉证书被吊销的终端。调用方持有 mu。
func (s *Server) offlineRevoke(match func(*offlineCert) string) {
	st := offlineMod(s)
	now := s.now().UTC().Truncate(time.Millisecond)
	removed := []protocol.P2PPeerRef{}
	changed := false
	for _, ct := range st.certs {
		if !ct.revokedAt.IsZero() {
			continue
		}
		reason := match(ct)
		if reason == "" {
			continue
		}
		ct.revokedAt, ct.reason, changed = now, reason, true
		if st.current[ct.deviceID] == ct.serial {
			removed = append(removed, protocol.P2PPeerRef{UserID: ct.userID, DeviceID: ct.deviceID})
		}
	}
	if !changed {
		return
	}
	st.crlNumber, st.crlUpdated = st.crlNumber+1, now
	crl := protocol.Frame{T: protocol.FrameEventPush, D: mustJSON(s.offlineCRLEvent())}
	var peers *protocol.Frame
	if len(removed) > 0 {
		sort.Slice(removed, func(i, j int) bool { return removed[i].DeviceID < removed[j].DeviceID })
		peers = &protocol.Frame{T: protocol.FrameP2PPeers, D: mustJSON(protocol.P2PPeersPush{
			Peers: []protocol.P2PPeer{}, Removed: removed, GeneratedAt: now})}
	}
	for _, conn := range s.conns {
		if conn.offlineP2P {
			conn.push(crl)
			if peers != nil {
				conn.push(*peers)
			}
		}
	}
}

// offlineRevokeDevice 吊销一个终端全部还没吊销的证书，reason 取 CARevoke 开头的常量。
// 供停用账号、移除终端、远程擦除等接口调用（见 docs/api/offline.md「吊销」）。调用方持有 mu。
func (s *Server) offlineRevokeDevice(deviceID, reason string) {
	s.offlineRevoke(func(ct *offlineCert) string {
		if ct.deviceID == deviceID {
			return reason
		}
		return ""
	})
}

// offlineRefresh 补做吊销：接口桩的登录模块不通知本模块，所以在读取吊销列表、签发证书、终端认证和补传前检查一遍，
// 申请证书时的登录已结束（退出、被下线、改密）的按 logged_out 吊销，账号已停用的按 account_disabled 吊销。调用方持有 mu。
func (s *Server) offlineRefresh() {
	s.offlineRevoke(func(ct *offlineCert) string {
		if u := s.users[ct.userID]; u == nil || u.disabled {
			return protocol.CARevokeAccountDisabled
		}
		if ct.sess.revoked {
			return protocol.CARevokeLoggedOut
		}
		return ""
	})
}

// ---- 地址表 ----

// offlineAttach 在 auth 成功后调用：参与降级的终端（Windows）记下这次上报的地址，推一次 ca_crl 和全量地址表，
// 地址有变化时把它推给其他终端；没有上报能用的地址时照常收地址表，只是不出现在别人的表里；证书 24 小时内到期时推 ca_renew。调用方持有 mu。
func (s *Server) offlineAttach(conn *wsConn, req protocol.WSAuthRequest) {
	sess := s.sessions[conn.deviceID]
	if sess == nil || sess.platform != protocol.PlatformWindows {
		return
	}
	s.offlineRefresh() // 在本连接登记前做，本连接只收下面这一次 ca_crl
	st := offlineMod(s)
	now := s.now().UTC().Truncate(time.Millisecond)
	addrs, port := offlineLANAddrs(req.LanAddrs), req.P2PPort
	if port <= 0 || port > 65535 {
		port = offlineDefaultPort
	}
	old := st.peers[conn.deviceID]
	listed := s.offlinePeerEntry(conn.deviceID) != nil
	changed := old == nil || !slices.Equal(old.lanAddrs, addrs) || old.port != port
	st.peers[conn.deviceID] = &offlinePeer{userID: conn.userID, platform: sess.platform, lanAddrs: addrs,
		port: port, lastSeen: now}
	conn.offlineP2P = true
	conn.push(protocol.Frame{T: protocol.FrameEventPush, D: mustJSON(s.offlineCRLEvent())})
	peers := s.offlinePeerList(conn.deviceID)
	parts := max(1, (len(peers)+offlinePeersPerPart-1)/offlinePeersPerPart)
	for i := 0; i < parts; i++ {
		chunk := peers[min(i*offlinePeersPerPart, len(peers)):min((i+1)*offlinePeersPerPart, len(peers))]
		conn.push(protocol.Frame{T: protocol.FrameP2PPeers, D: mustJSON(protocol.P2PPeersPush{
			Full: true, Part: i + 1, Parts: parts, Peers: chunk, GeneratedAt: now})})
	}
	if changed && len(addrs) > 0 {
		s.offlinePeerChanged(conn.deviceID)
	} else if changed && listed {
		s.offlinePeerPush(conn.deviceID, protocol.P2PPeersPush{Peers: []protocol.P2PPeer{},
			Removed: []protocol.P2PPeerRef{{UserID: conn.userID, DeviceID: conn.deviceID}}})
	}
	if ct := st.certs[st.current[conn.deviceID]]; ct != nil && ct.revokedAt.IsZero() && ct.notAfter.Sub(now) < offlineRenewAfter {
		conn.push(protocol.Frame{T: protocol.FrameEventPush, D: mustJSON(protocol.CARenewEvent{
			Kind: protocol.EventCARenew, Reason: protocol.CARenewExpiring})})
	}
}

// offlineLANAddrs 留下能直连的 IPv4 地址，规则和真实服务相同（offline.md「实现说明」）。
func offlineLANAddrs(in []string) []string {
	var out []string
	for _, v := range in {
		a, err := netip.ParseAddr(v)
		if err == nil && a.Is4() && a.IsGlobalUnicast() && !slices.Contains(out, a.String()) && len(out) < 16 {
			out = append(out, a.String())
		}
	}
	return out
}

// offlinePeerEntry 是地址表里的一个终端：最近一次上报了能用的地址、当前证书没有吊销也没有过期、账号没有停用；不满足时返回 nil。调用方持有 mu。
func (s *Server) offlinePeerEntry(deviceID string) *protocol.P2PPeer {
	st := offlineMod(s)
	p, ct := st.peers[deviceID], st.certs[st.current[deviceID]]
	if p == nil || len(p.lanAddrs) == 0 || ct == nil || !ct.revokedAt.IsZero() || s.now().After(ct.notAfter) || s.users[p.userID] == nil || s.users[p.userID].disabled {
		return nil
	}
	return &protocol.P2PPeer{UserID: p.userID, DeviceID: deviceID, Platform: p.platform, LANAddrs: slices.Clone(p.lanAddrs),
		P2PPort: p.port, CertSerial: ct.serial, CertNotAfter: ct.notAfter, LastSeenAt: p.lastSeen}
}

// offlinePeerList 是推给某个终端的全量地址表，不含它自己。接口桩不模拟通讯录可见性，范围是全部人员的终端。调用方持有 mu。
func (s *Server) offlinePeerList(exceptDevice string) []protocol.P2PPeer {
	list := []protocol.P2PPeer{}
	for id := range offlineMod(s).peers {
		if p := s.offlinePeerEntry(id); id != exceptDevice && p != nil {
			list = append(list, *p)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].UserID != list[j].UserID {
			return list[i].UserID < list[j].UserID
		}
		return list[i].DeviceID < list[j].DeviceID
	})
	return list
}

// offlinePeerChanged 把一个终端的新地址或新证书用 p2p.peers 增量推给其他在线的参与降级的终端。调用方持有 mu。
func (s *Server) offlinePeerChanged(deviceID string) {
	p := s.offlinePeerEntry(deviceID)
	if p == nil {
		return
	}
	s.offlinePeerPush(deviceID, protocol.P2PPeersPush{Peers: []protocol.P2PPeer{*p}})
}

// offlinePeerPush 把一个终端的变化推给其他在线的参与降级的终端。调用方持有 mu。
func (s *Server) offlinePeerPush(deviceID string, push protocol.P2PPeersPush) {
	push.GeneratedAt = s.now().UTC().Truncate(time.Millisecond)
	f := protocol.Frame{T: protocol.FrameP2PPeers, D: mustJSON(push)}
	for _, conn := range s.conns {
		if conn.offlineP2P && conn.deviceID != deviceID {
			conn.push(f)
		}
	}
}

// ---- 补传 ----

func offlineSyncFrame(s *Server, conn *wsConn, raw json.RawMessage) (any, *apiError) {
	if sess := s.sessions[conn.deviceID]; sess == nil {
		return nil, unauthorized()
	} else if e := offlineAllowed(sess.platform); e != nil {
		return nil, e
	}
	var req protocol.OfflineSyncRequest
	if json.Unmarshal(raw, &req) != nil {
		return nil, badField("d", "invalid_json")
	}
	switch {
	case len(req.Items) == 0:
		return nil, badField("items", "required")
	case len(req.Items) > offlineSyncMax:
		return nil, badField("items", "too_many")
	}
	s.offlineRefresh()
	resp := protocol.OfflineSyncResponse{Results: make([]protocol.OfflineSyncResult, 0, len(req.Items))}
	for _, it := range req.Items {
		resp.Results = append(resp.Results, s.offlineSyncOne(conn.userID, it))
	}
	return resp, nil
}

// offlineSyncOne 按 docs/api/offline.md「补传 sync.offline」的步骤处理一条（不检查保留期）。调用方持有 mu。
func (s *Server) offlineSyncOne(submitter int64, it protocol.OfflineSyncItem) protocol.OfflineSyncResult {
	var res protocol.OfflineSyncResult
	reject := func(reason string) protocol.OfflineSyncResult {
		res.Result, res.Reason = protocol.OfflineResultRejected, reason
		return res
	}
	// 1. 解析
	raw, err := base64.StdEncoding.DecodeString(it.Raw)
	sm, parsed := signedmsg.Parse(raw)
	if err != nil || !parsed {
		return reject(protocol.OfflineRejectBadFormat)
	}
	res.ID, res.ConvID = sm.ID, sm.ConvID
	h, herr := strconv.ParseUint(sm.HLC, 10, 64)
	switch {
	case herr != nil || h == 0, sm.V != protocol.OfflineSignedVersion, !uuidV7.MatchString(sm.ID), sm.ConvID <= 0, sm.SenderID <= 0,
		sm.DeviceID == "", sm.CertSerial == "", !bytes.HasPrefix(bytes.TrimSpace(sm.Content), []byte("{")):
		return reject(protocol.OfflineRejectBadFormat)
	case sm.Kind != protocol.MsgKindText && sm.Kind != protocol.MsgKindImage && sm.Kind != protocol.MsgKindFile:
		return reject(protocol.OfflineRejectBadFormat)
	}
	// 2. 去重
	if ref, ok := s.msgByID[sm.ID]; ok {
		m := &s.convs[ref.convID].msgs[ref.seq-1]
		if m.SenderKind != protocol.SenderUser || m.SenderID != sm.SenderID || ref.convID != sm.ConvID {
			return reject(protocol.OfflineRejectIDConflict)
		}
		res.Result, res.ConvID, res.Seq, res.HLC = protocol.OfflineResultExists, ref.convID, m.Seq, m.HLC
		res.FileAttached = s.offlineAttachFile(submitter, m, it.FileID)
		return res
	}
	// 3、4. 找证书、验签
	st := offlineMod(s)
	ct := st.certs[sm.CertSerial]
	if ct == nil || ct.userID != sm.SenderID || ct.deviceID != sm.DeviceID {
		return reject(protocol.OfflineRejectCertUnknown)
	}
	sig, err := base64.StdEncoding.DecodeString(it.Sig)
	sum := sha256.Sum256(raw)
	if err != nil || !ecdsa.VerifyASN1(ct.pub, sum[:], sig) {
		return reject(protocol.OfflineRejectBadSignature)
	}
	// 5. 时间点：HLC 的时间部分，晚于服务端当前时间时按当前时间算
	now := s.now().UTC().Truncate(time.Millisecond)
	at := convHLCTime(sm.HLC)
	if at.After(now) {
		at = now
	}
	switch {
	case at.Before(ct.notBefore) || at.After(ct.notAfter.Add(offlineGrace)):
		return reject(protocol.OfflineRejectCertExpired)
	case !ct.revokedAt.IsZero() && !at.Before(ct.revokedAt):
		return reject(protocol.OfflineRejectCertRevoked)
	}
	// 6. 会话和成员
	c := s.convs[sm.ConvID]
	if c == nil || c.dissolved || (c.typ != protocol.ConvTypeDirect && c.typ != protocol.ConvTypeGroup && c.typ != protocol.ConvTypeSelf) {
		return reject(protocol.OfflineRejectConvNotFound)
	}
	if !offlineMemberAt(c, sm.SenderID, at) {
		return reject(protocol.OfflineRejectNotMember)
	}
	left := !convActive(c.members[sm.SenderID]) // 发送者已离开时，只收仍在会话里的人代交的
	switch {
	case submitter == sm.SenderID && left:
		return reject(protocol.OfflineRejectNotMember)
	case submitter != sm.SenderID && (!offlineMemberAt(c, submitter, at) || left && !convActive(c.members[submitter])):
		return reject(protocol.OfflineRejectSubmitterNotMember)
	}
	// 7. 内容
	body := s.offlineContent(c, sm)
	if body == nil {
		return reject(protocol.OfflineRejectInvalidContent)
	}
	// 8. 文件
	content := mustJSON(body.text)
	if sm.Kind != protocol.MsgKindText {
		ref := protocol.FileRef{Name: body.desc.Name, Size: body.desc.Size, Mime: body.desc.Mime} // 还没补传文件时 id 为 0
		if it.FileID > 0 {
			f := s.offlineFile(submitter, c, sm.Kind, body.desc, it.FileID)
			if f == nil {
				return reject(protocol.OfflineRejectFileMismatch)
			}
			ref, res.FileAttached = s.offlineBindFile(submitter, c, f, body.desc), true
		}
		content = mustJSON(protocol.FileContent{File: ref, Quote: body.quote})
		if sm.Kind == protocol.MsgKindImage {
			content = mustJSON(protocol.ImageContent{File: ref, Width: body.width, Height: body.height, Quote: body.quote})
		}
		st.files[sm.ID] = body.desc
	}
	// 9、10. 入库并推送：HLC 保留发送端的值，只在晚于服务端当前时间时纠正
	if h > uint64(now.UnixMilli())<<16 { //nolint:gosec // 服务端时间在 1970 年之后
		h = s.nextHLC(now)
	} else {
		s.lastHLC = max(s.lastHLC, h)
	}
	msg := protocol.Message{ConvID: c.id, Seq: int64(len(c.msgs)) + 1, ID: sm.ID, SenderKind: protocol.SenderUser, SenderID: sm.SenderID,
		Kind: sm.Kind, Content: content, HLC: strconv.FormatUint(h, 10), CreatedAt: now, Origin: protocol.MsgOriginP2P}
	s.appendMsg(c, msg, body.mentioned, nil)
	res.Result, res.Seq, res.HLC = protocol.OfflineResultCreated, msg.Seq, msg.HLC
	return res
}

// offlineMemberAt 判断 userID 在时间点 at 是不是会话成员：最近一次入会不晚于 at，且没有在 at 之前离开。
func offlineMemberAt(c *conv, userID int64, at time.Time) bool {
	m := c.members[userID]
	if m == nil || convJoinedAt(c, m).After(at) {
		return false
	}
	return convActive(m) || m.leftAt.IsZero() || !m.leftAt.Before(at)
}

// offlineBody 是校验后的降级消息内容。
type offlineBody struct {
	text          *protocol.TextContent // text 消息补全后的内容
	desc          protocol.OfflineFileDesc
	width, height int
	quote         *protocol.MsgQuote
	mentioned     []int64
}

// offlineContent 按 msg.send 的规则校验内容（身份和群设置按当前状态），不合规时返回 nil；
// 引用的消息找不到，或者不是签名里写的那个人发的，去掉引用。调用方持有 mu。
func (s *Server) offlineContent(c *conv, sm protocol.OfflineSignedMessage) *offlineBody {
	sender := c.members[sm.SenderID]
	if c.typ == protocol.ConvTypeGroup && c.muteAll && sender.role == protocol.ConvRoleMember {
		return nil
	}
	b := &offlineBody{}
	var quote *protocol.MsgQuote
	switch sm.Kind {
	case protocol.MsgKindText:
		var t protocol.TextContent
		if json.Unmarshal(sm.Content, &t) != nil || strings.TrimSpace(t.Text) == "" || utf8.RuneCountInString(t.Text) > textMaxLen ||
			len(t.MentionApps) > 0 || (len(t.Mentions) > 0 && c.typ == protocol.ConvTypeSelf) ||
			(t.MentionAll && (c.typ != protocol.ConvTypeGroup || sender.role == protocol.ConvRoleMember)) {
			return nil
		}
		for _, id := range t.Mentions {
			if m := c.members[id]; m == nil || !convActive(m) {
				return nil
			}
		}
		b.text, b.mentioned = &protocol.TextContent{Text: t.Text, Mentions: t.Mentions, MentionAll: t.MentionAll}, t.Mentions
		if t.MentionAll {
			b.mentioned = convActiveIDs(c)
		}
		quote = t.Quote
	case protocol.MsgKindImage:
		var ic protocol.OfflineImageContent
		if json.Unmarshal(sm.Content, &ic) != nil || ic.Width <= 0 || ic.Height <= 0 || !offlineDescOK(ic.File) {
			return nil
		}
		b.desc, b.width, b.height = ic.File, ic.Width, ic.Height
		quote = ic.Quote
	default:
		var fc protocol.OfflineFileContent
		if json.Unmarshal(sm.Content, &fc) != nil || !offlineDescOK(fc.File) {
			return nil
		}
		b.desc = fc.File
		quote = fc.Quote
	}
	if quote != nil {
		if b.quote = s.convQuote(c, sender, quote.MsgID); b.quote != nil && quote.SenderID != 0 && quote.SenderID != b.quote.SenderID {
			b.quote = nil
		}
		if b.text != nil {
			b.text.Quote = b.quote
		}
	}
	return b
}

func offlineDescOK(d protocol.OfflineFileDesc) bool {
	return d.Name != "" && d.Size > 0 && offlineSHA256.MatchString(d.SHA256)
}

// offlineFile 找补传时绑定的文件：必须由提交者上传、用途为 chat、属于同一会话，SHA-256 和大小与文件描述一致；
// 图片消息上传时和签名里的文件名都要是图片。调用方持有 mu。
func (s *Server) offlineFile(submitter int64, c *conv, kind string, desc protocol.OfflineFileDesc, fileID int64) *fileRec {
	f := s.files[fileID]
	if f == nil || f.info.UploaderKind != protocol.SenderUser || f.info.UploaderID != submitter || f.info.Purpose != protocol.FilePurposeChat ||
		f.info.ConvID != c.id || f.info.SHA256 != desc.SHA256 || f.info.Size != desc.Size {
		return nil
	}
	if _, gone := convMod(s).goneFiles[fileID]; gone || s.fileCheckFile(protocol.FilePurposeChat, desc.Name, desc.Size) != nil {
		return nil
	}
	image := func(name string) bool { return convImageExts[strings.ToLower(path.Ext(name))] }
	if kind == protocol.MsgKindImage && (!image(f.info.Name) || !image(desc.Name)) {
		return nil
	}
	return f
}

// offlineBindFile 把文件放进会话的消息，文件名用签名里的，不用上传时的。调用方持有 mu。
func (s *Server) offlineBindFile(submitter int64, c *conv, f *fileRec, desc protocol.OfflineFileDesc) protocol.FileRef {
	ref := s.convBindFile(c, f, submitter)
	info := &s.files[ref.ID].info
	info.Name, info.Mime = desc.Name, mimeOf(desc.Name)
	ref.Name, ref.Mime = info.Name, info.Mime
	return ref
}

// offlineAttachFile 给已存在、还缺文件的降级消息补上文件；补上时返回 true。调用方持有 mu。
func (s *Server) offlineAttachFile(submitter int64, m *protocol.Message, fileID int64) bool {
	desc, ok := offlineMod(s).files[m.ID]
	if fileID <= 0 || !ok || m.Recalled != nil {
		return false
	}
	var cur struct {
		File protocol.FileRef `json:"file"`
	}
	c := s.convs[m.ConvID]
	if json.Unmarshal(m.Content, &cur) != nil || cur.File.ID != 0 {
		return false
	}
	f := s.offlineFile(submitter, c, m.Kind, desc, fileID)
	if f == nil {
		return false
	}
	ref := s.offlineBindFile(submitter, c, f, desc)
	if m.Kind == protocol.MsgKindImage {
		var ic protocol.ImageContent
		_ = json.Unmarshal(m.Content, &ic)
		ic.File = ref
		m.Content = mustJSON(ic)
	} else {
		var fc protocol.FileContent
		_ = json.Unmarshal(m.Content, &fc)
		fc.File = ref
		m.Content = mustJSON(fc)
	}
	return true
}
