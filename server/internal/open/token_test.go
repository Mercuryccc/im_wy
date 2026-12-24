package open

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// open 调一个开放接口，来源 IP 在 inspect 的白名单里；want 是状态码，code 是失败时的错误码。检查失败响应的格式和请求编号。
func (e *env) open(t *testing.T, method, path, token, body string, want int, code string, out any) *httptest.ResponseRecorder {
	t.Helper()
	w, r := httptest.NewRecorder(), httptest.NewRequest(method, "/open/v1"+path, strings.NewReader(body))
	r.RemoteAddr = "10.10.2.15:4000"
	r.Header.Set("X-Forwarded-For", "192.0.2.1") // 不看这个
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	e.h.ServeHTTP(w, r)
	var bad protocol.OpenError
	_ = json.Unmarshal(w.Body.Bytes(), &bad)
	id := w.Header().Get("X-Request-Id")
	if w.Code != want || bad.Code != code || !strings.HasPrefix(id, "req_") || code != "" && (bad.RequestID != id || bad.Msg == "") {
		t.Fatalf("%s %s %s = %d %s（%s），应为 %d %s", method, path, body, w.Code, w.Body, id, want, code)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// register 登记一个应用并换令牌。
func (e *env) register(t *testing.T, body string) (app protocol.OpenAppCreateResponse, token string) {
	t.Helper()
	e.call(t, "POST", "", body, 201, &app)
	return app, e.token(t, app.App.AppID, app.AppSecret)
}

func (e *env) token(t *testing.T, appID, secret string) string {
	t.Helper()
	var got protocol.OpenTokenResponse
	e.open(t, "POST", "/auth/token", "", fmt.Sprintf(`{"app_id":%q,"app_secret":%q}`, appID, secret), 200, "", &got)
	if !strings.HasPrefix(got.AccessToken, "oat_") || len(got.AccessToken) != 47 || got.TokenType != "Bearer" || got.ExpiresIn != 7200 {
		t.Fatalf("令牌 = %+v", got)
	}
	return got.AccessToken
}

// valid 报告令牌现在还能不能认出应用。
func (e *env) valid(t *testing.T, token string) bool {
	t.Helper()
	id, err := e.svc.tokenApp(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	return id != 0
}

func TestToken(t *testing.T) {
	e := newEnv(t)
	app, first := e.register(t, inspect)
	e.now = t0.Add(time.Hour)
	second := e.token(t, app.App.AppID, app.AppSecret)
	if !e.valid(t, first) || !e.valid(t, second) || first == second {
		t.Error("新旧令牌应并存")
	}
	if e.now = e.now.Add(5 * time.Minute); e.valid(t, first) || !e.valid(t, second) {
		t.Error("旧令牌 5 分钟后失效，新的不受影响")
	}
	if e.now = t0.Add(3 * time.Hour); e.valid(t, second) {
		t.Error("2 小时后失效")
	}
	e.token(t, app.App.AppID, app.AppSecret)
	var rows int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM app_tokens").Scan(&rows); err != nil || rows != 1 {
		t.Errorf("过期的令牌应删掉：%d 条 %v", rows, err)
	}

	// 轮换：旧凭证 24 小时内仍可换令牌，已签发的令牌不受影响。
	current := e.token(t, app.App.AppID, app.AppSecret)
	var rotated protocol.OpenAppRotateSecretResponse
	e.call(t, "POST", "/1001/rotate-secret", "", 200, &rotated)
	if !e.valid(t, current) {
		t.Error("轮换不影响已签发的令牌")
	}
	e.now = e.now.Add(24*time.Hour - time.Second)
	e.token(t, app.App.AppID, app.AppSecret)
	e.now = e.now.Add(time.Second)
	e.audits = nil
	stale := fmt.Sprintf(`{"app_id":%q,"app_secret":%q}`, app.App.AppID, app.AppSecret)
	e.open(t, "POST", "/auth/token", "", stale, 401, "invalid_credentials", nil)
	e.token(t, app.App.AppID, rotated.AppSecret)
	e.open(t, "POST", "/auth/token", "", stale, 401, "invalid_credentials", nil) // 反复失败的一分钟内只记一条
	if len(e.audits) != 2 {
		t.Fatalf("操作日志 = %+v", e.audits)
	}
	l := e.audits[0]
	if l.Action != "open.token.issue" || l.Role != "app" || l.ActorID != 1001 || l.IP != "10.10.2.15" || l.Detail["event"] != "token" || l.Detail["result"] != "failed" ||
		l.Detail["error_code"] != "invalid_credentials" || l.Detail["http_status"] != 401 || !strings.HasPrefix(l.Detail["request_id"].(string), "req_") {
		t.Errorf("失败的日志 = %+v", l)
	}
	if l := e.audits[1]; l.Detail["result"] != "success" || l.Detail["error_code"] != nil || l.Summary != "换访问令牌" {
		t.Errorf("成功的日志 = %+v", l)
	}
	if raw, _ := json.Marshal(e.audits); strings.Contains(string(raw), "sk_") || strings.Contains(string(raw), "oat_") {
		t.Errorf("日志里有凭证或令牌：%s", raw)
	}
}

// 停用、来源 IP 不对、缺权限的请求也有次数上限，和正常请求分开、按来源 IP 计；同样的日志一分钟只写一条。
func TestDeniedLimited(t *testing.T) {
	for change, code := range map[string]string{`{"ip_allowlist":["10.10.3.0/24"]}`: "ip_not_allowed", `{"scopes":["file:upload"],"group_ids":[]}`: "scope_required", "": "app_disabled"} {
		e := newEnv(t)
		_, token := e.register(t, inspect)
		if change != "" {
			e.call(t, "PATCH", "/1001", change, 200, nil)
		} else {
			e.call(t, "POST", "/1001/disable", "", 200, nil)
		}
		e.audits, e.hits = nil, map[string]int{}
		for i := range openPerSec + 10 {
			if i < openPerSec {
				e.open(t, "POST", "/messages", token, `{}`, 403, code, nil)
			} else if w := e.open(t, "POST", "/messages", token, `{}`, 429, "rate_limited", nil); w.Header().Get("Retry-After") != "1" {
				t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
			}
		}
		if want := map[string]int{"open.denied 1001:10.10.2.15": openPerSec + 10}; len(e.audits) != 2 || !maps.Equal(e.hits, want) {
			t.Errorf("%s：写了 %d 条日志，计数 %v", code, len(e.audits), e.hits)
		}
		if l := e.audits[0]; l.Detail["event"] != "send" || !strings.HasPrefix(l.Summary, "发消息 · ") { // 还不知道发给谁
			t.Errorf("%s 的日志 = %+v", code, l)
		}
	}
}

func TestTokenRejected(t *testing.T) {
	e := newEnv(t)
	app, token := e.register(t, inspect)
	req := fmt.Sprintf(`{"app_id":%q,"app_secret":%q}`, app.App.AppID, app.AppSecret)
	e.open(t, "POST", "/auth/token", "", `{"app_id":"x"}`, 400, "invalid_request", nil)
	e.open(t, "POST", "/auth/token", "", `{"app_id":1}`, 400, "invalid_request", nil)
	e.open(t, "POST", "/auth/token", "", `{"app_id":"nobody","app_secret":"sk_x"}`, 401, "invalid_credentials", nil)
	e.open(t, "POST", "/auth/token", "", `{"app_id":"测试","app_secret":"sk_x"}`, 401, "invalid_credentials", nil)
	e.open(t, "POST", "/auth/token", "", `{"app_id":"`+strings.Repeat("x", openBodyMax)+`"}`, 413, "payload_too_large", nil)

	e.busy = "open"
	if w := e.open(t, "POST", "/auth/token", "", req, 429, "rate_limited", nil); w.Header().Get("Retry-After") != "2" {
		t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
	}
	e.busy, e.down = "", errors.New("连不上 Redis") // 计数不可用时放行
	e.token(t, app.App.AppID, app.AppSecret)
	e.down = nil

	// 停用后令牌仍认得出应用（要返回 app_disabled）；重新启用后不恢复。
	e.call(t, "POST", "/1001/disable", "", 200, nil)
	if !e.valid(t, token) {
		t.Error("停用后令牌应仍认得出应用")
	}
	e.audits = nil
	e.open(t, "POST", "/auth/token", "", req, 403, "app_disabled", nil)
	if l := e.audits[0]; l.Detail["result"] != "rejected" || l.Summary != "换访问令牌 · 应用已停用" {
		t.Errorf("被拒绝的日志 = %+v", l)
	}
	if e.call(t, "POST", "/1001/enable", "", 200, nil); e.valid(t, token) {
		t.Error("重新启用后，停用前的令牌不恢复")
	}
	e.token(t, app.App.AppID, app.AppSecret)
	e.call(t, "PATCH", "/1001", `{"ip_allowlist":["10.10.3.0/24"]}`, 200, nil)
	e.open(t, "POST", "/auth/token", "", req, 403, "ip_not_allowed", nil)
	e.call(t, "PATCH", "/1001", `{"scopes":["sso:login"],"group_ids":[],"ip_allowlist":["10.10.2.15"],"sso_protocol":"oidc","redirect_uris":["https://a.local/"]}`, 200, nil)
	e.open(t, "POST", "/auth/token", "", req, 403, "scope_required", nil)
}
