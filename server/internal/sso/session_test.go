package sso

import (
	"context"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	li   = int64(21)
	wang = int64(35)
)

// fakeSettings 是测试用的统一认证设置。
type fakeSettings struct{ v protocol.SSOSettings }

func (f *fakeSettings) SSOSettings(context.Context) (protocol.SSOSettings, error) { return f.v, nil }

type sessionEnv struct {
	*env
	st *fakeSettings
	s  *Sessions
	q  *db.Queries
}

func newSessionEnv(t *testing.T) *sessionEnv {
	e := &sessionEnv{env: newEnv(t), st: &fakeSettings{protocol.SSOSettings{SessionTTL: 8 * 3600, IdleTimeout: 2 * 3600}}}
	e.s, e.q = NewSessions(e.st), db.New(e.conn)
	for id, name := range map[int64]string{li: "李想", wang: "王强"} {
		e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, source, created_at, updated_at) VALUES (?, ?, ?, '', 'manual', ?, ?)", id, fmt.Sprintf("IT%04d", id), name, t0, t0)
	}
	return e
}

func (e *sessionEnv) open(t *testing.T, l login) (cookie string, sess *session, ended []*session) {
	t.Helper()
	l.at = e.now
	err := e.svc.inTx(t.Context(), func(q *db.Queries) (err error) {
		cookie, sess, ended, err = e.s.open(t.Context(), q, l)
		return err
	})
	if err != nil || sess == nil || sess.userID != l.userID {
		t.Fatalf("建立会话 = %+v %v", sess, err)
	}
	return cookie, sess, ended
}

func (e *sessionEnv) find(t *testing.T, cookie string) *session {
	t.Helper()
	sess, err := e.s.find(t.Context(), e.q, cookieHash(cookie), e.now)
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func (e *sessionEnv) device(t *testing.T, sess *session) (via, device string) {
	t.Helper()
	if err := e.conn.QueryRow("SELECT via, COALESCE(device_id, '') FROM sso_sessions WHERE id = ?", sess.id).Scan(&via, &device); err != nil {
		t.Fatal(err)
	}
	return via, device
}

func TestSessionOpen(t *testing.T) {
	e := newSessionEnv(t)
	cookie, first, _ := e.open(t, login{userID: li, via: viaChat, deviceID: "d1"})
	if len(cookie) != 43 || len(first.sid()) != 32 || first.username != "IT0021" || first.name != "李想" || !first.authAt.Equal(t0) || !first.expiresAt.Equal(t0.Add(8*time.Hour)) {
		t.Fatalf("会话 = %q %+v", cookie, first)
	}
	var hash []byte
	if err := e.conn.QueryRow("SELECT token_hash FROM sso_sessions").Scan(&hash); err != nil || hex.EncodeToString(hash) != hex.EncodeToString(cookieHash(cookie)) {
		t.Errorf("库里应只有哈希：%x %v", hash, err)
	}

	// 同一个人在统一登录页再输一次密码：沿用，登录时间和有效期重新算，还记在原来的终端下。
	e.now, e.st.v.SessionTTL = t0.Add(time.Hour), 4*3600
	again, sess, ended := e.open(t, login{userID: li, cookie: cookie, via: protocol.SSOMethodPassword})
	if again != cookie || sess.sid() != first.sid() || ended != nil || !sess.authAt.Equal(e.now) || !e.find(t, cookie).expiresAt.Equal(t0.Add(5*time.Hour)) {
		t.Errorf("沿用 = %+v %v", sess, ended)
	}
	if via, device := e.device(t, sess); via != viaChat || device != "d1" {
		t.Errorf("沿用后 = %s %s", via, device)
	}
	// 从工作台打开：只重新算空闲时间，改记在这次的终端下。
	e.now = t0.Add(2 * time.Hour)
	_, sess, _ = e.open(t, login{userID: li, cookie: cookie, via: protocol.SSOMethodWorkbench, deviceID: "d2"})
	if _, device := e.device(t, sess); device != "d2" || !sess.authAt.Equal(t0.Add(time.Hour)) || !sess.expiresAt.Equal(t0.Add(5*time.Hour)) {
		t.Errorf("从工作台打开 = %+v %s", sess, device)
	}
	e.now = t0.Add(4*time.Hour - time.Millisecond)
	if e.find(t, cookie) == nil {
		t.Error("空闲时间应从工作台打开时重新算")
	}

	// 换一个人登录：先结束原来的。
	other, sess, ended := e.open(t, login{userID: wang, cookie: cookie, via: protocol.SSOMethodPassword})
	if other == cookie || len(ended) != 1 || ended[0].sid() != first.sid() || e.find(t, cookie) != nil || e.find(t, other).sid() != sess.sid() {
		t.Errorf("换人 = %+v %+v", sess, ended)
	}
	if next, sess, ended := e.open(t, login{userID: li, cookie: "x" + cookie, via: viaChat}); next == cookie || ended != nil || sess.sid() == first.sid() {
		t.Errorf("认不得的 Cookie = %+v %+v", sess, ended)
	}
}

func TestSessionExpiry(t *testing.T) {
	e := newSessionEnv(t)
	cookie, sess, _ := e.open(t, login{userID: li, via: protocol.SSOMethodPassword})
	use := func(app int64, ticket string) {
		t.Helper()
		if err := e.s.use(t.Context(), e.q, sess, app, ticket, e.now); err != nil {
			t.Fatal(err)
		}
	}
	e.now = t0.Add(2*time.Hour - time.Millisecond)
	use(7, "")
	use(8, "ST-1")
	use(8, "ST-2")
	if got := e.find(t, cookie); got == nil || fmt.Sprint(got.apps) != "[{7 []} {8 [ST-1 ST-2]}]" {
		t.Errorf("登录过的系统 = %+v", got)
	}
	e.now = t0.Add(3 * time.Hour)
	e.st.v = protocol.SSOSettings{SessionTTL: 4 * 3600, IdleTimeout: 1800} // 空闲超时马上按新的
	if e.find(t, cookie) != nil {
		t.Error("空闲超时后应失效")
	}
	e.st.v.IdleTimeout = 4 * 3600
	for e.now.Before(t0.Add(8 * time.Hour)) { // 有效期还是建立时的 8 小时，不顺延
		use(7, "")
		e.now = e.now.Add(time.Hour)
	}
	if e.find(t, cookie) != nil {
		t.Error("到期后应失效")
	}
	e.now = e.now.Add(-time.Millisecond)
	if e.find(t, cookie) == nil {
		t.Error("到期前应有效")
	}
	e.exec(t, "UPDATE users SET status = 'disabled' WHERE id = ?", li)
	if e.find(t, cookie) != nil {
		t.Error("账号停用后应失效")
	}
}
