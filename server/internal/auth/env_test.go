package auth

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

// 测试环境：每个验收测试都在内存 Store 和真实 MySQL（设置了 IM_TEST_MYSQL_DSN 时，CI 里总会设置）上各跑一遍。

const testPassword = "Test1234"

type env struct {
	t        *testing.T
	svc      *Service
	router   *gin.Engine
	clock    *fakeClock
	notes    *fakeNotifier
	logs     *syncBuffer
	settings *protocol.AdminLoginSettings
	depts    *fakeDepts
	seed     seeder
}

// seeder 准备测试数据：建账号、角色等是其他交付项（管理后台）的事，Store 里没有，所以测试直接写库。
type seeder interface {
	addUser(t *testing.T, username, name, hash string, mustChange bool) int64
	addRole(t *testing.T, userID int64, role string, deptID int64)
	setUserStatus(t *testing.T, id int64, status string)
	setWipe(t *testing.T, deviceID string)
	wipeDelivered(t *testing.T, deviceID string) (at time.Time, ok bool)
	review(t *testing.T, username, status, reason string, reviewerID int64, role string, at time.Time)
	sessionExpiry(t *testing.T, deviceID string) time.Time // 该设备最近一次登录的会话的刷新令牌到期时间
}

// revoke 吊销刷新令牌所在的会话。
func (e *env) revoke(refresh string) {
	e.t.Helper()
	sid, _, _ := parseRefreshToken(refresh)
	if err := e.svc.store.RevokeSession(context.Background(), sid, e.clock.Now(), "device_wiped"); err != nil {
		e.t.Fatal(err)
	}
}

// eachStore 在两种 Store 上各跑一遍 fn。
func eachStore(t *testing.T, fn func(t *testing.T, e *env)) {
	t.Run("mem", func(t *testing.T) {
		m := newMemStore()
		fn(t, newEnv(t, m, memSeeder{m}))
	})
	t.Run("mysql", func(t *testing.T) {
		db := mysqltest.New(t)
		fn(t, newEnv(t, NewMySQLStore(db), sqlSeeder{db}))
	})
}

func newMySQLEnv(t *testing.T) *env {
	t.Helper()
	conn := mysqltest.New(t)
	return newEnv(t, NewMySQLStore(conn), sqlSeeder{conn})
}

func newEnv(t *testing.T, store Store, seed seeder) *env {
	t.Helper()
	settings := DefaultLoginSettings()
	e := &env{t: t, clock: &fakeClock{now: time.Date(2027, 1, 11, 1, 0, 0, 0, time.UTC)}, notes: newFakeNotifier(),
		logs: &syncBuffer{}, settings: &settings, seed: seed,
		depts: &fakeDepts{items: []protocol.AuthRegisterDept{
			{ID: 1, Name: "本单位"}, {ID: 3, Name: "信息技术部", ParentID: ptr(int64(1))}, {ID: 4, Name: "综合办公室", ParentID: ptr(int64(1))},
		}, names: map[int64]string{1: "本单位", 3: "信息技术部", 4: "综合办公室", 7: "保卫处"}}}
	log := slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.svc = New(Config{Store: store, Notifier: e.notes, Settings: settingsFunc(func() protocol.AdminLoginSettings { return *e.settings }),
		Departments: e.depts, Hasher: &Hasher{Time: 1, Memory: 64, Threads: 1}, Log: log, Now: e.clock.Now})
	e.router = httpapi.NewRouter(NewHandler(e.svc).Register)
	return e
}

func ptr[T any](v T) *T { return &v }

// user 建一个可以登录的账号，密码是 testPassword。
func (e *env) user(username, name string) int64 {
	e.t.Helper()
	hash, err := e.svc.hasher.Hash(testPassword)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.seed.addUser(e.t, username, name, hash, false)
}

// ---- 请求 ----

type reqOpt func(*http.Request)

func withToken(tok string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

// withCookie 带上请求 Cookie（只有名和值）。
func withCookie(name, value string) reqOpt {
	return func(r *http.Request) { r.Header.Add("Cookie", name+"="+value) }
}

func withIP(ip string) reqOpt { return func(r *http.Request) { r.RemoteAddr = ip + ":40000" } }

func (e *env) do(method, path string, body any, opts ...reqOpt) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd *bytes.Reader
	switch b := body.(type) {
	case nil:
		rd = bytes.NewReader(nil)
	case string:
		rd = bytes.NewReader([]byte(b))
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.RemoteAddr = "10.10.3.21:40000"
	for _, o := range opts {
		o(req)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return v
}

// wantErr 检查失败响应的 HTTP 状态和错误码，返回 err 对象。
func wantErr(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) protocol.Error {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, status, rec.Body.String())
	}
	body := decode[protocol.ErrorBody](t, rec)
	if body.Err.Code != code || body.Err.Msg == "" {
		t.Fatalf("err = %+v, want code %q with a message", body.Err, code)
	}
	return body.Err
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body %s", rec.Code, status, rec.Body.String())
	}
}

// login 登录并返回响应；失败时测试失败。
func (e *env) login(username, platform string, deviceID string) protocol.AuthLoginResponse {
	e.t.Helper()
	rec := e.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Username: username, Password: testPassword,
		Device: protocol.AuthLoginDevice{Platform: platform, ID: deviceID, Name: "PC-" + platform}})
	wantStatus(e.t, rec, http.StatusOK)
	return decode[protocol.AuthLoginResponse](e.t, rec)
}

func (e *env) loginRec(username, password, platform string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Username: username, Password: password,
		Device: protocol.AuthLoginDevice{Platform: platform}})
}

// me 用访问令牌调 /me，返回 HTTP 状态。
func (e *env) me(token string) int {
	e.t.Helper()
	return e.do("GET", "/api/v1/auth/me", nil, withToken(token)).Code
}

// ---- 假的依赖 ----

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type kickRec struct{ deviceID, reason, msg string }

type closeRec struct {
	deviceID string
	code     int
}

type fakeNotifier struct {
	mu     sync.Mutex
	kicks  []kickRec
	closes []closeRec
	online map[string]bool
}

func newFakeNotifier() *fakeNotifier { return &fakeNotifier{online: map[string]bool{}} }

func (n *fakeNotifier) Kick(deviceID, reason, msg string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.kicks = append(n.kicks, kickRec{deviceID, reason, msg})
}

func (n *fakeNotifier) Close(deviceID string, code int, _ string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closes = append(n.closes, closeRec{deviceID, code})
}

func (n *fakeNotifier) Online(deviceID string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.online[deviceID]
}

func (n *fakeNotifier) takeKicks() []kickRec {
	n.mu.Lock()
	defer n.mu.Unlock()
	k := n.kicks
	n.kicks = nil
	return k
}

type settingsFunc func() protocol.AdminLoginSettings

func (f settingsFunc) LoginSettings(context.Context) (protocol.AdminLoginSettings, error) {
	return f(), nil
}

type fakeDepts struct {
	items []protocol.AuthRegisterDept
	names map[int64]string
}

func (d *fakeDepts) ForRegistration(context.Context) ([]protocol.AuthRegisterDept, error) {
	return d.items, nil
}

func (d *fakeDepts) Names(_ context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	for _, id := range ids {
		if n, ok := d.names[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// ---- 两种 Store 的测试数据 ----

type memSeeder struct{ m *memStore }

func (s memSeeder) addUser(_ *testing.T, username, name, hash string, mustChange bool) int64 {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	id := s.m.st.nextUser
	s.m.st.nextUser++
	s.m.st.users[id] = User{ID: id, Username: username, DisplayName: name, PasswordHash: hash, Status: userActive,
		MustChangePassword: mustChange}
	return id
}

func (s memSeeder) addRole(_ *testing.T, userID int64, role string, deptID int64) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.st.roles[userID] = append(s.m.st.roles[userID], Role{Role: role, DeptID: deptID})
}

func (s memSeeder) setUserStatus(_ *testing.T, id int64, status string) {
	_ = s.m.updateUser(id, func(u *User) { u.Status = status })
}

func (s memSeeder) setWipe(_ *testing.T, deviceID string) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	d := s.m.st.devices[deviceID]
	d.WipePending = true
	s.m.st.devices[deviceID] = d
}

func (s memSeeder) wipeDelivered(_ *testing.T, deviceID string) (time.Time, bool) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	at, ok := s.m.st.wiped[deviceID]
	return at, ok
}

func (s memSeeder) review(t *testing.T, username, status, reason string, reviewerID int64, role string, at time.Time) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	for id, r := range s.m.st.regs {
		if r.Username == username {
			r.Status, r.RejectReason, r.ReviewerID, r.ReviewerRole, r.ReviewedAt = status, reason, reviewerID, role, &at
			s.m.st.regs[id] = r
			return
		}
	}
	t.Fatalf("没有工号 %s 的申请", username)
}

func (s memSeeder) sessionExpiry(t *testing.T, deviceID string) time.Time {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	var latest memSession
	for _, ss := range s.m.st.sessions {
		if ss.DeviceID == deviceID && !ss.CreatedAt.Before(latest.CreatedAt) {
			latest = ss
		}
	}
	if latest.ID == nil {
		t.Fatalf("设备 %s 没有会话", deviceID)
	}
	return latest.ExpiresAt
}

type sqlSeeder struct{ db *sql.DB }

func (s sqlSeeder) exec(t *testing.T, q string, args ...any) sql.Result {
	t.Helper()
	res, err := s.db.ExecContext(context.Background(), q, args...)
	if err != nil {
		t.Fatalf("%s: %v", strings.Fields(q)[0], err)
	}
	return res
}

func (s sqlSeeder) addUser(t *testing.T, username, name, hash string, mustChange bool) int64 {
	now := time.Now().UTC()
	res := s.exec(t, `INSERT INTO users (username, display_name, password_hash, status, source, must_change_password, created_at, updated_at)
		VALUES (?, ?, ?, 'active', 'manual', ?, ?, ?)`, username, name, hash, mustChange, now, now)
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (s sqlSeeder) addRole(t *testing.T, userID int64, role string, deptID int64) {
	s.exec(t, `INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, ?, ?, ?)`, userID, role, deptID, time.Now().UTC())
}

func (s sqlSeeder) setUserStatus(t *testing.T, id int64, status string) {
	s.exec(t, `UPDATE users SET status = ? WHERE id = ?`, status, id)
}

func (s sqlSeeder) setWipe(t *testing.T, deviceID string) {
	s.exec(t, `UPDATE devices SET wipe_pending = TRUE WHERE id = ?`, deviceID)
}

func (s sqlSeeder) wipeDelivered(t *testing.T, deviceID string) (time.Time, bool) {
	t.Helper()
	var at sql.NullTime
	if err := s.db.QueryRowContext(context.Background(), `SELECT wipe_delivered_at FROM devices WHERE id = ?`, deviceID).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at.Time, at.Valid
}

func (s sqlSeeder) review(t *testing.T, username, status, reason string, reviewerID int64, role string, at time.Time) {
	var r any
	if reason != "" {
		r = reason
	}
	s.exec(t, `UPDATE registrations SET status = ?, reject_reason = ?, reviewer_id = ?, reviewer_role = ?, reviewed_at = ? WHERE username = ?`,
		status, r, reviewerID, role, at, username)
}

func (s sqlSeeder) sessionExpiry(t *testing.T, deviceID string) time.Time {
	var exp time.Time
	err := s.db.QueryRowContext(context.Background(),
		`SELECT expires_at FROM sessions WHERE device_id = ? ORDER BY created_at DESC LIMIT 1`, deviceID).Scan(&exp)
	if err != nil {
		t.Fatal(err)
	}
	return exp.UTC()
}
