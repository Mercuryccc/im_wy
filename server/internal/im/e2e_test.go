package im

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"im/server/internal/gateway"
	"im/server/internal/protocol"
)

func init() { gin.SetMode(gin.TestMode) }

// tokenAuth：令牌就是用户 ID。
type tokenAuth struct{}

func (tokenAuth) Authenticate(_ context.Context, req protocol.WSAuthRequest, _ gateway.Peer) (gateway.Identity, error) {
	uid, _ := strconv.ParseInt(req.Token, 10, 64)
	return gateway.Identity{UserID: uid, DeviceID: req.DeviceID}, nil
}

func wsLogin(t *testing.T, url, token, device string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, url, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	wsWrite(t, ws, `{"t":"auth","id":1,"d":{"token":"`+token+`","device_id":"`+device+`","client_version":"1.0.0"}}`)
	if f := wsRead(t, ws); f.T != protocol.FrameRes {
		t.Fatalf("auth got %+v", f)
	}
	return ws
}

func wsWrite(t *testing.T, ws *websocket.Conn, s string) {
	t.Helper()
	if err := ws.Write(context.Background(), websocket.MessageText, []byte(s)); err != nil {
		t.Fatal(err)
	}
}

func wsRead(t *testing.T, ws *websocket.Conn) protocol.Frame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var f protocol.Frame
	_ = json.Unmarshal(data, &f)
	return f
}

// 验收：推送到达全部成员的在线终端，含发送者的其他终端，不含发出这条消息的连接。
func TestSendPushThroughGateway(t *testing.T) {
	e := newSendEnv(t)
	gw := gateway.New(gateway.Config{Auth: tokenAuth{}})
	e.svc.pusher = gw
	e.svc.Register(gw)
	r := gin.New()
	gw.Register(r)
	hs := httptest.NewServer(r)
	defer hs.Close()
	url := "ws" + strings.TrimPrefix(hs.URL, "http") + "/ws"
	conv := newGroup(t, e.svc.store, 1, 2)

	a := wsLogin(t, url, "1", "a")
	b := wsLogin(t, url, "1", "b")
	c := wsLogin(t, url, "2", "c")
	wsWrite(t, a, `{"t":"msg.send","id":7,"d":{"id":"`+testID(1).String()+`","conv_id":`+strconv.FormatInt(conv, 10)+
		`,"kind":"text","content":{"text":"你好"}}}`)
	if f := wsRead(t, a); f.T != protocol.FrameRes || f.ID != 7 {
		t.Fatalf("sender got %+v", f)
	}
	for _, ws := range []*websocket.Conn{b, c} {
		f := wsRead(t, ws)
		var m protocol.Message
		_ = json.Unmarshal(f.D, &m)
		if f.T != protocol.FrameMsgPush || m.Seq != 1 || m.ID != testID(1).String() || m.SenderID != 1 {
			t.Errorf("push = %s %s", f.T, f.D)
		}
	}
	wsWrite(t, a, `{"t":"ping"}`) // 发送的连接下一帧就是 pong，没有 msg.push
	if f := wsRead(t, a); f.T != protocol.FramePong {
		t.Errorf("sender got %+v", f)
	}
	_ = gw.Shutdown(context.Background())
}
