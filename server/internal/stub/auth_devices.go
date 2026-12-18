package stub

// 本人终端（列表、让某个终端下线、下线其他全部终端）：docs/api/http/auth.md 的接口桩。
// 本文件也登记 auth 模块：本人终端和自助注册（auth_register.go）的路由、模块状态和示例注册申请。

import (
	"net/http"
	"sort"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const authModName = "auth"

// authState 是 auth 模块自己的数据。
type authState struct {
	devices map[string]*authDevice // 设备 ID → 登录时记下的终端信息
	apps    map[string]*authApp    // 工号 → 注册申请的内容（状态在 Server.regs，通过后删掉那里的记录）
}

// authDevice 是登录时记下的终端信息；会话本身在 Server.sessions。
type authDevice struct {
	name       string
	ip         string
	loggedInAt time.Time
}

func init() {
	registerModule(module{name: authModName, seed: authSeed, routes: authRoutes})
}

// authSt 返回 auth 模块的状态。调用方持有 mu。
func authSt(s *Server) *authState {
	st := modState[authState](s, authModName)
	if st.devices == nil {
		st.devices = map[string]*authDevice{}
		st.apps = map[string]*authApp{}
	}
	return st
}

func authRoutes(s *Server, pub, authed *gin.RouterGroup) {
	authed.GET("/api/v1/auth/devices", s.authListDevices)
	authed.POST("/api/v1/auth/devices/:device_id/logout", s.authLogoutDevice)
	authed.POST("/api/v1/auth/logout-others", s.authLogoutOthers)

	pub.GET("/api/v1/auth/register/departments", s.authRegisterDepts)
	pub.POST("/api/v1/auth/register", s.authRegister)
	pub.POST("/api/v1/auth/register/status", s.authRegisterStatus)
	pub.PUT("/api/v1/auth/register", s.authRegisterUpdate)
}

// authNoteLogin 记下本次登录的终端名称、来源 IP 和时间，供终端列表显示。调用方持有 mu。
func (s *Server) authNoteLogin(deviceID, name, ip string, now time.Time) {
	authSt(s).devices[deviceID] = &authDevice{name: name, ip: ip, loggedInAt: now.UTC().Truncate(time.Millisecond)}
}

// authActive 判断会话是否仍是登录状态：未吊销、刷新令牌未过期。
func authActive(sess *session, now time.Time) bool {
	return !sess.revoked && now.Before(sess.refreshExp)
}

func (s *Server) authListDevices(c *gin.Context) {
	cur := curSession(c)
	now := s.now()
	items := []protocol.AuthDevice{}
	for _, sess := range s.sessions {
		if sess.userID == cur.userID && authActive(sess, now) {
			items = append(items, s.authDeviceView(sess, cur, now))
		}
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Current != b.Current {
			return a.Current
		}
		if !a.LoggedInAt.Equal(b.LoggedInAt) {
			return a.LoggedInAt.After(b.LoggedInAt)
		}
		return a.ID < b.ID
	})
	reply(c, http.StatusOK, protocol.AuthDeviceListResponse{
		Items: items,
		Limits: []protocol.AuthDeviceLimit{
			{Class: protocol.AuthDeviceClassWindows, Max: 1},
			{Class: protocol.AuthDeviceClassWeb, Max: 1},
			{Class: protocol.AuthDeviceClassMobile, Max: 1},
		},
		OnExceed: protocol.AuthOnExceedKickOldest,
	}, nil)
}

// authDeviceView 是终端列表里的一项。接口桩不记录客户端版本和断开时间：在线时 last_seen_at 为现在，不在线时为 null。
func (s *Server) authDeviceView(sess, cur *session, now time.Time) protocol.AuthDevice {
	v := protocol.AuthDevice{
		ID:       sess.deviceID,
		Platform: sess.platform,
		Online:   s.conns[sess.deviceID] != nil,
		Current:  sess.deviceID == cur.deviceID,
	}
	if d := authSt(s).devices[sess.deviceID]; d != nil {
		v.Name, v.IP, v.LoggedInAt = d.name, d.ip, d.loggedInAt
	} else { // 不是经登录接口建立的会话：用最近一次换发访问令牌的时间代替
		v.LoggedInAt = sess.accessExp.Add(-accessTTL).UTC().Truncate(time.Millisecond)
	}
	if v.Online {
		t := now.UTC().Truncate(time.Millisecond)
		v.LastSeenAt = &t
	}
	return v
}

func (s *Server) authLogoutDevice(c *gin.Context) {
	cur := curSession(c)
	id := c.Param("device_id")
	if id == cur.deviceID {
		reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "这是本机，退出本机请用退出登录",
			map[string]any{"fields": map[string]any{"device_id": "current"}}))
		return
	}
	sess := s.sessions[id]
	if sess == nil || sess.userID != cur.userID || !authActive(sess, s.now()) {
		reply(c, 0, nil, notFoundMsg("终端不存在或已经下线"))
		return
	}
	s.authKickSelf(sess)
	c.Status(http.StatusNoContent)
}

func (s *Server) authLogoutOthers(c *gin.Context) {
	cur := curSession(c)
	now := s.now()
	for id, sess := range s.sessions {
		if id != cur.deviceID && sess.userID == cur.userID && authActive(sess, now) {
			s.authKickSelf(sess)
		}
	}
	c.Status(http.StatusNoContent)
}

// authKickSelf 吊销本人另一个终端的令牌；它在线时推 kicked（self_logout）后以 4003 断开。调用方持有 mu。
func (s *Server) authKickSelf(sess *session) {
	s.revoke(sess)
	s.kick(sess.deviceID, protocol.WSKickSelfLogout, "你已在其他设备上让本机下线，请重新登录")
}
