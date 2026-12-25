package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/sso"
)

var errDown = errors.New("数据库断开")

// fake 代替其他模块：unread 是每个人的未读公告数，systems 是每个人工作台上的接入系统。
type fake struct {
	user    int64
	unread  map[int64]int
	systems map[int64][]protocol.OpenApp
	on      bool
	ai      map[int64]string // 每个人用不了 AI 的原因，没有的能用
	down    string           // 哪个模块出错
	issued  []sso.WorkbenchCode
	audits  []auth.AuditEntry
}

func (f *fake) err(what string) error {
	if f.down == what {
		return errDown
	}
	return nil
}

func (f *fake) Unread(_ context.Context, userID int64) (int, error) {
	return f.unread[userID], f.err("unread")
}

func (f *fake) WorkbenchLogin(context.Context) (bool, error) { return f.on, f.err("settings") }

func (f *fake) Status(_ context.Context, userID int64) (*protocol.AIStatusResponse, error) {
	return &protocol.AIStatusResponse{Available: f.ai[userID] == "", Msg: f.ai[userID]}, f.err("ai")
}

func (f *fake) OnWorkbench(_ context.Context, userID, appID int64) (out []protocol.OpenApp, err error) {
	for _, a := range f.systems[userID] {
		if appID == 0 || a.ID == appID {
			out = append(out, a)
		}
	}
	return out, f.err("systems")
}

func (f *fake) IssueWorkbenchCode(_ *http.Request, v sso.WorkbenchCode) (code, openURL string, err error) {
	f.issued = append(f.issued, v)
	return "wl_x", "https://im.example.local/sso/workbench?code=wl_x&app_id=5", f.err("codes")
}

func (f *fake) Record(_ context.Context, e auth.AuditEntry) { f.audits = append(f.audits, e) }

// call 用 user 的身份请求，返回响应。
func (f *fake) call(method, path string, user int64) *httptest.ResponseRecorder {
	f.user = user
	login := func(c *gin.Context) {
		if f.user == 0 {
			httpapi.WriteError(c, http.StatusUnauthorized, protocol.Error{Code: protocol.CodeUnauthorized, Msg: "请先登录"})
			c.Abort()
		}
	}
	h := NewHandler(Config{Notices: f, Systems: f, Settings: f, Codes: f, AI: f, Auditor: f, Login: login,
		User: func(*gin.Context) auth.Principal { return auth.Principal{UserID: f.user, DeviceID: "d1"} }})
	r := httptest.NewRequest(method, "/api/v1/workbench/apps"+path, nil)
	r.RemoteAddr = "10.10.3.21:40000"
	w := httptest.NewRecorder()
	httpapi.NewRouter(h.Register).ServeHTTP(w, r)
	return w
}

func newFake() *fake {
	return &fake{unread: map[int64]int{9: 2}, on: true, ai: map[int64]string{17: "还没有开放"}, systems: map[int64][]protocol.OpenApp{9: {
		{ID: 5, Name: "单点登录测试系统", Desc: "测试", IconURL: "/api/v1/apps/5/icon?v=1", HomeURL: "https://test.example.local/"},
		{ID: 7, Name: "报表", HomeURL: "https://report.example.local/"},
	}}}
}

func TestApps(t *testing.T) {
	f := newFake()
	builtin := func(badge int, ai string) []protocol.WorkbenchApp {
		return []protocol.WorkbenchApp{
			{Kind: "builtin", Key: "notices", Name: "公告", Desc: "单位和部门公告", Available: true, Badge: badge},
			{Kind: "builtin", Key: "spaces", Name: "文件库", Desc: "部门和群的文件空间", Available: true},
			{Kind: "builtin", Key: "ai", Name: "AI 助手", Desc: "问答、写作和文件库问答", Available: ai == "", UnavailableMsg: ai},
		}
	}
	systems := []protocol.WorkbenchApp{
		{Kind: "sso", AppID: 5, Name: "单点登录测试系统", Desc: "测试", IconURL: "/api/v1/apps/5/icon?v=1", HomeURL: "https://test.example.local/", Available: true},
		{Kind: "sso", AppID: 7, Name: "报表", HomeURL: "https://report.example.local/", Available: true},
	}
	for _, x := range []struct {
		user int64
		on   bool
		want []protocol.WorkbenchApp
	}{{9, true, append(builtin(2, ""), systems...)}, {9, false, append(builtin(2, ""), systems...)}, {17, true, builtin(0, "还没有开放")}} {
		f.on = x.on
		var got protocol.WorkbenchAppsResponse
		if w := f.call("GET", "", x.user); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("%d：%d %s", x.user, w.Code, w.Body)
		}
		if want := (protocol.WorkbenchAppsResponse{Items: x.want, PasswordlessEnabled: x.on}); !reflect.DeepEqual(got, want) {
			t.Errorf("%d：%+v", x.user, got)
		}
	}
	if w := f.call("GET", "", 0); w.Code != http.StatusUnauthorized {
		t.Errorf("没登录 = %d", w.Code)
	}
	for _, f.down = range []string{"unread", "settings", "systems"} {
		if w := f.call("GET", "", 9); w.Code != http.StatusInternalServerError {
			t.Errorf("%s 出错 = %d %s", f.down, w.Code, w.Body)
		}
	}
	f.down = "ai" // 只有 AI 那一格不能用，别的照常
	var got protocol.WorkbenchAppsResponse
	want := append(builtin(2, "AI 助手暂不可用，请稍后再试"), systems...)
	if w := f.call("GET", "", 9); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got.Items, want) {
		t.Errorf("AI 出错 = %d %+v", w.Code, got)
	}
}

func TestLoginCode(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	f := newFake()
	w := f.call("POST", "/5/login-code", 9)
	if want := `{"code":"wl_x","open_url":"https://im.example.local/sso/workbench?code=wl_x\u0026app_id=5","expires_in":60}`; w.Code != 200 || w.Body.String() != want || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("登录码 = %d %s", w.Code, w.Body)
	}
	if want := []sso.WorkbenchCode{{UserID: 9, AppID: 5, DeviceID: "d1", IP: "10.10.3.21"}}; !reflect.DeepEqual(f.issued, want) {
		t.Errorf("签发 = %+v", f.issued)
	}
	want := []auth.AuditEntry{{Action: "workbench.login_code", ActorID: 9, IP: "10.10.3.21", Target: "app:5", TargetLabel: "单点登录测试系统",
		Summary: "从工作台打开“单点登录测试系统”，签发一次性登录码", Detail: map[string]any{"app_id": int64(5), "device_id": "d1"}}}
	if !reflect.DeepEqual(f.audits, want) {
		t.Errorf("操作日志 = %+v", f.audits)
	}
	reject := func(path string, user int64, status int, code string) {
		t.Helper()
		if w := f.call("POST", path, user); w.Code != status || !strings.Contains(w.Body.String(), `"`+code+`"`) {
			t.Errorf("%s（%d）= %d %s", path, user, w.Code, w.Body)
		}
	}
	for _, path := range []string{"/6/login-code", "/0/login-code", "/-5/login-code", "/x/login-code"} {
		reject(path, 9, 404, "not_found")
	}
	reject("/5/login-code", 17, 404, "not_found") // 没有权限和没有这个系统一样
	reject("/5/login-code", 0, 401, "unauthorized")
	f.on = false
	reject("/5/login-code", 9, 403, "feature_disabled")
	f.on = true
	if len(f.issued) != 1 {
		t.Errorf("不该签发：%+v", f.issued)
	}
	for _, f.down = range []string{"settings", "systems", "codes"} {
		reject("/5/login-code", 9, 500, "internal")
	}
	if len(f.audits) != 1 || strings.Contains(logs.String(), "wl_") {
		t.Errorf("没签发的不写操作日志，服务日志里没有登录码：%d 条 %s", len(f.audits), logs.String())
	}
}
