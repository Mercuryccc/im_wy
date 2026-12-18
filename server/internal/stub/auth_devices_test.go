package stub

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"im/server/internal/protocol"
)

func authListDevices(t *testing.T, srv *httptest.Server, token string) protocol.AuthDeviceListResponse {
	t.Helper()
	r := call(t, srv, http.MethodGet, "/api/v1/auth/devices", token, "", nil)
	if r.status != http.StatusOK {
		t.Fatalf("devices = %d %s", r.status, r.body)
	}
	return decode[protocol.AuthDeviceListResponse](t, r.body)
}

func authMeStatus(t *testing.T, srv *httptest.Server, token string) int {
	t.Helper()
	return call(t, srv, http.MethodGet, "/api/v1/auth/me", token, "", nil).status
}

func TestAuthDevicesList(t *testing.T) {
	_, srv := newTestServer(t)
	win := login(t, srv, "IT0021", protocol.PlatformWindows)
	phone := login(t, srv, "IT0021", protocol.PlatformAndroid)
	web := login(t, srv, "IT0021", protocol.PlatformWeb)
	login(t, srv, "IT0012", protocol.PlatformWindows) // 别人的终端不出现
	authed(t, srv, phone)

	l := authListDevices(t, srv, win.AccessToken)
	if len(l.Items) != 3 || l.Items[0].ID != win.DeviceID || !l.Items[0].Current || l.OnExceed != protocol.AuthOnExceedKickOldest ||
		len(l.Limits) != 3 || l.Limits[2].Class != protocol.AuthDeviceClassMobile || l.Limits[2].Max != 1 {
		t.Fatalf("devices = %+v", l)
	}
	byID := map[string]protocol.AuthDevice{}
	for _, d := range l.Items {
		byID[d.ID] = d
		if d.Name != "TEST-PC" || d.IP != "127.0.0.1" || d.LoggedInAt.IsZero() {
			t.Fatalf("device = %+v", d)
		}
	}
	if p := byID[phone.DeviceID]; !p.Online || p.LastSeenAt == nil || p.Current || p.Platform != protocol.PlatformAndroid {
		t.Fatalf("phone = %+v", p)
	}
	if w := byID[web.DeviceID]; w.Online || w.LastSeenAt != nil {
		t.Fatalf("web = %+v", w)
	}

	// 必须先改密的账号不能调。
	l31 := login(t, srv, "IT0031", protocol.PlatformWindows)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/auth/devices", l31.AccessToken, "", nil), http.StatusForbidden, protocol.CodePasswordChangeRequired)
}

func TestAuthLogoutDevice(t *testing.T) {
	_, srv := newTestServer(t)
	win := login(t, srv, "IT0021", protocol.PlatformWindows)
	phone := login(t, srv, "IT0021", protocol.PlatformAndroid)
	other := login(t, srv, "IT0012", protocol.PlatformWindows)
	pc := authed(t, srv, phone)
	logoutDevice := func(id string) result {
		return call(t, srv, http.MethodPost, "/api/v1/auth/devices/"+id+"/logout", win.AccessToken, "", nil)
	}

	apiErr(t, logoutDevice(win.DeviceID), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, logoutDevice("dv_nope"), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, logoutDevice(other.DeviceID), http.StatusNotFound, protocol.CodeNotFound)

	if r := logoutDevice(phone.DeviceID); r.status != http.StatusNoContent {
		t.Fatalf("logout device = %d %s", r.status, r.body)
	}
	f := pc.read()
	if ev := decode[protocol.WSKickedEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventKicked ||
		ev.Reason != protocol.WSKickSelfLogout || ev.Msg == "" {
		t.Fatalf("kicked = %+v", f)
	}
	pc.expectClose(protocol.WSCloseKicked)
	if authMeStatus(t, srv, phone.AccessToken) != http.StatusUnauthorized {
		t.Fatal("phone token still works")
	}
	apiErr(t, logoutDevice(phone.DeviceID), http.StatusNotFound, protocol.CodeNotFound) // 已经下线
	if n := len(authListDevices(t, srv, win.AccessToken).Items); n != 1 {
		t.Fatalf("devices after logout = %d", n)
	}
}

func TestAuthLogoutOthers(t *testing.T) {
	_, srv := newTestServer(t)
	win := login(t, srv, "IT0021", protocol.PlatformWindows)
	phone := login(t, srv, "IT0021", protocol.PlatformHarmony)
	web := login(t, srv, "IT0021", protocol.PlatformWeb)
	other := login(t, srv, "IT0012", protocol.PlatformWeb)
	wc := authed(t, srv, web)
	logoutOthers := func() int {
		return call(t, srv, http.MethodPost, "/api/v1/auth/logout-others", win.AccessToken, "", nil).status
	}

	if st := logoutOthers(); st != http.StatusNoContent {
		t.Fatalf("logout-others = %d", st)
	}
	if ev := decode[protocol.WSKickedEvent](t, wc.read().D); ev.Reason != protocol.WSKickSelfLogout {
		t.Fatalf("kicked = %+v", ev)
	}
	wc.expectClose(protocol.WSCloseKicked)
	for token, want := range map[string]int{win.AccessToken: http.StatusOK, phone.AccessToken: http.StatusUnauthorized,
		web.AccessToken: http.StatusUnauthorized, other.AccessToken: http.StatusOK} {
		if got := authMeStatus(t, srv, token); got != want {
			t.Fatalf("me = %d, want %d", got, want)
		}
	}
	if l := authListDevices(t, srv, win.AccessToken); len(l.Items) != 1 || !l.Items[0].Current {
		t.Fatalf("devices = %+v", l.Items)
	}
	if st := logoutOthers(); st != http.StatusNoContent { // 没有其他终端时也是 204
		t.Fatalf("logout-others again = %d", st)
	}
}
