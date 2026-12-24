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
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 单点登录会话（docs/api/sso.md「单点登录会话」）。Cookie im_sso 是随机数，库里只存哈希；会话和聊天的登录各算各的。

// 会话的建立方式（sso_sessions.via）；统一登录页和工作台用 protocol.SSOMethod*。
const viaChat = "chat" // 浏览器端登录聊天

// Settings 读取统一认证设置，由 settings.Service 实现。
type Settings interface {
	SSOSettings(ctx context.Context) (protocol.SSOSettings, error)
}

// Sessions 建立和结束单点登录会话，都在调用方的事务 q 里做。
type Sessions struct{ settings Settings }

// NewSessions 返回 Sessions。
func NewSessions(st Settings) *Sessions { return &Sessions{settings: st} }

// session 是一个有效的会话。
type session struct {
	id        []byte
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
	Tickets []string `json:"tickets,omitempty"` // CAS 的票据，退出请求里要写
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
	r, err := q.SSOSession(ctx, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	st, err := s.settings.SSOSettings(ctx)
	if err != nil {
		return nil, err
	}
	if r.Status != "active" || !at.Before(r.ExpiresAt) || at.Sub(r.LastSeenAt) >= time.Duration(st.IdleTimeout)*time.Second {
		return nil, nil
	}
	v := &session{id: r.ID, userID: r.UserID, username: r.Username, name: r.DisplayName, authAt: r.AuthAt, expiresAt: r.ExpiresAt}
	if err := json.Unmarshal(r.Apps, &v.apps); err != nil {
		return nil, fmt.Errorf("单点登录会话 %s 登录过的系统：%w", v.sid(), err)
	}
	return v, nil
}

// open 为 l 建立会话，返回 Cookie 的值。浏览器带着同一个人的有效会话时沿用；带着别人的时先结束它，放在 ended 里。
func (s *Sessions) open(ctx context.Context, q *db.Queries, l login) (cookie string, sess *session, ended []*session, err error) {
	st, err := s.settings.SSOSettings(ctx)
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
		if err := q.RevokeSSOSession(ctx, db.RevokeSSOSessionParams{RevokedAt: nullTime(l.at), ID: old.id}); err != nil {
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
		sess.apps[i].Tickets = append(sess.apps[i].Tickets, ticket)
	}
	apps, err := json.Marshal(sess.apps)
	if err != nil {
		return err
	}
	return q.UseSSOSession(ctx, db.UseSSOSessionParams{Apps: apps, LastSeenAt: at, ID: sess.id})
}

// random 返回 32 字节随机数的 base64url 写法，43 个字符。
func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b64(b)
}
