package im

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/ca"
	"im/server/internal/protocol"
)

type noKick struct{}

func (noKick) Kick(string, string, string) {}
func (noKick) Close(string, int, string)   {}
func (noKick) Online(string) bool          { return false }

// 用真实的证书模块和账号模块走一遍：申请证书、签名、补传；停用账号后，之前发的还能补传，之后发的被拒绝。
func TestOfflineWithRealCerts(t *testing.T) {
	e := newOfflineEnv(t)
	dir := t.TempDir()
	if err := ca.Init(dir, []string{"im.example.internal"}, t0); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return e.now }
	authority, err := ca.Open(dir, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	certs := ca.New(ca.Config{Authority: authority, DB: e.conn, Platforms: []string{protocol.PlatformWindows}, Now: now})
	e.svc.certs = certs
	store := auth.NewMySQLStore(e.conn)
	store.SetCerts(certs)
	accounts := auth.New(auth.Config{Store: store, Notifier: noKick{}, Now: now})

	sid := make([]byte, 16)
	hash := make([]byte, 32)
	e.exec(t, "INSERT INTO devices (id, user_id, platform, created_at, updated_at) VALUES ('dv_2', 2, 'windows', ?, ?)", t0, t0)
	e.exec(t, `INSERT INTO sessions (id, device_id, user_id, refresh_hash, expires_at, access_hash, access_expires_at, created_at)
		VALUES (?, 'dv_2', 2, ?, ?, ?, ?, ?)`, sid, hash, t0.Add(720*time.Hour), hash, t0.Add(2*time.Hour), t0)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	e.now = t0.Add(time.Minute)
	cert, err := certs.Issue(context.Background(), ca.Device{UserID: 2, DeviceID: "dv_2", Platform: protocol.PlatformWindows, SessionID: sid},
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr})))
	if err != nil {
		t.Fatal(err)
	}
	e.keys[cert.Serial] = key

	conv := newGroup(t, e.svc.store, 1, 2, 3)
	msg := func(n int, at time.Time) protocol.OfflineSyncItem {
		m := text(2, conv, n, at, "降级消息")
		m.CertSerial = cert.Serial
		raw, _ := json.Marshal(m)
		return e.signRaw(t, cert.Serial, raw)
	}
	e.now = t0.Add(30 * time.Minute)
	if _, err := accounts.ForceLogoutDevice(context.Background(), "dv_2", protocol.WSKickAccountDisabled); err != nil {
		t.Fatal(err)
	}
	e.now = t0.Add(time.Hour)
	rs := e.sync(t, 3, msg(1, t0.Add(20*time.Minute)), msg(2, t0.Add(40*time.Minute)))
	if rs[0].Result != protocol.OfflineResultCreated || rs[1].Reason != protocol.OfflineRejectCertRevoked {
		t.Errorf("停用前、停用后发的 = %+v", rs)
	}
	forged := msg(3, t0.Add(20*time.Minute))
	forged.Sig = msg(4, t0.Add(20*time.Minute)).Sig
	if r := e.sync(t, 3, forged)[0]; r.Reason != protocol.OfflineRejectBadSignature {
		t.Errorf("伪造签名 = %+v", r)
	}
}
