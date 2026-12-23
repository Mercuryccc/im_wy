package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"unicode/utf8"

	"im/server/internal/protocol"
)

// deviceNameMaxLen 是终端名称的最大字数（devices.name 的列宽）。
const deviceNameMaxLen = 64

// LoginResult 是登录成功的结果；浏览器端的刷新令牌由 HTTP 层放进 Cookie，不放响应体。
type LoginResult struct {
	protocol.AuthLoginResponse
}

// Login 是 POST /api/v1/auth/login。
//
// 顺序：参数 → 允许的网段 → 密码（含锁定）→ 注册申请 → 停用 → 远程擦除 → 终端数上限 → 建会话。
// 先校验密码再提示停用、终端擦除和上限，不向不知道密码的人透露账号状态。
func (s *Service) Login(ctx context.Context, req protocol.AuthLoginRequest, ip string) (*LoginResult, error) {
	fields := map[string]string{}
	if req.Username == "" {
		fields["username"] = "required"
	}
	if req.Password == "" {
		fields["password"] = "required"
	}
	class := deviceClass(req.Device.Platform)
	if class == "" {
		fields["device.platform"] = "invalid"
	}
	if utf8.RuneCountInString(req.Device.Name) > deviceNameMaxLen {
		fields["device.name"] = "too_long"
	}
	if len(fields) > 0 {
		return nil, invalidRequest(fields)
	}
	st, err := s.loginSettings(ctx)
	if err != nil {
		return nil, err
	}
	if !IPAllowed(st.IPAllowlist, ip) {
		s.audit.Record(ctx, AuditEntry{Action: "auth.login_failed", Target: req.Username, IP: ip,
			Detail: map[string]any{"code": protocol.CodeIPNotAllowed}})
		return nil, newError(http.StatusForbidden, protocol.CodeIPNotAllowed, "当前网络不允许登录，请在单位内网的指定网段使用", nil)
	}

	u, err := s.store.UserByUsername(ctx, req.Username)
	switch {
	case errors.Is(err, ErrNotFound) || (err == nil && u.Username != req.Username):
		// 没有账号（工号只差大小写也算没有）：可能是还不能登录的注册申请。
		e, err := s.loginWithoutAccount(ctx, req, st.Password, ip)
		if err != nil {
			return nil, err
		}
		s.audit.Record(ctx, AuditEntry{Action: "auth.login_failed", Target: req.Username, IP: ip,
			Detail: map[string]any{"code": e.Body.Code}})
		return nil, e
	case err != nil:
		return nil, err
	}

	var res *LoginResult
	var fail *Error
	var kicks []kicked
	err = s.store.InTx(ctx, func(tx Store) error {
		u, err := tx.LockUser(ctx, u.ID)
		if err != nil {
			return err
		}
		if fail, err = s.checkUserPassword(ctx, tx, u, u.PasswordHash, req.Password, wrongLogin, st.Password, ip); fail != nil || err != nil {
			return err // 密码错误时提交，留下失败计数
		}
		if u.Status != userActive {
			fail = newError(http.StatusForbidden, protocol.CodeAuthAccountDisabled, "账号已被停用，如有疑问请联系管理员", nil)
			return nil
		}
		res, kicks, fail, err = s.openSession(ctx, tx, u, req.Device, class, st, ip)
		return err
	})
	if err != nil {
		return nil, err
	}
	if fail != nil {
		s.audit.Record(ctx, AuditEntry{Action: "auth.login_failed", ActorID: u.ID, Target: req.Username, IP: ip,
			Detail: map[string]any{"code": fail.Body.Code}})
		return nil, fail
	}
	s.notifyKicked(ctx, kicks, ip)
	s.audit.Record(ctx, AuditEntry{Action: "auth.login", ActorID: u.ID, Target: res.DeviceID, IP: ip,
		Detail: map[string]any{"platform": req.Device.Platform}})
	return res, nil
}

// loginWithoutAccount 处理没有账号的工号：注册申请审核中或被退回时，用申请时设置的密码校验后返回原因；
// 工号不存在时与密码错误的结果相同。总是返回 *Error。
func (s *Service) loginWithoutAccount(ctx context.Context, req protocol.AuthLoginRequest, p protocol.AdminPasswordPolicy, ip string) (*Error, error) {
	reg, err := s.store.RegistrationByUsername(ctx, req.Username)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	want := ""
	if err == nil && reg.Username == req.Username && reg.Status != protocol.AuthRegStatusApproved {
		want = reg.PasswordHash
	}
	if e, err := s.checkOtherPassword(ctx, req.Username, want, req.Password, wrongLogin, p, ip); e != nil || err != nil {
		return e, err
	}
	if reg.Status == protocol.AuthRegStatusPending {
		return newError(http.StatusForbidden, protocol.CodeAuthRegistrationPending,
			fmt.Sprintf("工号 %s 的注册申请还在审核中，审核通过后才能登录。", req.Username), nil), nil
	}
	return newError(http.StatusForbidden, protocol.CodeAuthRegistrationRejected,
		fmt.Sprintf("工号 %s 的注册申请被退回：%s", req.Username, reg.RejectReason),
		protocol.AuthRejectedDetails{Reason: reg.RejectReason}), nil
}

// openSession 在登录事务里检查远程擦除和终端数上限，沿用或新建设备，挤掉超限的同类终端，建会话。
func (s *Service) openSession(ctx context.Context, tx Store, u User, dev protocol.AuthLoginDevice, class string,
	st protocol.AdminLoginSettings, ip string) (*LoginResult, []kicked, *Error, error) {
	now := s.now()
	// 沿用设备 ID：属于同一账号、同一终端类型时沿用，否则新建。已被远程擦除的设备不论属于谁都拒绝：那台机器上要先清数据。
	deviceID := ""
	if dev.ID != "" {
		d, err := tx.Device(ctx, dev.ID)
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return nil, nil, nil, err
		case d.WipePending:
			fail, err := s.wipedDevice(ctx, tx, d.ID)
			return nil, nil, fail, err
		case d.UserID == u.ID && d.Platform == dev.Platform:
			deviceID = d.ID
		}
	}

	active, err := tx.ActiveSessions(ctx, u.ID, now)
	if err != nil {
		return nil, nil, nil, err
	}
	// 同类的其他终端，按最早一次登录排序；同一设备重新登录不占新名额。
	others := map[string]ActiveSession{}
	for _, a := range active {
		if a.DeviceID == deviceID || deviceClass(a.Platform) != class {
			continue
		}
		if o, ok := others[a.DeviceID]; !ok || a.LoggedInAt.Before(o.LoggedInAt) {
			others[a.DeviceID] = a
		}
	}
	limit := deviceLimit(st.DeviceLimits, class)
	var evict []string
	if len(others)+1 > limit {
		if st.OnExceed == protocol.AuthOnExceedReject {
			return nil, nil, newError(http.StatusForbidden, protocol.CodeAuthDeviceLimitReached,
				"你的账号已在另一台同类设备上登录，请先在那台设备上退出，或联系管理员",
				protocol.AuthDeviceLimitDetails{DeviceClass: class, Max: limit}), nil
		}
		list := make([]ActiveSession, 0, len(others))
		for _, a := range others {
			list = append(list, a)
		}
		sort.Slice(list, func(i, j int) bool {
			if !list[i].LoggedInAt.Equal(list[j].LoggedInAt) {
				return list[i].LoggedInAt.Before(list[j].LoggedInAt)
			}
			return list[i].DeviceID < list[j].DeviceID
		})
		for _, a := range list[:len(others)+1-limit] {
			evict = append(evict, a.DeviceID)
		}
	}
	kicks, err := s.revokeActive(ctx, tx, u.ID, protocol.WSKickSamePlatformLogin, func(a ActiveSession) bool {
		for _, id := range evict {
			if a.DeviceID == id {
				return true
			}
		}
		return false
	})
	if err != nil {
		return nil, nil, nil, err
	}

	if deviceID == "" {
		deviceID = newDeviceID()
		if err := tx.CreateDevice(ctx, Device{ID: deviceID, UserID: u.ID, Platform: dev.Platform, Name: dev.Name, IP: ip}, now); err != nil {
			return nil, nil, nil, err
		}
	} else {
		// 同一设备重新登录：旧会话作废，不推送 kicked（是同一台机器）。
		if _, err := s.revokeActive(ctx, tx, u.ID, revokeRelogin, func(a ActiveSession) bool { return a.DeviceID == deviceID }); err != nil {
			return nil, nil, nil, err
		}
		if err := tx.SetDeviceLogin(ctx, deviceID, dev.Name, ip, now); err != nil {
			return nil, nil, nil, err
		}
	}

	sid := newSessionID()
	access, aHash := newAccessToken()
	refresh, rHash := newRefreshToken(sid)
	if err := tx.CreateSession(ctx, NewSession{ID: sid, DeviceID: deviceID, UserID: u.ID, RefreshHash: rHash,
		ExpiresAt: now.Add(refreshTTL), AccessHash: aHash, AccessExpiresAt: now.Add(accessTTL), CreatedAt: now}); err != nil {
		return nil, nil, nil, err
	}
	if err := tx.SetUserLoggedIn(ctx, u.ID, now); err != nil {
		return nil, nil, nil, err
	}
	return &LoginResult{protocol.AuthLoginResponse{
		AccessToken:        access,
		AccessExpiresIn:    int(accessTTL.Seconds()),
		RefreshToken:       refresh,
		RefreshExpiresIn:   int(refreshTTL.Seconds()),
		DeviceID:           deviceID,
		MustChangePassword: u.MustChangePassword,
		User:               protocol.AuthUser{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName},
	}}, kicks, nil, nil
}

// deviceLimit 返回一类终端的上限；设置里没有这一类时按 1。
func deviceLimit(limits []protocol.AuthDeviceLimit, class string) int {
	for _, l := range limits {
		if l.Class == class && l.Max > 0 {
			return l.Max
		}
	}
	return 1
}

// IPAllowed 判断来源 IP 是否在允许登录的网段里；名单为空表示不限制。名单里写错的条目不匹配任何地址。
func IPAllowed(allowlist []string, ip string) bool {
	if len(allowlist) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, entry := range allowlist {
		entry = strings.TrimSpace(entry)
		if strings.Contains(entry, "/") {
			if p, err := netip.ParsePrefix(entry); err == nil && p.Masked().Contains(addr) {
				return true
			}
			continue
		}
		if a, err := netip.ParseAddr(entry); err == nil && a.Unmap() == addr {
			return true
		}
	}
	return false
}

// RefreshRequest 是一次刷新：浏览器端的令牌来自 Cookie，没有设备 ID。
type RefreshRequest struct {
	Token    string
	DeviceID string
	Web      bool
}

// Refresh 是 POST /api/v1/auth/refresh：刷新令牌一次性使用，换发新的访问令牌和刷新令牌，到期时间从现在起 30 天。
// 旧的访问令牌同时失效。已换发过的旧刷新令牌再次出现时，吊销该终端的整个会话并以 4001 断开它的连接。
func (s *Service) Refresh(ctx context.Context, req RefreshRequest, ip string) (*protocol.AuthRefreshResponse, error) {
	if !req.Web && req.DeviceID != "" && req.Token != "" {
		// 终端已被远程擦除时，即使会话已被吊销也要告诉它，让它清掉本地数据。
		d, err := s.store.Device(ctx, req.DeviceID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if err == nil && d.WipePending {
			return nil, errOr(s.wipedDevice(ctx, s.store, d.ID))
		}
	}
	sid, hash, ok := parseRefreshToken(req.Token)
	if !ok {
		return nil, errUnauthorized()
	}
	var resp *protocol.AuthRefreshResponse
	var reused *Session
	var fail *Error
	err := s.store.InTx(ctx, func(tx Store) error {
		now := s.now()
		sess, err := tx.LockSession(ctx, sid)
		if errors.Is(err, ErrNotFound) {
			fail = errUnauthorized()
			return nil
		}
		if err != nil {
			return err
		}
		switch {
		case sess.Revoked || !now.Before(sess.ExpiresAt):
			fail = errUnauthorized()
			return nil
		case !bytes.Equal(sess.RefreshHash, hash):
			fail, reused = errUnauthorized(), &sess
			return tx.RevokeSession(ctx, sess.ID, now, revokeRefreshReused)
		case !req.Web && req.DeviceID != sess.DeviceID:
			fail = errUnauthorized()
			return nil
		}
		u, err := tx.UserByID(ctx, sess.UserID)
		if err != nil {
			return err
		}
		if u.Status != userActive {
			fail = errUnauthorized()
			return tx.RevokeSession(ctx, sess.ID, now, revokeUserDisabled)
		}
		access, aHash := newAccessToken()
		refresh, rHash := newRefreshToken(sess.ID)
		if err := tx.RotateSession(ctx, sess.ID, rHash, now.Add(refreshTTL), aHash, now.Add(accessTTL), now); err != nil {
			return err
		}
		resp = &protocol.AuthRefreshResponse{AccessToken: access, AccessExpiresIn: int(accessTTL.Seconds()),
			RefreshToken: refresh, RefreshExpiresIn: int(refreshTTL.Seconds())}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if reused != nil {
		s.notifier.Close(reused.DeviceID, protocol.WSCloseUnauthenticated, "refresh token reused")
		s.audit.Record(ctx, AuditEntry{Action: "auth.refresh_reused", ActorID: reused.UserID, Target: reused.DeviceID, IP: ip})
	}
	if fail != nil {
		return nil, fail
	}
	return resp, nil
}

// Logout 是 POST /api/v1/auth/logout：吊销本终端的会话，以 1000 断开本终端的连接。
// 令牌无效时什么都不做（接口照样返回 204）；访问令牌过期但会话还有效时也吊销，免得退出后刷新令牌仍然可用。
func (s *Service) Logout(ctx context.Context, token, ip string) error {
	hash := accessHash(token)
	if hash == nil {
		return nil
	}
	as, err := s.store.SessionByAccess(ctx, hash)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if as.Revoked || !s.now().Before(as.ExpiresAt) {
		return nil
	}
	if err := s.store.RevokeSession(ctx, as.SessionID, s.now(), revokeLogout); err != nil {
		return err
	}
	s.notifier.Close(as.DeviceID, wsCloseNormal, "logout")
	s.audit.Record(ctx, AuditEntry{Action: "auth.logout", ActorID: as.UserID, Target: as.DeviceID, IP: ip})
	return nil
}
