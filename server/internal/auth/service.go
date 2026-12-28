// Package auth 是登录、令牌、本人终端、改密和自助注册（docs/api/http/auth.md），以及给其他模块用的令牌校验和强制下线。
//
// 业务逻辑在 Service 里，不依赖 Gin；HTTP 处理在 http.go，只做参数绑定和响应。
// 依赖的其他模块见 deps.go。
package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	accessTTL  = 2 * time.Hour       // 访问令牌有效期
	refreshTTL = 30 * 24 * time.Hour // 刷新令牌有效期，每次刷新从刷新时起重新算（滑动续期）
)

// 会话被吊销的原因（sessions.revoke_reason），只供排查，不返回给客户端。
const (
	revokeLogout        = "logout"         // 本人退出
	revokeRelogin       = "relogin"        // 同一设备重新登录
	revokeRefreshReused = "refresh_reused" // 已换发过的刷新令牌又出现了
	revokeUserDisabled  = "user_disabled"  // 刷新时发现账号已停用
)

// Config 是 Service 的依赖；没给的用默认实现（见 deps.go）。
type Config struct {
	Store       Store
	Notifier    Notifier
	Auditor     Auditor
	Settings    Settings
	Departments Departments
	Attempts    AttemptCounter
	Hasher      *Hasher
	Log         *slog.Logger
	Now         func() time.Time
}

// Service 是 auth 的业务逻辑。
type Service struct {
	store         Store
	notifier      Notifier
	audit         Auditor
	settings      Settings
	depts         Departments
	attempts      AttemptCounter
	localAttempts *MemoryAttempts // Redis 出错时用
	hasher        *Hasher
	log           *slog.Logger
	clock         func() time.Time
}

// New 返回 Service。
func New(c Config) *Service {
	s := &Service{store: c.Store, notifier: c.Notifier, audit: c.Auditor, settings: c.Settings,
		depts: c.Departments, attempts: c.Attempts, hasher: c.Hasher, log: c.Log, clock: c.Now, localAttempts: NewMemoryAttempts()}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.notifier == nil {
		s.notifier = OfflineNotifier{Log: s.log}
	}
	if s.audit == nil {
		s.audit = LogAuditor{Log: s.log}
	}
	if s.settings == nil {
		s.settings = StaticSettings(DefaultLoginSettings())
	}
	if s.depts == nil {
		s.depts = NoDepartments{}
	}
	if s.attempts == nil {
		s.attempts = s.localAttempts
	}
	if s.hasher == nil {
		s.hasher = NewHasher()
	}
	if s.clock == nil {
		s.clock = time.Now
	}
	return s
}

// now 返回当前时间：UTC、精确到毫秒，与库里 DATETIME(3) 一致。
func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Millisecond) }

func (s *Service) loginSettings(ctx context.Context) (protocol.AdminLoginSettings, error) {
	st, err := s.settings.LoginSettings(ctx)
	if err != nil {
		return st, fmt.Errorf("读取登录设置：%w", err)
	}
	return st, nil
}

// Principal 是一个已登录请求的身份，由 Authenticate 返回。
type Principal struct {
	UserID             int64
	DeviceID           string
	SessionID          []byte
	Platform           string
	MustChangePassword bool
}

// Authenticate 校验访问令牌：令牌不存在、已过期、已被吊销，账号已停用，终端已被远程擦除，都返回 unauthorized。
// 必须先改密的账号也能通过，由调用方决定是否放行（见 http.go 的 RequireLogin）。
func (s *Service) Authenticate(ctx context.Context, token string) (Principal, error) {
	hash := accessHash(token)
	if hash == nil {
		return Principal{}, errUnauthorized()
	}
	as, err := s.store.SessionByAccess(ctx, hash)
	if errors.Is(err, ErrNotFound) {
		return Principal{}, errUnauthorized()
	}
	if err != nil {
		return Principal{}, err
	}
	now := s.now()
	if as.Revoked || !now.Before(as.AccessExpiresAt) || !now.Before(as.ExpiresAt) ||
		as.UserStatus != userActive || as.WipePending {
		return Principal{}, errUnauthorized()
	}
	return Principal{UserID: as.UserID, DeviceID: as.DeviceID, SessionID: as.SessionID, Platform: as.Platform,
		MustChangePassword: as.MustChangePassword}, nil
}

// ---- 密码校验与失败计数（docs/api/http/auth.md「失败计数与锁定」）----

// wrongKind 是密码错误时返回的错误码、HTTP 状态和提示的开头：登录和注册申请用 wrong_password，改密用 wrong_old_password。
type wrongKind struct {
	status int
	code   string
	msg    string
}

var (
	wrongLogin = wrongKind{http.StatusUnauthorized, protocol.CodeAuthWrongPassword, "工号或密码错误"}
	wrongOld   = wrongKind{http.StatusBadRequest, protocol.CodeAuthWrongOldPassword, "当前密码不对"}
)

func (s *Service) wrongPassword(k wrongKind, p protocol.AdminPasswordPolicy, count int) *Error {
	left := p.LockThreshold - count
	return newError(k.status, k.code,
		fmt.Sprintf("%s，还可尝试 %d 次；连续输错 %d 次锁定 %d 分钟", k.msg, left, p.LockThreshold, p.LockDuration/60),
		protocol.AuthAttemptsDetails{RemainingAttempts: left})
}

func (s *Service) accountLocked(p protocol.AdminPasswordPolicy, until, now time.Time) *Error {
	wait := int((until.Sub(now) + time.Second - 1) / time.Second)
	return newError(http.StatusForbidden, protocol.CodeAuthAccountLocked,
		fmt.Sprintf("连续输错 %d 次，账号已锁定，请 %d 分钟后再试", p.LockThreshold, (wait+59)/60),
		protocol.AuthLockedDetails{LockedUntil: until, RetryAfter: wait})
}

// checkUserPassword 在事务 tx 里校验有账号的工号的密码，失败计数记在 users 表。
// 返回 nil 表示密码正确（计数已清零，调用方继续在同一事务里写）；返回 *Error 时调用方应提交事务（计数要留下），
// 提交后调 recordLocked，再把错误返回给客户端。
// u 必须是 tx.LockUser 刚读出的。want 为空时总按密码错误处理（例如有账号但没有注册申请时查申请进度）。
func (s *Service) checkUserPassword(ctx context.Context, tx Store, u User, want, password string, k wrongKind,
	p protocol.AdminPasswordPolicy, ip string) (*Error, error) {
	now := s.now()
	if !u.LockedUntil.IsZero() {
		if now.Before(u.LockedUntil) {
			return s.accountLocked(p, u.LockedUntil, now), nil
		}
		u.FailedCount = 0 // 锁定到期，计数清零
	}
	ok, err := s.hasher.Verify(want, password)
	if err != nil {
		return nil, fmt.Errorf("校验用户 %d 的密码：%w", u.ID, err)
	}
	if ok {
		if u.FailedCount != 0 || !u.LockedUntil.IsZero() {
			if err := tx.SetUserFailures(ctx, u.ID, 0, time.Time{}, ip, now); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	count := u.FailedCount + 1
	var until time.Time
	if count >= p.LockThreshold {
		until = now.Add(time.Duration(p.LockDuration) * time.Second)
	}
	if err := tx.SetUserFailures(ctx, u.ID, count, until, ip, now); err != nil {
		return nil, err
	}
	if !until.IsZero() {
		e := s.accountLocked(p, until, now)
		e.lockedUntil = until
		return e, nil
	}
	return s.wrongPassword(k, p, count), nil
}

// checkOtherPassword 校验还没有账号的工号（不存在的工号、还不能登录的注册申请）的密码，失败计数在 AttemptCounter。
// want 为空时（工号不存在）照样算一遍哈希再按密码错误计数。返回 nil 表示密码正确。
func (s *Service) checkOtherPassword(ctx context.Context, username, want, password string, k wrongKind,
	p protocol.AdminPasswordPolicy, ip string) (*Error, error) {
	attempts, now := &requestAttempts{s.attempts, s.localAttempts, s.log}, s.now()
	until, err := attempts.LockedUntil(ctx, username, now)
	if err != nil {
		return nil, err
	}
	if !until.IsZero() {
		return s.accountLocked(p, until, now), nil
	}
	ok, err := s.hasher.Verify(want, password)
	if err != nil {
		return nil, fmt.Errorf("校验工号 %q 的申请密码：%w", username, err)
	}
	if ok {
		return nil, attempts.Reset(ctx, username)
	}
	count, until, err := attempts.Fail(ctx, username, now, p.LockThreshold, time.Duration(p.LockDuration)*time.Second)
	if err != nil {
		return nil, err
	}
	if !until.IsZero() {
		s.recordUnknown(ctx, "auth.locked", username, ip, "连续输错密码，已锁定", map[string]any{"username": username, "locked_until": until})
		return s.accountLocked(p, until, now), nil
	}
	return s.wrongPassword(k, p, count), nil
}

// ---- 强制下线 ----

// kicked 是一次被下线：事务提交后再通知终端。
type kicked struct {
	userID   int64
	deviceID string
	reason   string
	platform string
	class    string // 只在 same_platform_login 时用，决定提示语里的“Windows 电脑”“浏览器”“手机”
}

// kickMsg 是 kicked 的提示（docs/api/ws.md「kicked」）。
func kickMsg(reason, class string) string {
	switch reason {
	case protocol.WSKickSamePlatformLogin:
		switch class {
		case protocol.AuthDeviceClassWeb:
			return "你的账号在另一个浏览器上登录，本机已下线"
		case protocol.AuthDeviceClassMobile:
			return "你的账号在另一部手机上登录，本机已下线"
		}
		return "你的账号在另一台 Windows 电脑上登录，本机已下线"
	case protocol.WSKickAdmin:
		return "管理员已将你的账号下线，请重新登录"
	case protocol.WSKickPasswordChanged:
		return "账号密码已在其他终端修改，请用新密码重新登录"
	case protocol.WSKickAccountDisabled:
		return "账号已被停用，如有疑问请联系管理员"
	case protocol.WSKickDeviceRemoved:
		return "管理员已移除本终端的登录，请重新登录"
	case protocol.WSKickSelfLogout:
		return "你已在其他设备上让本机下线，请重新登录"
	}
	return "你已下线，请重新登录"
}

// notifyKicked 在事务提交后给被下线的终端推送 kicked 并写操作日志。
func (s *Service) notifyKicked(ctx context.Context, list []kicked, ip string) {
	for _, k := range list {
		s.notifier.Kick(k.deviceID, k.reason, kickMsg(k.reason, k.class))
	}
	var u User
	for _, k := range list {
		if u.ID != k.userID {
			u = s.person(ctx, k.userID)
		}
		action, what := "auth.kicked", "的"+PlatformLabels[k.platform]+"终端被挤下线"
		switch k.reason {
		case protocol.WSKickSelfLogout:
			action, what = "auth.device_logout", "让自己的"+PlatformLabels[k.platform]+"终端下线"
		case protocol.WSKickPasswordChanged:
			what = "修改密码后，" + PlatformLabels[k.platform] + "终端下线"
		}
		s.record(ctx, action, u, ip, what, map[string]any{"reason": k.reason, "platform": k.platform, "device_id": k.deviceID})
	}
}

// revokeActive 在事务里吊销账号下符合 match 的全部有效会话，返回被下线的终端（每个终端一次）。
// 单点登录会话跟着结束，ip 写在它的日志里。
func (s *Service) revokeActive(ctx context.Context, tx Store, userID int64, reason, ip string, match func(ActiveSession) bool) ([]kicked, error) {
	now := s.now()
	active, err := tx.ActiveSessions(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	var out []kicked
	seen := map[string]bool{}
	for _, a := range active {
		if !match(a) {
			continue
		}
		if err := tx.RevokeSession(ctx, a.SessionID, now, reason); err != nil {
			return nil, err
		}
		if !seen[a.DeviceID] {
			seen[a.DeviceID] = true
			out = append(out, kicked{userID: userID, deviceID: a.DeviceID, reason: reason, platform: a.Platform, class: deviceClass(a.Platform)})
		}
	}
	if reason == protocol.WSKickDeviceRemoved && len(out) == 0 {
		return nil, nil // 这个终端已经不在登录状态，什么都不做
	}
	return out, s.endKicked(ctx, tx, userID, out, reason, ip)
}

// ForcedLogout 是 ForceLogout 做的一次下线。
type ForcedLogout struct {
	Devices []string // 下线了的终端

	s     *Service
	list  []kicked
	certs Certs    // 吊销过证书时不为 nil
	after []func() // 单点登录会话的
}

// Done 在事务提交后调用：新的吊销列表尽快推给其他终端；kick 为 true 时下线的在线终端收到 kicked 并断开
// （远程擦除由调用方推 device_wipe，传 false）。
func (f *ForcedLogout) Done(kick bool) {
	if f.certs != nil {
		f.certs.CertsRevoked()
	}
	for _, fn := range f.after {
		fn()
	}
	for _, k := range f.list {
		if kick {
			f.s.notifier.Kick(k.deviceID, k.reason, kickMsg(k.reason, k.class))
		}
	}
}

// ForceLogout 在调用方的事务 q 里让账号的全部终端（deviceID 不为空时只有这一个）下线：吊销令牌，并吊销设备证书，
// 含现在没有登录的终端的；账号的单点登录会话全部结束。reason 见 protocol.WSKick*。供管理后台停用账号、重置密码、远程擦除调用，
// 和那些操作在同一个事务里；提交后要调用 Done。操作日志由调用方按管理员操作写。
func (s *Service) ForceLogout(ctx context.Context, q *db.Queries, userID int64, deviceID, reason string) (*ForcedLogout, error) {
	st, ok := s.store.(*MySQLStore)
	if !ok {
		return nil, errors.New("ForceLogout 只能用 MySQLStore")
	}
	f := &ForcedLogout{s: s, Devices: []string{}}
	var err error
	// 证书在下面按账号一次吊销，这里的 Store 不带证书模块。
	tx := &MySQLStore{q: q, sso: st.sso}
	f.list, err = s.revokeActive(ctx, tx, userID, reason, "", func(a ActiveSession) bool {
		return deviceID == "" || a.DeviceID == deviceID
	})
	f.after = tx.after
	if err != nil {
		return nil, err
	}
	for _, k := range f.list {
		f.Devices = append(f.Devices, k.deviceID)
	}
	if r, ok := certRevokeReason(reason); ok && st.certs != nil {
		now := s.now()
		revoked, err := st.certs.RevokeUserCerts(ctx, q, userID, deviceID, now, r)
		if err != nil {
			return nil, fmt.Errorf("吊销设备证书：%w", err)
		}
		if revoked {
			f.certs = st.certs
			if err := st.certs.BumpCRL(ctx, q, now); err != nil {
				return nil, err
			}
		}
	}
	return f, nil
}

// ForceLogoutDevice 让一个终端下线：令牌立即失效，在线时收到 kicked（reason 见 protocol.WSKick*）。
// 供管理后台的强制下线调用；终端不存在或已不在登录状态时什么都不做，返回 false。
func (s *Service) ForceLogoutDevice(ctx context.Context, deviceID, reason string) (bool, error) {
	var list []kicked
	err := s.store.InTx(ctx, func(tx Store) error {
		d, err := tx.Device(ctx, deviceID)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		list, err = s.revokeActive(ctx, tx, d.UserID, reason, "", func(a ActiveSession) bool { return a.DeviceID == deviceID })
		return err
	})
	if err != nil {
		return false, err
	}
	for _, k := range list {
		s.notifier.Kick(k.deviceID, k.reason, kickMsg(k.reason, k.class))
	}
	return len(list) > 0, nil
}

// KickOnline 断开登录已经失效、长连接却还在的终端，返回有没有断开：上次下线已经提交，但没有断开成
// （例如提交时数据库连接断了，不知道成没成功）。供管理后台再次强制下线、再次禁用账号时补做。
func (s *Service) KickOnline(deviceID, reason string) bool {
	if !s.notifier.Online(deviceID) {
		return false
	}
	s.notifier.Kick(deviceID, reason, kickMsg(reason, ""))
	return true
}

// deviceClass 返回终端类型所属的类别；类型不合法时为空。安卓和鸿蒙同属“手机”。
func deviceClass(platform string) string {
	switch platform {
	case protocol.PlatformWindows:
		return protocol.AuthDeviceClassWindows
	case protocol.PlatformWeb:
		return protocol.AuthDeviceClassWeb
	case protocol.PlatformAndroid, protocol.PlatformHarmony:
		return protocol.AuthDeviceClassMobile
	}
	return ""
}
