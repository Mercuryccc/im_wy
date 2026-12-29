package stub

// 跨模块的测试：几个模块拼在一起后的行为（各模块自己的测试见各自的 _test.go）。

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/coder/websocket"

	"im/server/internal/protocol"
)

// AI 对话经 msg.send 提问：写入提问、推 ai.delta、自动取标题；sync.convs 里是 AI 助手的应用会话，删除后不再出现。
func TestIntegrationAIChatViaMsgSend(t *testing.T) {
	_, srv := aiServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	chat := aiNewChat(t, srv, l.AccessToken)

	ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, textReq(chat.ID, 1, protocol.TextContent{Text: "差旅住宿\n\n怎么  报销"})))
	var deltas []protocol.AIDelta
	titled, answered := false, false
	for !answered || len(deltas) == 0 || deltas[len(deltas)-1].State == protocol.AITaskStreaming {
		f := c.read()
		switch f.T {
		case protocol.FrameAIDelta:
			deltas = append(deltas, decode[protocol.AIDelta](t, f.D))
		case protocol.FrameMsgPush:
			if m := decode[protocol.Message](t, f.D); m.ConvID == chat.ID && m.SenderKind == protocol.SenderApp && m.AI != nil {
				answered = true
			}
		case protocol.FrameEventPush:
			if ev := decode[protocol.AIChatUpdatedEvent](t, f.D); ev.Kind == protocol.EventAIChatUpdated && ev.Title == "差旅住宿 怎么 报销" {
				titled = true
			}
		}
	}
	if deltas[len(deltas)-1].State != protocol.AITaskDone || !titled {
		t.Fatalf("deltas = %+v, titled = %v", deltas, titled)
	}

	find := func() *protocol.Conv {
		for _, v := range ok[protocol.SyncConvsResponse](t, c.request(protocol.FrameSyncConvs, struct{}{})).Items {
			if v.ID == chat.ID {
				return &v
			}
		}
		return nil
	}
	v := find()
	if v == nil || v.Type != protocol.ConvTypeApp || v.PeerAppID != aiAppID || v.Title != "差旅住宿 怎么 报销" || v.ReadonlyReason != "" {
		t.Fatalf("sync.convs ai chat = %+v", v)
	}

	// 图片不能发进 AI 对话。
	img := protocol.MsgSendRequest{ID: msgID(2), ConvID: chat.ID, Kind: protocol.MsgKindImage,
		Content: mustJSON(protocol.ImageContent{File: protocol.FileRef{ID: 5300}, Width: 1, Height: 1})}
	if f := c.request(protocol.FrameMsgSend, img); errCode(f) != protocol.CodeInvalidRequest {
		t.Fatalf("image to ai chat: %+v", f)
	}

	if r := aiDo(t, srv, l.AccessToken, "DELETE", fmt.Sprintf("/api/v1/ai/chats/%d", chat.ID), nil); r.status != 204 {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}
	for {
		f := c.read()
		if f.T == protocol.FrameEventPush && decode[protocol.ConvSettingsEvent](t, f.D).Kind == protocol.EventConvSettings {
			break
		}
	}
	if v := find(); v != nil {
		t.Fatalf("deleted ai chat still in sync.convs: %+v", v)
	}
}

// 公告发布后，公告助手的卡片进的是会话模块的应用会话：只读，不能回复。
func TestIntegrationNoticeCardConv(t *testing.T) {
	_, srv := newTestServer(t)
	admin := login(t, srv, "IT0021", protocol.PlatformWindows)
	zhang := connect(t, srv, "IT0012", protocol.PlatformWindows)

	r := call(t, srv, "POST", "/api/v1/notices", admin.AccessToken, "", protocol.NoticeCreateRequest{
		Title: "机房巡检通知", BodyHTML: "<p>本周五下午巡检。</p>",
		Scope: protocol.NoticeScope{Kind: "users", UserIDs: []int64{17}},
	})
	if r.status != 201 && r.status != 200 {
		t.Fatalf("publish: %d %s", r.status, r.body)
	}
	var push protocol.Message
	for push.ID == "" {
		if f := zhang.read(); f.T == protocol.FrameMsgPush {
			push = decode[protocol.Message](t, f.D)
		}
	}
	if push.SenderKind != protocol.SenderApp || push.SenderID != convNoticeAppID || push.Kind != protocol.MsgKindCard {
		t.Fatalf("card = %+v", push)
	}
	var v *protocol.Conv
	for _, it := range ok[protocol.SyncConvsResponse](t, zhang.request(protocol.FrameSyncConvs, struct{}{})).Items {
		if it.ID == push.ConvID {
			v = &it
		}
	}
	if v == nil || v.PeerAppID != convNoticeAppID || v.ReadonlyReason != protocol.ConvReadonlyAppNotice {
		t.Fatalf("notice conv = %+v", v)
	}
	if f := zhang.request(protocol.FrameMsgSend, textReq(push.ConvID, 1, protocol.TextContent{Text: "收到"})); errCode(f) != protocol.CodeForbidden {
		t.Fatalf("reply to notice app: %+v", f)
	}
}

// 后台禁用账号：在线终端被踢下线，之后登录返回 account_disabled，群主转给入群最早的群管理员，部门群里移出。
func TestIntegrationAdminDisableUser(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	zl := login(t, srv, "IT0002", protocol.PlatformWindows) // 李娜
	c := authed(t, srv, zl)
	adminLocked(s, func() { // 李娜是 1024 的群管理员；临时把 1101 的群主改成她，看停用后转给谁
		cv := s.convs[1101]
		cv.members[cv.ownerID].role, cv.ownerID, cv.members[21].role = protocol.ConvRoleMember, 21, protocol.ConvRoleOwner
	})

	adminWant[protocol.AdminUserDisableResponse](t, adminDo(t, srv, sys, http.MethodPost, "/api/v1/admin/users/21/disable",
		protocol.AdminUserDisableRequest{Reason: "调离"}), http.StatusOK)
	for { // 前面可能有部门群的 member_removed 等推送
		f := c.read()
		if ev := decode[protocol.WSKickedEvent](t, f.D); f.T == protocol.FrameEventPush && ev.Kind == protocol.EventKicked {
			if ev.Reason != protocol.WSKickAccountDisabled {
				t.Fatalf("kicked = %+v", ev)
			}
			break
		}
	}
	c.expectClose(websocket.StatusCode(protocol.WSCloseKicked))
	apiErr(t, postLogin(t, srv, "IT0002", samplePassword, protocol.PlatformWeb), http.StatusForbidden, protocol.CodeAuthAccountDisabled)

	adminLocked(s, func() {
		cv := s.convs[1101]
		if cv.ownerID == 21 || cv.members[cv.ownerID].role != protocol.ConvRoleOwner || cv.members[21].role != protocol.ConvRoleMember {
			t.Errorf("1101 owner = %d", cv.ownerID)
		}
		if m := s.convs[1024].members[21]; m == nil || m.status != protocol.ConvStatusRemoved {
			t.Errorf("1024 member 21 = %+v", m)
		}
	})
}

// 远程擦除离线终端：刷新令牌、WebSocket auth、带设备 ID 登录都返回 device_wiped，进度变为 delivered。
func TestIntegrationAdminWipeOffline(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")
	l := login(t, srv, "IT0019", protocol.PlatformWindows)
	r := adminWant[protocol.AdminDeviceWipeResponse](t, adminDo(t, srv, sys, http.MethodPost, "/api/v1/admin/devices/"+l.DeviceID+"/wipe", nil), http.StatusAccepted)
	if r.Wipe != protocol.AdminWipePending {
		t.Fatalf("wipe = %+v", r)
	}

	// 只知道设备 ID、令牌不是它的，不算送达。
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/auth/refresh", "", "", protocol.AuthRefreshRequest{RefreshToken: "rt_x", DeviceID: l.DeviceID}),
		http.StatusUnauthorized, protocol.CodeUnauthorized)
	other := dial(t, srv)
	if f := other.request(protocol.FrameAuth, protocol.WSAuthRequest{Token: "at_x", DeviceID: l.DeviceID, ClientVersion: "1.0.0"}); errCode(f) != protocol.CodeUnauthorized {
		t.Errorf("别的令牌 = %+v", f)
	}
	req := loginReq("IT0002", samplePassword, protocol.PlatformWindows) // 别人带着这个设备 ID 登录
	req.Device.ID = l.DeviceID
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/auth/login", "", "", req), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
	later := login(t, srv, "IT0002", protocol.PlatformWindows) // 同一台电脑后来换了人用，登录和刷新时报上存着的别的设备 ID
	third := login(t, srv, "IT0012", protocol.PlatformWindows) // 他的设备 ID 也存在这台电脑上：不知道是不是真的，登录留着
	req.Device.ID, req.Device.OtherIDs = later.DeviceID, []string{"dv_x", l.DeviceID, third.DeviceID}
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/auth/login", "", "", req), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
	if code := call(t, srv, http.MethodGet, "/api/v1/auth/me", later.AccessToken, "", nil).status; code != http.StatusUnauthorized { // 数据要清空，登录一起失效
		t.Errorf("登录被拒以后 /me = %d", code)
	}
	later = login(t, srv, "IT0002", protocol.PlatformWindows)
	conn := authed(t, srv, later)
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/auth/refresh", "", "", protocol.AuthRefreshRequest{RefreshToken: later.RefreshToken, DeviceID: later.DeviceID, OtherDeviceIDs: req.Device.OtherIDs}),
		http.StatusForbidden, protocol.CodeAdminDeviceWiped)
	if code := call(t, srv, http.MethodGet, "/api/v1/auth/me", later.AccessToken, "", nil).status; code != http.StatusUnauthorized { // 数据要清空，登录一起失效
		t.Errorf("被拒以后 /me = %d", code)
	}
	conn.expectClose(protocol.WSCloseUnauthenticated)
	if code := call(t, srv, http.MethodGet, "/api/v1/auth/me", third.AccessToken, "", nil).status; code != http.StatusOK {
		t.Errorf("第三个人 /me = %d", code)
	}
	adminLocked(s, func() {
		if w := s.adminDB().wiped[l.DeviceID]; w.status != protocol.AdminWipePending {
			t.Errorf("别的令牌、别的账号以后 = %+v", w)
		}
	})

	refresh := call(t, srv, http.MethodPost, "/api/v1/auth/refresh", "", "", protocol.AuthRefreshRequest{RefreshToken: l.RefreshToken, DeviceID: l.DeviceID})
	if e := apiErr(t, refresh, http.StatusForbidden, protocol.CodeAdminDeviceWiped); e.Details["device_id"] != l.DeviceID {
		t.Fatalf("refresh details = %v", e.Details)
	}
	adminLocked(s, func() {
		if w := s.adminDB().wiped[l.DeviceID]; w == nil || w.status != protocol.AdminWipeDelivered {
			t.Errorf("wipe status = %+v", w)
		}
	})

	c := dial(t, srv)
	f := c.request(protocol.FrameAuth, protocol.WSAuthRequest{Token: l.AccessToken, DeviceID: l.DeviceID, ClientVersion: "1.0.0"})
	if errCode(f) != protocol.CodeAdminDeviceWiped {
		t.Fatalf("ws auth = %+v", f)
	}
	c.expectClose(websocket.StatusCode(protocol.WSCloseKicked))

	req = loginReq("IT0019", samplePassword, protocol.PlatformWindows)
	req.Device.ID = l.DeviceID
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/auth/login", "", "", req), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
	if again := login(t, srv, "IT0019", protocol.PlatformWindows); again.DeviceID == l.DeviceID { // 不带设备 ID 登录得到新的
		t.Fatalf("device id reused: %s", again.DeviceID)
	}
}

// 退群后不能再访问群里的文件和群空间；群解散后，解散时的成员仍能访问解散前的文件，群空间只有原群主能只读访问。
func TestIntegrationLeaveGroupFilesAndSpace(t *testing.T) {
	_, srv := newTestServer(t)
	zw := login(t, srv, "IT0012", protocol.PlatformWindows).AccessToken
	ln := login(t, srv, "IT0002", protocol.PlatformWindows).AccessToken
	wq := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	get := func(path, token string) result { return call(t, srv, http.MethodGet, path, token, "", nil) }
	post := func(path, token string) result { return call(t, srv, http.MethodPost, path, token, "", nil) }
	if get("/api/v1/files/5204", zw).status != http.StatusOK || get("/api/v1/spaces/12", zw).status != http.StatusOK {
		t.Fatal("张伟 before leave")
	}
	if r := post("/api/v1/convs/1101/leave", zw); r.status != http.StatusNoContent {
		t.Fatalf("leave = %d %s", r.status, r.body)
	}
	apiErr(t, get("/api/v1/files/5204", zw), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, get("/api/v1/spaces/12", zw), http.StatusNotFound, protocol.CodeNotFound)

	if r := post("/api/v1/convs/1101/dissolve", wq); r.status != http.StatusNoContent {
		t.Fatalf("dissolve = %d %s", r.status, r.body)
	}
	if r := get("/api/v1/files/5204", ln); r.status != http.StatusOK {
		t.Fatalf("李娜 after dissolve = %d %s", r.status, r.body)
	}
	apiErr(t, get("/api/v1/spaces/12", ln), http.StatusNotFound, protocol.CodeNotFound)
	sp := decode[protocol.Space](t, get("/api/v1/spaces/12", wq).body)
	if sp.State != protocol.SpaceStateGroupDissolved || sp.MyPerm != protocol.SpacePermReadOnly {
		t.Fatalf("原群主 space = %+v", sp)
	}
}
