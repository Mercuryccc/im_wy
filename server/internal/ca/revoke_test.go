package ca

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

type push struct {
	to []string
	t  string
	d  any
}

// fakeGateway 记下推送；online 是在线终端。
type fakeGateway struct {
	mu     sync.Mutex
	online []gateway.Identity
	pushed chan push
}

func (g *fakeGateway) OnlineDevices() []gateway.Identity {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.online)
}

func (g *fakeGateway) PushDevices(to []string, t string, d any) { g.pushed <- push{to, t, d} }

func (g *fakeGateway) setOnline(ds ...Device) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.online = nil
	for _, d := range ds {
		g.online = append(g.online, gateway.Identity{UserID: d.UserID, DeviceID: d.DeviceID, Platform: d.Platform})
	}
}

// next 等下一次吊销列表推送。
func (g *fakeGateway) next(t *testing.T) (push, protocol.CACRLEvent) {
	t.Helper()
	select {
	case p := <-g.pushed:
		ev, ok := p.d.(protocol.CACRLEvent)
		if !ok || p.t != protocol.FrameEventPush || ev.Kind != protocol.EventCACRL {
			t.Fatalf("推送的不是吊销列表：%+v", p)
		}
		return p, ev
	case <-time.After(10 * time.Second):
		t.Fatal("没有收到吊销列表")
		return push{}, protocol.CACRLEvent{}
	}
}

type noKick struct{}

func (noKick) Kick(string, string, string) {}
func (noKick) Close(string, int, string)   {}
func (noKick) Online(string) bool          { return false }

// accounts 是接上了设备证书模块的真实账号服务。
func (e *env) accounts() *auth.Service {
	st := auth.NewMySQLStore(e.db)
	st.SetCerts(e.svc)
	return auth.New(auth.Config{Store: st, Notifier: noKick{}, Now: func() time.Time { return e.now }})
}

func (e *env) run() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.svc.Run(ctx); close(done) }()
	e.t.Cleanup(func() { cancel(); <-done })
}

// disable 按停用账号的方式让 userID 的全部终端下线。
func (e *env) disable(userID int64) *auth.ForcedLogout {
	e.t.Helper()
	tx, err := e.db.Begin()
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	f, err := e.accounts().ForceLogout(context.Background(), db.New(tx), userID, "", protocol.WSKickAccountDisabled)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		e.t.Fatal(err)
	}
	f.Done(true)
	return f
}

// 禁用账号后，在线的桌面端很快收到新的吊销列表，里面是这个账号全部终端还没过期的证书，含已经没有有效登录的终端。
func TestDisableAccountPushesCRL(t *testing.T) {
	e := newEnv(t)
	a1, a2, b := e.login(9, "dv_a1", protocol.PlatformWindows), e.login(9, "dv_a2", protocol.PlatformWindows), e.login(17, "dv_b", protocol.PlatformWindows)
	web := e.login(17, "dv_w", protocol.PlatformWeb)
	var want []string
	want = append(want, e.issue(a1).Serial, e.issue(a1).Serial, e.issue(a2).Serial) // a1 续期过，两张都吊销
	keep := e.issue(b).Serial
	if _, err := e.db.Exec("UPDATE sessions SET expires_at = ? WHERE device_id = 'dv_a2'", e.now); err != nil {
		t.Fatal(err)
	}
	e.gw.setOnline(b, web)
	e.run()

	if f := e.disable(9); !slices.Equal(f.Devices, []string{"dv_a1"}) {
		t.Errorf("下线的终端 = %v", f.Devices)
	}
	p, ev := e.gw.next(t) // 最多等 10 秒，比没有通知时的检查（crlCheck）短得多：等得到就是马上推的
	if !slices.Equal(p.to, []string{"dv_b"}) || ev.CRLNumber != 1 {
		t.Errorf("推给 %v，版本号 %d", p.to, ev.CRLNumber)
	}
	var got []string
	for _, r := range ev.Revoked {
		c, err := e.svc.q.GetDeviceCert(context.Background(), r.Serial)
		if err != nil || c.RevokeReason.String != protocol.CARevokeAccountDisabled || !c.RevokedAt.Time.Equal(e.now) {
			t.Errorf("吊销记录 = %+v %v", c, err)
		}
		got = append(got, r.Serial)
	}
	slices.Sort(want)
	if !slices.Equal(got, want) || slices.Contains(got, keep) {
		t.Errorf("吊销了 %v，应该是 %v", got, want)
	}
	var n int
	if err := e.db.QueryRow("SELECT COUNT(*) FROM devices WHERE user_id = 9 AND cert_serial IS NOT NULL").Scan(&n); err != nil || n != 0 {
		t.Errorf("终端上还留着 %d 张当前证书 %v", n, err)
	}
	// 被下线的终端拿不到新证书。
	if _, err := e.svc.Issue(context.Background(), a1, csrPEM(t, newKey(t), &x509.CertificateRequest{})); err == nil {
		t.Error("下线后还能申请")
	}
}

func TestRevokeReasons(t *testing.T) {
	e := newEnv(t)
	acc := e.accounts()
	for i, tc := range []struct{ kick, want string }{
		{protocol.WSKickAdmin, protocol.CARevokeKicked},
		{protocol.WSKickPasswordChanged, protocol.CARevokeKicked},
		{protocol.WSKickDeviceRemoved, protocol.CARevokeDeviceRemoved},
		{protocol.CARevokeDeviceWiped, protocol.CARevokeDeviceWiped},
	} {
		d := e.login(9, "dv_"+string(rune('a'+i)), protocol.PlatformWindows)
		serial := e.issue(d).Serial
		if _, err := acc.ForceLogoutDevice(context.Background(), d.DeviceID, tc.kick); err != nil {
			t.Fatal(err)
		}
		l, err := e.svc.CRL(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		k := slices.IndexFunc(l.Revoked, func(r protocol.CARevokedCert) bool { return r.Serial == serial })
		c, err := e.svc.q.GetDeviceCert(context.Background(), serial)
		if err != nil || l.CRLNumber != int64(i+1) || k < 0 || c.RevokeReason.String != tc.want {
			t.Errorf("%s：版本号 %d，%+v", tc.kick, l.CRLNumber, l.Revoked)
		}
	}
	// 没有证书的终端下线，列表不变。
	e.login(9, "dv_z", protocol.PlatformWindows)
	if _, err := acc.ForceLogoutDevice(context.Background(), "dv_z", protocol.WSKickAdmin); err != nil {
		t.Fatal(err)
	}
	if l, err := e.svc.CRL(context.Background()); err != nil || l.CRLNumber != 4 {
		t.Errorf("版本号 = %+v %v", l, err)
	}
}

// 吊销列表接口只给参与降级的终端；过了宽限期的证书移出列表；认证成功后推一次。
func TestCRL(t *testing.T) {
	e := newEnv(t)
	e.dev = e.login(9, "dv_a", protocol.PlatformWindows)
	get := func() (int, protocol.CACRLResponse) {
		w := httptest.NewRecorder()
		e.r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/ca/crl", nil))
		var l protocol.CACRLResponse
		_ = json.Unmarshal(w.Body.Bytes(), &l)
		return w.Code, l
	}
	if code, l := get(); code != 200 || l.CRLNumber != 0 || l.Revoked == nil || l.UpdatedAt.IsZero() {
		t.Errorf("还没有吊销过：%d %+v", code, l)
	}
	e.issue(e.dev)
	if _, err := e.accounts().ForceLogoutDevice(context.Background(), "dv_a", protocol.WSKickAdmin); err != nil {
		t.Fatal(err)
	}
	_, l := get()
	if l.CRLNumber != 1 || len(l.Revoked) != 1 {
		t.Fatalf("吊销后 = %+v", l)
	}
	if raw, _ := json.Marshal(l.Revoked); string(raw) != `[{"serial":"`+l.Revoked[0].Serial+`"}]` {
		t.Errorf("每一项只有序列号 = %s", raw)
	}
	e.svc.Connected(context.Background(), gateway.Identity{UserID: 9, DeviceID: "dv_w", Platform: protocol.PlatformWeb}, protocol.WSAuthRequest{})
	e.svc.Connected(context.Background(), gateway.Identity{UserID: 17, DeviceID: "dv_b", Platform: protocol.PlatformWindows}, protocol.WSAuthRequest{})
	if p, ev := e.gw.next(t); !slices.Equal(p.to, []string{"dv_b"}) || len(ev.Revoked) != 1 {
		t.Errorf("认证后推给 %v：%+v", p.to, ev)
	}
	e.now = t0.Add(deviceTTL + Grace)
	if _, l := get(); l.CRLNumber != 1 || len(l.Revoked) != 0 {
		t.Errorf("过了宽限期 = %+v", l)
	}
	e.dev.Platform = protocol.PlatformWeb
	if code, _ := get(); code != http.StatusForbidden {
		t.Errorf("浏览器端 = %d", code)
	}
}

// 同一台机器重新登录不吊销；退出登录、刷新时发现账号已停用要吊销。会话已吊销过的不重复计。
func TestRevokeSessionReasons(t *testing.T) {
	e := newEnv(t)
	st := auth.NewMySQLStore(e.db)
	st.SetCerts(e.svc)
	for _, tc := range []struct{ device, reason, want string }{
		{"dv_a", "relogin", ""}, {"dv_b", "logout", protocol.CARevokeLoggedOut},
		{"dv_c", "user_disabled", protocol.CARevokeAccountDisabled}, {"dv_d", "refresh_reused", protocol.CARevokeKicked},
	} {
		d := e.login(9, tc.device, protocol.PlatformWindows)
		serial := e.issue(d).Serial
		for range 2 {
			if err := st.RevokeSession(context.Background(), d.SessionID, e.now, tc.reason); err != nil {
				t.Fatal(err)
			}
		}
		c, err := e.svc.q.GetDeviceCert(context.Background(), serial)
		if err != nil || c.RevokeReason.String != tc.want || c.RevokedAt.Valid != (tc.want != "") {
			t.Errorf("%s：%+v %v", tc.reason, c.RevokeReason, err)
		}
	}
	if l, err := e.svc.CRL(context.Background()); err != nil || l.CRLNumber != 3 {
		t.Errorf("版本号 = %+v %v", l, err)
	}
}

// 别的账号在同一台电脑上的终端被擦除：登录、刷新被拒时，这台电脑的证书一起吊销，原因是远程擦除。
func TestRevokeWipedOther(t *testing.T) {
	e := newEnv(t)
	acc := e.accounts()
	const password = "Test-Pass-9" //nolint:gosec // 测试账号的密码
	hash, err := acc.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	e.exec("INSERT INTO users (id, username, display_name, password_hash, source, created_at, updated_at) VALUES (9, 'IT0009', '李娜', ?, 'manual', ?, ?)", hash, e.now, e.now)
	e.login(17, "dv_other", protocol.PlatformWindows)
	e.exec("UPDATE devices SET wipe_pending = TRUE WHERE id = 'dv_other'")
	req := protocol.AuthLoginRequest{Username: "IT0009", Password: password, Device: protocol.AuthLoginDevice{Platform: protocol.PlatformWindows}}
	for i, refresh := range []bool{false, true} {
		res, err := acc.Login(t.Context(), req, "10.10.3.21", "")
		if err != nil {
			t.Fatal(err)
		}
		d := Device{UserID: 9, DeviceID: res.DeviceID, Platform: protocol.PlatformWindows}
		if err := e.db.QueryRow("SELECT id FROM sessions WHERE device_id = ? AND revoked_at IS NULL", res.DeviceID).Scan(&d.SessionID); err != nil {
			t.Fatal(err)
		}
		serial := e.issue(d).Serial
		if refresh {
			_, err = acc.Refresh(t.Context(), auth.RefreshRequest{Token: res.RefreshToken, DeviceID: res.DeviceID, Others: []string{"dv_other"}}, "10.10.3.21")
		} else {
			again := req
			again.Device.ID, again.Device.OtherIDs = res.DeviceID, []string{"dv_other"}
			_, err = acc.Login(t.Context(), again, "10.10.3.21", "")
		}
		if e, ok := errors.AsType[*auth.Error](err); !ok || e.Body.Code != protocol.CodeAdminDeviceWiped {
			t.Fatalf("应被拒绝：%v", err)
		}
		c, err := e.svc.q.GetDeviceCert(t.Context(), serial)
		l, crlErr := e.svc.CRL(t.Context())
		if err != nil || crlErr != nil || c.RevokeReason.String != protocol.CARevokeDeviceWiped || l.CRLNumber != int64(i+1) {
			t.Errorf("刷新 %v：%+v，%+v %v %v", refresh, c.RevokeReason, l, err, crlErr)
		}
	}
}

// 每次建连用这次上报的地址整体替换原来的，不能直连的地址不要；浏览器端不记。
func TestConnectedSavesAddrs(t *testing.T) {
	e := newEnv(t)
	win, web := e.login(9, "dv_a", protocol.PlatformWindows), e.login(9, "dv_w", protocol.PlatformWeb)
	for _, tc := range []struct {
		dev   Device
		addrs []string
		port  int
		want  string
	}{
		{win, []string{"127.0.0.1", "169.254.1.1", "fe80::1", "192.0.2.2", "x", "192.0.2.2", "0.0.0.0", "224.0.0.1", "198.51.100.2"}, 70000,
			`["192.0.2.2", "198.51.100.2"] 47100`},
		{win, []string{"192.0.2.3"}, 47200, `["192.0.2.3"] 47200`},
		{win, nil, 0, "NULL 47100"},
		{web, []string{"192.0.2.3"}, 47200, "NULL 0"},
	} {
		e.svc.Connected(context.Background(), gateway.Identity{UserID: 9, DeviceID: tc.dev.DeviceID, Platform: tc.dev.Platform},
			protocol.WSAuthRequest{LanAddrs: tc.addrs, P2PPort: tc.port})
		var got string
		if err := e.db.QueryRow("SELECT CONCAT(COALESCE(CAST(lan_addrs AS CHAR), 'NULL'), ' ', p2p_port) FROM devices WHERE id = ?", tc.dev.DeviceID).Scan(&got); err != nil || got != tc.want {
			t.Errorf("%v：存成 %s %v，应该是 %s", tc.addrs, got, err, tc.want)
		}
	}
}
