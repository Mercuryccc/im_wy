package stub

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func workbenchPostCode(t *testing.T, srv *httptest.Server, token, appID string) appResult {
	t.Helper()
	return appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/workbench/apps/" + appID + "/login-code", token: token})
}

func TestWorkbenchApps(t *testing.T) {
	_, srv, _ := appTestServer(t)
	lina, wg := appLogin(t, srv, "IT0002"), appLogin(t, srv, "BW0051")

	list := appWant[protocol.WorkbenchAppsResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/workbench/apps", token: lina}),
		http.StatusOK)
	if len(list.Items) != 5 || !list.PasswordlessEnabled || list.Items[0].Key != protocol.WorkbenchBuiltinNotices ||
		list.Items[2].Key != protocol.WorkbenchBuiltinAI || list.Items[3].AppID != 5 || list.Items[3].HomeURL != "https://sso-test.unit.local/" ||
		list.Items[3].IconURL == "" || list.Items[4].AppID != 6 || list.Items[4].Kind != protocol.WorkbenchKindSSO {
		t.Fatalf("list = %+v", list)
	}
	list = appWant[protocol.WorkbenchAppsResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/workbench/apps", token: wg}),
		http.StatusOK)
	if len(list.Items) != 3 {
		t.Fatalf("list = %+v", list)
	}
	appErr(t, workbenchPostCode(t, srv, wg, "5"), http.StatusNotFound, protocol.CodeNotFound)
	appErr(t, workbenchPostCode(t, srv, lina, "7"), http.StatusNotFound, protocol.CodeNotFound)
	appErr(t, workbenchPostCode(t, srv, lina, "x"), http.StatusNotFound, protocol.CodeNotFound)
}

func TestWorkbenchLoginCode(t *testing.T) {
	_, srv, clk := appTestServer(t)
	lina, admin := appLogin(t, srv, "IT0002"), appLogin(t, srv, "IT0021")

	code := appWant[protocol.WorkbenchLoginCodeResponse](t, workbenchPostCode(t, srv, lina, "5"), http.StatusOK)
	if !strings.HasPrefix(code.Code, "wl_") || code.ExpiresIn != 60 ||
		code.OpenURL != srv.URL+"/sso/workbench?code="+url.QueryEscape(code.Code)+"&app_id=5" {
		t.Fatalf("code = %+v", code)
	}
	// 打开：建立会话，跳到首页；登录码只能用一次。
	r := appDo(t, srv, appReq{method: http.MethodGet, path: code.OpenURL})
	if u := ssoLocation(t, r); u.String() != "https://sso-test.unit.local/" {
		t.Fatalf("location = %s", u)
	}
	c := r.cookie(protocol.SSOCookieName)
	if c == nil || !c.HttpOnly || r.header.Get("Referrer-Policy") != "no-referrer" || r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("cookie = %+v header = %s", c, r.header)
	}
	cookie := c.Name + "=" + c.Value
	back := ssoLocation(t, appDo(t, srv, appReq{method: http.MethodGet, path: ssoAuthorizeURL("w1"), cookie: cookie}))
	if back.Query().Get("code") == "" {
		t.Fatalf("authorize = %s", back)
	}
	r = appDo(t, srv, appReq{method: http.MethodGet, path: code.OpenURL})
	if ssoLocation(t, r); r.cookie(protocol.SSOCookieName) != nil {
		t.Fatal("code reused")
	}

	// app_id 不符、过期：作废，跳首页但不建立会话。
	code = appWant[protocol.WorkbenchLoginCodeResponse](t, workbenchPostCode(t, srv, lina, "5"), http.StatusOK)
	r = appDo(t, srv, appReq{method: http.MethodGet, path: strings.Replace(code.OpenURL, "app_id=5", "app_id=6", 1)})
	if u := ssoLocation(t, r); u.Host != "cas-test.unit.local" || r.cookie(protocol.SSOCookieName) != nil {
		t.Fatalf("mismatch = %s %+v", u, r.cookies)
	}
	if r = appDo(t, srv, appReq{method: http.MethodGet, path: code.OpenURL}); r.cookie(protocol.SSOCookieName) != nil {
		t.Fatal("mismatched code still usable")
	}
	code = appWant[protocol.WorkbenchLoginCodeResponse](t, workbenchPostCode(t, srv, lina, "6"), http.StatusOK)
	clk.add(61 * time.Second)
	if r = appDo(t, srv, appReq{method: http.MethodGet, path: code.OpenURL}); r.cookie(protocol.SSOCookieName) != nil {
		t.Fatal("expired code still usable")
	}
	ssoPageErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/sso/workbench?code=x&app_id=7"}), protocol.SSOPageErrAppUnavailable)

	// 每人每分钟 10 次。
	clk.add(time.Minute)
	for range workbenchCodeRate {
		appWant[protocol.WorkbenchLoginCodeResponse](t, workbenchPostCode(t, srv, lina, "6"), http.StatusOK)
	}
	appErr(t, workbenchPostCode(t, srv, lina, "6"), http.StatusTooManyRequests, protocol.CodeRateLimited)

	// 关闭免密打开：不再签发，已签发的也作废。
	clk.add(time.Minute)
	code = appWant[protocol.WorkbenchLoginCodeResponse](t, workbenchPostCode(t, srv, lina, "5"), http.StatusOK)
	appWant[protocol.SSOSettings](t, appDo(t, srv, appReq{method: http.MethodPut, path: "/api/v1/admin/sso/settings", token: admin,
		body: protocol.SSOSettings{SessionTTL: 28800, IdleTimeout: 7200, SLOEnabled: true}}), http.StatusOK)
	list := appWant[protocol.WorkbenchAppsResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/workbench/apps", token: lina}),
		http.StatusOK)
	if list.PasswordlessEnabled || len(list.Items) != 5 {
		t.Fatalf("list = %+v", list)
	}
	appErr(t, workbenchPostCode(t, srv, lina, "5"), http.StatusForbidden, protocol.CodeFeatureDisabled)
	if r = appDo(t, srv, appReq{method: http.MethodGet, path: code.OpenURL}); r.cookie(protocol.SSOCookieName) != nil {
		t.Fatal("code usable after disabling")
	}

	// 免密打开写进最近登录。
	logins := appWant[protocol.SSOLoginsResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/sso/logins", token: admin}),
		http.StatusOK)
	found := false
	for _, l := range logins.Items {
		found = found || (l.Method == protocol.SSOMethodWorkbench && l.Result == protocol.SSOResultSuccess && l.User != nil && l.User.ID == 21)
	}
	if !found {
		t.Fatalf("logins = %+v", logins.Items)
	}
}
