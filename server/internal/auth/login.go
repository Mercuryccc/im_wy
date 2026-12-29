package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"unicode/utf8"

	"im/server/internal/db"
	"im/server/internal/iprange"
	"im/server/internal/protocol"
)

// deviceNameMaxLen 是终端名称的最大字数（devices.name 的列宽）。
const deviceNameMaxLen = 64

// LoginResult 是登录成功的结果；浏览器端的刷新令牌由 HTTP 层放进 Cookie，不放响应体。
type LoginResult struct {
	protocol.AuthLoginResponse
	SSO SSOCookie // 浏览器端同时建立的单点登录会话
}

// Login 是 POST /api/v1/auth/login。
//
// 顺序：参数 → 允许的网段 → 密码（含锁定）→ 注册申请 → 远程擦除 → 停用 → 终端数上限 → 建会话。
// 先校验密码再提示停用、终端擦除和上限，不向不知道密码的人透露账号状态。
// ssoCookie 是浏览器带来的 im_sso。
func (s *Service) Login(ctx context.Context, req protocol.AuthLoginRequest, ip, ssoCookie string) (*LoginResult, error) {
	fields := map[string]string{}
	if reason := CheckGivenUsername(req.Username); reason != "" {
		fields["username"] = reason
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
	if len(req.Device.OtherIDs) > protocol.AuthOtherDevicesMax {
		fields["device.other_ids"] = "too_many"
	}
	if len(fields) > 0 {
		return nil, invalidRequest(fields)
	}
	st, err := s.loginSettings(ctx)
	if err != nil {
		return nil, err
	}
	var res *LoginResult
	var kicks []kicked
	u, fail, err := s.signIn(ctx, req.Username, req.Password, ip, append([]string{req.Device.ID}, req.Device.OtherIDs...), st, func(tx Store, u User) (fail *Error, err error) {
		res, kicks, fail, err = s.openSession(ctx, tx, u, req.Device, class, st, ip, ssoCookie)
		return fail, err
	})
	if err != nil {
		return nil, err
	}
	if fail != nil {
		s.recordFailed(ctx, req.Username, u, fail, ip)
		s.recordWiped(ctx, u, fail, ip)
		s.recordLocked(ctx, u, fail, ip)
		return nil, fail
	}
	s.notifyKicked(ctx, kicks, ip)
	s.record(ctx, "auth.login", u, ip, "在"+PlatformLabels[req.Device.Platform]+"终端登录", map[string]any{"platform": req.Device.Platform, "device_id": res.DeviceID})
	return res, nil
}

// VerifyLogin 为统一登录页校验工号和密码，规则和 Login 相同（允许的网段、锁定、注册申请、停用），失败次数一起算。
// 通过后在同一个事务里调 then，这时账号的行锁着。登录成功和失败的操作日志由调用方写；
// 返回的 User 是这个工号的账号，没有时为零值，失败时也返回。
func (s *Service) VerifyLogin(ctx context.Context, username, password, ip string, then func(q *db.Queries, u User) error) (User, error) {
	fields := map[string]string{}
	if reason := CheckGivenUsername(username); reason != "" {
		fields["username"] = reason
	}
	if password == "" {
		fields["password"] = "required"
	}
	if len(fields) > 0 {
		return User{}, invalidRequest(fields)
	}
	st, err := s.loginSettings(ctx)
	if err != nil {
		return User{}, err
	}
	u, fail, err := s.signIn(ctx, username, password, ip, nil, st, func(tx Store, u User) (*Error, error) {
		return nil, then(tx.(*MySQLStore).q, u)
	})
	if fail != nil {
		s.recordLocked(ctx, u, fail, ip)
	}
	return u, errOr(fail, err)
}

// signIn 是登录和统一登录页共用的检查：允许的网段 → 密码（含锁定）→ 注册申请 → 远程擦除 → 停用，都通过后在同一个事务里调 then。
// 密码错误和 then 返回 *Error 时照样提交，留下失败计数。devices 是登录请求带来的设备 ID，自己的在最前面，统一登录页没有。
func (s *Service) signIn(ctx context.Context, username, password, ip string, devices []string, st protocol.AdminLoginSettings,
	then func(tx Store, u User) (*Error, error)) (User, *Error, error) {
	if !IPAllowed(st.IPAllowlist, ip) {
		return User{}, newError(http.StatusForbidden, protocol.CodeIPNotAllowed, "当前网络不允许登录，请在单位内网的指定网段使用", nil), nil
	}
	u, err := s.store.UserByUsername(ctx, username)
	switch {
	case errors.Is(err, ErrNotFound) || (err == nil && u.Username != username):
		// 没有账号（工号只差大小写也算没有）：可能是还不能登录的注册申请。
		fail, err := s.loginWithoutAccount(ctx, username, password, st.Password, ip)
		return User{}, fail, err
	case err != nil:
		return User{}, nil, err
	}
	var fail *Error
	err = s.store.InTx(ctx, func(tx Store) error {
		u, err := tx.LockUser(ctx, u.ID)
		if err != nil {
			return err
		}
		if fail, err = s.checkUserPassword(ctx, tx, u, u.PasswordHash, password, wrongLogin, st.Password, ip); fail != nil || err != nil {
			return err // 密码错误时提交，留下失败计数
		}
		if fail, err = s.checkWiped(ctx, tx, u, devices, ip); fail != nil || err != nil {
			return err
		}
		if u.Status != userActive {
			fail = newError(http.StatusForbidden, protocol.CodeAuthAccountDisabled, "账号已被停用，如有疑问请联系管理员", nil)
			return nil
		}
		fail, err = then(tx, u)
		return err
	})
	if err != nil {
		return User{}, nil, err
	}
	return u, fail, nil
}

// checkWiped 拒绝带着已被远程擦除的设备 ID 登录，不论它属于谁、账号有没有停用：那台机器上要先清数据。
// 他自己在那台机器上的会话一起吊销：清完令牌就没了，留着会占终端数。
func (s *Service) checkWiped(ctx context.Context, tx Store, u User, devices []string, ip string) (*Error, error) {
	list, err := pendingWipes(ctx, tx, devices)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	active, err := tx.ActiveSessions(ctx, u.ID, s.now())
	if err != nil {
		return nil, err
	}
	for _, a := range active {
		if slices.Contains(devices, a.DeviceID) {
			if err := s.endSession(ctx, tx, Session{ID: a.SessionID, DeviceID: a.DeviceID, UserID: u.ID}, protocol.CARevokeDeviceWiped, ip); err != nil {
				return nil, err
			}
		}
	}
	e, err := s.refuseWiped(ctx, tx, u.ID, list)
	if err != nil {
		return nil, err
	}
	for _, id := range devices { // 退出过的没有会话，所以按设备 ID 找
		d, err := tx.Device(ctx, id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if err == nil && d.UserID == u.ID {
			e.wipedOn = d.ID
			break
		}
	}
	return e, nil
}

// loginWithoutAccount 处理没有账号的工号：注册申请审核中或被退回时，用申请时设置的密码校验后返回原因；
// 工号不存在时与密码错误的结果相同。总是返回 *Error。
func (s *Service) loginWithoutAccount(ctx context.Context, username, password string, p protocol.AdminPasswordPolicy, ip string) (*Error, error) {
	reg, err := s.store.RegistrationByUsername(ctx, username)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	want := ""
	if err == nil && reg.Username == username && reg.Status != protocol.AuthRegStatusApproved {
		want = reg.PasswordHash
	}
	if e, err := s.checkOtherPassword(ctx, username, want, password, wrongLogin, p, ip); e != nil || err != nil {
		return e, err
	}
	if reg.Status == protocol.AuthRegStatusPending {
		return newError(http.StatusForbidden, protocol.CodeAuthRegistrationPending,
			fmt.Sprintf("工号 %s 的注册申请还在审核中，审核通过后才能登录。", username), nil), nil
	}
	return newError(http.StatusForbidden, protocol.CodeAuthRegistrationRejected,
		fmt.Sprintf("工号 %s 的注册申请被退回：%s", username, reg.RejectReason),
		protocol.AuthRejectedDetails{Reason: reg.RejectReason}), nil
}

// openSession 在登录事务里检查终端数上限，沿用或新建设备，挤掉超限的同类终端，建会话。
func (s *Service) openSession(ctx context.Context, tx Store, u User, dev protocol.AuthLoginDevice, class string,
	st protocol.AdminLoginSettings, ip, ssoCookie string) (*LoginResult, []kicked, *Error, error) {
	now := s.now()
	// 沿用设备 ID：属于同一账号、同一终端类型时沿用，否则新建。已被远程擦除的在 checkWiped 里拒绝了。
	deviceID := ""
	if dev.ID != "" {
		d, err := tx.Device(ctx, dev.ID)
		switch {
		case errors.Is(err, ErrNotFound):
		case err != nil:
			return nil, nil, nil, err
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
	if deviceID == "" {
		deviceID = newDeviceID()
		if err := tx.CreateDevice(ctx, Device{ID: deviceID, UserID: u.ID, Platform: dev.Platform, Name: dev.Name, IP: ip}, now); err != nil {
			return nil, nil, nil, err
		}
	} else {
		// 同一设备重新登录：旧会话作废，不推送 kicked（是同一台机器）。
		if _, err := s.revokeActive(ctx, tx, u.ID, revokeRelogin, ip, func(a ActiveSession) bool { return a.DeviceID == deviceID }); err != nil {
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
	var cookie SSOCookie
	if dev.Platform == protocol.PlatformWeb && !u.MustChangePassword {
		cookie, err = s.chatSSO(ctx, tx, SSOChatLogin{UserID: u.ID, DeviceID: deviceID, Cookie: ssoCookie, IP: ip, At: now})
		if err != nil {
			return nil, nil, nil, err
		}
	}
	// 单点登录会话已改记在这次的终端下，挤掉旧终端时不会一起结束。
	kicks, err := s.revokeActive(ctx, tx, u.ID, protocol.WSKickSamePlatformLogin, ip, func(a ActiveSession) bool {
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
	return &LoginResult{SSO: cookie, AuthLoginResponse: protocol.AuthLoginResponse{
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
	return len(allowlist) == 0 || iprange.Contains(allowlist, ip)
}

// RefreshRequest 是一次刷新：浏览器端的令牌来自 Cookie，没有设备 ID。
type RefreshRequest struct {
	Token    string
	DeviceID string
	Others   []string // 本机存着的别的账号的设备 ID
	Web      bool
}

// endSession 在事务里吊销一个会话，连同记在这个终端下的单点登录会话。
func (s *Service) endSession(ctx context.Context, tx Store, sess Session, reason, ip string) error {
	if err := tx.RevokeSession(ctx, sess.ID, s.now(), reason); err != nil {
		return err
	}
	return s.endSSO(ctx, tx, SSOEnd{UserID: sess.UserID, Devices: []string{sess.DeviceID}, Reason: reason, IP: ip})
}

// Refresh 是 POST /api/v1/auth/refresh：刷新令牌一次性使用，换发新的访问令牌和刷新令牌，到期时间从现在起 30 天。
// 旧的访问令牌同时失效。已换发过的旧刷新令牌再次出现时，吊销该终端的整个会话并以 4001 断开它的连接。
func (s *Service) Refresh(ctx context.Context, req RefreshRequest, ip string) (*protocol.AuthRefreshResponse, error) {
	if len(req.Others) > protocol.AuthOtherDevicesMax {
		return nil, invalidRequest(map[string]string{"other_device_ids": "too_many"})
	}
	sid, hash, ok := parseRefreshToken(req.Token)
	if !ok {
		return nil, errUnauthorized()
	}
	var resp *protocol.AuthRefreshResponse
	var sess Session
	var ended string // 这次吊销了会话的原因
	var fail *Error
	var wiped []Device // 这台终端，或者本机存着的别的账号的，已被远程擦除
	err := s.store.InTx(ctx, func(tx Store) error {
		now := s.now()
		var err error
		sess, err = tx.LockSession(ctx, sid)
		if errors.Is(err, ErrNotFound) {
			fail = errUnauthorized()
			return nil
		}
		if err != nil {
			return err
		}
		if !req.Web && sess.DeviceID == req.DeviceID {
			// 终端已被远程擦除时，即使会话已被吊销也要告诉它，让它清掉本地数据。
			if wiped, err = pendingWipes(ctx, tx, append([]string{sess.DeviceID}, req.Others...)); err != nil {
				return err
			}
		}
		switch {
		case sess.Revoked || !now.Before(sess.ExpiresAt):
			fail = errUnauthorized()
			return nil
		case !bytes.Equal(sess.RefreshHash, hash):
			fail, ended = errUnauthorized(), revokeRefreshReused
			return s.endSession(ctx, tx, sess, ended, ip)
		case len(wiped) > 0: // 清完令牌就没了，会话留着会占终端数
			ended = protocol.CARevokeDeviceWiped
			return s.endSession(ctx, tx, sess, ended, ip)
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
	switch ended {
	case revokeRefreshReused:
		s.notifier.Close(sess.DeviceID, protocol.WSCloseUnauthenticated, "refresh token reused")
		s.record(ctx, "auth.refresh_reused", s.person(ctx, sess.UserID), ip, "的刷新令牌被重复使用，已让该终端下线", map[string]any{"device_id": sess.DeviceID})
	case protocol.CARevokeDeviceWiped:
		s.notifier.Close(sess.DeviceID, protocol.WSCloseUnauthenticated, "device wiped")
	}
	if len(wiped) > 0 {
		fail, err = s.refuseWiped(ctx, s.store, sess.UserID, wiped)
		if err != nil {
			return nil, err
		}
		fail.wipedOn = sess.DeviceID
		s.recordWiped(ctx, s.person(ctx, sess.UserID), fail, ip)
	}
	if fail != nil {
		return nil, fail
	}
	return resp, nil
}

// Logout 是 POST /api/v1/auth/logout：吊销本终端的会话，以 1000 断开本终端的连接；记在它下面的和 ssoCookie 指向的单点登录会话也结束。
// 令牌无效时只结束单点登录会话（接口照样返回 204）；访问令牌过期但会话还有效时也吊销，免得退出后刷新令牌仍然可用。
func (s *Service) Logout(ctx context.Context, token, ip, ssoCookie string) error {
	var as AccessSession // 没有有效的会话时为零值
	if hash := accessHash(token); hash != nil {
		v, err := s.store.SessionByAccess(ctx, hash)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && !v.Revoked && s.now().Before(v.ExpiresAt) {
			as = v
		}
	}
	err := s.store.InTx(ctx, func(tx Store) error {
		if as.UserID != 0 {
			if err := tx.RevokeSession(ctx, as.SessionID, s.now(), revokeLogout); err != nil {
				return err
			}
		}
		return s.endSSO(ctx, tx, SSOEnd{UserID: as.UserID, Devices: []string{as.DeviceID}, Cookie: ssoCookie, Reason: revokeLogout, IP: ip})
	})
	if err != nil || as.UserID == 0 {
		return err
	}
	s.notifier.Close(as.DeviceID, wsCloseNormal, "logout")
	s.record(ctx, "auth.logout", s.person(ctx, as.UserID), ip, "退出"+PlatformLabels[as.Platform]+"终端的登录", map[string]any{"platform": as.Platform, "device_id": as.DeviceID})
	return nil
}
