package auth

import (
	"context"
	"errors"
)

// WebSocket 建连（docs/api/ws.md「auth」）用到的校验和终端记录，由网关调用。

// AuthenticateDevice 校验 auth 帧的令牌和设备 ID：
//   - 令牌是这台终端的，而它已被远程擦除，返回 device_wiped（下达擦除时会话已经吊销，照样认这个令牌，让它清掉本地数据）；
//     只有设备 ID 对得上的不算：同事也看得到设备 ID，不能替它把擦除进度改成已送达；
//   - 令牌无效、过期、已被吊销，或与 deviceID 不是同一个终端，返回 unauthorized；
//   - 账号必须先改密，返回 password_change_required。
func (s *Service) AuthenticateDevice(ctx context.Context, token, deviceID string) (Principal, error) {
	if hash := accessHash(token); hash != nil {
		as, err := s.store.SessionByAccess(ctx, hash)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return Principal{}, err
		}
		if err == nil && as.WipePending && as.DeviceID == deviceID {
			return Principal{}, errOr(s.wipedDevice(ctx, s.store, deviceID))
		}
	}
	p, err := s.Authenticate(ctx, token)
	if err != nil {
		return Principal{}, err
	}
	if p.DeviceID != deviceID {
		return Principal{}, errUnauthorized()
	}
	if p.MustChangePassword {
		return Principal{}, errPasswordChangeRequired()
	}
	return p, nil
}

// wipedDevice 返回给已被远程擦除的终端的错误，并记下指令已经送达（终端收到后清掉本地数据）。
func (s *Service) wipedDevice(ctx context.Context, store Store, deviceID string) (*Error, error) {
	if err := store.SetWipeDelivered(ctx, deviceID, s.now()); err != nil {
		return nil, err
	}
	return errDeviceWiped(deviceID), nil
}

// DeviceConnected 记下终端建连时上报的客户端版本和来源 IP，最近在线时间为现在（终端列表显示）。
func (s *Service) DeviceConnected(ctx context.Context, deviceID, clientVersion, ip string) error {
	return s.store.SetDeviceConnected(ctx, deviceID, clientVersion, ip, s.now())
}

// DeviceSeen 把终端的最近在线时间记为现在；连接断开时调用。
func (s *Service) DeviceSeen(ctx context.Context, deviceID string) error {
	return s.store.SetDeviceSeen(ctx, deviceID, s.now())
}
