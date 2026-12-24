package sso

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 单点登录会话（docs/api/sso.md「单点登录会话」）。Cookie im_sso 是随机数，库里只存哈希；会话和聊天的登录各算各的。

// 会话的建立方式（sso_sessions.via）；统一登录页和工作台用 protocol.SSOMethod*。
const viaChat = "chat" // 浏览器端登录聊天

// Settings 读写统一认证设置，由 settings.Service 实现。读的时候用 q：在事务里也读。
type Settings interface {
	SSOSettings(ctx context.Context, q *db.Queries) (protocol.SSOSettings, error)
	SetSSO(ctx context.Context, by int64, v protocol.SSOSettings) (old protocol.SSOSettings, err error)
}

// Sessions 建立和结束单点登录会话，都在调用方的事务 q 里做，实现 auth.SSO。
// 事务里只能用 q：再向连接池要一条连接，同时登录的人一多就把连接占满、互相等死。
type Sessions struct {
	settings Settings
	audit    auth.Auditor
}

// NewSessions 返回 Sessions；结束会话时往 log 写操作日志。
func NewSessions(st Settings, log auth.Auditor) *Sessions { return &Sessions{settings: st, audit: log} }

// session 是一个有效的会话。
type session struct {
	id        []byte
	active    bool // 账号没有停用
	userID    int64
	username  string
	name      string
	authAt    time.Time
	expiresAt time.Time
	apps      []loggedApp
}

// sid 是给接入系统的会话编号。
func (s *session) sid() string { return hex.EncodeToString(s.id) }

// loggedApp 是会话登录过的一个接入系统。
type loggedApp struct {
	AppID   int64    `json:"app_id"`
	Tickets []string `json:"tickets,omitempty"` // CAS 的票据，退出请求里要写；最近一次用 OIDC 登录的没有
}

// login 是一次要建立会话的登录。
type login struct {
	userID   int64
	cookie   string // 浏览器带来的 im_sso
	via      string
	deviceID string // 记在哪个聊天终端下；统一登录页为空
	at       time.Time
}

func cookieHash(v string) []byte {
	h := sha256.Sum256([]byte(v))
	return h[:]
}

// find 按 Cookie 找会话；没有、已结束、过期或账号停用时返回 nil。
func (s *Sessions) find(ctx context.Context, q *db.Queries, hash []byte, at time.Time) (*session, error) {
	v, err := s.read(ctx, q, hash, at)
	if v != nil && !v.active {
		return nil, err
	}
	return v, err
}

// read 和 find 相同，但账号停用的也返回：停用账号时先改状态再结束会话，这时仍要发退出通知。
func (s *Sessions) read(ctx context.Context, q *db.Queries, hash []byte, at time.Time) (*session, error) {
	r, err := q.SSOSession(ctx, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	st, err := s.settings.SSOSettings(ctx, q)
	if err != nil {
		return nil, err
	}
	if !at.Before(r.ExpiresAt) || at.Sub(r.LastSeenAt) >= time.Duration(st.IdleTimeout)*time.Second {
		return nil, nil
	}
	v := &session{id: r.ID, active: r.Status == "active", userID: r.UserID, username: r.Username, name: r.DisplayName, authAt: r.AuthAt, expiresAt: r.ExpiresAt}
	if err := json.Unmarshal(r.Apps, &v.apps); err != nil {
		return nil, fmt.Errorf("单点登录会话 %s 登录过的系统：%w", v.sid(), err)
	}
	return v, nil
}

// open 为 l 建立会话，返回 Cookie 的值。浏览器带着同一个人的有效会话时沿用；带着别人的时先结束它，放在 ended 里。
func (s *Sessions) open(ctx context.Context, q *db.Queries, l login) (cookie string, sess *session, ended []*session, err error) {
	st, err := s.settings.SSOSettings(ctx, q)
	if err != nil {
		return "", nil, nil, err
	}
	expires := l.at.Add(time.Duration(st.SessionTTL) * time.Second)
	device := sql.NullString{String: l.deviceID, Valid: l.deviceID != ""}
	old, err := s.lock(ctx, q, l.cookie, l.at)
	switch {
	case err != nil:
		return "", nil, nil, err
	case old != nil && old.userID == l.userID:
		if l.via != protocol.SSOMethodWorkbench { // 输入过密码的，登录时间和到期时间重新算
			old.authAt, old.expiresAt = l.at, expires
		}
		return l.cookie, old, nil, q.RenewSSOSession(ctx, db.RenewSSOSessionParams{AuthAt: old.authAt, ExpiresAt: old.expiresAt, LastSeenAt: l.at, DeviceID: device, ID: old.id})
	case old != nil:
		if err := s.revoke(ctx, q, old, l.at); err != nil {
			return "", nil, nil, err
		}
		ended = append(ended, old)
	}
	cookie = random()
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	if err := q.InsertSSOSession(ctx, db.InsertSSOSessionParams{ID: id, TokenHash: cookieHash(cookie), UserID: l.userID, Via: l.via, DeviceID: device, At: l.at, ExpiresAt: expires}); err != nil {
		return "", nil, nil, err
	}
	sess, err = s.find(ctx, q, cookieHash(cookie), l.at)
	return cookie, sess, ended, err
}

// lock 锁住并返回 Cookie 对应的有效会话，没有时返回 nil。
func (s *Sessions) lock(ctx context.Context, q *db.Queries, cookie string, at time.Time) (*session, error) {
	if cookie == "" {
		return nil, nil
	}
	hash := cookieHash(cookie)
	if _, err := q.LockSSOSession(ctx, hash); errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return s.find(ctx, q, hash, at)
}

// use 用会话登录了一个接入系统：记下来，空闲时间重新算。sess 要是锁着的；ticket 是 CAS 的票据。
func (s *Sessions) use(ctx context.Context, q *db.Queries, sess *session, appID int64, ticket string, at time.Time) error {
	i := slices.IndexFunc(sess.apps, func(a loggedApp) bool { return a.AppID == appID })
	if i < 0 {
		i = len(sess.apps)
		sess.apps = append(sess.apps, loggedApp{AppID: appID})
	}
	if ticket != "" {
		list := append(sess.apps[i].Tickets, ticket)
		sess.apps[i].Tickets = list[max(0, len(list)-ticketMax):]
	} else {
		sess.apps[i].Tickets = nil // 应用从 CAS 改成了 OIDC
	}
	apps, err := json.Marshal(sess.apps)
	if err != nil {
		return err
	}
	return q.UseSSOSession(ctx, db.UseSSOSessionParams{Apps: apps, LastSeenAt: at, ID: sess.id})
}

// endCookie 结束 Cookie 对应的会话，没有时返回 nil。
func (s *Sessions) endCookie(ctx context.Context, q *db.Queries, cookie string, at time.Time) (*session, error) {
	sess, err := s.lock(ctx, q, cookie, at)
	if err != nil || sess == nil {
		return nil, err
	}
	return sess, s.revoke(ctx, q, sess, at)
}

// endUser 结束一个账号记在 devices 这些终端下的会话，devices 为 nil 时结束全部，返回结束了的有效会话。
// 空闲超时的也一起作废，免得以后放宽空闲超时又能用；但它们本来就失效了，不算在结果里，也不发退出通知。
func (s *Sessions) endUser(ctx context.Context, q *db.Queries, userID int64, devices []string, at time.Time) ([]*session, error) {
	rows, err := q.LockUserSSOSessions(ctx, db.LockUserSSOSessionsParams{UserID: userID, ExpiresAt: at})
	if err != nil {
		return nil, err
	}
	var out []*session
	for _, r := range rows {
		if devices != nil && !slices.Contains(devices, r.DeviceID.String) {
			continue
		}
		sess, err := s.read(ctx, q, r.TokenHash, at)
		if err != nil {
			return nil, err
		}
		if sess == nil {
			err = q.RevokeSSOSession(ctx, db.RevokeSSOSessionParams{RevokedAt: nullTime(at), ID: r.ID})
		} else {
			err = s.revoke(ctx, q, sess, at)
			out = append(out, sess)
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ChatLogin 实现 auth.SSO。
func (s *Sessions) ChatLogin(ctx context.Context, q *db.Queries, l auth.SSOChatLogin) (auth.SSOCookie, func(), error) {
	cookie, sess, ended, err := s.open(ctx, q, login{userID: l.UserID, cookie: l.Cookie, via: viaChat, deviceID: l.DeviceID, at: l.At})
	if err != nil {
		return auth.SSOCookie{}, func() {}, err
	}
	return auth.SSOCookie{Value: cookie, MaxAge: int(sess.expiresAt.Sub(l.At) / time.Second)},
		func() { s.ended(ctx, ended, auth.SSOEnd{Reason: auth.SSOEndSwitched, IP: l.IP}) }, nil
}

// End 实现 auth.SSO。
func (s *Sessions) End(ctx context.Context, q *db.Queries, e auth.SSOEnd) (func(), error) {
	var list []*session
	if sess, err := s.endCookie(ctx, q, e.Cookie, e.At); err != nil {
		return func() {}, err
	} else if sess != nil {
		list = append(list, sess)
	}
	if e.UserID != 0 {
		more, err := s.endUser(ctx, q, e.UserID, e.Devices, e.At)
		if err != nil {
			return func() {}, err
		}
		list = append(list, more...)
	}
	return func() { s.ended(ctx, list, e) }, nil
}

// endCAS 是经 /cas/logout 退出时的原因。
const endCAS = "cas_logout"

var endLabels = map[string]string{
	endCAS: "在接入系统里退出", auth.SSOEndSwitched: "这个浏览器换了账号登录", "logout": "退出聊天", "refresh_reused": "终端的刷新令牌被重复使用",
	protocol.WSKickSelfLogout: "本人让终端下线", protocol.WSKickSamePlatformLogin: "终端被挤下线", protocol.WSKickPasswordChanged: "修改密码",
	protocol.WSKickAdmin: "管理员重置密码或强制下线", protocol.WSKickAccountDisabled: "账号停用", protocol.WSKickDeviceRemoved: "管理员强制终端下线",
	protocol.CARevokeDeviceWiped: "远程擦除终端",
}

// ended 在事务提交后为结束了的会话写 sso.logout。
func (s *Sessions) ended(ctx context.Context, list []*session, v auth.SSOEnd) {
	ctx = context.WithoutCancel(ctx)
	for _, sess := range list {
		e := auth.AuditEntry{Action: "sso.logout", ActorID: sess.userID, IP: v.IP, Target: "user:" + strconv.FormatInt(sess.userID, 10),
			TargetLabel: sess.name + "（" + sess.username + "）", Summary: "结束 " + sess.name + " 的单点登录会话：" + endLabels[v.Reason],
			Detail: map[string]any{"reason": v.Reason, "result": protocol.SSOResultSuccess, "username": sess.username, "apps": len(sess.apps)}}
		if v.AppID != 0 {
			e.Detail["app_id"], e.Detail["protocol"] = v.AppID, v.Protocol
		}
		if v.ByAdmin {
			e.ActorID, e.Role = 0, protocol.AuditActorSystem
		}
		s.audit.Record(ctx, e)
	}
}

// random 返回 32 字节随机数的 base64url 写法，43 个字符。
func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b64(b)
}
