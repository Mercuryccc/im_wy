package stub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"im/server/internal/protocol"
)

// frame 同时能装下请求的响应和推送帧。
type frame struct {
	T   string          `json:"t"`
	ID  int64           `json:"id"`
	OK  bool            `json:"ok"`
	D   json.RawMessage `json:"d"`
	Err *protocol.Error `json:"err"`
}

type client struct {
	t    *testing.T
	ws   *websocket.Conn
	next int64
	// skipP2P 为 true 时读帧跳过降级模式的推送（每个 Windows 终端连上后都会收到），只有降级模式的测试才看它们。
	skipP2P bool
}

func dial(t *testing.T, srv *httptest.Server) *client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	ws.SetReadLimit(4 << 20) // sync.msgs 一页 200 条，超过默认的 32 KB
	t.Cleanup(func() { _ = ws.CloseNow() })
	return &client{t: t, ws: ws}
}

// authed 用登录结果建连并完成 auth。
func authed(t *testing.T, srv *httptest.Server, l protocol.AuthLoginResponse) *client {
	t.Helper()
	c := dial(t, srv)
	c.skipP2P = true
	a := ok[protocol.WSAuthResponse](t, c.request(protocol.FrameAuth,
		protocol.WSAuthRequest{Token: l.AccessToken, DeviceID: l.DeviceID, ClientVersion: "1.0.0"}))
	if a.UserID != l.User.ID || a.PingInterval != 25 || a.IdleTimeout <= 0 || a.ServerTime.IsZero() {
		t.Fatalf("auth = %+v", a)
	}
	return c
}

func connect(t *testing.T, srv *httptest.Server, username, platform string) *client {
	t.Helper()
	return authed(t, srv, login(t, srv, username, platform))
}

func (c *client) write(raw string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, []byte(raw)); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

func (c *client) read() frame {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, data, err := c.ws.Read(ctx)
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	f := decode[frame](c.t, data)
	if c.skipP2P && (f.T == protocol.FrameP2PPeers || f.T == protocol.FrameEventPush && strings.Contains(string(f.D), `"kind":"`+protocol.EventCACRL+`"`)) {
		return c.read()
	}
	return f
}

// request 发一个请求帧，并要求下一帧就是它的响应。
func (c *client) request(typ string, d any) frame {
	c.t.Helper()
	c.next++
	c.write(string(mustJSON(protocol.Frame{T: typ, ID: c.next, D: mustJSON(d)})))
	f := c.read()
	if f.T != protocol.FrameRes || f.ID != c.next {
		c.t.Fatalf("want res %d, got %+v", c.next, f)
	}
	return f
}

// expectClose 读到连接关闭为止，检查关闭码。
func (c *client) expectClose(code websocket.StatusCode) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := c.ws.Read(ctx); err != nil {
			if got := websocket.CloseStatus(err); got != code {
				c.t.Fatalf("close status = %d (%v), want %d", got, err, code)
			}
			return
		}
	}
}

func ok[T any](t *testing.T, f frame) T {
	t.Helper()
	if !f.OK {
		t.Fatalf("response not ok: %+v", f.Err)
	}
	return decode[T](t, f.D)
}

func errCode(f frame) string {
	if f.Err == nil {
		return ""
	}
	return f.Err.Code
}

func msgID(n int) string { return fmt.Sprintf("0193f2c5-0000-7000-8000-%012x", n) }

func textReq(convID int64, n int, t protocol.TextContent) protocol.MsgSendRequest {
	return protocol.MsgSendRequest{ID: msgID(n), ConvID: convID, Kind: protocol.MsgKindText, Content: mustJSON(t)}
}

func TestWSAuthAndBadFrames(t *testing.T) {
	_, srv := newTestServer(t)
	c := connect(t, srv, "IT0021", protocol.PlatformWindows)
	c.write(`{"t":"ping"}`)
	if f := c.read(); f.T != protocol.FramePong {
		t.Fatalf("want pong, got %+v", f)
	}
	if f := c.request("msg.unknown", struct{}{}); errCode(f) != protocol.CodeInvalidRequest {
		t.Fatalf("unsupported frame: %+v", f)
	}
	c.write(`not json`)
	c.expectClose(protocol.WSCloseBadFrame)

	c = dial(t, srv) // 认证前发了别的帧
	c.write(`{"t":"ping"}`)
	c.expectClose(protocol.WSCloseUnauthenticated)

	c = dial(t, srv)
	f := c.request(protocol.FrameAuth, protocol.WSAuthRequest{Token: "at_bad", DeviceID: "dv_bad", ClientVersion: "1.0.0"})
	if errCode(f) != protocol.CodeUnauthorized {
		t.Fatalf("bad token: %+v", f)
	}
	c.expectClose(protocol.WSCloseUnauthenticated)

	l := login(t, srv, "IT0031", protocol.PlatformWeb) // 必须先改密
	c = dial(t, srv)
	f = c.request(protocol.FrameAuth, protocol.WSAuthRequest{Token: l.AccessToken, DeviceID: l.DeviceID, ClientVersion: "1.0.0"})
	if errCode(f) != protocol.CodePasswordChangeRequired {
		t.Fatalf("must change password: %+v", f)
	}
	c.expectClose(protocol.WSCloseUnauthenticated)
}

func TestWSTimeoutsAndLimit(t *testing.T) {
	_, srv := newTestServer(t, func(s *Server) { s.authTimeout, s.idleTimeout = 300*time.Millisecond, 2*time.Second })
	dial(t, srv).expectClose(protocol.WSCloseUnauthenticated)
	connect(t, srv, "IT0021", protocol.PlatformWindows).expectClose(protocol.WSCloseIdleTimeout)

	c := connect(t, srv, "IT0002", protocol.PlatformWeb)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = c.ws.Write(ctx, websocket.MessageText, []byte(`{"t":"ping","d":"`+strings.Repeat("x", 1<<20)+`"}`))
	c.expectClose(websocket.StatusMessageTooBig)
}

func TestWSSyncConvs(t *testing.T) {
	_, srv := newTestServer(t)
	c := connect(t, srv, "IT0021", protocol.PlatformWindows)
	items := ok[protocol.SyncConvsResponse](t, c.request(protocol.FrameSyncConvs, struct{}{})).Items
	var ids []int64
	for _, v := range items {
		ids = append(ids, v.ID)
	}
	if fmt.Sprint(ids) != "[1101 1024 2049 2048 1102]" {
		t.Fatalf("order = %v", ids)
	}
	dept, direct, muted := items[1], items[3], items[4]
	if dept.Unread != 3 || dept.ReadSeq != 353 || dept.MaxSeq != 356 || dept.MentionSeq != 340 || dept.DeptID != 3 ||
		dept.Notice == nil || dept.LastMsg == nil || dept.LastMsg.ID != "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60" {
		t.Fatalf("dept group = %+v", dept)
	}
	if direct.PeerUser == nil || direct.PeerUser.DisplayName != "张伟" || direct.Unread != 0 || direct.MemberCount != 2 {
		t.Fatalf("direct = %+v", direct)
	}
	if muted.ReadonlyReason != protocol.ConvReadonlyMuted || !muted.Muted || !muted.MuteAll {
		t.Fatalf("muted group = %+v", muted)
	}
}

func TestWSSyncMsgs(t *testing.T) {
	_, srv := newTestServer(t)
	c := connect(t, srv, "IT0021", protocol.PlatformWindows)
	page := ok[protocol.SyncMsgsResponse](t, c.request(protocol.FrameSyncMsgs, protocol.SyncMsgsRequest{ConvID: 1024}))
	if len(page.Items) != 200 || page.Items[0].Seq != 1 || page.Items[199].Seq != 200 || !page.HasMore {
		t.Fatalf("first page: %d items, has_more %v", len(page.Items), page.HasMore)
	}
	page = ok[protocol.SyncMsgsResponse](t, c.request(protocol.FrameSyncMsgs, protocol.SyncMsgsRequest{ConvID: 1024, AfterSeq: 350}))
	if len(page.Items) != 6 || page.HasMore || page.Items[0].Recalled == nil || page.Items[0].Content != nil {
		t.Fatalf("tail = %+v", page)
	}
	if f := c.request(protocol.FrameSyncMsgs, protocol.SyncMsgsRequest{ConvID: 1024, Limit: 201}); errCode(f) != protocol.CodeInvalidRequest {
		t.Fatalf("limit 201: %+v", f)
	}
	if f := c.request(protocol.FrameSyncMsgs, protocol.SyncMsgsRequest{ConvID: 2050}); errCode(f) != protocol.CodeNotFound {
		t.Fatalf("not a member: %+v", f)
	}
}

func TestWSMsgSendPushAndIdempotent(t *testing.T) {
	_, srv := newTestServer(t)
	a := connect(t, srv, "IT0021", protocol.PlatformWindows)
	a2 := connect(t, srv, "IT0021", protocol.PlatformAndroid)
	b := connect(t, srv, "IT0002", protocol.PlatformWeb)
	req := textReq(1024, 1, protocol.TextContent{Text: "@李娜 看一下", Mentions: []int64{21}})

	// request 要求下一帧就是响应，所以发送连接没收到自己的 msg.push。
	r := ok[protocol.MsgSendResponse](t, a.request(protocol.FrameMsgSend, req))
	if r.Seq != 357 || r.HLC == "" || r.CreatedAt.IsZero() {
		t.Fatalf("send = %+v", r)
	}
	for _, other := range []*client{a2, b} {
		f := other.read()
		if m := decode[protocol.Message](t, f.D); f.T != protocol.FrameMsgPush || m.Seq != 357 || m.ID != req.ID || m.SenderID != 9 {
			t.Fatalf("push = %+v", f)
		}
	}

	again := ok[protocol.MsgSendResponse](t, a.request(protocol.FrameMsgSend, req))
	if again.Seq != r.Seq || again.HLC != r.HLC {
		t.Fatalf("resend = %+v, want %+v", again, r)
	}
	b.write(`{"t":"ping"}`)
	if f := b.read(); f.T != protocol.FramePong {
		t.Fatalf("resend was pushed again: %+v", f)
	}
	if f := b.request(protocol.FrameMsgSend, req); errCode(f) != protocol.CodeConflict {
		t.Fatalf("someone else's id: %+v", f)
	}
	for _, v := range ok[protocol.SyncConvsResponse](t, b.request(protocol.FrameSyncConvs, struct{}{})).Items {
		if v.ID == 1024 && v.MentionSeq != 357 {
			t.Fatalf("李娜 mention_seq = %d, want 357", v.MentionSeq)
		}
	}
}

func TestWSMsgSendErrors(t *testing.T) {
	_, srv := newTestServer(t)
	c := connect(t, srv, "IT0021", protocol.PlatformWindows)
	badID := textReq(1024, 2, protocol.TextContent{Text: "hi"})
	badID.ID = "not-a-uuid"
	noFile := protocol.MsgSendRequest{ID: msgID(6), ConvID: 1024, Kind: protocol.MsgKindFile, Content: json.RawMessage(`{"file":{}}`)}
	for _, tc := range []struct {
		name string
		req  protocol.MsgSendRequest
		code string
	}{
		{"全员禁言", textReq(1102, 1, protocol.TextContent{Text: "hi"}), protocol.CodeConvMuted},
		{"ID 不是 UUIDv7", badID, protocol.CodeInvalidRequest},
		{"不是成员", textReq(2050, 3, protocol.TextContent{Text: "hi"}), protocol.CodeNotFound},
		{"普通成员 @所有人", textReq(1024, 4, protocol.TextContent{Text: "@所有人", MentionAll: true}), protocol.CodeForbidden},
		{"超过 5000 字", textReq(1024, 5, protocol.TextContent{Text: strings.Repeat("字", 5001)}), protocol.CodeInvalidRequest},
		{"文件没有 ID", noFile, protocol.CodeInvalidRequest},
	} {
		if f := c.request(protocol.FrameMsgSend, tc.req); errCode(f) != tc.code {
			t.Errorf("%s: got %+v, want %s", tc.name, f.Err, tc.code)
		}
	}
}

func TestWSQuoteAndAutoReply(t *testing.T) {
	_, srv := newTestServer(t)
	c := connect(t, srv, "IT0021", protocol.PlatformWindows)
	req := textReq(2048, 1, protocol.TextContent{Text: "在吗", Quote: &protocol.MsgQuote{MsgID: "0193f2c4-0800-7000-8000-000000000058"}})
	r := ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, req))
	q := decode[protocol.TextContent](t, r.Content).Quote
	if r.Seq != 89 || q == nil || q.Seq != 88 || q.SenderID != 17 || q.Summary != "示例消息 88" {
		t.Fatalf("send = %+v, quote %+v", r, q)
	}
	// 张伟不在线：接口桩以他的身份自动回复。
	f := c.read()
	if m := decode[protocol.Message](t, f.D); f.T != protocol.FrameMsgPush || m.Seq != 90 || m.SenderID != 17 ||
		!strings.Contains(string(m.Content), "接口桩自动回复") {
		t.Fatalf("auto reply = %+v", f)
	}
}

func TestWSReadMark(t *testing.T) {
	_, srv := newTestServer(t)
	a := connect(t, srv, "IT0021", protocol.PlatformWindows)
	a2 := connect(t, srv, "IT0021", protocol.PlatformAndroid)
	r := ok[protocol.ReadMarkResponse](t, a.request(protocol.FrameReadMark, protocol.ReadMarkRequest{ConvID: 1024, ReadSeq: 9999}))
	if r.ReadSeq != 356 || r.Unread != 0 || r.MaxSeq != 356 {
		t.Fatalf("read.mark = %+v", r)
	}
	f := a2.read()
	if p := decode[protocol.ReadPush](t, f.D); f.T != protocol.FrameReadPush || p.ConvID != 1024 || p.Self == nil || p.Self.ReadSeq != 356 || p.Self.MaxSeq != 356 {
		t.Fatalf("read.push = %+v", f)
	}
	r = ok[protocol.ReadMarkResponse](t, a.request(protocol.FrameReadMark, protocol.ReadMarkRequest{ConvID: 1024, ReadSeq: 100}))
	if r.ReadSeq != 356 {
		t.Fatalf("read_seq went back to %d", r.ReadSeq)
	}
	if f := a.request(protocol.FrameReadMark, protocol.ReadMarkRequest{ConvID: 1024, ReadSeq: -1}); errCode(f) != protocol.CodeInvalidRequest {
		t.Fatalf("negative read_seq: %+v", f)
	}
}

func TestWSReplacedKickedAndLogout(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	first := authed(t, srv, l)
	second := authed(t, srv, l) // 同一设备再建连，旧连接被替换
	first.expectClose(protocol.WSCloseReplaced)

	login(t, srv, "IT0021", protocol.PlatformWindows) // 同类终端新登录，挤掉旧的
	f := second.read()
	if ev := decode[protocol.WSKickedEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventKicked ||
		ev.Reason != protocol.WSKickSamePlatformLogin {
		t.Fatalf("kicked = %+v", f)
	}
	second.expectClose(protocol.WSCloseKicked)

	l = login(t, srv, "IT0012", protocol.PlatformHarmony)
	c := authed(t, srv, l)
	if r := call(t, srv, http.MethodPost, "/api/v1/auth/logout", l.AccessToken, "", nil); r.status != http.StatusNoContent {
		t.Fatalf("logout = %d", r.status)
	}
	c.expectClose(websocket.StatusNormalClosure)
}
