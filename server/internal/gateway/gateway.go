// Package gateway 是 WebSocket 接入（docs/api/ws.md）：/ws 升级、auth 首帧、心跳与空闲断开、
// 在线连接表（进程内存）和按用户、终端推送。请求帧由各模块用 Handle 登记处理函数。
//
// 技术设计「实时推送不经过队列」：消息提交后由本进程直接推给在线终端，所以连接表只在 im-server 里。
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// 默认值，见 docs/api/ws.md「连接过程」「帧格式」。
const (
	DefaultAuthTimeout = 10 * time.Second // 建连后多久内必须发 auth
	DefaultIdleTimeout = 60 * time.Second // 多久收不到任何帧就断开
	PingInterval       = 25 * time.Second // 写在 auth 响应里，客户端按它发 ping
	OrgChangedWindow   = 10 * time.Second // org_changed 的合并窗口

	maxDeviceID    = 64               // 服务端发的都是 36 个字符
	readLimit      = 1 << 20          // 客户端单帧上限 1 MB，超过时 coder/websocket 以 1009 关闭
	outQueue       = 256              // 每条连接待写出的帧；满了说明客户端读得太慢，断开
	maxQueued      = 16 << 20         // 每条连接待写出的帧共多少字节；已经超过时再有新的就断开
	writeTimeout   = 10 * time.Second // 写一帧的超时
	closeGrace     = 5 * time.Second  // 安排关闭以后最多再等多久，到时没有关好就强行断开
	authCheckLimit = 5 * time.Second  // 校验 auth 帧（查库、查版本）的超时
	requestTimeout = 30 * time.Second // 处理一个请求帧的超时
	maxInflight    = 8                // 每条连接同时处理的无序请求帧
	orderedQueue   = 64               // 每条连接排队等待的有序请求帧（msg.send）
)

// 允许建连的页面来源：同源总是允许，另外放行本机的开发服务器和 Tauri 页面；不带 Origin 的原生客户端不受限。
var originPatterns = []string{"localhost", "localhost:*", "127.0.0.1:*", "tauri.localhost"}

// Identity 是 auth 帧认证通过的终端。
type Identity struct {
	UserID   int64
	DeviceID string
	Platform string
}

// Peer 是建连请求的来源。
type Peer struct {
	IP   string // 来源 IP（连接的对端地址）
	Base string // 本服务器地址（scheme://host），拼下载地址用
}

// AuthError 是 auth 帧认证失败：先回带 Err 的 res，再以 Close 关闭连接。
type AuthError struct {
	Err   protocol.Error
	Close int
}

func (e *AuthError) Error() string { return "gateway: auth: " + e.Err.Code }

// Authenticator 校验 auth 帧。返回 *AuthError 时按它回错误并断开；返回其他错误时按内部错误（1011）断开。
type Authenticator interface {
	Authenticate(ctx context.Context, req protocol.WSAuthRequest, peer Peer) (Identity, error)
}

// Presence 收到终端上线、心跳和下线；用来维护 Redis 里的在线状态和终端的最近在线时间。
// 出错只记日志，不影响连接。同一设备被新连接替换时，旧连接不再调 Disconnected。
type Presence interface {
	Connected(ctx context.Context, id Identity, req protocol.WSAuthRequest, peer Peer) error
	Heartbeat(ctx context.Context, id Identity) error
	Disconnected(ctx context.Context, id Identity) error
}

// ProtocolError 是处理函数可以返回的错误：按它的内容回给客户端。其他错误回 internal 并记日志。
type ProtocolError interface {
	error
	ProtocolError() protocol.Error
}

// Handler 处理一个请求帧，返回响应的 d。
type Handler func(ctx context.Context, c *Conn, d json.RawMessage) (any, error)

// Config 是 Server 的依赖和参数；Auth 必填，其余不填时用默认值。
type Config struct {
	Auth        Authenticator
	Presence    Presence
	Log         *slog.Logger
	Now         func() time.Time
	AuthTimeout time.Duration
	IdleTimeout time.Duration
	OrgWindow   time.Duration // org_changed 的合并窗口
	// RecallWindow 返回现在的撤回时限（秒），放进 auth 响应；不设时响应里没有这一项。
	RecallWindow func(ctx context.Context) (int, error)
}

type handler struct {
	fn      Handler
	ordered bool
}

// Server 是网关：一个进程一个。
type Server struct {
	auth        Authenticator
	presence    Presence
	log         *slog.Logger
	now         func() time.Time
	authTimeout time.Duration
	idleTimeout time.Duration
	orgWindow   time.Duration
	grace       time.Duration // closeGrace；用例里改短
	handlers    map[string]handler

	recallWindow func(ctx context.Context) (int, error)
	recallMu     sync.RWMutex // 读撤回时限到登记连接之间持有读锁：这期间改了的，等登记完再推，新连接不会漏掉

	mu       sync.Mutex
	devices  map[string]*Conn         // 设备 ID → 连接；每个设备只保持一条
	users    map[int64]map[*Conn]bool // 用户 ID → 该用户的连接
	watchers map[int64]map[*Conn]bool // 会话 ID → 用 conv.watch 打开了它的连接
	closed   bool                     // 已停机，不再接受新连接
	orgTimer *time.Timer              // org_changed 合并窗口；不为 nil 表示窗口结束时要推送
	wg       sync.WaitGroup           // 正在服务的连接和请求
}

// New 返回 Server。
func New(cfg Config) *Server {
	s := &Server{auth: cfg.Auth, presence: cfg.Presence, log: cfg.Log, now: cfg.Now,
		authTimeout: cfg.AuthTimeout, idleTimeout: cfg.IdleTimeout, orgWindow: cfg.OrgWindow, grace: closeGrace,
		recallWindow: cfg.RecallWindow, handlers: map[string]handler{}, devices: map[string]*Conn{}, users: map[int64]map[*Conn]bool{},
		watchers: map[int64]map[*Conn]bool{}}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.authTimeout <= 0 {
		s.authTimeout = DefaultAuthTimeout
	}
	if s.idleTimeout <= 0 {
		s.idleTimeout = DefaultIdleTimeout
	}
	if s.orgWindow <= 0 {
		s.orgWindow = OrgChangedWindow
	}
	return s
}

// Handle 登记帧类型 t 的处理函数；只能在 Register 之前调用。ordered 为 true 时，同一连接的这类帧按收到的顺序
// 逐个处理（msg.send 按顺序分配序号）；其他帧并发处理，响应顺序不保证。
func (s *Server) Handle(t string, fn Handler, ordered bool) {
	s.handlers[t] = handler{fn: fn, ordered: ordered}
}

// Register 挂上 GET /ws。
func (s *Server) Register(r *gin.Engine) {
	r.GET("/ws", func(c *gin.Context) {
		scheme := "http" // im-server 自己终止 TLS（技术设计「网络与端口」），所以看连接是否 TLS
		if c.Request.TLS != nil {
			scheme = "https"
		}
		s.serve(c.Writer, c.Request, Peer{IP: c.ClientIP(), Base: scheme + "://" + c.Request.Host})
	})
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request, peer Peer) {
	s.mu.Lock()
	closed := s.closed
	if !closed {
		s.wg.Add(1)
	}
	s.mu.Unlock()
	if closed {
		http.Error(w, "server shutting down", http.StatusServiceUnavailable)
		return
	}
	defer s.wg.Done()
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: originPatterns})
	if err != nil {
		return // Accept 已写好错误响应
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(readLimit)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	c := s.authenticate(ctx, cancel, ws, peer)
	if c == nil {
		return
	}
	go c.writeLoop(ctx)
	s.wg.Add(1)
	go c.orderedLoop(ctx)
	defer s.detach(c)

	idle := time.AfterFunc(s.idleTimeout, func() { s.closeConn(c, protocol.WSCloseIdleTimeout, "idle timeout") })
	defer idle.Stop()
	for {
		f, ok := readFrame(ctx, ws)
		if !ok {
			return
		}
		idle.Reset(s.idleTimeout)
		switch {
		case c.leaving(): // 已经下线：只等对方的关闭帧，收到的请求不再处理
		case f.T == protocol.FramePing:
			c.send(pongFrame)
			c.heartbeat(ctx)
		case f.ID == 0: // 客户端发来的、没有 id 的帧忽略
		default:
			c.dispatch(ctx, f)
		}
	}
}

var pongFrame = mustJSON(protocol.Frame{T: protocol.FramePong})

// readFrame 读一帧；不是文本、不是合法 JSON 或缺少 t 时以 4000 关闭。连接已断开时返回 false。
func readFrame(ctx context.Context, ws *websocket.Conn) (protocol.Frame, bool) {
	var f protocol.Frame
	typ, data, err := ws.Read(ctx)
	if err != nil {
		return f, false
	}
	if typ != websocket.MessageText || json.Unmarshal(data, &f) != nil || f.T == "" {
		_ = ws.Close(protocol.WSCloseBadFrame, "bad frame")
		return f, false
	}
	return f, true
}

// authenticate 等第一帧 auth；成功时登记连接、准备好 auth 响应，失败时回错误响应后断开。drop 取消 ctx。
func (s *Server) authenticate(ctx context.Context, drop context.CancelFunc, ws *websocket.Conn, peer Peer) *Conn {
	timer := time.AfterFunc(s.authTimeout, func() { _ = ws.Close(protocol.WSCloseUnauthenticated, "auth timeout") })
	defer timer.Stop()
	f, ok := readFrame(ctx, ws)
	if !ok {
		return nil
	}
	if f.T != protocol.FrameAuth {
		_ = ws.Close(protocol.WSCloseUnauthenticated, "auth required")
		return nil
	}
	var req protocol.WSAuthRequest
	if json.Unmarshal(f.D, &req) != nil || len(req.DeviceID) > maxDeviceID {
		req = protocol.WSAuthRequest{} // 令牌为空，按 unauthorized 处理；不拿超长的值去查库、写日志
	}
	id, ok := s.verify(ctx, ws, f.ID, req, peer)
	if !ok {
		return nil
	}
	timer.Stop()

	c := newConn(s, ws, id, drop)
	s.recallMu.RLock()
	c.hello = okFrame(f.ID, protocol.WSAuthResponse{
		UserID:       id.UserID,
		ServerTime:   s.now().UTC().Truncate(time.Millisecond),
		PingInterval: int(PingInterval / time.Second),
		IdleTimeout:  int(s.idleTimeout / time.Second),
		RecallWindow: s.currentRecall(ctx),
	})
	s.mu.Lock()
	if old := s.devices[id.DeviceID]; old != nil {
		old.endLocked(nil, protocol.WSCloseReplaced, "replaced")
		s.removeLocked(old)
	}
	s.devices[id.DeviceID] = c
	if s.users[id.UserID] == nil {
		s.users[id.UserID] = map[*Conn]bool{}
	}
	s.users[id.UserID][c] = true
	s.mu.Unlock()
	s.recallMu.RUnlock()
	// 登记以后再查一次：上次校验以后、登记以前被下线的，Kick 找不到这条连接。下线都是先吊销会话再 Kick，
	// 所以在登记以前 Kick 的，这里一定查得到已经吊销。这时写循环、读循环都还没有开始，auth 响应没有写出。
	if _, ok := s.verify(ctx, ws, f.ID, req, peer); !ok {
		s.detach(c)
		return nil
	}
	s.log.InfoContext(ctx, "WebSocket 已认证", "user_id", id.UserID, "device_id", id.DeviceID, "ip", peer.IP)
	if s.presence != nil && !c.leaving() { // 再查的时候已经被替换或断开的不记：之后没有人会替它记下线
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), authCheckLimit)
		defer cancel()
		if err := s.presence.Connected(pctx, id, req, peer); err != nil {
			s.log.WarnContext(ctx, "记录终端上线失败", "device_id", id.DeviceID, "err", err)
		}
		if !s.Online(id.DeviceID) { // 记上线的时候被替换，而替换它的连接也已经断开、记过下线了：补记一次
			if err := s.presence.Disconnected(pctx, id); err != nil {
				s.log.WarnContext(ctx, "记录终端下线失败", "device_id", id.DeviceID, "err", err)
			}
		}
	}
	return c
}

// verify 校验 auth 帧；不通过时回错误响应、断开连接，返回 false。
func (s *Server) verify(ctx context.Context, ws *websocket.Conn, frameID int64, req protocol.WSAuthRequest, peer Peer) (Identity, bool) {
	actx, cancel := context.WithTimeout(ctx, authCheckLimit)
	id, err := s.auth.Authenticate(actx, req, peer)
	cancel()
	if err == nil {
		return id, true
	}
	var ae *AuthError
	if !errors.As(err, &ae) {
		s.log.ErrorContext(ctx, "WebSocket 认证出错", "ip", peer.IP, "err", err)
		ae = &AuthError{Err: internalError(), Close: protocol.WSCloseInternalError}
	}
	s.log.InfoContext(ctx, "WebSocket 认证失败", "ip", peer.IP, "device_id", req.DeviceID, "code", ae.Err.Code)
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	_ = ws.Write(wctx, websocket.MessageText, mustJSON(protocol.Response{T: protocol.FrameRes, ID: frameID, Err: &ae.Err}))
	cancel()
	_ = ws.Close(websocket.StatusCode(ae.Close), ae.Err.Code)
	return Identity{}, false
}

// currentRecall 读现在的撤回时限；读不到时返回 0，不影响连接。
func (s *Server) currentRecall(ctx context.Context) int {
	if s.recallWindow == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, authCheckLimit)
	defer cancel()
	v, err := s.recallWindow(ctx)
	if err != nil {
		s.log.WarnContext(ctx, "读不到撤回时限", "err", err)
		return 0
	}
	return v
}

// RecallWindowChanged 在后台改了撤回时限并提交以后，把现在的值推给全部在线终端。
// 值在这里重新读：两个人同时改时，最后推的一定是最后存的。
func (s *Server) RecallWindowChanged(ctx context.Context) {
	s.recallMu.Lock()
	defer s.recallMu.Unlock()
	if v := s.currentRecall(context.WithoutCancel(ctx)); v > 0 {
		s.PushAll(protocol.FrameEventPush, protocol.MsgSettingsEvent{Kind: protocol.EventMsgSettings, RecallWindow: v})
	}
}

// detach 在连接结束时从连接表移除；已被新连接替换的不再通知下线。
func (s *Server) detach(c *Conn) {
	s.mu.Lock()
	current := s.devices[c.id.DeviceID] == c
	if current {
		delete(s.devices, c.id.DeviceID)
	}
	s.removeLocked(c)
	c.closing = true
	s.mu.Unlock()
	if current && s.presence != nil {
		ctx, cancel := context.WithTimeout(context.Background(), authCheckLimit)
		defer cancel()
		if err := s.presence.Disconnected(ctx, c.id); err != nil {
			s.log.Warn("记录终端下线失败", "device_id", c.id.DeviceID, "err", err)
		}
	}
	s.log.Info("WebSocket 已断开", "user_id", c.id.UserID, "device_id", c.id.DeviceID)
}

// removeLocked 把 c 从用户的连接和打开的会话里移除。调用方持有 mu。
func (s *Server) removeLocked(c *Conn) {
	s.unwatchLocked(c)
	if m := s.users[c.id.UserID]; m != nil {
		delete(m, c)
		if len(m) == 0 {
			delete(s.users, c.id.UserID)
		}
	}
}

// Shutdown 停止接受新连接，已有连接写完排着的帧后以 1001 关闭（最多 closeGrace），等它们结束或 ctx 到期。用于 http.Server.RegisterOnShutdown。
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	for _, c := range s.devices {
		c.closeAfterLocked(websocket.StatusGoingAway, "server shutting down")
	}
	if s.orgTimer != nil {
		s.orgTimer.Stop()
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func okFrame(id int64, d any) []byte {
	return mustJSON(protocol.Response{T: protocol.FrameRes, ID: id, OK: true, D: mustJSON(d)})
}

func errFrame(id int64, e protocol.Error) []byte {
	return mustJSON(protocol.Response{T: protocol.FrameRes, ID: id, Err: &e})
}

func internalError() protocol.Error {
	return protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"}
}

// mustJSON 编码协议结构；这些结构都能编码，出错说明代码有误。
func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
