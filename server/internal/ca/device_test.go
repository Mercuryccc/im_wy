package ca

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

type env struct {
	t   *testing.T
	db  *sql.DB
	now time.Time
	svc *Service
	gw  *fakeGateway
	dev Device // HTTP 请求以这个终端的身份发出
	r   *gin.Engine
}

func newEnv(t *testing.T) *env {
	gin.SetMode(gin.TestMode)
	e := &env{t: t, db: mysqltest.New(t), now: t0, gw: &fakeGateway{pushed: make(chan push, 100)}}
	a, _ := newAuthority(t, &e.now)
	e.svc = New(Config{Authority: a, DB: e.db, Platforms: []string{protocol.PlatformWindows}, Gateway: e.gw,
		Now: func() time.Time { return e.now }})
	e.r = gin.New()
	NewHandler(e.svc, func(*gin.Context) {}, func(*gin.Context) Device { return e.dev }).Register(e.r)
	return e
}

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Exec(query, args...); err != nil {
		e.t.Fatal(err)
	}
}

// login 建一个登录着的终端；会话 ID 由设备 ID 补齐到 16 字节。
func (e *env) login(userID int64, device, platform string) Device {
	e.t.Helper()
	sid := []byte((device + strings.Repeat("-", 16))[:16])
	e.exec("INSERT INTO devices (id, user_id, platform, created_at, updated_at) VALUES (?, ?, ?, ?, ?)", device, userID, platform, e.now, e.now)
	hash := make([]byte, 32)
	copy(hash, sid)
	e.exec("INSERT INTO sessions (id, device_id, user_id, refresh_hash, expires_at, access_hash, access_expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		sid, device, userID, hash, e.now.Add(30*24*time.Hour), hash, e.now.Add(2*time.Hour), e.now)
	return Device{UserID: userID, DeviceID: device, Platform: platform, SessionID: sid}
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func csrPEM(t *testing.T, key any, tmpl *x509.CertificateRequest) string {
	t.Helper()
	der, err := x509.CreateCertificateRequest(rand.Reader, tmpl, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))
}

func (e *env) issue(d Device) *protocol.CADeviceCertResponse {
	e.t.Helper()
	resp, err := e.svc.Issue(context.Background(), d, csrPEM(e.t, newKey(e.t), &x509.CertificateRequest{}))
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func (e *env) post(body any) (int, []byte) {
	e.t.Helper()
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	e.r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/ca/device-cert", bytes.NewReader(b)))
	return w.Code, w.Body.Bytes()
}

func TestIssue(t *testing.T) {
	e := newEnv(t)
	e.dev = e.login(9, "dv_a", protocol.PlatformWindows)
	key := newKey(t)
	// 请求里冒充别人的 Subject 和 SAN 不起作用。
	csr := csrPEM(t, key, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "17/dv_b"}, DNSNames: []string{"im.example.internal"},
		URIs: []*url.URL{{Scheme: "urn", Opaque: "im:user:17"}}})
	code, body := e.post(protocol.CADeviceCertRequest{CSR: csr})
	var resp protocol.CADeviceCertResponse
	if err := json.Unmarshal(body, &resp); err != nil || code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	block, _ := pem.Decode([]byte(resp.Cert))
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(cert.URIs) != 2 || cert.URIs[0].String() != "urn:im:user:9" || cert.URIs[1].String() != "urn:im:device:dv_a" ||
		len(cert.DNSNames) != 0 || cert.Subject.CommonName != "9/dv_a" || !key.PublicKey.Equal(cert.PublicKey) {
		t.Errorf("证书身份 = %v %v %v", cert.URIs, cert.DNSNames, cert.Subject)
	}
	if !resp.NotBefore.Equal(t0.Add(-5*time.Minute)) || !resp.NotAfter.Equal(t0.Add(7*24*time.Hour)) || !resp.RenewAfter.Equal(t0.Add(24*time.Hour)) {
		t.Errorf("时间 = %v %v %v", resp.NotBefore, resp.NotAfter, resp.RenewAfter)
	}
	// 证书链到根证书，双方既能当客户端也能当服务端。
	roots, subs := x509.NewCertPool(), x509.NewCertPool()
	roots.AddCert(e.svc.a.root)
	subs.AppendCertsFromPEM([]byte(resp.Chain[0]))
	for _, u := range []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth} {
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, Intermediates: subs, CurrentTime: t0, KeyUsages: []x509.ExtKeyUsage{u}}); err != nil {
			t.Errorf("用途 %v：%v", u, err)
		}
	}
	// 签发记录和当前证书都记下了；续期后旧证书还在、没有吊销。
	e.now = e.now.Add(24 * time.Hour)
	second := e.issue(e.dev)
	var cur string
	var n int
	if err := e.db.QueryRow("SELECT cert_serial FROM devices WHERE id = 'dv_a'").Scan(&cur); err != nil || cur != second.Serial || cur == resp.Serial {
		t.Errorf("当前证书 = %s %v", cur, err)
	}
	if err := e.db.QueryRow("SELECT COUNT(*) FROM device_certs WHERE user_id = 9 AND device_id = 'dv_a' AND revoked_at IS NULL").Scan(&n); err != nil || n != 2 {
		t.Errorf("签发记录 %d 条 %v", n, err)
	}
	row, err := e.svc.q.GetDeviceCert(context.Background(), resp.Serial)
	if err != nil {
		t.Fatal(err)
	}
	if pub, err := x509.ParsePKIXPublicKey(row.PublicKey); err != nil || !key.PublicKey.Equal(pub) || !row.NotAfter.Equal(resp.NotAfter) {
		t.Errorf("记下的公钥或到期时间不对：%v %v", err, row.NotAfter)
	}
	c, err := e.svc.Cert(context.Background(), resp.Serial)
	if err != nil || c.UserID != 9 || c.DeviceID != "dv_a" || !key.PublicKey.Equal(c.PublicKey) || c.RevokedAt != nil || !c.NotBefore.Equal(resp.NotBefore) {
		t.Errorf("取签发记录 = %+v %v", c, err)
	}
	if c, err := e.svc.Cert(context.Background(), "ff"); c != nil || err != nil {
		t.Errorf("没有签发过的 = %+v %v", c, err)
	}
}

func TestIssueRejected(t *testing.T) {
	e := newEnv(t)
	win := e.login(9, "dv_a", protocol.PlatformWindows)
	web := e.login(9, "dv_w", protocol.PlatformWeb)
	phone := e.login(9, "dv_p", protocol.PlatformAndroid)
	good := csrPEM(t, newKey(t), &x509.CertificateRequest{})
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode([]byte(good))
	block.Bytes[len(block.Bytes)-1] ^= 1 // 自签名对不上
	for _, tc := range []struct {
		name string
		dev  Device
		csr  string
		code int
		want string
	}{
		{"浏览器", web, good, 403, protocol.CodeCAP2PNotAllowed},
		{"手机", phone, good, 403, protocol.CodeCAP2PNotAllowed},
		{"没给", win, "", 400, protocol.CodeInvalidRequest},
		{"不是 PEM", win, "abc", 400, protocol.CodeCAInvalidCSR},
		{"RSA", win, csrPEM(t, rsaKey, &x509.CertificateRequest{}), 400, protocol.CodeCAInvalidCSR},
		{"P-384", win, csrPEM(t, p384, &x509.CertificateRequest{}), 400, protocol.CodeCAInvalidCSR},
		{"自签名无效", win, string(pem.EncodeToMemory(block)), 400, protocol.CodeCAInvalidCSR},
	} {
		e.dev = tc.dev
		code, body := e.post(protocol.CADeviceCertRequest{CSR: tc.csr})
		var eb protocol.ErrorBody
		_ = json.Unmarshal(body, &eb)
		if code != tc.code || eb.Err.Code != tc.want {
			t.Errorf("%s：%d %s", tc.name, code, body)
		}
	}
	// 令牌校验之后刚被下线：不签。
	e.dev = win
	e.exec("UPDATE sessions SET revoked_at = ? WHERE device_id = 'dv_a'", e.now)
	if code, body := e.post(protocol.CADeviceCertRequest{CSR: good}); code != http.StatusUnauthorized {
		t.Errorf("会话已吊销：%d %s", code, body)
	}
	var n int
	if err := e.db.QueryRow("SELECT COUNT(*) FROM device_certs").Scan(&n); err != nil || n != 0 {
		t.Errorf("被拒绝的也留下了 %d 条记录 %v", n, err)
	}
}
