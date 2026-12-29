package stub

// 登录、刷新、登出、当前用户、改密、密码规则：docs/api/http/auth.md 的接口桩。
// 同一份文档的本人终端在 auth_devices.go，自助注册在 auth_register.go。

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

const (
	accessTTL         = 2 * time.Hour
	refreshTTL        = 30 * 24 * time.Hour
	refreshCookie     = "im_rt"
	refreshCookiePath = "/api/v1/auth/refresh"
	minPasswordLen    = 8
)

// apiError 是业务函数返回的错误：HTTP 状态和响应体里的 err。WebSocket 只用其中的 Error。
type apiError struct {
	status int
	protocol.Error
}

func fail(status int, code, msg string, d map[string]any) *apiError {
	return &apiError{status: status, Error: protocol.Error{Code: code, Msg: msg, Details: d}}
}

func invalidRequest(fields map[string]any) *apiError {
	return fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "请求参数不对", map[string]any{"fields": fields})
}

func unauthorized() *apiError {
	return fail(http.StatusUnauthorized, protocol.CodeUnauthorized, "登录已失效，请重新登录", nil)
}

func reply(c *gin.Context, status int, v any, e *apiError) {
	switch {
	case e != nil:
		httpapi.WriteError(c, e.status, e.Error)
	case v == nil:
		c.Status(status)
	default:
		c.JSON(status, v)
	}
}

func bindJSON(c *gin.Context, v any) bool {
	if err := c.ShouldBindJSON(v); err != nil {
		reply(c, 0, nil, invalidRequest(map[string]any{"body": "invalid_json"}))
		return false
	}
	return true
}

func bearer(c *gin.Context) string {
	token, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	return token
}

func setRefreshCookie(c *gin.Context, token string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     refreshCookie,
		Value:    token,
		Path:     refreshCookiePath,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) handleLogin(c *gin.Context) {
	if c.ContentType() != "application/json" { // 防止跨站伪造登录
		reply(c, 0, nil, badField("content_type", "must_be_json"))
		return
	}
	var req protocol.AuthLoginRequest
	if !bindJSON(c, &req) {
		return
	}
	resp, e := s.login(req, c.ClientIP())
	if e == nil && req.Device.Platform == protocol.PlatformWeb {
		setRefreshCookie(c, resp.RefreshToken, int(refreshTTL/time.Second))
		resp.RefreshToken = ""
	}
	reply(c, http.StatusOK, resp, e)
}

func (s *Server) handleRefresh(c *gin.Context) {
	body, err := c.GetRawData()
	if err != nil {
		reply(c, 0, nil, invalidRequest(map[string]any{"body": "unreadable"}))
		return
	}
	var req protocol.AuthRefreshRequest
	web := len(bytes.TrimSpace(body)) == 0 // 浏览器端不带请求体，刷新令牌在 Cookie 里
	if web {
		req.RefreshToken, _ = c.Cookie(refreshCookie)
	} else if err := json.Unmarshal(body, &req); err != nil {
		reply(c, 0, nil, invalidRequest(map[string]any{"body": "invalid_json"}))
		return
	}
	resp, e := s.refreshTokens(req, web)
	if web {
		if e != nil {
			setRefreshCookie(c, "", -1)
		} else {
			setRefreshCookie(c, resp.RefreshToken, int(refreshTTL/time.Second))
			resp.RefreshToken = ""
		}
	}
	reply(c, http.StatusOK, resp, e)
}

func (s *Server) handleLogout(c *gin.Context) {
	s.logout(bearer(c))
	setRefreshCookie(c, "", -1)
	c.Status(http.StatusNoContent)
}

func (s *Server) handleMe(c *gin.Context) {
	resp, e := s.me(bearer(c))
	reply(c, http.StatusOK, resp, e)
}

func (s *Server) handleChangePassword(c *gin.Context) {
	var req protocol.AuthChangePasswordRequest
	if !bindJSON(c, &req) {
		return
	}
	reply(c, http.StatusNoContent, nil, s.changePassword(bearer(c), req))
}

func (s *Server) handlePasswordPolicy(c *gin.Context) {
	c.JSON(http.StatusOK, protocol.AuthPasswordPolicy{
		MinLength: minPasswordLen,
		Rules:     []string{protocol.AuthPwRuleUpperLower, protocol.AuthPwRuleDigit, protocol.AuthPwRuleNotUsername},
	})
}

func (s *Server) login(req protocol.AuthLoginRequest, ip string) (*protocol.AuthLoginResponse, *apiError) {
	fields := map[string]any{}
	if reason := auth.CheckGivenUsername(req.Username); reason != "" {
		fields["username"] = reason
	}
	if req.Password == "" {
		fields["password"] = "required"
	}
	if deviceClass(req.Device.Platform) == "" {
		fields["device.platform"] = "invalid"
	}
	if utf8.RuneCountInString(req.Device.Name) > 64 {
		fields["device.name"] = "too_long"
	}
	if len(req.Device.OtherIDs) > protocol.AuthOtherDevicesMax {
		fields["device.other_ids"] = "too_many"
	}
	if len(fields) > 0 {
		return nil, invalidRequest(fields)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if e := s.checkPassword(req.Username, req.Password, now, http.StatusUnauthorized, protocol.CodeAuthWrongPassword, "密码错误"); e != nil {
		return nil, e
	}
	if reg, ok := s.regs[req.Username]; ok && reg.status != protocol.AuthRegStatusApproved {
		if reg.status == protocol.AuthRegStatusPending {
			return nil, fail(http.StatusForbidden, protocol.CodeAuthRegistrationPending,
				fmt.Sprintf("工号 %s 的注册申请还在审核中，审核通过后才能登录。", req.Username), nil)
		}
		return nil, fail(http.StatusForbidden, protocol.CodeAuthRegistrationRejected,
			fmt.Sprintf("工号 %s 的注册申请被退回：%s", req.Username, reg.reason),
			details(protocol.AuthRejectedDetails{Reason: reg.reason}))
	}
	u := s.byName[req.Username]
	if u == nil { // 申请已标为通过、账号还没开通，只在后台模块的数据不一致时出现；按密码错误处理，不计数
		return nil, fail(http.StatusUnauthorized, protocol.CodeAuthWrongPassword, "工号或密码错误", nil)
	}
	// 带着已被远程擦除的设备 ID 登录，停用的账号也一样
	ids := append([]string{req.Device.ID}, req.Device.OtherIDs...)
	if e := s.adminRefuseWiped(u.id, ids); e != nil {
		for _, id := range ids { // 他自己在那台机器上的登录一起失效
			if sess := s.sessions[id]; sess != nil && sess.userID == u.id && !sess.revoked {
				s.revoke(sess)
			}
		}
		return nil, e
	}
	if u.disabled { // 先校验密码再提示停用，不向不知道密码的人透露账号状态
		return nil, fail(http.StatusForbidden, protocol.CodeAuthAccountDisabled, "账号已被停用，如有疑问请联系管理员", nil)
	}
	sess := s.newSession(u, req.Device, now)
	s.authNoteLogin(sess.deviceID, req.Device.Name, ip, now)
	return &protocol.AuthLoginResponse{
		AccessToken:        sess.access,
		AccessExpiresIn:    int(accessTTL / time.Second),
		RefreshToken:       sess.refresh,
		RefreshExpiresIn:   int(refreshTTL / time.Second),
		DeviceID:           sess.deviceID,
		MustChangePassword: u.mustChange,
		User:               protocol.AuthUser{ID: u.id, Username: u.username, DisplayName: u.name},
	}, nil
}

// checkPassword 校验密码并维护失败计数；登录、改密、查询和修改注册申请共用一个计数，工号不存在也计数。调用方持有 mu。
func (s *Server) checkPassword(username, password string, now time.Time, status int, code, wrongMsg string) *apiError {
	return s.authVerify(username, password, s.authPasswordOf(username), now, status, code, wrongMsg)
}

// authVerify 是 checkPassword 的实现：want 是这个工号应有的密码，为空时总按密码错误计数。调用方持有 mu。
func (s *Server) authVerify(username, password, want string, now time.Time, status int, code, wrongMsg string) *apiError {
	f := s.failures[username]
	if f != nil && !f.lockedUntil.IsZero() {
		if now.Before(f.lockedUntil) {
			return s.locked(f.lockedUntil, now)
		}
		delete(s.failures, username) // 锁定到期，计数清零
		f = nil
	}
	if want != "" && password == want {
		delete(s.failures, username)
		return nil
	}
	if f == nil {
		f = &failure{}
		s.failures[username] = f
	}
	f.count++
	if f.count >= s.maxFailures {
		f.lockedUntil = now.Add(s.lockDuration)
		return s.locked(f.lockedUntil, now)
	}
	left := s.maxFailures - f.count
	return fail(status, code,
		fmt.Sprintf("%s，还可尝试 %d 次；连续输错 %d 次锁定 %d 分钟", wrongMsg, left, s.maxFailures, int(s.lockDuration/time.Minute)),
		details(protocol.AuthAttemptsDetails{RemainingAttempts: left}))
}

func (s *Server) locked(until, now time.Time) *apiError {
	wait := int((until.Sub(now) + time.Second - 1) / time.Second)
	return fail(http.StatusForbidden, protocol.CodeAuthAccountLocked,
		fmt.Sprintf("连续输错 %d 次，账号已锁定，请 %d 分钟后再试", s.maxFailures, (wait+59)/60),
		details(protocol.AuthLockedDetails{LockedUntil: until.UTC(), RetryAfter: wait}))
}

// newSession 为本次登录建会话：沿用同账号、同终端类型的设备 ID，挤掉同类的其他终端（每类上限 1）。调用方持有 mu。
func (s *Server) newSession(u *user, dev protocol.AuthLoginDevice, now time.Time) *session {
	deviceID := ""
	if old := s.sessions[dev.ID]; dev.ID != "" && old != nil && old.userID == u.id && old.platform == dev.Platform {
		deviceID = dev.ID
		s.revoke(old)
	}
	if deviceID == "" {
		deviceID = "dv_" + rand.Text()
	}
	class := deviceClass(dev.Platform)
	for id, other := range s.sessions {
		if id != deviceID && other.userID == u.id && !other.revoked && deviceClass(other.platform) == class {
			s.revoke(other)
			s.kick(id, protocol.WSKickSamePlatformLogin, "你的账号已在另一台同类设备上登录，本机已退出")
		}
	}
	sess := &session{
		userID:     u.id,
		deviceID:   deviceID,
		platform:   dev.Platform,
		access:     "at_" + rand.Text(),
		accessExp:  now.Add(accessTTL),
		refresh:    "rt_" + rand.Text(),
		refreshExp: now.Add(refreshTTL),
	}
	s.sessions[deviceID] = sess
	s.access[sess.access] = sess
	s.refresh[sess.refresh] = sess
	return sess
}

// revoke 让会话的访问令牌和刷新令牌立即失效；会话记录保留，供下次登录沿用设备 ID。调用方持有 mu。
func (s *Server) revoke(sess *session) {
	delete(s.access, sess.access)
	delete(s.refresh, sess.refresh)
	sess.revoked = true
}

func (s *Server) refreshTokens(req protocol.AuthRefreshRequest, web bool) (*protocol.AuthRefreshResponse, *apiError) {
	if len(req.OtherDeviceIDs) > protocol.AuthOtherDevicesMax {
		return nil, invalidRequest(map[string]any{"other_device_ids": "too_many"})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if deviceID, ok := s.usedRefresh[req.RefreshToken]; ok {
		// 已换发过的旧令牌再次出现，可能被盗用：吊销该终端的整个会话。
		if sess := s.sessions[deviceID]; sess != nil && !sess.revoked {
			s.revoke(sess)
			s.closeConn(deviceID, protocol.WSCloseUnauthenticated, "refresh token reused")
		}
		return nil, unauthorized()
	}
	if w := s.adminDB().wiped[req.DeviceID]; !web && w != nil && w.refresh == req.RefreshToken { // 令牌是这台终端的，而它已被远程擦除
		return nil, s.adminCheckWiped(req.DeviceID)
	}
	sess := s.refresh[req.RefreshToken]
	now := s.now()
	if req.RefreshToken == "" || sess == nil || now.After(sess.refreshExp) || (!web && req.DeviceID != sess.deviceID) {
		return nil, unauthorized()
	}
	if e := s.adminRefuseWiped(sess.userID, req.OtherDeviceIDs); e != nil { // 本机存着的别的账号的；清完令牌就没了，本机的登录一起失效
		s.revoke(sess)
		s.closeConn(sess.deviceID, protocol.WSCloseUnauthenticated, "device wiped")
		return nil, e
	}
	// 旧的访问令牌和刷新令牌一起作废，旧刷新令牌记下来做盗用检测。
	s.usedRefresh[sess.refresh] = sess.deviceID
	delete(s.access, sess.access)
	delete(s.refresh, sess.refresh)
	sess.access, sess.accessExp = "at_"+rand.Text(), now.Add(accessTTL)
	sess.refresh, sess.refreshExp = "rt_"+rand.Text(), now.Add(refreshTTL)
	s.access[sess.access] = sess
	s.refresh[sess.refresh] = sess
	return &protocol.AuthRefreshResponse{
		AccessToken:      sess.access,
		AccessExpiresIn:  int(accessTTL / time.Second),
		RefreshToken:     sess.refresh,
		RefreshExpiresIn: int(refreshTTL / time.Second),
	}, nil
}

func (s *Server) logout(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess := s.access[token]; sess != nil {
		s.revoke(sess)
		s.closeConn(sess.deviceID, websocket.StatusNormalClosure, "logout")
	}
}

// sessionFor 按访问令牌找会话。调用方持有 mu。
func (s *Server) sessionFor(token string) (*session, *apiError) {
	sess := s.access[token]
	if token == "" || sess == nil || s.now().After(sess.accessExp) {
		return nil, unauthorized()
	}
	return sess, nil
}

func (s *Server) me(token string) (*protocol.AuthMeResponse, *apiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, e := s.sessionFor(token)
	if e != nil {
		return nil, e
	}
	u := s.users[sess.userID]
	return &protocol.AuthMeResponse{
		ID: u.id, Username: u.username, DisplayName: u.name, MustChangePassword: u.mustChange, Roles: u.roles,
	}, nil
}

func (s *Server) changePassword(token string, req protocol.AuthChangePasswordRequest) *apiError {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, e := s.sessionFor(token)
	if e != nil {
		return e
	}
	fields := map[string]any{}
	if req.OldPassword == "" {
		fields["old_password"] = "required"
	}
	if req.NewPassword == "" {
		fields["new_password"] = "required"
	}
	if len(fields) > 0 {
		return invalidRequest(fields)
	}
	u := s.users[sess.userID]
	if e := s.checkPassword(u.username, req.OldPassword, s.now(), http.StatusBadRequest, protocol.CodeAuthWrongOldPassword, "当前密码不对"); e != nil {
		return e
	}
	if failed := failedRules(u.username, req.NewPassword); len(failed) > 0 {
		return fail(http.StatusBadRequest, protocol.CodeAuthWeakPassword, "新密码不符合密码要求",
			details(protocol.AuthWeakPasswordDetails{FailedRules: failed, MinLength: minPasswordLen}))
	}
	u.password, u.mustChange = req.NewPassword, false
	for id, other := range s.sessions {
		if id != sess.deviceID && other.userID == u.id && !other.revoked {
			s.revoke(other)
			s.kick(id, protocol.WSKickPasswordChanged, "账号在其他终端修改了密码，请重新登录")
		}
	}
	return nil
}

// failedRules 按默认密码规则校验：8 位以上、含大小写字母、含数字、不能与工号相同。
func failedRules(username, pw string) []string {
	var failed []string
	if utf8.RuneCountInString(pw) < minPasswordLen {
		failed = append(failed, protocol.AuthPwRuleMinLength)
	}
	var upper, lower, digit bool
	for _, r := range pw {
		upper = upper || unicode.IsUpper(r)
		lower = lower || unicode.IsLower(r)
		digit = digit || unicode.IsDigit(r)
	}
	if !upper || !lower {
		failed = append(failed, protocol.AuthPwRuleUpperLower)
	}
	if !digit {
		failed = append(failed, protocol.AuthPwRuleDigit)
	}
	if strings.EqualFold(pw, username) {
		failed = append(failed, protocol.AuthPwRuleNotUsername)
	}
	return failed
}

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
