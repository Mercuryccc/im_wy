package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/coder/websocket"

	"im/server/internal/protocol"
)

// Conn 是一条已认证的连接。出站帧由 writeLoop 写出：先是 auth 响应，再按顺序写 out 队列。
type Conn struct {
	s       *Server
	ws      *websocket.Conn
	id      Identity
	cancel  context.CancelFunc // 强行断开：正在进行的读写都停下
	hello   []byte             // auth 响应；不排进 out，马上结束连接时也写出
	out     chan outFrame
	stop    chan struct{}       // 关闭后不再写 out 里的帧，只写 last
	ordered chan protocol.Frame // 等待按顺序处理的请求帧
	sem     chan struct{}       // 并发处理的请求帧名额

	// 以下由 Server.mu 保护。
	queued  int64    // out 里的帧和正在写的一帧共多少字节
	closing bool     // 已安排关闭：不再排新帧，也不再处理收到的请求
	ended   bool     // stop 已关闭
	last    outFrame // stop 关闭以后写的最后一帧，关闭以前写好
	watch   int64    // 用 conv.watch 打开的会话，0 表示没有
}

type outFrame struct {
	data   []byte
	code   websocket.StatusCode // 不为 0 时，写完前面的帧后以它关闭连接
	reason string
}

func newConn(s *Server, ws *websocket.Conn, id Identity, cancel context.CancelFunc) *Conn {
	return &Conn{s: s, ws: ws, id: id, cancel: cancel, out: make(chan outFrame, outQueue), stop: make(chan struct{}),
		ordered: make(chan protocol.Frame, orderedQueue), sem: make(chan struct{}, maxInflight)}
}

// Identity 返回连接的用户和终端。
func (c *Conn) Identity() Identity { return c.id }

// send 把帧排进写队列。
func (c *Conn) send(data []byte) {
	c.s.mu.Lock()
	c.pushLocked(data)
	c.s.mu.Unlock()
}

// pushLocked 把帧排进写队列；帧数满了，或者排着的已经超过 maxQueued 字节，说明客户端读得太慢，断开。
// 队列没超过时，单独一帧再大也放得进去。调用方持有 Server.mu。
func (c *Conn) pushLocked(data []byte) {
	if c.closing {
		return
	}
	if c.queued <= maxQueued {
		select {
		case c.out <- outFrame{data: data}:
			c.queued += int64(len(data))
			return
		default:
		}
	}
	c.s.log.Warn("WebSocket 写队列已满，断开", "user_id", c.id.UserID, "device_id", c.id.DeviceID, "frames", len(c.out), "bytes", c.queued)
	c.endLocked(nil, websocket.StatusInternalError, "send queue full")
}

// closeAfterLocked 在已排队的帧写完后以 code 关闭连接，最多再等 closeGrace。调用方持有 Server.mu。
func (c *Conn) closeAfterLocked(code websocket.StatusCode, reason string) {
	if c.closing {
		return
	}
	select {
	case c.out <- outFrame{code: code, reason: reason}:
		c.closing = true
		time.AfterFunc(c.s.grace, c.cancel)
	default:
		c.endLocked(nil, code, reason)
	}
}

// endLocked 马上结束连接：还没写的帧都丢掉（客户端重连后自己同步），写完正在写的一帧，再写 data（可以没有），
// 以 code 关闭；closeGrace 以后还没有关好就强行断开。调用方持有 Server.mu。
func (c *Conn) endLocked(data []byte, code websocket.StatusCode, reason string) {
	if c.ended {
		return
	}
	c.closing, c.ended = true, true
	c.last = outFrame{data: data, code: code, reason: reason}
	close(c.stop)
	for more := true; more; {
		select {
		case <-c.out:
		default:
			more = false
		}
	}
	time.AfterFunc(c.s.grace, c.cancel)
}

// leaving 报告连接是不是已经安排关闭。
func (c *Conn) leaving() bool {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	return c.closing
}

func (c *Conn) writeLoop(ctx context.Context) {
	ok := c.write(ctx, c.hello)
	for ok {
		select {
		case <-c.stop: // 先看 stop：两个都有时下面的 select 是随机挑的
			c.finish(ctx, c.last)
			return
		default:
		}
		select {
		case <-ctx.Done():
			return
		case <-c.stop:
		case f := <-c.out:
			if f.code != 0 {
				c.finish(ctx, f)
				return
			}
			ok = c.write(ctx, f.data)
			c.s.mu.Lock()
			c.queued -= int64(len(f.data))
			c.s.mu.Unlock()
		}
	}
}

// write 写一帧；写不出去时断开，返回 false。
func (c *Conn) write(ctx context.Context, data []byte) bool {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, data); err != nil {
		_ = c.ws.CloseNow()
		return false
	}
	return true
}

// finish 写最后一帧（可以没有内容），然后关闭连接。
func (c *Conn) finish(ctx context.Context, f outFrame) {
	if f.data == nil || c.write(ctx, f.data) {
		_ = c.ws.Close(f.code, f.reason)
	}
}

// dispatch 处理一个带 id 的请求帧：没登记的类型回 invalid_request；有序的帧排队，其余的并发处理。
// 名额或队列满时阻塞读循环，让客户端放慢。
func (c *Conn) dispatch(ctx context.Context, f protocol.Frame) {
	h, ok := c.s.handlers[f.T]
	switch {
	case !ok:
		c.send(errFrame(f.ID, protocol.Error{Code: protocol.CodeInvalidRequest, Msg: "不支持这种帧：" + f.T,
			Details: map[string]any{"t": "unsupported"}}))
	case h.ordered:
		select {
		case c.ordered <- f:
		case <-ctx.Done():
		}
	default:
		select {
		case c.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		c.s.wg.Add(1) // 读循环所在的 serve 还占着计数，这里加不会和 Wait 冲突
		go func() {
			defer c.s.wg.Done()
			defer func() { <-c.sem }()
			c.handle(ctx, h.fn, f)
		}()
	}
}

// orderedLoop 逐个处理有序的请求帧，连接结束时退出。
func (c *Conn) orderedLoop(ctx context.Context) {
	defer c.s.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-c.ordered:
			c.handle(ctx, c.s.handlers[f.T].fn, f)
		}
	}
}

// handle 调处理函数并回响应。处理不随连接断开取消：已写库的消息仍要推给其他成员。
// 排队期间已经下线的不再处理。
func (c *Conn) handle(ctx context.Context, fn Handler, f protocol.Frame) {
	if c.leaving() {
		return
	}
	hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
	defer cancel()
	d, err := c.safeCall(hctx, fn, f.D)
	if err == nil {
		c.send(okFrame(f.ID, d))
		return
	}
	var pe ProtocolError
	if errors.As(err, &pe) {
		c.send(errFrame(f.ID, pe.ProtocolError()))
		return
	}
	c.s.log.ErrorContext(ctx, "处理 WebSocket 请求出错", "t", f.T, "user_id", c.id.UserID, "err", err)
	c.send(errFrame(f.ID, internalError()))
}

// safeCall 调处理函数；处理函数 panic 时按内部错误回，不让整个进程退出。
func (c *Conn) safeCall(ctx context.Context, fn Handler, d json.RawMessage) (v any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = panicError{r}
		}
	}()
	return fn(ctx, c, d)
}

type panicError struct{ v any }

func (e panicError) Error() string { return "panic: " + jsonString(e.v) }

func jsonString(v any) string {
	if err, ok := v.(error); ok {
		return err.Error()
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// heartbeat 在收到 ping 时刷新在线状态；出错只记日志。
func (c *Conn) heartbeat(ctx context.Context) {
	if c.s.presence == nil {
		return
	}
	hctx, cancel := context.WithTimeout(ctx, authCheckLimit)
	defer cancel()
	if err := c.s.presence.Heartbeat(hctx, c.id); err != nil {
		c.s.log.WarnContext(ctx, "刷新在线状态失败", "device_id", c.id.DeviceID, "err", err)
	}
}

// ---- 推送 ----

// Push 把 t 类型、内容为 d 的帧推给这些用户的全部在线终端，except 不为 nil 时跳过这条连接
// （msg.send 不推给发送它的连接）。没有在线终端的用户跳过，不补发：客户端建连后自己同步。
// 返回推到了的用户数：至少有一条连接收到这一帧的。
func (s *Server) Push(userIDs []int64, t string, d any, except *Conn) int {
	data := mustJSON(protocol.Frame{T: t, D: mustJSON(d)})
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, uid := range userIDs {
		reached := false
		for c := range s.users[uid] {
			if c != except {
				c.pushLocked(data)
				reached = true
			}
		}
		if reached {
			n++
		}
	}
	return n
}

// PushOthers 把帧推给这个用户的其他在线终端，跳过 deviceID：在 HTTP 接口里改了本人状态时用。
func (s *Server) PushOthers(userID int64, deviceID, t string, d any) {
	data := mustJSON(protocol.Frame{T: t, D: mustJSON(d)})
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.users[userID] {
		if c.id.DeviceID != deviceID {
			c.pushLocked(data)
		}
	}
}

// PushAll 把帧推给全部在线终端。
func (s *Server) PushAll(t string, d any) {
	data := mustJSON(protocol.Frame{T: t, D: mustJSON(d)})
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.devices {
		c.pushLocked(data)
	}
}

// OnlineDevices 返回全部在线终端。
func (s *Server) OnlineDevices() []Identity {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Identity, 0, len(s.devices))
	for _, c := range s.devices {
		out = append(out, c.id)
	}
	return out
}

// PushDevices 把帧推给这些终端，不在线的跳过。
func (s *Server) PushDevices(deviceIDs []string, t string, d any) {
	if len(deviceIDs) == 0 {
		return
	}
	data := mustJSON(protocol.Frame{T: t, D: mustJSON(d)})
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range deviceIDs {
		if c := s.devices[id]; c != nil {
			c.pushLocked(data)
		}
	}
}

// Kick 推送 kicked 后以 4003 断开该终端的连接；终端不在线时什么也不做。实现 auth.Notifier。
func (s *Server) Kick(deviceID, reason, msg string) {
	s.CloseWith(deviceID, protocol.WSKickedEvent{Kind: protocol.EventKicked, Reason: reason, Msg: msg}, protocol.WSCloseKicked, "kicked")
}

// CloseWith 推送内容为 event 的 event.push，随后以 code 断开该终端的连接；终端不在线时什么也不做。
// 还没写给它的帧都丢掉，之后收到的请求也不再处理：对方读得慢时不能拖着不下线。
func (s *Server) CloseWith(deviceID string, event any, code int, reason string) {
	data := mustJSON(protocol.Frame{T: protocol.FrameEventPush, D: mustJSON(event)})
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.devices[deviceID]; c != nil {
		c.endLocked(data, websocket.StatusCode(code), reason)
	}
}

// Close 断开该终端的连接，不推送 kicked；没写完的帧同 CloseWith。实现 auth.Notifier。
func (s *Server) Close(deviceID string, code int, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.devices[deviceID]; c != nil {
		c.endLocked(nil, websocket.StatusCode(code), reason)
	}
}

// closeConn 断开这条连接（例如空闲超时）。
func (s *Server) closeConn(c *Conn, code websocket.StatusCode, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.endLocked(nil, code, reason)
}

// Online 返回该终端现在是否有连接。实现 auth.Notifier。
func (s *Server) Online(deviceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.devices[deviceID] != nil
}

// OrgChanged 在合并窗口结束时向全部在线终端推送一次 org_changed，窗口内的多次变化只推一次。实现 org.Notifier。
func (s *Server) OrgChanged(context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.orgTimer != nil || s.closed {
		return
	}
	s.orgTimer = time.AfterFunc(s.orgWindow, func() {
		s.mu.Lock()
		s.orgTimer = nil
		s.mu.Unlock()
		s.PushAll(protocol.FrameEventPush, protocol.OrgChangedEvent{Kind: protocol.EventOrgChanged})
	})
}

// Watch 记下这条连接当前打开的会话（conv.watch），新的替换旧的；0 表示不再看。断线后失效。
func (c *Conn) Watch(convID int64) {
	s := c.s
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unwatchLocked(c)
	if convID == 0 || c.closing {
		return
	}
	if s.watchers[convID] == nil {
		s.watchers[convID] = map[*Conn]bool{}
	}
	s.watchers[convID][c] = true
	c.watch = convID
}

func (s *Server) unwatchLocked(c *Conn) {
	if m := s.watchers[c.watch]; m != nil {
		delete(m, c)
		if len(m) == 0 {
			delete(s.watchers, c.watch)
		}
	}
	c.watch = 0
}

// PushWatchers 把 t 类型的帧推给打开了该会话的连接；d 由 build 按连接的用户生成，ok 为 false 时不推给这个用户。
// build 在持有网关的锁时调用，不能再调网关。
func (s *Server) PushWatchers(convID int64, t string, build func(userID int64) (d any, ok bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	frames := map[int64][]byte{}
	for c := range s.watchers[convID] {
		data, done := frames[c.id.UserID]
		if !done {
			if d, ok := build(c.id.UserID); ok {
				data = mustJSON(protocol.Frame{T: t, D: mustJSON(d)})
			}
			frames[c.id.UserID] = data
		}
		if data != nil {
			c.pushLocked(data)
		}
	}
}
