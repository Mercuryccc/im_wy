package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/coder/websocket"

	"im/server/internal/protocol"
)

// Conn 是一条已认证的连接。出站帧都经 out 队列由 writeLoop 按顺序写出。
type Conn struct {
	s       *Server
	ws      *websocket.Conn
	id      Identity
	out     chan outFrame
	ordered chan protocol.Frame // 等待按顺序处理的请求帧
	sem     chan struct{}       // 并发处理的请求帧名额
	closing bool                // 已安排关闭，不再排新帧；由 Server.mu 保护
	watch   int64               // 用 conv.watch 打开的会话，0 表示没有；由 Server.mu 保护
}

type outFrame struct {
	data   []byte
	code   websocket.StatusCode // 不为 0 时，写完前面的帧后以它关闭连接
	reason string
}

func newConn(s *Server, ws *websocket.Conn, id Identity) *Conn {
	return &Conn{s: s, ws: ws, id: id, out: make(chan outFrame, outQueue),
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

// pushLocked 把帧排进写队列；队列满说明客户端读得太慢，断开。调用方持有 Server.mu。
func (c *Conn) pushLocked(data []byte) {
	if c.closing {
		return
	}
	select {
	case c.out <- outFrame{data: data}:
	default:
		c.closing = true
		c.s.log.Warn("WebSocket 写队列已满，断开", "user_id", c.id.UserID, "device_id", c.id.DeviceID)
		go func() { _ = c.ws.Close(websocket.StatusInternalError, "send queue full") }()
	}
}

// closeAfterLocked 在已排队的帧写完后以 code 关闭连接。调用方持有 Server.mu。
func (c *Conn) closeAfterLocked(code websocket.StatusCode, reason string) {
	if c.closing {
		return
	}
	c.closing = true
	select {
	case c.out <- outFrame{code: code, reason: reason}:
	default:
		go func() { _ = c.ws.Close(code, reason) }()
	}
}

func (c *Conn) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-c.out:
			if f.data != nil {
				wctx, cancel := context.WithTimeout(ctx, writeTimeout)
				err := c.ws.Write(wctx, websocket.MessageText, f.data)
				cancel()
				if err != nil {
					_ = c.ws.CloseNow()
					return
				}
			}
			if f.code != 0 {
				_ = c.ws.Close(f.code, f.reason)
				return
			}
		}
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
func (c *Conn) handle(ctx context.Context, fn Handler, f protocol.Frame) {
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

// pushAll 把帧推给全部在线终端。
func (s *Server) pushAll(t string, d any) {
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
	data := mustJSON(protocol.Frame{T: protocol.FrameEventPush,
		D: mustJSON(protocol.WSKickedEvent{Kind: protocol.EventKicked, Reason: reason, Msg: msg})})
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.devices[deviceID]; c != nil {
		c.pushLocked(data)
		c.closeAfterLocked(protocol.WSCloseKicked, "kicked")
	}
}

// Close 断开该终端的连接，不推送 kicked。实现 auth.Notifier。
func (s *Server) Close(deviceID string, code int, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.devices[deviceID]; c != nil {
		c.closeAfterLocked(websocket.StatusCode(code), reason)
	}
}

// closeConn 断开这条连接（例如空闲超时）。
func (s *Server) closeConn(c *Conn, code websocket.StatusCode, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.closeAfterLocked(code, reason)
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
		s.pushAll(protocol.FrameEventPush, protocol.OrgChangedEvent{Kind: protocol.EventOrgChanged})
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
