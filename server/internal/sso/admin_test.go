package sso

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// admin 以系统管理员的身份调后台接口，want 是错误码，为空表示成功。
func (e *sessionEnv) admin(t *testing.T, method, path, body, want string, out any) {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1/admin/sso"+path, strings.NewReader(body))
	r.Header.Set("X-Test-User", "9")
	r.RemoteAddr = "10.10.1.9:40000"
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	var fail protocol.ErrorBody
	if err := json.Unmarshal(w.Body.Bytes(), &fail); err != nil || fail.Err.Code != want || (w.Code == 200) != (want == "") {
		t.Fatalf("%s %s %s = %d %s，应为 %q", method, path, body, w.Code, w.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

// logged 直接写一条操作日志，返回它的 ID。
func (e *sessionEnv) logged(t *testing.T, at time.Time, action string, actor int64, target, summary, detail string) int64 {
	t.Helper()
	var id int64
	if err := e.conn.QueryRow("SELECT COALESCE(MAX(id), 0) + 1 FROM audit_log").Scan(&id); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO audit_log (id, at, actor_role, actor_id, action, target, target_label, summary, detail, ip, prev_hash, hash) VALUES (?, ?, 'user', ?, ?, ?, '', ?, ?, '10.10.3.21', '', '')`,
		id, at, actor, action, target, summary, detail)
	return id
}

func TestOverview(t *testing.T) {
	e := newOIDCEnv(t)
	oidc, cas, other := e.app(t, "test", false), e.casApp(t, "cas", casService), e.app(t, "other", false)
	e.exec(t, `UPDATE apps SET scopes = '["msg:send"]' WHERE id = ?`, other)
	e.exec(t, "UPDATE apps SET status = 'disabled', icon_version = 2, icon = 'x' WHERE id = ?", cas)
	for _, v := range []struct {
		before time.Duration
		action string
		app    int64
		result string
	}{{26 * time.Hour, "sso.login", oidc, "success"}, {30 * time.Minute, "sso.login", oidc, "success"}, {0, "sso.login", oidc, "wrong_password"}, {0, "sso.login", cas, "success"},
		{0, "sso.logout", cas, "success"}} {
		e.logged(t, t0.Add(-v.before), v.action, li, fmt.Sprintf("app:%d", v.app), "", fmt.Sprintf(`{"result":%q}`, v.result))
	}
	var got protocol.SSOOverview
	e.admin(t, "GET", "", "", "", &got)
	if got.Issuer != "https://im.local" || got.DiscoveryURL != "https://im.local/.well-known/openid-configuration" || got.CASURL != "https://im.local/cas" || got.Settings != e.st.v ||
		got.Keys.Current.Kid != "k-20270111-01" || got.Keys.Current.Alg != "RS256" || !got.Keys.Current.CreatedAt.Equal(t0) || got.Keys.Previous != nil || got.Today != (protocol.SSOLoginStats{Logins: 3, Rejected: 1}) {
		t.Errorf("概览 = %+v", got)
	}
	if len(got.Apps) != 2 {
		t.Fatalf("接入的系统 = %+v", got.Apps)
	}
	a, b := got.Apps[1], got.Apps[0]
	if a.App != (protocol.OpenAppRef{ID: oidc, Name: "测试系统 test"}) || a.Protocol != "oidc" || a.ClientID != "test" || a.ServiceURL != "" || a.IconURL != "" || a.TodayLogins != 2 || a.Status != "active" ||
		a.VisibleScope.Depts == nil || (*a.VisibleScope.Depts)[0].Name != "信息技术部" {
		t.Errorf("OIDC 应用 = %+v", a)
	}
	if b.App.ID != cas || b.Protocol != "cas" || b.ClientID != "" || b.ServiceURL != casService || b.IconURL == "" || b.TodayLogins != 1 || b.Status != "disabled" {
		t.Errorf("CAS 应用 = %+v", b)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/admin/sso/keys/rotate", nil))
	if w.Code != 403 {
		t.Errorf("不是系统管理员 = %d", w.Code)
	}
}

func TestSettings(t *testing.T) {
	e := newSessionEnv(t)
	body := `{"session_ttl":14400,"idle_timeout":14400,"slo_enabled":false,"workbench_login_enabled":true}`
	var got protocol.SSOSettings
	e.admin(t, "PUT", "/settings", body, "", &got)
	e.admin(t, "PUT", "/settings", body, "", nil)
	if want := (protocol.SSOSettings{SessionTTL: 14400, IdleTimeout: 14400, WorkbenchLoginEnabled: true}); got != want || e.st.v != want {
		t.Errorf("设置 = %+v %+v", got, e.st.v)
	}
	if len(e.audits) != 1 {
		t.Fatalf("没有变化时不写日志：%+v", e.audits)
	}
	want := map[string]any{"session_ttl": []any{28800.0, 14400.0}, "idle_timeout": []any{7200.0, 14400.0}, "workbench_login_enabled": []any{false, true}}
	if l := e.audits[0]; l.Action != "sso.settings.update" || l.ActorID != 9 || l.Role != "sysadmin" || l.IP != "10.10.1.9" || l.Target != "settings:sso" || !reflect.DeepEqual(l.Detail["changes"], want) {
		t.Errorf("操作日志 = %+v", l)
	}
	for _, bad := range []string{`[]`, `{"session_ttl":14400,"idle_timeout":1800,"slo_enabled":true}`, `{"session_ttl":14400,"idle_timeout":1800,"slo_enabled":true,"workbench_login_enabled":null}`, `{"session_ttl":14401,"idle_timeout":1800,"slo_enabled":true,"workbench_login_enabled":true}`,
		`{"session_ttl":14400,"idle_timeout":0,"slo_enabled":true,"workbench_login_enabled":true}`} {
		e.admin(t, "PUT", "/settings", bad, "invalid_request", nil)
	}
}

func TestRotate(t *testing.T) {
	e := newSessionEnv(t)
	var got protocol.SSOKeys
	e.admin(t, "POST", "/keys/rotate", "", "", &got)
	if got.Current.Kid != "k-20270111-02" || got.Previous == nil || got.Previous.Kid != "k-20270111-01" || got.Previous.ExpiresAt == nil || !got.Previous.ExpiresAt.Equal(t0.Add(24*time.Hour)) || got.Current.ExpiresAt != nil {
		t.Errorf("第一次 = %+v %+v", got.Current, got.Previous)
	}
	if l := e.audits[0]; len(e.audits) != 1 || l.Action != "sso.key.rotate" || l.Detail["kid"] != "k-20270111-02" || l.Detail["old_kid"] != "k-20270111-01" || l.ActorID != 9 {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	// 24 小时内再换：更早的那把立即删除。
	e.now = t0.Add(time.Hour)
	e.admin(t, "POST", "/keys/rotate", "", "", &got)
	var n int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM sso_keys").Scan(&n); err != nil || n != 2 || got.Current.Kid != "k-20270111-03" || got.Previous.Kid != "k-20270111-02" {
		t.Errorf("第二次 = %+v %+v，共 %d 把 %v", got.Current, got.Previous, n, err)
	}
	// 第二天从 01 起；旧的到期后不再显示。
	e.now = t0.Add(26 * time.Hour)
	if e.admin(t, "POST", "/keys/rotate", "", "", &got); got.Current.Kid != "k-20270112-01" || got.Previous.Kid != "k-20270111-03" {
		t.Errorf("第二天 = %+v %+v", got.Current, got.Previous)
	}
	e.now = t0.Add(51 * time.Hour)
	var v protocol.SSOOverview
	if e.admin(t, "GET", "", "", "", &v); v.Keys.Current.Kid != "k-20270112-01" || v.Keys.Previous != nil {
		t.Errorf("到期后 = %+v", v.Keys)
	}
}

func TestLogins(t *testing.T) {
	e := newOIDCEnv(t)
	e.now = time.Now().UTC().Truncate(time.Millisecond)
	oidc, cas := e.app(t, "test", false), e.casApp(t, "cas", casService)
	at := e.now.Add(-time.Hour)
	add := func(action string, actor int64, target, detail string) int64 {
		at = at.Add(time.Minute)
		return e.logged(t, at, action, actor, target, "x", detail)
	}
	mark := fmt.Sprintf(`"app_id":%d,"app_name":"早先的名字"`, cas)
	first := add("sso.login", li, fmt.Sprintf("app:%d", oidc), `{"app_name":"早先的名字","method":"password","protocol":"oidc","result":"success","username":"IT0021"}`)
	notice := add("sso.logout_notify", 0, "sso_notice:a", `{`+mark+`,"attempts":1,"protocol":"cas","result":"notify_retrying","user_id":21,"username":"IT0021"}`)
	add("sso.login", 0, fmt.Sprintf("app:%d", cas), `{"method":"password","protocol":"cas","result":"wrong_password","username":"IT9999"}`)
	add("sso.logout", 0, "user:35", `{"apps":1,"reason":"account_disabled","result":"success","username":"IT0035"}`)
	add("sso.logout", li, "user:21", fmt.Sprintf(`{"app_id":%d,"apps":1,"protocol":"cas","reason":"cas_logout","result":"success","username":"IT0021"}`, cas))
	add("sso.logout_notify", 0, "sso_notice:a", `{`+mark+`,"attempts":2,"protocol":"cas","result":"notify_failed","user_id":21,"username":"IT0021"}`)
	add("sso.code_exchange", li, "app:1", `{"result":"success"}`)
	e.logged(t, e.now.Add(-25*time.Hour), "sso.login", li, fmt.Sprintf("app:%d", oidc), "", `{"result":"success","username":"IT0021"}`)

	list := func(query string) (out protocol.SSOLoginsResponse) {
		t.Helper()
		e.admin(t, "GET", "/logins?"+query, "", "", &out)
		return out
	}
	all := list("")
	if all.Total != 5 || all.Rejected != 2 || len(all.Items) != 5 || all.NextCursor != "" {
		t.Fatalf("最近 24 小时 = %+v", all)
	}
	user, casRef := &protocol.UserRef{ID: li, DisplayName: "李想"}, &protocol.OpenAppRef{ID: cas, Name: "测试系统 cas"}
	want := []protocol.SSOLoginRecord{
		{User: user, Username: "IT0021", App: casRef, Protocol: "cas", Event: "logout", Result: "success"},
		{User: &protocol.UserRef{ID: wang, DisplayName: "王强"}, Username: "IT0035", Event: "logout", Result: "success"},
		{Username: "IT9999", App: casRef, Protocol: "cas", Event: "login", Method: "password", Result: "wrong_password"},
		{ID: notice, User: user, Username: "IT0021", App: casRef, Protocol: "cas", Event: "logout_notify", Result: "notify_failed"},
		{ID: first, User: user, Username: "IT0021", App: &protocol.OpenAppRef{ID: oidc, Name: "测试系统 test"}, Protocol: "oidc", Event: "login", Method: "password", Result: "success"},
	}
	for i, got := range all.Items {
		if want[i].ID == 0 {
			want[i].ID = got.ID
		}
		want[i].At, want[i].IP = got.At, "10.10.3.21"
		if !reflect.DeepEqual(got, want[i]) {
			t.Errorf("第 %d 条 = %+v，应为 %+v", i+1, got, want[i])
		}
	}
	for query, n := range map[string][2]int{"result=failed": {2, 2}, "result=success": {3, 0}, fmt.Sprintf("app_id=%d", cas): {3, 2}, fmt.Sprintf("app_id=%d&result=failed", oidc): {0, 0},
		"from=2020-01-01T00:00:00Z": {6, 2}} {
		if got := list(query); got.Total != n[0] || got.Rejected != n[1] || len(got.Items) != n[0] {
			t.Errorf("%s = %d 条，%d 条没成功，应为 %v", query, got.Total, got.Rejected, n)
		}
	}
	e.audits = nil
	one := list("limit=2")
	if two := list("limit=2&cursor=" + one.NextCursor); len(two.Items) != 2 || two.Items[0].ID != all.Items[2].ID || two.Total != 5 {
		t.Errorf("第二页 = %+v", two)
	}
	if l := e.audits[0]; len(e.audits) != 1 || l.Action != "sso.login_record.query" || l.ActorID != 9 || l.Role != "sysadmin" {
		t.Errorf("翻页只写一条查看日志：%+v", e.audits)
	}
	for _, q := range []string{"app_id=-1", "app_id=x", "result=rejected", "limit=201", "cursor=x", "from=x"} {
		e.admin(t, "GET", "/logins?"+q, "", "invalid_request", nil)
	}
}
