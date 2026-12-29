package ratelimit_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/admin"
	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/ca"
	"im/server/internal/client"
	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/im"
	"im/server/internal/kv"
	"im/server/internal/monitor"
	"im/server/internal/notice"
	"im/server/internal/open"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
	"im/server/internal/search"
	"im/server/internal/space"
	"im/server/internal/sso"
	"im/server/internal/workbench"
)

// full 当作计数都已经满了（先放行 pass 次），记下最后用的是哪条限额、按什么计数。
type full struct {
	pass int
	free bool // 同时进行的不限
	got  string
}

func (f *full) Allow(_ context.Context, _, subject string, lim kv.Limit, _ time.Time) (bool, time.Duration, error) {
	f.got = fmt.Sprintf("%d 次 / %v 按 %s", lim.Count, lim.Per, subject)
	f.pass--
	return f.pass >= 0, 7 * time.Second, nil
}

func (f *full) Acquire(_ context.Context, _, subject string, limit int, _ time.Duration, _ time.Time) (string, bool, error) {
	f.got = fmt.Sprintf("同时 %d 个 按 %s", limit, subject)
	return "", f.free, nil
}

func (f *full) Release(context.Context, string, string, string) error { return nil }

// oneSession 只有一个已登录的终端。
type oneSession struct{ auth.Store }

func (oneSession) SessionByAccess(context.Context, []byte) (auth.AccessSession, error) {
	far := time.Now().Add(time.Hour)
	return auth.AccessSession{UserID: 42, DeviceID: "dv_1", UserStatus: "active", Platform: protocol.PlatformWindows, AccessExpiresAt: far, ExpiresAt: far}, nil
}

// passwordless 打开了“从工作台免密打开”。
type passwordless struct{}

func (passwordless) WorkbenchLogin(context.Context) (bool, error) { return true, nil }

// 接口文档写明的限额都接在对应的接口上，超过时返回 429 rate_limited 和 Retry-After，不再往下执行。
// 发消息、转发、创建上传、申请下载票据、发布公告的限额在业务层检查，测试在各自的模块里。
func TestDocumentedLimits(t *testing.T) {
	counts := &full{}
	rl := ratelimit.New(counts, counts, nil)
	authH := auth.NewHandler(auth.New(auth.Config{Store: oneSession{}}))
	login := authH.RequireLogin(false)
	user := func(c *gin.Context) int64 { return auth.CurrentPrincipal(c).UserID }
	device := func(c *gin.Context) string { return auth.CurrentPrincipal(c).DeviceID }
	who := func(c *gin.Context) (int64, string) { return user(c), device(c) }
	orgH := org.NewHandler(org.New(org.Config{Presences: struct{ org.Presences }{}, Avatars: struct{ org.Avatars }{}}), login, user, device)
	adminH := admin.NewHandler(admin.New(admin.Config{}), login, who)
	auditH := audit.NewHandler(audit.NewService(nil, nil, audit.NewChain(nil, nil, "", nil), nil, nil, nil), login, user)
	fileH := file.NewHandler(file.New(file.Config{}), login, func(c *gin.Context) (int64, string, []byte) { return user(c), device(c), nil })
	searchH := search.NewHandler(search.NewService(nil, nil, nil, nil), login, user)
	dir := t.TempDir()
	if err := ca.Init(dir, []string{"im.internal"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	authority, err := ca.Open(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	caH := ca.NewHandler(ca.New(ca.Config{Authority: authority, Platforms: []string{protocol.PlatformWindows}}), login,
		func(c *gin.Context) ca.Device {
			return ca.Device{UserID: user(c), DeviceID: device(c), Platform: protocol.PlatformWindows}
		})
	clientH := client.NewHandler(nil, nil)
	imH := im.NewHandler(im.New(im.Config{}), login, user)
	spaceH := space.NewHandler(space.New(space.Config{}), login, user)
	noticeH := notice.NewHandler(notice.New(notice.Config{}), login, who, func(*http.Request) string { return "" })
	openH := open.NewHandler(open.New(open.Config{}), login, nil, user)
	workbenchH := workbench.NewHandler(workbench.Config{Settings: passwordless{}, Login: login, User: auth.CurrentPrincipal})
	var register []func(*gin.Engine)
	for _, h := range []interface {
		SetLimiter(*ratelimit.Limiter)
		Register(*gin.Engine)
	}{authH, orgH, adminH, auditH, fileH, searchH, imH, spaceH, noticeH, openH, caH, clientH, sso.NewHandler(sso.New(sso.Config{})), workbenchH} {
		h.SetLimiter(rl)
		register = append(register, h.Register)
	}
	register = append(register, monitor.NewHandler(monitor.New(monitor.Config{}), adminH.SysadminOnly(), user).Register)
	r := httpapi.NewRouter(register...)

	sid := base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	refresh := `{"refresh_token":"rt_` + sid + "." + base64.RawURLEncoding.EncodeToString(make([]byte, 32)) + `"}`
	const ip, me = "10.0.0.9", "42"
	for _, c := range []struct{ path, body, want string }{
		{"POST /auth/login", "", "20 次 / 1m0s 按 " + ip},
		{"POST /auth/refresh", refresh, "10 次 / 1m0s 按 s:" + sid},
		{"POST /auth/refresh", `{"refresh_token":"x"}`, "10 次 / 1m0s 按 ip:" + ip},
		{"POST /auth/password", "", "5 次 / 1m0s 按 " + me},
		{"POST /auth/devices/dv_2/logout", "", "10 次 / 1m0s 按 " + me},
		{"POST /auth/logout-others", "", "10 次 / 1m0s 按 " + me},
		{"POST /auth/register", "", "10 次 / 1h0m0s 按 " + ip},
		{"POST /auth/register/status", "", "10 次 / 1m0s 按 " + ip},
		{"PUT /auth/register", "", "10 次 / 1m0s 按 " + ip},
		{"GET /auth/register/departments", "", "60 次 / 1m0s 按 " + ip},
		{"GET /auth/password-policy", "", "60 次 / 1m0s 按 " + ip},
		{"GET /org/contacts/sync", "", "30 次 / 1m0s 按 " + me},
		{"GET /org/depts", "", "120 次 / 1m0s 按 " + me},
		{"GET /org/depts/1/members", "", "120 次 / 1m0s 按 " + me},
		{"GET /org/users/1", "", "120 次 / 1m0s 按 " + me},
		{"GET /org/me", "", "120 次 / 1m0s 按 " + me},
		{"GET /org/users/1/avatar", "", "300 次 / 1m0s 按 " + me},
		{"GET /org/presence", "", "60 次 / 1m0s 按 " + me},
		{"PATCH /org/me", "", "10 次 / 1m0s 按 " + me},
		{"PUT /org/presence/me", "", "10 次 / 1m0s 按 " + me},
		{"PUT /org/presence/idle", "", "10 次 / 1m0s 按 dv_1"},
		{"PUT /org/me/avatar", "", "10 次 / 1h0m0s 按 " + me},
		{"DELETE /org/me/avatar", "", "10 次 / 1h0m0s 按 " + me},
		{"GET /admin/users", "", "120 次 / 1m0s 按 " + me},
		{"POST /admin/users/export", "", "5 次 / 1m0s 按 " + me},
		{"POST /admin/import", "", "5 次 / 1m0s 按 " + me},
		{"GET /admin/monitor/overview", "", "120 次 / 1m0s 按 " + me},
		{"GET /audit/logs", "", "60 次 / 1m0s 按 " + me},
		{"PUT /files/uploads/up_1/chunks/0", "", "同时 6 个 按 " + me},
		{"POST /files/uploads", "", "同时 6 个 按 " + me},
		{"DELETE /files/uploads/up_1", "", "同时 6 个 按 " + me},
		{"POST /stickers", "", "同时 6 个 按 " + me},
		{"DELETE /stickers/1", "", "同时 6 个 按 " + me},
		{"PUT /stickers/order", "", "同时 6 个 按 " + me},
		{"POST /spaces/1/dirs", "", "同时 6 个 按 " + me},
		{"PATCH /spaces/1/entries/2", "", "同时 6 个 按 " + me},
		{"DELETE /spaces/1/trash", "", "同时 6 个 按 " + me},
		{"POST /spaces/1/files", "", "600 次 / 1m0s 按 " + me},
		{"PATCH /convs/1", "", "同时 6 个 按 " + me},
		{"POST /convs/1/members", "", "同时 6 个 按 " + me},
		{"DELETE /convs/1/members/2", "", "同时 6 个 按 " + me},
		{"PUT /convs/1/admins/2", "", "同时 6 个 按 " + me},
		{"DELETE /convs/1/admins/2", "", "同时 6 个 按 " + me},
		{"POST /convs/1/transfer-owner", "", "同时 6 个 按 " + me},
		{"POST /convs/1/leave", "", "同时 6 个 按 " + me},
		{"POST /convs/1/dissolve", "", "同时 6 个 按 " + me},
		{"POST /convs/groups", "", "同时 6 个 按 " + me},
		{"POST /convs/1/forward", "", "同时 6 个 按 " + me},
		{"POST /convs/1/messages/x/remind", "", "同时 6 个 按 " + me},
		{"PATCH /convs/1/settings", "", "同时 6 个 按 " + me},
		{"POST /ai/forward", "", "同时 6 个 按 " + me},
		{"POST /ai/chats", "", "同时 6 个 按 " + me},
		{"PATCH /ai/chats/1", "", "同时 6 个 按 " + me},
		{"DELETE /ai/chats/1", "", "同时 6 个 按 " + me},
		{"POST /notices", "", "同时 6 个 按 " + me},
		{"POST /notices/1/remind", "", "同时 6 个 按 " + me},
		{"POST /notices/1/recall", "", "同时 6 个 按 " + me},
		{"POST /notices/1/read", "", "同时 6 个 按 " + me},
		{"POST /notices/1/ack", "", "同时 6 个 按 " + me},
		{"POST /notices/drafts", "", "同时 6 个 按 " + me},
		{"PUT /notices/drafts/1", "", "同时 6 个 按 " + me},
		{"DELETE /notices/drafts/1", "", "同时 6 个 按 " + me},
		{"POST /convs/1/robots", "", "30 次 / 1m0s 按 " + me},
		{"DELETE /convs/1/robots/2", "", "同时 6 个 按 " + me},
		{"GET /search/messages?q=x", "", "5 次 / 1s 按 " + me},
		{"POST /ca/device-cert", "", "10 次 / 1h0m0s 按 dv_1"},
		{"POST /workbench/apps/5/login-code", "", "10 次 / 1m0s 按 " + me},
		{"GET /client/latest?platform=windows", "", "60 次 / 1m0s 按 " + ip},
		{"GET /client/downloads", "", "60 次 / 1m0s 按 " + ip},
		{"GET /client/tauri/windows/x86_64/1.0.0", "", "60 次 / 1m0s 按 " + ip},
		{"GET /client/files/im.apk", "", "同时 4 个 按 " + ip},
		{"GET /oauth2/authorize", "", "60 次 / 1m0s 按 " + ip},
		{"POST /oauth2/authorize", "", "60 次 / 1m0s 按 " + ip},
		{"GET /cas/login", "", "60 次 / 1m0s 按 " + ip},
		{"POST /sso/login", "", "20 次 / 1m0s 按 " + ip},
	} {
		counts.got, counts.pass, counts.free = "", 0, c.path == "POST /spaces/1/files"
		method, path, _ := strings.Cut(c.path, " ")
		if path == "/admin/users/export" || path == "/admin/import" || path == "/convs/1/robots/2" { // 先过每分钟多少次的那一条
			counts.pass = 1
		}
		prefix := "/api/v1"
		if strings.HasPrefix(path, "/oauth2/") || strings.HasPrefix(path, "/cas/") {
			prefix = ""
		}
		req := httptest.NewRequest(method, prefix+path, strings.NewReader(c.body))
		req.RemoteAddr = ip + ":40000"
		req.Header.Set("Authorization", "Bearer at_x")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if counts.got != c.want || w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), `"rate_limited"`) {
			t.Errorf("%s = %q，%d %q %s；要 %q", c.path, counts.got, w.Code, w.Header().Get("Retry-After"), w.Body, c.want)
		}
	}
}
