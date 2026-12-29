package gateway

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

// fakeSessions：令牌 good 属于终端 d1（用户 9，windows）；wiped、change 分别是被擦除和必须改密；其他无效。
type fakeSessions struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeSessions) AuthenticateDevice(_ context.Context, token, deviceID string) (auth.Principal, error) {
	fail := func(code string) error { return &auth.Error{Status: 401, Body: protocol.Error{Code: code}} }
	switch {
	case token == "wiped":
		return auth.Principal{}, fail(protocol.CodeAdminDeviceWiped)
	case token == "change":
		return auth.Principal{}, fail(protocol.CodePasswordChangeRequired)
	case token == "down":
		return auth.Principal{}, errors.New("db down")
	case token == "good" && deviceID == "d1":
		return auth.Principal{UserID: 9, DeviceID: "d1", Platform: protocol.PlatformWindows}, nil
	}
	return auth.Principal{}, fail(protocol.CodeUnauthorized)
}

func (f *fakeSessions) add(s string) { f.mu.Lock(); f.calls = append(f.calls, s); f.mu.Unlock() }
func (f *fakeSessions) DeviceConnected(_ context.Context, deviceID, version, ip, name string) error {
	f.add("connected " + deviceID + " " + version + " " + ip + " " + name)
	return nil
}
func (f *fakeSessions) DeviceSeen(_ context.Context, deviceID string) error {
	f.add("seen " + deviceID)
	return errors.New("db down")
}

type fakeVersions struct{}

func (fakeVersions) UpgradeRequired(platform, version, base string) *protocol.Error {
	if platform == protocol.PlatformWindows && version == "0.9.0" {
		return &protocol.Error{Code: protocol.CodeClientUpgradeRequired, Details: map[string]any{"download_url": base + "/x.msi"}}
	}
	return nil
}

type fakePresences struct{ fakeSessions }

func (p *fakePresences) Connect(_ context.Context, uid int64, d string, _ time.Time) error {
	p.add("connect " + d)
	return nil
}
func (p *fakePresences) Heartbeat(context.Context, int64, string, time.Time) error { return nil }
func (p *fakePresences) Disconnect(_ context.Context, _ int64, d string) error {
	p.add("disconnect " + d)
	return nil
}

func TestLoginAuthenticate(t *testing.T) {
	l := &Login{Sessions: &fakeSessions{}, Versions: fakeVersions{}, Presences: &fakePresences{}}
	peer := Peer{IP: "10.0.0.5", Base: "https://im.local"}
	for _, tc := range []struct {
		token, version, code string
		close                int
	}{
		{"nope", "1.0.0", protocol.CodeUnauthorized, protocol.WSCloseUnauthenticated},
		{"change", "1.0.0", protocol.CodePasswordChangeRequired, protocol.WSCloseUnauthenticated},
		{"wiped", "1.0.0", protocol.CodeAdminDeviceWiped, protocol.WSCloseKicked},
		{"good", "", protocol.CodeInvalidRequest, protocol.WSCloseUnauthenticated},
		{"good", "1.0", protocol.CodeInvalidRequest, protocol.WSCloseUnauthenticated},
		{"good", "0.9.0", protocol.CodeClientUpgradeRequired, protocol.WSCloseUpgradeRequired},
	} {
		_, err := l.Authenticate(context.Background(), protocol.WSAuthRequest{Token: tc.token, DeviceID: "d1", ClientVersion: tc.version}, peer)
		var ae *AuthError
		if !errors.As(err, &ae) || ae.Err.Code != tc.code || ae.Close != tc.close {
			t.Errorf("%s %q: err = %v", tc.token, tc.version, err)
		}
	}
	if _, err := l.Authenticate(context.Background(), protocol.WSAuthRequest{Token: "down", DeviceID: "d1", ClientVersion: "1.0.0"}, peer); err == nil {
		t.Error("内部错误应原样返回")
	} else if ae := (*AuthError)(nil); errors.As(err, &ae) {
		t.Error("内部错误不应是 AuthError")
	}
	id, err := l.Authenticate(context.Background(), protocol.WSAuthRequest{Token: "good", DeviceID: "d1", ClientVersion: "1.0.0"}, peer)
	if err != nil || id != (Identity{UserID: 9, DeviceID: "d1", Platform: protocol.PlatformWindows}) {
		t.Errorf("good = %+v, %v", id, err)
	}
}

// 端到端：上线、下线记到 Redis 和终端表；令牌不进日志。
func TestLoginThroughGateway(t *testing.T) {
	sess, pres := &fakeSessions{}, &fakePresences{}
	l := &Login{Sessions: sess, Versions: fakeVersions{}, Presences: pres}
	logs := &bytes.Buffer{}
	var logMu sync.Mutex
	s := New(Config{Auth: l, Presence: l, Log: slog.New(slog.NewTextHandler(lockedWriter{logs, &logMu}, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	r := gin.New()
	s.Register(r)
	hs := httptest.NewServer(r)
	defer hs.Close()
	url := "ws" + strings.TrimPrefix(hs.URL, "http") + "/ws"

	c := dial(t, url)
	c.write(`{"t":"auth","id":1,"d":{"token":"good","device_id":"d1","client_version":"1.0.3","device_name":"PC-021"}}`)
	if r := c.res(); !r.OK {
		t.Fatalf("auth: %+v", r.Err)
	}
	bad := dial(t, url)
	bad.write(`{"t":"auth","id":1,"d":{"token":"at_SECRET","device_id":"d1","client_version":"1.0.3"}}`)
	bad.res()
	bad.closed(protocol.WSCloseUnauthenticated)
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
	_ = s.Shutdown(context.Background())
	waitFor(t, func() bool { pres.mu.Lock(); defer pres.mu.Unlock(); return len(pres.calls) == 2 })
	if got := strings.Join(pres.calls, ","); got != "connect d1,disconnect d1" {
		t.Errorf("presences = %s", got)
	}
	if got := strings.Join(sess.calls, ","); !strings.HasPrefix(got, "connected d1 1.0.3 127.0.0.1 PC-021,seen d1") {
		t.Errorf("sessions = %s", got)
	}
	logMu.Lock()
	defer logMu.Unlock()
	if out := logs.String(); strings.Contains(out, "good") || strings.Contains(out, "SECRET") || !strings.Contains(out, "记录终端下线失败") {
		t.Errorf("logs = %s", out)
	}
}

type lockedWriter struct {
	b  *bytes.Buffer
	mu *sync.Mutex
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}
