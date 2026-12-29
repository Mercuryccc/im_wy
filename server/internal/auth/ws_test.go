package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var ae *Error
	if !errors.As(err, &ae) || ae.Body.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

// WebSocket auth：令牌和设备要对得上；必须改密、被远程擦除的终端分别报错；建连和断开记到终端列表。
func TestAuthenticateDevice(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		e.user("IT0002", "李娜")
		a := e.login("IT0002", "windows", "")
		b := e.login("IT0002", "web", "")
		p, err := e.svc.AuthenticateDevice(ctx, a.AccessToken, a.DeviceID)
		if err != nil || p.DeviceID != a.DeviceID || p.Platform != "windows" {
			t.Fatalf("AuthenticateDevice = %+v, %v", p, err)
		}
		_, err = e.svc.AuthenticateDevice(ctx, a.AccessToken, b.DeviceID)
		wantCode(t, err, protocol.CodeUnauthorized)
		_, err = e.svc.AuthenticateDevice(ctx, "at_nope", a.DeviceID)
		wantCode(t, err, protocol.CodeUnauthorized)

		if err := e.svc.DeviceConnected(ctx, a.DeviceID, "1.0.3", "10.10.3.21", " PC-"+strings.Repeat("长", 70)); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.DeviceConnected(ctx, a.DeviceID, "1.0.3", "10.10.3.21", " "); err != nil { // 没有上报名称的不改
			t.Fatal(err)
		}
		e.clock.advance(time.Minute)
		if err := e.svc.DeviceSeen(ctx, a.DeviceID); err != nil {
			t.Fatal(err)
		}
		d, err := e.svc.store.Device(ctx, a.DeviceID)
		if err != nil || d.ClientVersion != "1.0.3" || d.IP != "10.10.3.21" || d.LastSeenAt == nil ||
			!d.LastSeenAt.Equal(e.clock.Now()) || d.Name != "PC-"+strings.Repeat("长", 61) {
			t.Errorf("device = %+v, %v", d, err)
		}

		e.seed.setWipe(t, a.DeviceID)
		// 只知道设备 ID 的不算送达。
		for _, token := range []string{"", "x", "at_nope", b.AccessToken} {
			_, err = e.svc.AuthenticateDevice(ctx, token, a.DeviceID)
			wantCode(t, err, protocol.CodeUnauthorized)
		}
		_, err = e.svc.AuthenticateDevice(ctx, a.AccessToken, b.DeviceID)
		wantCode(t, err, protocol.CodeUnauthorized)
		if at, ok := e.seed.wipeDelivered(t, a.DeviceID); ok {
			t.Errorf("别的令牌建连以后算成送达了：%s", at)
		}
		e.revoke(a.RefreshToken) // 下达擦除时会话已经吊销
		_, err = e.svc.AuthenticateDevice(ctx, a.AccessToken, a.DeviceID)
		wantCode(t, err, protocol.CodeAdminDeviceWiped)
		if _, ok := e.seed.wipeDelivered(t, a.DeviceID); !ok {
			t.Error("建连时收到 device_wiped 应算送达")
		}

		hash, err := e.svc.hasher.Hash(testPassword)
		if err != nil {
			t.Fatal(err)
		}
		e.seed.addUser(t, "IT0050", "新员工", hash, true)
		c := e.login("IT0050", "web", "")
		_, err = e.svc.AuthenticateDevice(ctx, c.AccessToken, c.DeviceID)
		wantCode(t, err, protocol.CodePasswordChangeRequired)
	})
}
