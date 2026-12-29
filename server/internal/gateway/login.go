package gateway

import (
	"context"
	"errors"
	"time"

	"im/server/internal/auth"
	"im/server/internal/client"
	"im/server/internal/protocol"
)

// Login 实现 Authenticator 和 Presence：令牌和设备交给账号模块校验，最低版本按发布清单检查；
// 在线状态写 Redis，终端的客户端版本、来源 IP、名称和最近在线时间写回终端表（终端列表显示）。
type Login struct {
	Sessions  Sessions  // *auth.Service
	Versions  Versions  // *client.Release
	Presences Presences // *kv.Presences
	// OnConnected 不为 nil 时，在终端认证成功、记好在线状态后调用（降级模式的证书和地址表）。
	OnConnected func(ctx context.Context, id Identity, req protocol.WSAuthRequest)
	Now         func() time.Time
}

// Sessions 是账号模块提供的令牌校验和终端记录。
type Sessions interface {
	AuthenticateDevice(ctx context.Context, token, deviceID string) (auth.Principal, error)
	DeviceConnected(ctx context.Context, deviceID, clientVersion, ip, name string) error
	DeviceSeen(ctx context.Context, deviceID string) error
}

// Versions 检查客户端是否低于最低版本。
type Versions interface {
	UpgradeRequired(platform, version, base string) *protocol.Error
}

// Presences 是 Redis 里的在线终端记录。
type Presences interface {
	Connect(ctx context.Context, userID int64, deviceID string, now time.Time) error
	Heartbeat(ctx context.Context, userID int64, deviceID string, now time.Time) error
	Disconnect(ctx context.Context, userID int64, deviceID string) error
}

func (l *Login) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Authenticate 实现 Authenticator（docs/api/ws.md「auth」的错误码和关闭码）。先校验令牌，再看版本：
// 最低版本按令牌所属终端的类型取，不信客户端自报。
func (l *Login) Authenticate(ctx context.Context, req protocol.WSAuthRequest, peer Peer) (Identity, error) {
	p, err := l.Sessions.AuthenticateDevice(ctx, req.Token, req.DeviceID)
	if err != nil {
		var ae *auth.Error
		if !errors.As(err, &ae) {
			return Identity{}, err
		}
		code := protocol.WSCloseUnauthenticated
		if ae.Body.Code == protocol.CodeAdminDeviceWiped {
			code = protocol.WSCloseKicked
		}
		return Identity{}, &AuthError{Err: ae.Body, Close: code}
	}
	if !client.ValidVersion(req.ClientVersion) {
		reason := "invalid"
		if req.ClientVersion == "" {
			reason = "required"
		}
		return Identity{}, &AuthError{Close: protocol.WSCloseUnauthenticated, Err: protocol.Error{
			Code: protocol.CodeInvalidRequest, Msg: "请求参数不对",
			Details: map[string]any{"fields": map[string]string{"client_version": reason}}}}
	}
	if e := l.Versions.UpgradeRequired(p.Platform, req.ClientVersion, peer.Base); e != nil {
		return Identity{}, &AuthError{Err: *e, Close: protocol.WSCloseUpgradeRequired}
	}
	return Identity{UserID: p.UserID, DeviceID: p.DeviceID, Platform: p.Platform}, nil
}

// Connected 实现 Presence。
func (l *Login) Connected(ctx context.Context, id Identity, req protocol.WSAuthRequest, peer Peer) error {
	err := errors.Join(l.Presences.Connect(ctx, id.UserID, id.DeviceID, l.now()),
		l.Sessions.DeviceConnected(ctx, id.DeviceID, req.ClientVersion, peer.IP, req.DeviceName))
	if l.OnConnected != nil {
		l.OnConnected(ctx, id, req)
	}
	return err
}

// Heartbeat 实现 Presence：给 Redis 里的在线记录续期（丢了就重建）。
func (l *Login) Heartbeat(ctx context.Context, id Identity) error {
	return l.Presences.Heartbeat(ctx, id.UserID, id.DeviceID, l.now())
}

// Disconnected 实现 Presence。
func (l *Login) Disconnected(ctx context.Context, id Identity) error {
	return errors.Join(l.Presences.Disconnect(ctx, id.UserID, id.DeviceID), l.Sessions.DeviceSeen(ctx, id.DeviceID))
}
