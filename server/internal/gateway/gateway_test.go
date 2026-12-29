package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func init() { gin.SetMode(gin.TestMode) }

// fakeAuth：令牌 u<用户 ID> 通过；old 要求升级；boom 是内部错误；其他都是 unauthorized。
type fakeAuth struct{}

func (fakeAuth) Authenticate(_ context.Context, req protocol.WSAuthRequest, _ Peer) (Identity, error) {
	switch {
	case req.Token == "old":
		return Identity{}, &AuthError{Close: protocol.WSCloseUpgradeRequired, Err: protocol.Error{
			Code: protocol.CodeClientUpgradeRequired, Msg: "请升级", Details: map[string]any{"min_version": "1.0.2"}}}
	case req.Token == "boom":
		return Identity{}, errors.New("db down")
	case strings.HasPrefix(req.Token, "u"):
		if uid, err := strconv.ParseInt(req.Token[1:], 10, 64); err == nil {
			return Identity{UserID: uid, DeviceID: req.DeviceID, Platform: protocol.PlatformWeb}, nil
		}
	}
	return Identity{}, &AuthError{Close: protocol.WSCloseUnauthenticated,
		Err: protocol.Error{Code: protocol.CodeUnauthorized, Msg: "请重新登录"}}
}

// fakePresence 记下上线、下线的终端。
type fakePresence struct {
	mu     sync.Mutex
	events []string
}

func (p *fakePresence) add(e string) { p.mu.Lock(); p.events = append(p.events, e); p.mu.Unlock() }
func (p *fakePresence) Connected(_ context.Context, id Identity, _ protocol.WSAuthRequest, _ Peer) error {
	p.add("on " + id.DeviceID)
	return nil
}
func (p *fakePresence) Heartbeat(context.Context, Identity) error { return nil }
func (p *fakePresence) Disconnected(_ context.Context, id Identity) error {
	p.add("off " + id.DeviceID)
	return nil
}
func (p *fakePresence) list() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.events)
}

type failure struct{ e protocol.Error }

func (f failure) Error() string                 { return f.e.Code }
func (f failure) ProtocolError() protocol.Error { return f.e }

func newTestServer(t *testing.T, cfg Config) (*Server, string) {
	t.Helper()
	if cfg.Auth == nil {
		cfg.Auth = fakeAuth{}
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := New(cfg)
	var mu sync.Mutex
	var order []int
	s.Handle("test.echo", func(_ context.Context, _ *Conn, d json.RawMessage) (any, error) { return d, nil }, false)
	s.Handle("test.fail", func(context.Context, *Conn, json.RawMessage) (any, error) {
		return nil, failure{protocol.Error{Code: protocol.CodeForbidden, Msg: "不行"}}
	}, false)
	s.Handle("test.panic", func(context.Context, *Conn, json.RawMessage) (any, error) { panic("oops") }, false)
	s.Handle("test.push", func(_ context.Context, c *Conn, d json.RawMessage) (any, error) {
		var to []int64
		_ = json.Unmarshal(d, &to)
		return s.Push(to, "test.pushed", map[string]int64{"from": c.Identity().UserID}, c), nil
	}, false)
	s.Handle("test.watch", func(_ context.Context, c *Conn, d json.RawMessage) (any, error) {
		n, _ := strconv.ParseInt(string(d), 10, 64)
		c.Watch(n)
		return nil, nil
	}, false)
	s.Handle("test.ordered", func(_ context.Context, _ *Conn, d json.RawMessage) (any, error) {
		n, _ := strconv.Atoi(string(d))
		time.Sleep(time.Millisecond * time.Duration(n%3)) // 处理时间不同，并发处理时顺序会乱
		mu.Lock()
		defer mu.Unlock()
		order = append(order, n)
		return slices.Clone(order), nil
	}, true)
	r := gin.New()
	s.Register(r)
	hs := httptest.NewServer(r)
	t.Cleanup(func() {
		_ = s.Shutdown(context.Background())
		hs.Close()
	})
	return s, "ws" + strings.TrimPrefix(hs.URL, "http") + "/ws"
}

type wsClient struct {
	t  *testing.T
	ws *websocket.Conn
}

func dial(t *testing.T, url string) *wsClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, url, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return &wsClient{t: t, ws: ws}
}

// login 建连并认证，返回 auth 响应。
func login(t *testing.T, url, token, device string) (*wsClient, protocol.WSAuthResponse) {
	t.Helper()
	c := dial(t, url)
	c.write(`{"t":"auth","id":1,"d":{"token":"` + token + `","device_id":"` + device + `","client_version":"1.0.0"}}`)
	res := c.res()
	if !res.OK {
		t.Fatalf("auth: %+v", res.Err)
	}
	var d protocol.WSAuthResponse
	_ = json.Unmarshal(res.D, &d)
	return c, d
}

func (c *wsClient) write(s string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

// read 读下一帧；连接关闭时返回关闭码。
func (c *wsClient) read(timeout time.Duration) (protocol.Frame, []byte, websocket.StatusCode) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, data, err := c.ws.Read(ctx)
	if err != nil {
		if code := websocket.CloseStatus(err); code != -1 {
			return protocol.Frame{}, nil, code
		}
		c.t.Fatalf("read: %v", err)
	}
	var f protocol.Frame
	if err := json.Unmarshal(data, &f); err != nil {
		c.t.Fatalf("decode %s: %v", data, err)
	}
	return f, data, 0
}

func (c *wsClient) res() protocol.Response {
	c.t.Helper()
	f, data, code := c.read(5 * time.Second)
	if code != 0 || f.T != protocol.FrameRes {
		c.t.Fatalf("want res, got %s (close %d)", data, code)
	}
	var r protocol.Response
	_ = json.Unmarshal(data, &r)
	return r
}

func (c *wsClient) closed(want websocket.StatusCode) {
	c.t.Helper()
	f, data, code := c.read(5 * time.Second)
	if code != want {
		c.t.Fatalf("want close %d, got %s %s (close %d)", want, f.T, data, code)
	}
}

func TestAuthTimeoutAndFramesBeforeAuth(t *testing.T) {
	_, url := newTestServer(t, Config{AuthTimeout: 100 * time.Millisecond})
	start := time.Now()
	dial(t, url).closed(protocol.WSCloseUnauthenticated)
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Errorf("closed after %v, before the auth timeout", d)
	}
	c := dial(t, url)
	c.write(`{"t":"ping"}`)
	c.closed(protocol.WSCloseUnauthenticated)
	c = dial(t, url)
	c.write(`not json`)
	c.closed(protocol.WSCloseBadFrame)
}

func TestAuthFailures(t *testing.T) {
	_, url := newTestServer(t, Config{})
	for _, tc := range []struct {
		token, code string
		close       websocket.StatusCode
	}{
		{"nope", protocol.CodeUnauthorized, protocol.WSCloseUnauthenticated},
		{"old", protocol.CodeClientUpgradeRequired, protocol.WSCloseUpgradeRequired},
		{"boom", protocol.CodeInternal, protocol.WSCloseInternalError},
	} {
		c := dial(t, url)
		c.write(`{"t":"auth","id":7,"d":{"token":"` + tc.token + `","device_id":"d1"}}`)
		res := c.res()
		if res.OK || res.ID != 7 || res.Err.Code != tc.code {
			t.Errorf("%s: res = %+v", tc.token, res)
		}
		c.closed(tc.close)
	}
}

type logLines chan string

func (l logLines) Write(b []byte) (int, error) { l <- string(b); return len(b), nil }

// 过长的终端编号按没有登录处理，日志里不照抄；单帧超过 1 MB 时以 1009 关闭，刚好 1 MB 的照常处理。
func TestTooLong(t *testing.T) {
	lines := make(logLines, 20)
	_, url := newTestServer(t, Config{Log: slog.New(slog.NewTextHandler(lines, nil))})
	c := dial(t, url)
	c.write(`{"t":"auth","id":7,"d":{"token":"u1","device_id":"` + strings.Repeat("d", maxDeviceID+1) + `"}}`)
	if res := c.res(); res.OK || res.Err.Code != protocol.CodeUnauthorized {
		t.Errorf("终端编号过长 = %+v", res)
	}
	c.closed(protocol.WSCloseUnauthenticated)
	if s := <-lines; !strings.Contains(s, "WebSocket 认证失败") || strings.Contains(s, "ddd") {
		t.Errorf("日志 = %.300s", s)
	}

	c, _ = login(t, url, "u1", "d1")
	frame := func(size int) string {
		head, tail := `{"t":"test.echo","id":2,"d":"`, `"}`
		return head + strings.Repeat("x", size-len(head)-len(tail)) + tail
	}
	c.ws.SetReadLimit(4 << 20)
	if c.write(frame(1 << 20)); !c.res().OK {
		t.Error("刚好 1 MB 的一帧应当照常处理")
	}
	c.write(frame(1<<20 + 1))
	c.closed(websocket.StatusMessageTooBig)
}

func TestAuthPingAndRequests(t *testing.T) {
	p := &fakePresence{}
	_, url := newTestServer(t, Config{Presence: p})
	c, d := login(t, url, "u5", "d1")
	if d.UserID != 5 || d.PingInterval != 25 || d.IdleTimeout != 60 || d.ServerTime.IsZero() {
		t.Errorf("auth response = %+v", d)
	}
	c.write(`{"t":"ping"}`)
	if f, data, _ := c.read(5 * time.Second); f.T != protocol.FramePong || strings.Contains(string(data), `"id"`) {
		t.Errorf("ping got %s", data)
	}
	c.write(`{"t":"test.echo","d":{"a":1}}`) // 没有 id：忽略
	c.write(`{"t":"test.echo","id":2,"d":{"a":1}}`)
	if r := c.res(); !r.OK || r.ID != 2 || string(r.D) != `{"a":1}` {
		t.Errorf("echo = %+v %s", r, r.D)
	}
	for _, tc := range []struct{ t, code string }{
		{"nope", protocol.CodeInvalidRequest}, {"test.fail", protocol.CodeForbidden}, {"test.panic", protocol.CodeInternal},
	} {
		c.write(`{"t":"` + tc.t + `","id":3}`)
		if r := c.res(); r.OK || r.Err.Code != tc.code {
			t.Errorf("%s = %+v", tc.t, r.Err)
		}
	}
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
	waitFor(t, func() bool { return len(p.list()) == 2 })
	if got := p.list(); !slices.Equal(got, []string{"on d1", "off d1"}) {
		t.Errorf("presence = %v", got)
	}
}

func TestIdleTimeout(t *testing.T) {
	_, url := newTestServer(t, Config{IdleTimeout: 300 * time.Millisecond})
	c, _ := login(t, url, "u1", "d1")
	for range 3 { // 有帧就不断开
		time.Sleep(150 * time.Millisecond)
		c.write(`{"t":"ping"}`)
		if f, _, code := c.read(time.Second); f.T != protocol.FramePong {
			t.Fatalf("ping got close %d", code)
		}
	}
	c.closed(protocol.WSCloseIdleTimeout)
}

func TestSameDeviceReplacesOldConnection(t *testing.T) {
	p := &fakePresence{}
	s, url := newTestServer(t, Config{Presence: p})
	old, _ := login(t, url, "u1", "d1")
	login(t, url, "u1", "d1")
	old.closed(protocol.WSCloseReplaced)
	if !s.Online("d1") {
		t.Error("d1 should still be online with the new connection")
	}
	time.Sleep(50 * time.Millisecond)
	if got := p.list(); !slices.Equal(got, []string{"on d1", "on d1"}) {
		t.Errorf("presence = %v, the replaced connection must not report offline", got)
	}
}

func TestPushToUsersExceptSender(t *testing.T) {
	_, url := newTestServer(t, Config{})
	a1, _ := login(t, url, "u1", "a1")
	a2, _ := login(t, url, "u1", "a2")
	b, _ := login(t, url, "u2", "b1")
	other, _ := login(t, url, "u3", "c1")
	a1.write(`{"t":"test.push","id":9,"d":[1,2,4]}`)
	if r := a1.res(); !r.OK || string(r.D) != "2" { // 1 的另一个终端和 2 推到了，4 不在线
		t.Fatalf("push = %+v %s", r.Err, r.D)
	}
	for _, c := range []*wsClient{a2, b} {
		if f, data, _ := c.read(5 * time.Second); f.T != "test.pushed" || string(f.D) != `{"from":1}` {
			t.Errorf("got %s", data)
		}
	}
	for _, c := range []*wsClient{a1, other} { // 发送的连接和不相关的人都收不到
		c.write(`{"t":"ping"}`)
		if f, data, _ := c.read(5 * time.Second); f.T != protocol.FramePong {
			t.Errorf("got %s before pong", data)
		}
	}
}

func TestPushOthers(t *testing.T) {
	s, url := newTestServer(t, Config{})
	a1, _ := login(t, url, "u1", "a1")
	a2, _ := login(t, url, "u1", "a2")
	b, _ := login(t, url, "u2", "b1")
	s.PushOthers(1, "a1", "test.pushed", 7)
	if f, data, _ := a2.read(5 * time.Second); f.T != "test.pushed" || string(f.D) != "7" {
		t.Errorf("got %s", data)
	}
	for _, c := range []*wsClient{a1, b} {
		c.write(`{"t":"ping"}`)
		if f, data, _ := c.read(5 * time.Second); f.T != protocol.FramePong {
			t.Errorf("got %s before pong", data)
		}
	}
}

func TestOrderedFramesKeepOrder(t *testing.T) {
	_, url := newTestServer(t, Config{})
	c, _ := login(t, url, "u1", "d1")
	const n = 30
	for i := range n {
		c.write(`{"t":"test.ordered","id":` + strconv.Itoa(i+1) + `,"d":` + strconv.Itoa(i) + `}`)
	}
	var last []int
	for range n {
		r := c.res()
		var got []int
		_ = json.Unmarshal(r.D, &got)
		if len(got) == n {
			last = got
		}
	}
	for i, v := range last {
		if v != i {
			t.Fatalf("order = %v", last)
		}
	}
	if len(last) != n {
		t.Fatalf("got %d results", len(last))
	}
}

func TestKickAndClose(t *testing.T) {
	s, url := newTestServer(t, Config{})
	c, _ := login(t, url, "u1", "d1")
	s.Kick("d1", protocol.WSKickAdmin, "已被管理员强制下线")
	f, data, _ := c.read(5 * time.Second)
	var ev protocol.WSKickedEvent
	_ = json.Unmarshal(f.D, &ev)
	if f.T != protocol.FrameEventPush || ev.Kind != protocol.EventKicked || ev.Reason != protocol.WSKickAdmin {
		t.Errorf("got %s", data)
	}
	c.closed(protocol.WSCloseKicked)
	waitFor(t, func() bool { return !s.Online("d1") })

	c, _ = login(t, url, "u1", "d2")
	s.Close("d2", protocol.WSCloseUnauthenticated, "password_changed")
	c.closed(protocol.WSCloseUnauthenticated)
	s.Kick("nobody", protocol.WSKickAdmin, "") // 不在线：什么也不做
}

// revocable 是能吊销的 fakeAuth。
type revocable struct {
	fakeAuth
	revoked atomic.Bool
	db      atomic.Bool // 数据库断开
}

func (a *revocable) Authenticate(ctx context.Context, req protocol.WSAuthRequest, peer Peer) (Identity, error) {
	if a.db.Load() {
		req.Token = "boom"
	} else if a.revoked.Load() {
		req.Token = ""
	}
	return a.fakeAuth.Authenticate(ctx, req, peer)
}

// 校验完令牌、还没有登记进连接表时被下线：Kick 找不到这条连接，登记以后要查出会话已经吊销，不能留下来。
func TestKickBeforeRegister(t *testing.T) {
	for name, tc := range map[string]struct {
		old   bool // 同一个终端原来就有一条连接
		db    bool // 再查时数据库断开
		code  string
		close int
	}{
		"新连接":   {code: protocol.CodeUnauthorized, close: protocol.WSCloseUnauthenticated},
		"替换旧连接": {old: true, code: protocol.CodeUnauthorized, close: protocol.WSCloseUnauthenticated},
		"查不了":   {db: true, code: protocol.CodeInternal, close: protocol.WSCloseInternalError},
	} {
		t.Run(name, func(t *testing.T) {
			a, p := &revocable{}, &fakePresence{}
			var slow atomic.Bool
			entered, hold := make(chan struct{}), make(chan struct{})
			s, url := newTestServer(t, Config{Auth: a, Presence: p, RecallWindow: func(context.Context) (int, error) {
				if slow.CompareAndSwap(true, false) {
					close(entered)
					<-hold
				}
				return 120, nil
			}})
			if tc.old {
				login(t, url, "u1", "d1")
			}
			slow.Store(true)
			c := dial(t, url)
			c.write(`{"t":"auth","id":1,"d":{"token":"u1","device_id":"d1","client_version":"1.0.0"}}`)
			<-entered // 令牌已经通过，还没有登记
			a.revoked.Store(true)
			a.db.Store(tc.db)
			if !tc.old { // 原来有连接时不调 Kick：看登记时替换掉它以后，在线状态有没有清掉
				s.Kick("d1", protocol.WSKickAdmin, "已被管理员强制下线")
			}
			close(hold)
			if r := c.res(); r.OK || r.Err == nil || r.Err.Code != tc.code {
				t.Errorf("auth 响应 = %+v %s", r, r.D)
			}
			c.closed(websocket.StatusCode(tc.close))
			waitFor(t, func() bool { return !s.Online("d1") })
			if n := s.Push([]int64{1}, "test.pushed", 1, nil); n != 0 {
				t.Errorf("还能推给 %d 人", n)
			}
			waitFor(t, func() bool { ev := p.list(); return len(ev) > 0 && ev[len(ev)-1] == "off d1" })
		})
	}
}

// gate 让第 at 次调用停住：关掉 entered，等 hold 关掉再继续。
type gate struct {
	n             atomic.Int64
	at            int64
	entered, hold chan struct{}
}

func (g *gate) pass() int64 {
	n := g.n.Add(1)
	if n == g.at {
		close(g.entered)
		<-g.hold
	}
	return n
}

type gatedAuth struct {
	fakeAuth
	gate
	bad int64 // 从第几次起会话已经吊销；0 是一直有效
}

func (a *gatedAuth) Authenticate(ctx context.Context, req protocol.WSAuthRequest, peer Peer) (Identity, error) {
	if n := a.pass(); a.bad > 0 && n >= a.bad {
		req.Token = ""
	}
	return a.fakeAuth.Authenticate(ctx, req, peer)
}

type gatedPresence struct {
	fakePresence
	gate
}

func (p *gatedPresence) Connected(ctx context.Context, id Identity, req protocol.WSAuthRequest, peer Peer) error {
	p.pass()
	return p.fakePresence.Connected(ctx, id, req, peer)
}

// 同一个终端并发建连：先来的停在登记以后、记上线以前，后来的把它替换掉又断开；先来的继续以后，不能又记成在线。
func TestReplacedWhileConnecting(t *testing.T) {
	for name, tc := range map[string]struct {
		auth, presence int64 // 停在第几次
		bad            int64
		want           string
	}{
		"再查时被替换，后来的正常断开":  {auth: 2, want: "[on d1 off d1]"},
		"再查时被替换，后来的已经被吊销": {auth: 2, bad: 4, want: "[off d1]"},
		"记上线时被替换":         {presence: 1, want: "[on d1 off d1 on d1 off d1]"},
	} {
		t.Run(name, func(t *testing.T) {
			entered, hold := make(chan struct{}), make(chan struct{})
			a := &gatedAuth{gate: gate{at: tc.auth, entered: entered, hold: hold}, bad: tc.bad}
			p := &gatedPresence{gate: gate{at: tc.presence, entered: entered, hold: hold}}
			s, url := newTestServer(t, Config{Auth: a, Presence: p})
			const auth = `{"t":"auth","id":1,"d":{"token":"u1","device_id":"d1","client_version":"1.0.0"}}`
			first := dial(t, url)
			first.write(auth)
			<-entered
			second := dial(t, url)
			second.write(auth)
			if r := second.res(); r.OK == (tc.bad > 0) {
				t.Fatalf("后来的 auth = %+v", r)
			}
			_ = second.ws.CloseNow()
			waitFor(t, func() bool { return !s.Online("d1") && slices.Contains(p.list(), "off d1") })
			close(hold)
			first.res() // 回完 auth 才断开，这时已经记完了
			first.closed(protocol.WSCloseReplaced)
			if ev := fmt.Sprint(p.list()); ev != tc.want {
				t.Errorf("在线记录 = %s，应为 %s", ev, tc.want)
			}
		})
	}
}

// big 登记返回 n 字节的 test.big 和计数的 test.count（按顺序处理）；返回处理了几个 test.count。
func big(s *Server, n int) *atomic.Int64 {
	var count atomic.Int64
	page := strings.Repeat("x", n)
	s.Handle("test.big", func(context.Context, *Conn, json.RawMessage) (any, error) { return page, nil }, false)
	s.Handle("test.count", func(context.Context, *Conn, json.RawMessage) (any, error) { return count.Add(1), nil }, true)
	return &count
}

// conn 返回终端现在的连接。
func (s *Server) conn(id string) *Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.devices[id]
}

func (c *Conn) backlog() (frames int, bytes int64) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	return len(c.out), c.queued
}

// drain 一直读到连接断开，返回读到的帧数、最后一帧和关闭码（没收到关闭帧时是 -1）。
func (c *wsClient) drain() (n int, last string, code websocket.StatusCode) {
	c.t.Helper()
	c.ws.SetReadLimit(64 << 20)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for {
		_, data, err := c.ws.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				c.t.Error("连接一直没有断开")
			}
			return n, last, websocket.CloseStatus(err)
		}
		n, last = n+1, string(data[:min(len(data), 200)])
	}
}

// 客户端只发请求、不读响应：排着的字节超过上限就断开，占着的内存马上放掉。
func TestSlowReaderBytes(t *testing.T) {
	s, url := newTestServer(t, Config{})
	big(s, 1<<20)
	c, _ := login(t, url, "u1", "d1")
	conn := s.conn("d1")
	for i := range 60 {
		c.write(fmt.Sprintf(`{"t":"test.big","id":%d}`, i+2))
	}
	waitFor(t, conn.leaving)
	if frames, _ := conn.backlog(); frames != 0 {
		t.Errorf("断开以后还排着 %d 帧", frames)
	}
	if n, last, code := c.drain(); code != websocket.StatusInternalError || n > 40 {
		t.Errorf("读到 %d 帧，最后是 %.60s，关闭码 %d", n, last, code)
	}

	// 队列空着时，一帧再大也发得出去。
	big(s, maxQueued+1)
	c, _ = login(t, url, "u1", "d2")
	c.ws.SetReadLimit(64 << 20)
	for i := range 3 {
		c.write(fmt.Sprintf(`{"t":"test.big","id":%d}`, i+2))
		if _, data, _ := c.read(20 * time.Second); len(data) < maxQueued {
			t.Fatalf("第 %d 帧：%d 字节", i, len(data))
		}
	}
	conn = s.conn("d2")
	waitFor(t, func() bool { _, bytes := conn.backlog(); return bytes == 0 })
}

// 写队列里排着大响应、对方又不读的时候下线：排着的马上丢掉，之后的请求不再处理，到时间就断开。
func TestKickSlowReader(t *testing.T) {
	kicked := `{"t":"event.push","d":{"kind":"kicked","reason":"admin","msg":"下线"}}`
	for name, tc := range map[string]struct {
		end   func(s *Server, t *testing.T, url string)
		last  string
		code  websocket.StatusCode
		grace time.Duration
	}{
		"踢下线":  {end: func(s *Server, _ *testing.T, _ string) { s.Kick("d1", protocol.WSKickAdmin, "下线") }, last: kicked, code: protocol.WSCloseKicked},
		"退出":   {end: func(s *Server, _ *testing.T, _ string) { s.Close("d1", 1000, "logout") }, code: 1000},
		"被替换":  {end: func(_ *Server, t *testing.T, url string) { login(t, url, "u1", "d1") }, code: protocol.WSCloseReplaced},
		"一直不读": {end: func(s *Server, _ *testing.T, _ string) { s.Kick("d1", protocol.WSKickAdmin, "下线") }, code: -1, grace: 200 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			s, url := newTestServer(t, Config{})
			if tc.grace > 0 {
				s.grace = tc.grace
			}
			count := big(s, 4<<20)
			c, _ := login(t, url, "u1", "d1")
			conn := s.conn("d1")
			for i := range 4 { // 本机的 TCP 缓冲装不下一帧，写循环停在前面的帧上
				c.write(fmt.Sprintf(`{"t":"test.big","id":%d}`, i+2))
			}
			waitFor(t, func() bool { n, _ := conn.backlog(); return n >= 2 })
			tc.end(s, t, url)
			for i := range 20 {
				c.write(fmt.Sprintf(`{"t":"test.count","id":%d}`, i+20))
			}
			if frames, _ := conn.backlog(); frames != 0 {
				t.Errorf("下线以后还排着 %d 帧", frames)
			}
			if tc.grace > 0 {
				time.Sleep(3 * tc.grace)
			}
			n, last, code := c.drain()
			if code != tc.code || n > 3 || tc.last != "" && last != tc.last {
				t.Errorf("读到 %d 帧，最后是 %.100s，关闭码 %d", n, last, code)
			}
			if count.Load() != 0 {
				t.Errorf("下线以后又处理了 %d 个请求", count.Load())
			}
		})
	}
}

// 排在有序队列里、还没开始处理的请求，下线以后不再处理；已经开始的做完。
func TestKickDropsQueuedRequests(t *testing.T) {
	s, url := newTestServer(t, Config{})
	var started, finished atomic.Int64
	hold := make(chan struct{})
	s.Handle("test.hold", func(context.Context, *Conn, json.RawMessage) (any, error) {
		started.Add(1)
		<-hold
		return finished.Add(1), nil
	}, true)
	c, _ := login(t, url, "u1", "d1")
	conn := s.conn("d1")
	for i := range 5 {
		c.write(fmt.Sprintf(`{"t":"test.hold","id":%d}`, i+2))
	}
	waitFor(t, func() bool { return started.Load() == 1 && len(conn.ordered) == 4 })
	s.Kick("d1", protocol.WSKickAdmin, "下线")
	close(hold)
	if _, last, code := c.drain(); code != protocol.WSCloseKicked || !strings.Contains(last, "kicked") {
		t.Errorf("最后是 %s，关闭码 %d", last, code)
	}
	waitFor(t, func() bool { return !s.Online("d1") })
	if started.Load() != 1 || finished.Load() != 1 {
		t.Errorf("开始 %d 个，做完 %d 个", started.Load(), finished.Load())
	}
}

func TestOrgChangedIsCoalesced(t *testing.T) {
	s, url := newTestServer(t, Config{OrgWindow: 100 * time.Millisecond})
	c, _ := login(t, url, "u1", "d1")
	for range 5 {
		s.OrgChanged(context.Background())
	}
	f, data, _ := c.read(5 * time.Second)
	if f.T != protocol.FrameEventPush || string(f.D) != `{"kind":"org_changed"}` {
		t.Fatalf("got %s", data)
	}
	c.write(`{"t":"ping"}`) // 只推了一次：下一帧就是 pong
	if f, data, _ := c.read(time.Second); f.T != protocol.FramePong {
		t.Errorf("got %s, want pong", data)
	}
}

// auth 响应带撤回时限，改了以后推给在线的终端；正在登录的终端不会漏掉改动，读不到时照样能连上。
func TestRecallWindow(t *testing.T) {
	var window atomic.Int64
	window.Store(120)
	entered, hold := make(chan struct{}), make(chan struct{})
	var slow atomic.Bool
	s, url := newTestServer(t, Config{RecallWindow: func(context.Context) (int, error) {
		v := int(window.Load())
		if slow.CompareAndSwap(true, false) {
			close(entered)
			<-hold
		}
		if v == 0 {
			return 0, errors.New("数据库连不上")
		}
		return v, nil
	}})
	pushed := func(c *wsClient, want string) {
		t.Helper()
		if f, data, _ := c.read(5 * time.Second); f.T != protocol.FrameEventPush || string(f.D) != `{"kind":"msg_settings","recall_window":`+want+`}` {
			t.Errorf("推送 = %s，应为 %s", data, want)
		}
	}
	c1, d := login(t, url, "u1", "d1")
	if d.RecallWindow != 120 {
		t.Errorf("auth 响应的撤回时限 = %d", d.RecallWindow)
	}

	slow.Store(true)
	c2 := dial(t, url)
	c2.write(`{"t":"auth","id":1,"d":{"token":"u2","device_id":"d2","client_version":"1.0.0"}}`)
	<-entered // d2 已经读到 120，还没有登记
	window.Store(300)
	done := make(chan struct{})
	go func() { s.RecallWindowChanged(context.Background()); close(done) }()
	time.Sleep(50 * time.Millisecond)
	close(hold)
	if r := c2.res(); !r.OK || !strings.Contains(string(r.D), `"recall_window":120`) {
		t.Errorf("d2 的 auth 响应 = %+v %s", r, r.D)
	}
	pushed(c2, "300")
	pushed(c1, "300")
	<-done

	window.Store(0)
	s.RecallWindowChanged(context.Background())
	c3, d := login(t, url, "u3", "d3")
	if d.RecallWindow != 0 {
		t.Errorf("读不到时 = %d", d.RecallWindow)
	}
	for _, c := range []*wsClient{c1, c3} { // 读不到时不推
		c.write(`{"t":"ping"}`)
		if f, data, _ := c.read(5 * time.Second); f.T != protocol.FramePong {
			t.Errorf("got %s, want pong", data)
		}
	}
}

func TestShutdownClosesConnections(t *testing.T) {
	s, url := newTestServer(t, Config{})
	c, _ := login(t, url, "u1", "d1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Shutdown(ctx) }()
	c.closed(websocket.StatusGoingAway)
	if err := <-done; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

func TestPushWatchers(t *testing.T) {
	s, url := newTestServer(t, Config{})
	a1, _ := login(t, url, "u1", "a1")
	a2, _ := login(t, url, "u1", "a2")
	b, _ := login(t, url, "u2", "b1")
	c, _ := login(t, url, "u3", "c1")
	for _, w := range []struct {
		c *wsClient
		d string
	}{{a1, "7"}, {a2, "7"}, {b, "8"}, {b, "7"}, {c, "7"}, {c, "0"}} { // b 换到 7，c 不再看
		w.c.write(`{"t":"test.watch","id":1,"d":` + w.d + `}`)
		if r := w.c.res(); !r.OK {
			t.Fatal(r.Err)
		}
	}
	var built []int64
	s.PushWatchers(7, "test.watched", func(uid int64) (any, bool) {
		built = append(built, uid)
		return map[string]int64{"to": uid}, uid != 2
	})
	s.PushWatchers(8, "test.watched", func(int64) (any, bool) { t.Error("8 已没人看"); return nil, false })
	slices.Sort(built)
	if !slices.Equal(built, []int64{1, 2}) { // 同一用户只生成一次
		t.Errorf("built = %v", built)
	}
	for _, x := range []*wsClient{a1, a2} {
		if f, data, _ := x.read(5 * time.Second); f.T != "test.watched" || string(f.D) != `{"to":1}` {
			t.Errorf("got %s", data)
		}
	}
	for _, x := range []*wsClient{b, c} {
		x.write(`{"t":"ping"}`)
		if f, data, _ := x.read(5 * time.Second); f.T != protocol.FramePong {
			t.Errorf("got %s before pong", data)
		}
	}
	_ = a1.ws.Close(websocket.StatusNormalClosure, "")
	_ = a2.ws.Close(websocket.StatusNormalClosure, "")
	waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.watchers[7]) == 1 && s.watchers[8] == nil }) // 只剩 b
}

func TestPushDevices(t *testing.T) {
	s, url := newTestServer(t, Config{})
	c1, _ := login(t, url, "u1", "d1")
	c2, _ := login(t, url, "u1", "d2")
	var online []string
	for _, id := range s.OnlineDevices() {
		online = append(online, id.DeviceID)
	}
	slices.Sort(online)
	if !slices.Equal(online, []string{"d1", "d2"}) {
		t.Errorf("在线终端 = %v", online)
	}
	s.PushDevices([]string{"d2", "nobody"}, "x", 1)
	if f, data, _ := c2.read(5 * time.Second); f.T != "x" {
		t.Errorf("d2 got %s", data)
	}
	c1.write(`{"t":"ping"}`) // d1 没有收到：下一帧就是 pong
	if f, data, _ := c1.read(5 * time.Second); f.T != protocol.FramePong {
		t.Errorf("d1 got %s, want pong", data)
	}
}

// 一次转发最多让一个终端收到 9 份 1 MB 的内容（messages.md「大小上限」）：正在读的终端不会因为它断开。
func TestForwardFitsQueue(t *testing.T) {
	s, url := newTestServer(t, Config{})
	c, _ := login(t, url, "u1", "d1")
	c.ws.SetReadLimit(1 << 20)
	msg := protocol.Message{Content: json.RawMessage(`"` + strings.Repeat("x", 250<<10) + `"`)}
	const n = 9 * 4
	for range n {
		s.Push([]int64{1}, protocol.FrameMsgPush, msg, nil)
	}
	for i := range n {
		if f, _, code := c.read(20 * time.Second); f.T != protocol.FrameMsgPush {
			t.Fatalf("第 %d 条 = %s，关闭码 %d", i+1, f.T, code)
		}
	}
}
