package sso

import (
	"context"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

const (
	li   = int64(21)
	wang = int64(35)
)

// fakeSettings 是测试用的统一认证设置。
type fakeSettings struct{ v protocol.SSOSettings }

func (f *fakeSettings) SSOSettings(context.Context, *db.Queries) (protocol.SSOSettings, error) {
	return f.v, nil
}

func (f *fakeSettings) SetSSO(_ context.Context, _ int64, v protocol.SSOSettings) (protocol.SSOSettings, error) {
	old := f.v
	f.v = v
	return old, nil
}

type sessionEnv struct {
	*env
	s *Sessions
	q *db.Queries
}

func newSessionEnv(t *testing.T) *sessionEnv {
	e := &sessionEnv{env: newEnv(t)}
	e.s, e.q = e.svc.Sessions, db.New(e.conn)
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

func TestSessionEnd(t *testing.T) {
	e := newSessionEnv(t)
	cookies := map[string]string{}
	for _, d := range []string{"d1", "d2", ""} {
		cookies[d], _, _ = e.open(t, login{userID: li, via: viaChat, deviceID: d})
	}
	mine, _, _ := e.open(t, login{userID: wang, via: viaChat, deviceID: "d1"})
	end := func(devices []string, want int) {
		t.Helper()
		if list, err := e.s.endUser(t.Context(), e.q, li, devices, e.now); err != nil || len(list) != want {
			t.Errorf("结束 %v = %+v %v", devices, list, err)
		}
	}
	end([]string{}, 0)
	end([]string{"d1", "d9"}, 1)
	if e.find(t, cookies["d1"]) != nil || e.find(t, cookies["d2"]) == nil || e.find(t, cookies[""]) == nil {
		t.Error("应只结束记在 d1 下的")
	}
	for i, want := range []bool{true, false} {
		if sess, err := e.s.endCookie(t.Context(), e.q, cookies["d2"], e.now); err != nil || (sess != nil) != want {
			t.Errorf("第 %d 次按 Cookie 结束 = %+v %v", i+1, sess, err)
		}
	}
	e.now = t0.Add(2 * time.Hour) // 都空闲超时了：作废，但不算结束了一个有效的会话
	end(nil, 0)
	e.st.v.IdleTimeout = 4 * 3600
	if e.find(t, cookies[""]) != nil || e.find(t, mine) == nil {
		t.Error("应作废本人的全部会话，不动别人的")
	}
}

// 按 auth.SSO 的接口结束：Cookie 指向的不论是谁的都结束，再加上账号在这些终端下的；提交后才写日志。
func TestSessionsEnd(t *testing.T) {
	e := newSessionEnv(t)
	var sso auth.SSO = e.s
	other, _, _ := e.open(t, login{userID: wang, via: viaChat, deviceID: "d9"})
	chat, done, err := sso.ChatLogin(t.Context(), e.q, auth.SSOChatLogin{UserID: li, DeviceID: "d1", IP: "10.10.3.21", At: e.now})
	if err != nil || chat.MaxAge != 8*3600 || e.find(t, chat.Value) == nil {
		t.Fatalf("登录聊天 = %+v %v", chat, err)
	}
	done()
	done, err = sso.End(t.Context(), e.q, auth.SSOEnd{UserID: li, Devices: []string{"d1"}, Cookie: other, Reason: "logout", IP: "10.10.3.21", At: e.now})
	if err != nil || len(e.audits) != 0 || e.find(t, other) != nil || e.find(t, chat.Value) != nil {
		t.Fatalf("退出 = %v，日志 %+v", err, e.audits)
	}
	done()
	if len(e.audits) != 2 || e.audits[0].ActorID != wang || e.audits[1].ActorID != li || e.audits[1].Detail["reason"] != "logout" || e.audits[1].IP != "10.10.3.21" {
		t.Errorf("日志 = %+v", e.audits)
	}
}
