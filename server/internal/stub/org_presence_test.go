package stub

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

func orgPresenceOfIDs(t *testing.T, srv *httptest.Server, token, ids string) []protocol.OrgPresence {
	t.Helper()
	return orgGet[protocol.OrgPresenceListResponse](t, srv, "/api/v1/org/presence?user_ids="+ids, token).Items
}

func orgSetStatus(t *testing.T, srv *httptest.Server, token string, req any) result {
	t.Helper()
	return call(t, srv, http.MethodPut, "/api/v1/org/presence/me", token, "", req)
}

// presenceIs 逐字段比较在线状态；manual 为 nil 表示不应带 manual（查询别人时）。
func presenceIs(p protocol.OrgPresence, userID int64, status, note string, manual *bool) bool {
	if p.UserID != userID || p.Status != status || p.Note != note || (p.Manual == nil) != (manual == nil) {
		return false
	}
	return manual == nil || *p.Manual == *manual
}

func orgSetIdleOf(t *testing.T, srv *httptest.Server, token string, idle bool) {
	t.Helper()
	if r := call(t, srv, http.MethodPut, "/api/v1/org/presence/idle", token, "", protocol.OrgIdleRequest{Idle: &idle}); r.status != http.StatusNoContent {
		t.Fatalf("idle = %d %s", r.status, r.body)
	}
}

func TestOrgPresence(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows)
	authed(t, srv, wq)
	ln := login(t, srv, "IT0002", protocol.PlatformWeb) // 李娜没有建连
	status9 := func(token string) protocol.OrgPresence {
		t.Helper()
		items := orgPresenceOfIDs(t, srv, token, "9")
		if len(items) != 1 {
			t.Fatalf("presence 9 = %+v", items)
		}
		return items[0]
	}

	items := orgPresenceOfIDs(t, srv, ln.AccessToken, "9,21,17,999,9")
	if len(items) != 3 || !presenceIs(items[0], 9, protocol.OrgPresenceOnline, "", nil) ||
		!presenceIs(items[1], 21, protocol.OrgPresenceOffline, "", ptrOf(false)) || items[2].Status != protocol.OrgPresenceOffline {
		t.Fatalf("presence = %+v", items)
	}

	// 手动状态：别人看到状态和说明，本人还看到 manual。
	r := orgSetStatus(t, srv, wq.AccessToken, protocol.OrgSetPresenceRequest{Status: protocol.OrgPresenceBusy, Note: "会议中"})
	if p := decode[protocol.OrgPresence](t, r.body); r.status != http.StatusOK ||
		!presenceIs(p, 9, protocol.OrgPresenceBusy, "会议中", ptrOf(true)) {
		t.Fatalf("set busy = %d %s", r.status, r.body)
	}
	if p := status9(ln.AccessToken); !presenceIs(p, 9, protocol.OrgPresenceBusy, "会议中", nil) {
		t.Fatalf("others see %+v", p)
	}
	if p := status9(wq.AccessToken); p.Manual == nil || !*p.Manual {
		t.Fatalf("self sees %+v", p)
	}
	r = orgSetStatus(t, srv, wq.AccessToken, protocol.OrgSetPresenceRequest{Status: protocol.OrgPresenceOnline, Note: "忽略"})
	if p := decode[protocol.OrgPresence](t, r.body); !presenceIs(p, 9, protocol.OrgPresenceOnline, "", ptrOf(false)) {
		t.Fatalf("back to auto = %s", r.body)
	}

	// 全部在线终端都空闲才算离开。
	orgSetIdleOf(t, srv, wq.AccessToken, true)
	if p := status9(ln.AccessToken); p.Status != protocol.OrgPresenceAway {
		t.Fatalf("idle windows = %+v", p)
	}
	phone := login(t, srv, "IT0021", protocol.PlatformAndroid)
	authed(t, srv, phone)
	if p := status9(ln.AccessToken); p.Status != protocol.OrgPresenceOnline {
		t.Fatalf("phone active = %+v", p)
	}
	orgSetIdleOf(t, srv, phone.AccessToken, true)
	if p := status9(ln.AccessToken); p.Status != protocol.OrgPresenceAway {
		t.Fatalf("both idle = %+v", p)
	}
	orgSetIdleOf(t, srv, wq.AccessToken, false)
	if p := status9(ln.AccessToken); p.Status != protocol.OrgPresenceOnline {
		t.Fatalf("windows back = %+v", p)
	}
	// 同一设备重新建连后默认不空闲。
	orgSetIdleOf(t, srv, wq.AccessToken, true)
	authed(t, srv, wq)
	orgSetIdleOf(t, srv, phone.AccessToken, true)
	if p := status9(ln.AccessToken); p.Status != protocol.OrgPresenceOnline {
		t.Fatalf("after reconnect = %+v", p)
	}
}

func TestOrgPresenceErrors(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows)
	many := make([]string, 501)
	for i := range many {
		many[i] = strconv.Itoa(i + 1)
	}
	for _, q := range []string{"", "?user_ids=", "?user_ids=9,a", "?user_ids=0", "?user_ids=" + strings.Join(many, ",")} {
		apiErr(t, call(t, srv, http.MethodGet, "/api/v1/org/presence"+q, wq.AccessToken, "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	for _, req := range []any{
		protocol.OrgSetPresenceRequest{Status: protocol.OrgPresenceOffline},
		protocol.OrgSetPresenceRequest{},
		protocol.OrgSetPresenceRequest{Status: protocol.OrgPresenceAway, Note: strings.Repeat("字", 21)},
	} {
		apiErr(t, orgSetStatus(t, srv, wq.AccessToken, req), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	apiErr(t, call(t, srv, http.MethodPut, "/api/v1/org/presence/idle", wq.AccessToken, "", struct{}{}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/org/presence?user_ids=9", "", "", nil), http.StatusUnauthorized, protocol.CodeUnauthorized)
}
