package stub

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// ---- 开放平台模块测试共用的工具 ----

// appClock 是可以拨动的时钟，传给 Server.now。
type appClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *appClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *appClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// appTestServer 起一个时钟可拨动的接口桩。
func appTestServer(t *testing.T) (*Server, *httptest.Server, *appClock) {
	t.Helper()
	clk := &appClock{t: time.Now()}
	s, srv := newTestServer(t, func(s *Server) { s.now = clk.now })
	return s, srv, clk
}

type appReq struct {
	method, path, token, cookie string
	ctype                       string // 缺省时有 body 为 application/json
	body                        any    // []byte 原样发送，其他编码成 JSON
	header                      map[string]string
}

type appResult struct {
	status  int
	body    []byte
	header  http.Header
	cookies []*http.Cookie
}

// appNoRedirect 不跟随 302，便于检查 Location。
var appNoRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func appDo(t *testing.T, srv *httptest.Server, r appReq) appResult {
	t.Helper()
	var rd io.Reader = http.NoBody
	switch b := r.body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	default:
		rd = bytes.NewReader(mustJSON(b))
	}
	target := r.path
	if strings.HasPrefix(target, "/") {
		target = srv.URL + target
	}
	req, err := http.NewRequest(r.method, target, rd)
	if err != nil {
		t.Fatal(err)
	}
	if r.ctype != "" {
		req.Header.Set("Content-Type", r.ctype)
	} else if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.token != "" {
		req.Header.Set("Authorization", "Bearer "+r.token)
	}
	if r.cookie != "" {
		req.Header.Set("Cookie", r.cookie)
	}
	for k, v := range r.header {
		req.Header.Set(k, v)
	}
	resp, err := appNoRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return appResult{status: resp.StatusCode, body: b, header: resp.Header, cookies: resp.Cookies()}
}

func (r appResult) cookie(name string) *http.Cookie {
	for _, c := range r.cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// appWant 要求指定的 HTTP 状态，返回解出的响应。
func appWant[T any](t *testing.T, r appResult, status int) T {
	t.Helper()
	if r.status != status {
		t.Fatalf("status = %d %s, want %d", r.status, r.body, status)
	}
	return decode[T](t, r.body)
}

// appErr 检查通用错误格式 {err:{code,msg}}。
func appErr(t *testing.T, r appResult, status int, code string) protocol.Error {
	t.Helper()
	e := decode[protocol.ErrorBody](t, r.body).Err
	if r.status != status || e.Code != code || e.Msg == "" {
		t.Fatalf("got %d %s, want %d %s", r.status, r.body, status, code)
	}
	return e
}

// appLogin 以 Windows 桌面端登录，返回访问令牌。
func appLogin(t *testing.T, srv *httptest.Server, username string) string {
	t.Helper()
	return login(t, srv, username, protocol.PlatformWindows).AccessToken
}

func appPNG(w, h int) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// ---- 应用管理 ----

func TestAppAdminCRUD(t *testing.T) {
	_, srv, _ := appTestServer(t)
	admin, lina := appLogin(t, srv, "IT0021"), appLogin(t, srv, "IT0002")

	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/apps", token: lina}), http.StatusForbidden, protocol.CodeForbidden)
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/apps"}), http.StatusUnauthorized, protocol.CodeUnauthorized)

	list := appWant[protocol.OpenAppListResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/apps", token: admin}), http.StatusOK)
	if len(list.Items) != 5 || list.Items[0].AppID != "old-attendance" || list.Items[4].AppID != "sso-test" {
		t.Fatalf("list = %+v", list.Items)
	}
	var inspect protocol.OpenApp
	for _, a := range list.Items {
		if a.ID == 7 {
			inspect = a
		}
	}
	if inspect.Name != "巡检脚本" || len(inspect.Groups) != 1 || inspect.Groups[0].Name != "项目周会" ||
		inspect.SecretLast4 != "cret" || inspect.IconURL != "/api/v1/apps/7/icon?v=1" ||
		inspect.VisibleScope.Depts == nil || len(*inspect.VisibleScope.Depts) != 1 || (*inspect.VisibleScope.Depts)[0].Name != "信息技术部" ||
		len(inspect.Kinds) != 1 || inspect.Kinds[0] != protocol.OpenAppKindServer || inspect.RedirectURIs == nil {
		t.Fatalf("app 7 = %+v", inspect)
	}

	// 校验：缺名称、缺权限范围。
	e := appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps", token: admin,
		body: protocol.OpenAppCreateRequest{Name: " "}}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if f, _ := e.Details["fields"].(map[string]any); f["name"] != "required" || f["scopes"] != "required" {
		t.Fatalf("details = %+v", e.Details)
	}
	// 单点登录要协议和回跳地址；CAS 回跳地址不能带查询参数。
	e = appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps", token: admin,
		body: protocol.OpenAppCreateRequest{Name: "门户", Scopes: []string{protocol.OpenScopeSSOLogin}, SSOProtocol: protocol.SSOProtocolCAS,
			VisibleScope: &protocol.OpenVisibleScope{All: true}, RedirectURIs: []string{"https://portal.unit.local/cas?x=1"}}}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	if f, _ := e.Details["fields"].(map[string]any); f["redirect_uris"] != "invalid" {
		t.Fatalf("details = %+v", e.Details)
	}
	valid := protocol.OpenAppCreateRequest{AppID: "sso-test", Name: "门户", Scopes: []string{protocol.OpenScopeMsgSend},
		VisibleScope: &protocol.OpenVisibleScope{DeptIDs: []int64{3}}, GroupIDs: []int64{1101}, IPAllowlist: []string{"10.0.0.0/8"}}
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps", token: admin, body: valid}),
		http.StatusConflict, protocol.CodeOpenAppIDTaken)
	for _, name := range []string{"巡检脚本", "ai 助手"} { // 不分大小写，也不能和自带应用同名
		valid.AppID, valid.Name = "", name
		appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps", token: admin, body: valid}),
			http.StatusConflict, protocol.CodeConflict)
	}
	valid.Name = "门户"
	created := appWant[protocol.OpenAppCreateResponse](t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps",
		token: admin, body: valid}), http.StatusCreated)
	if !strings.HasPrefix(created.AppSecret, "sk_") || !strings.HasPrefix(created.App.AppID, "app") ||
		created.App.SecretLast4 != created.AppSecret[len(created.AppSecret)-4:] || created.App.CreatedBy.ID != 9 ||
		created.App.Status != protocol.OpenAppStatusActive {
		t.Fatalf("created = %+v", created)
	}
	path := "/api/v1/admin/apps/" + strconv.FormatInt(created.App.ID, 10)

	// 修改：加上 sso:login 但没给协议。
	scopes := []string{protocol.OpenScopeMsgSend, protocol.OpenScopeSSOLogin}
	e = appErr(t, appDo(t, srv, appReq{method: http.MethodPatch, path: path, token: admin,
		body: protocol.OpenAppUpdateRequest{Scopes: &scopes}}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if f, _ := e.Details["fields"].(map[string]any); f["sso_protocol"] != "required" || f["redirect_uris"] != "required" {
		t.Fatalf("details = %+v", e.Details)
	}
	name := "门户网站"
	upd := appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodPatch, path: path, token: admin,
		body: protocol.OpenAppUpdateRequest{Name: &name}}), http.StatusOK)
	if upd.Name != name || upd.AppID != created.App.AppID || len(upd.GroupIDs) != 1 {
		t.Fatalf("updated = %+v", upd)
	}
	got := appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodGet, path: path, token: admin}), http.StatusOK)
	if got.Name != name {
		t.Fatalf("get = %+v", got)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/apps/1", token: admin}), http.StatusNotFound, protocol.CodeNotFound)
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/apps/999", token: admin}), http.StatusNotFound, protocol.CodeNotFound)
}

func TestAppDisableRotateIcon(t *testing.T) {
	_, srv, clk := appTestServer(t)
	admin := appLogin(t, srv, "IT0021")

	// 停用后换令牌返回 app_disabled，启用后恢复。
	dis := appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps/7/disable", token: admin}), http.StatusOK)
	if dis.Status != protocol.OpenAppStatusDisabled || dis.DisabledAt == nil {
		t.Fatalf("disabled = %+v", dis)
	}
	r := openPostToken(t, srv, "app7c2e91d4b03a", "sk_stub-inspect-secret")
	openWantErr(t, r, http.StatusForbidden, protocol.CodeOpenAppDisabled)
	en := appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps/7/enable", token: admin}), http.StatusOK)
	if en.Status != protocol.OpenAppStatusActive || en.DisabledAt != nil {
		t.Fatalf("enabled = %+v", en)
	}

	// 轮换：新旧 secret 在 24 小时内都能换令牌，之后旧的失效。
	rot := appWant[protocol.OpenAppRotateSecretResponse](t, appDo(t, srv, appReq{method: http.MethodPost,
		path: "/api/v1/admin/apps/7/rotate-secret", token: admin}), http.StatusOK)
	if !strings.HasPrefix(rot.AppSecret, "sk_") || rot.OldSecretExpiresAt.Sub(clk.now()) < 23*time.Hour {
		t.Fatalf("rotate = %+v", rot)
	}
	openGetToken(t, srv, "app7c2e91d4b03a", rot.AppSecret)
	openGetToken(t, srv, "app7c2e91d4b03a", "sk_stub-inspect-secret")
	clk.add(25 * time.Hour)
	openWantErr(t, openPostToken(t, srv, "app7c2e91d4b03a", "sk_stub-inspect-secret"), http.StatusUnauthorized, protocol.CodeOpenInvalidCredentials)
	admin = appLogin(t, srv, "IT0021") // 访问令牌已过期

	// 图标：上传后按版本号换地址，不登录也能取，统一转成 128×128 PNG。
	appErr(t, appDo(t, srv, appReq{method: http.MethodPut, path: "/api/v1/admin/apps/7/icon", token: admin, ctype: "text/plain",
		body: []byte("x")}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	appErr(t, appDo(t, srv, appReq{method: http.MethodPut, path: "/api/v1/admin/apps/7/icon", token: admin, ctype: "image/png",
		body: []byte("not a png")}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	appErr(t, appDo(t, srv, appReq{method: http.MethodPut, path: "/api/v1/admin/apps/7/icon", token: admin, ctype: "image/png",
		body: make([]byte, appIconMax+1)}), http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge)
	icon := appWant[protocol.OpenAppIconResponse](t, appDo(t, srv, appReq{method: http.MethodPut, path: "/api/v1/admin/apps/7/icon",
		token: admin, ctype: "image/png", body: appPNG(300, 200)}), http.StatusOK)
	if icon.IconURL != "/api/v1/apps/7/icon?v=2" {
		t.Fatalf("icon = %+v", icon)
	}
	got := appDo(t, srv, appReq{method: http.MethodGet, path: icon.IconURL})
	if got.status != http.StatusOK || got.header.Get("Content-Type") != "image/png" {
		t.Fatalf("icon get = %d %s", got.status, got.header)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(got.body))
	if err != nil || cfg.Width != appIconSize || cfg.Height != appIconSize {
		t.Fatalf("icon size = %+v %v", cfg, err)
	}
	if r := appDo(t, srv, appReq{method: http.MethodDelete, path: "/api/v1/admin/apps/7/icon", token: admin}); r.status != http.StatusNoContent {
		t.Fatalf("delete icon = %d", r.status)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/apps/7/icon"}), http.StatusNotFound, protocol.CodeNotFound)
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/apps/1/icon"}), http.StatusNotFound, protocol.CodeNotFound)
}

func TestAppGroupOptionsCallsLookup(t *testing.T) {
	_, srv, _ := appTestServer(t)
	admin := appLogin(t, srv, "IT0021")

	opts := appWant[protocol.OpenGroupOptionsResponse](t, appDo(t, srv, appReq{method: http.MethodGet,
		path: "/api/v1/admin/apps/group-options?q=" + url.QueryEscape("周会"), token: admin}), http.StatusOK)
	if len(opts.Items) != 1 || opts.Items[0].ID != 1101 || opts.Items[0].MemberCount != 3 {
		t.Fatalf("options = %+v", opts)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/apps/group-options", token: admin}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/apps/group-options?q=a&limit=51", token: admin}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)

	calls := appWant[protocol.OpenCallsResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/apps/calls", token: admin}), http.StatusOK)
	if calls.Total != 6 || calls.Failed != 2 || len(calls.Items) != 6 || calls.Items[0].ID != 7006 {
		t.Fatalf("calls = %+v", calls)
	}
	failed := appWant[protocol.OpenCallsResponse](t, appDo(t, srv, appReq{method: http.MethodGet,
		path: "/api/v1/admin/apps/calls?result=failed&limit=1", token: admin}), http.StatusOK)
	if failed.Total != 2 || len(failed.Items) != 1 || failed.NextCursor == "" {
		t.Fatalf("failed = %+v", failed)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/apps/calls?result=rejected", token: admin}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	retry := appWant[protocol.OpenCallRecord](t, appDo(t, srv, appReq{method: http.MethodPost,
		path: "/api/v1/admin/apps/calls/7006/retry", token: admin}), http.StatusOK)
	if retry.Result != protocol.OpenCallResultRetrying || retry.Attempts != 6 || retry.CanRetry {
		t.Fatalf("retry = %+v", retry)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps/calls/7006/retry", token: admin}),
		http.StatusConflict, protocol.CodeConflict)
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps/calls/7001/retry", token: admin}),
		http.StatusConflict, protocol.CodeConflict)
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/apps/calls/1/retry", token: admin}),
		http.StatusNotFound, protocol.CodeNotFound)

	// 应用和机器人信息：机器人只有所在群的成员能查到。
	lookup := "/api/v1/apps/lookup?app_ids=7&app_ids=1&app_ids=404&robot_ids=12"
	lk := appWant[protocol.OpenLookupResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: lookup, token: admin}), http.StatusOK)
	if len(lk.Apps) != 2 || lk.Apps[0].Name != "巡检脚本" || len(lk.Apps[0].CanDo) != 2 || len(lk.Apps[0].CannotDo) != 2 ||
		!lk.Apps[1].Builtin || len(lk.Apps[1].CanDo) != 0 || len(lk.Robots) != 1 || lk.Robots[0].Name != "告警机器人" {
		t.Fatalf("lookup = %+v", lk)
	}
	zm := appLogin(t, srv, "BG0041")
	lk = appWant[protocol.OpenLookupResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: lookup, token: zm}), http.StatusOK)
	if len(lk.Robots) != 0 || lk.Robots == nil {
		t.Fatalf("lookup by non-member = %+v", lk)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/apps/lookup", token: zm}), http.StatusBadRequest, protocol.CodeInvalidRequest)
}
