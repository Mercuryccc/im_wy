package auth

import (
	"context"
	"errors"
	"strings"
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

// pendingWipes 从本机存着的设备 ID 里挑出已下达远程擦除的，次序不变。换过账号登录的电脑存着几个，哪个被擦除都要先清数据。
func pendingWipes(ctx context.Context, store Store, ids []string) ([]Device, error) {
	var out []Device
	for _, id := range ids {
		if id == "" {
			continue
		}
		d, err := store.Device(ctx, id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if err == nil && d.WipePending {
			out = append(out, d)
		}
	}
	return out, nil
}

// refuseWiped 返回给存着这些设备 ID 的终端的错误。只有 userID 自己的才记成送达：设备 ID 不保密，别人带着它来说明不了那台机器收到了；
// 别人的放在错误里，由调用方提交后用 recordWiped 写日志。
func (s *Service) refuseWiped(ctx context.Context, store Store, userID int64, list []Device) (*Error, error) {
	e := errDeviceWiped(list[0].ID)
	for _, d := range list {
		if d.UserID != userID {
			e.wipedOthers = append(e.wipedOthers, d)
		} else if _, err := s.wipedDevice(ctx, store, d.ID); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// wipedDevice 返回给已被远程擦除的终端的错误，并记下指令已经送达（终端收到后清掉本地数据）。
func (s *Service) wipedDevice(ctx context.Context, store Store, deviceID string) (*Error, error) {
	if err := store.SetWipeDelivered(ctx, deviceID, s.now()); err != nil {
		return nil, err
	}
	return errDeviceWiped(deviceID), nil
}

// DeviceConnected 记下终端建连时上报的客户端版本、来源 IP 和终端名称，最近在线时间为现在（终端列表显示）。
// 名称太长的截短，没有上报的不改。
func (s *Service) DeviceConnected(ctx context.Context, deviceID, clientVersion, ip, name string) error {
	r := []rune(strings.TrimSpace(name))
	return s.store.SetDeviceConnected(ctx, deviceID, clientVersion, ip, string(r[:min(len(r), deviceNameMaxLen)]), s.now())
}

// DeviceSeen 把终端的最近在线时间记为现在；连接断开时调用。
func (s *Service) DeviceSeen(ctx context.Context, deviceID string) error {
	return s.store.SetDeviceSeen(ctx, deviceID, s.now())
}
