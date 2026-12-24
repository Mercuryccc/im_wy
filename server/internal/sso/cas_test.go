package sso

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

const casService = "https://cas.example.local/app"

// casApp 登记一个 CAS 应用，只有信息技术部的人能登录。
func (e *sessionEnv) casApp(t *testing.T, appID, service string) int64 {
	t.Helper()
	id := e.app(t, appID, false)
	e.exec(t, "UPDATE apps SET sso_protocol = 'cas', redirect_uris = JSON_ARRAY(?) WHERE id = ?", service, id)
	return id
}

type casReply struct {
	XMLName xml.Name `xml:"http://www.yale.edu/tp/cas serviceResponse"`
	User    string   `xml:"authenticationSuccess>user"`
	Failure struct {
		Code string `xml:"code,attr"`
		Msg  string `xml:",chardata"`
	} `xml:"authenticationFailure"`
}

// validate 像接入系统的后端那样校验票据，want 是失败的 code，为空表示成功。
func (e *sessionEnv) validate(t *testing.T, path, service, ticket, more, want string) string {
	t.Helper()
	r := httptest.NewRequest("GET", path+"?service="+url.QueryEscape(service)+"&ticket="+url.QueryEscape(ticket)+more, nil)
	r.RemoteAddr = "10.10.2.15:40000"
	if strings.Contains(more, "from=outside") {
		r.RemoteAddr = "10.10.3.1:40000"
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	var got casReply
	if err := xml.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || w.Header().Get("Content-Type") != "application/xml; charset=utf-8" {
		t.Fatalf("%s = %d %s %v", path, w.Code, w.Body, err)
	}
	if got.Failure.Code != want || (got.User != "") != (want == "") {
		t.Errorf("校验票据 = %s，应为 %q", w.Body, want)
	}
	return w.Body.String()
}

func casLogin(service, more string) string {
	return "/cas/login?service=" + url.QueryEscape(service) + more
}

func TestCAS(t *testing.T) {
	e := newLoginEnv(t)
	id := e.casApp(t, "cas", casService)
	service := casService + "?page=a%20b&x=1#top"

	// 没有会话：去统一登录页，输密码后带着票据跳回。
	to := e.browse(t, "GET", casLogin(service, ""), "", "")
	var info protocol.SSORequestInfo
	if e.api(t, "GET", "requests/"+to.Query().Get("sso_req"), "", "", "", &info); info.Protocol != "cas" || info.App.ID != id {
		t.Errorf("登录请求 = %+v", info)
	}
	var login protocol.SSOLoginResponse
	cookie := e.api(t, "POST", "login", loginBody(to.Query().Get("sso_req"), "IT0021", password), "", "", &login).Value
	to, _ = url.Parse(login.RedirectURL)
	ticket := to.Query().Get("ticket")
	if !strings.HasPrefix(login.RedirectURL, casService+"?page=a%20b&x=1&ticket=ST-") || to.Fragment != "top" || e.ttl["cas_ticket:"+ticket] != 5*time.Minute {
		t.Fatalf("跳回 = %s", to)
	}
	e.audits = nil
	body := e.validate(t, "/cas/p3/serviceValidate", service, ticket, "&renew=true", "")
	if want := `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas">
  <cas:authenticationSuccess>
    <cas:user>IT0021</cas:user>
    <cas:attributes>
      <cas:user_id>21</cas:user_id>
      <cas:name>李想</cas:name>
      <cas:dept_id>3</cas:dept_id>
      <cas:dept_name>信息技术部</cas:dept_name>
      <cas:authenticationDate>2027-01-11T02:05:12Z</cas:authenticationDate>
      <cas:isFromNewLogin>true</cas:isFromNewLogin>
      <cas:longTermAuthenticationRequestTokenUsed>false</cas:longTermAuthenticationRequestTokenUsed>
    </cas:attributes>
  </cas:authenticationSuccess>
</cas:serviceResponse>`; body != strings.Replace(want, "2027-01-11T02:05:12Z", t0.Format(time.RFC3339), 1) {
		t.Errorf("3.0 的响应 = %s", body)
	}
	if l := e.audits[0]; len(e.audits) != 1 || l.Action != "sso.code_exchange" || l.ActorID != id || l.Target != "user:21" || l.Summary != "校验票据" || l.Detail["protocol"] != "cas" {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	if strings.Contains(fmt.Sprint(e.audits)+e.logs.String(), ticket) {
		t.Error("日志里有票据")
	}

	// 有会话：直接签发；2.0 只给工号；不是刚输密码的不能满足 renew。
	issue := func() string {
		t.Helper()
		v := e.browse(t, "GET", casLogin(service, "&gateway=true"), "", cookie).Query().Get("ticket")
		if v == "" {
			t.Fatal("没有签发票据")
		}
		return v
	}
	body = e.validate(t, "/cas/serviceValidate", service, issue(), "", "")
	if strings.Contains(body, "attributes") {
		t.Errorf("2.0 不应有属性：%s", body)
	}
	e.validate(t, "/cas/p3/serviceValidate", service, issue(), "&renew=true", "INVALID_TICKET")
	to = e.browse(t, "GET", casLogin(service, "&renew=true&gateway=true"), "", cookie)
	var r request
	if e.stored(t, "sso:req:"+to.Query().Get("sso_req"), requestTTL, &r); to.Path != "/login" || !r.Reauth {
		t.Errorf("renew = %s %+v", to, r)
	}

	const p3 = "/cas/p3/serviceValidate"
	e.validate(t, p3, "", "ST-x", "", "INVALID_REQUEST")
	e.validate(t, p3, service, "", "", "INVALID_REQUEST")
	e.validate(t, p3, service, ticket, "", "INVALID_TICKET") // 用过了
	v := issue()
	e.validate(t, p3, casService, v, "", "INVALID_SERVICE") // 和签发时的原文不同，票据也作废
	e.validate(t, p3, service, v, "", "INVALID_TICKET")
	e.validate(t, p3, service, issue(), "&from=outside", "INVALID_SERVICE")
	e.exec(t, "UPDATE apps SET ip_allowlist = '[]'") // 没填白名单就不限来源
	e.validate(t, p3, service, issue(), "&from=outside", "")
	e.exec(t, "UPDATE apps SET ip_allowlist = '[\"10.10.2.0/24\"]'")
	v = issue()
	e.exec(t, "UPDATE users SET status = 'disabled' WHERE id = ?", li)
	e.validate(t, p3, service, v, "", "INVALID_TICKET")
	e.exec(t, "UPDATE users SET status = 'active' WHERE id = ?", li)
	v = issue()
	e.exec(t, "UPDATE apps SET status = 'disabled'")
	e.validate(t, p3, service, v, "", "INVALID_SERVICE")
	e.exec(t, "UPDATE apps SET status = 'active'")
	e.down = fmt.Errorf("Redis 停着")
	e.validate(t, p3, service, "ST-x", "", "INTERNAL_ERROR")
	e.down = nil

	charset := regexp.MustCompile("^ST-[A-Za-z0-9-]{43}$")
	for range ticketMax + 5 {
		if v = issue(); !charset.MatchString(v) {
			t.Errorf("票据只能有字母、数字和 -：%s", v)
		}
	}
	if got := e.find(t, cookie).apps; len(got) != 1 || len(got[0].Tickets) != ticketMax || got[0].Tickets[ticketMax-1] != v {
		t.Errorf("记下的票据 = %+v", got)
	}
}

func TestCASJSON(t *testing.T) {
	e := newLoginEnv(t)
	e.casApp(t, "cas", casService)
	cookie, _, _ := e.open(t, login{userID: li, via: viaChat})
	ticket := e.browse(t, "GET", casLogin(casService, ""), "", cookie).Query().Get("ticket")
	e.validate(t, "/cas/p3/serviceValidate", casService, ticket, "&format=yaml", "INVALID_REQUEST") // 没有取走票据
	for _, x := range []struct {
		format string
		want   map[string]any
	}{
		{"JSON", map[string]any{"authenticationSuccess": map[string]any{"user": "IT0021", "attributes": map[string]any{"user_id": "21", "name": "李想", "dept_id": 3.0, "dept_name": "信息技术部",
			"authenticationDate": t0.Format(time.RFC3339), "isFromNewLogin": false, "longTermAuthenticationRequestTokenUsed": false}}}},
		{"json", map[string]any{"authenticationFailure": map[string]any{"code": "INVALID_TICKET", "description": "票据无效、已过期或已使用"}}},
	} {
		r := httptest.NewRequest("GET", "/cas/p3/serviceValidate?format="+x.format+"&service="+url.QueryEscape(casService)+"&ticket="+ticket, nil)
		r.RemoteAddr = "10.10.2.15:40000"
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		var got map[string]map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" ||
			w.Header().Get("Content-Type") != "application/json; charset=utf-8" || len(got) != 1 || !reflect.DeepEqual(got["serviceResponse"], x.want) {
			t.Errorf("format=%s = %d %s %v", x.format, w.Code, w.Body, err)
		}
	}
}

func TestCASLoginErrors(t *testing.T) {
	e := newLoginEnv(t)
	e.casApp(t, "cas", casService)
	e.app(t, "oidc", false)
	others, _, _ := e.open(t, login{userID: wang, via: viaChat})
	for path, want := range map[string]string{
		"/cas/login": "/login", casLogin(casService+"/x", ""): "/login?sso_error=invalid_redirect_uri", casLogin("https://evil.example/?"+casService, ""): "/login?sso_error=invalid_redirect_uri",
		casLogin(casService+"?"+strings.Repeat("a", paramMax), ""):      "/login?sso_error=invalid_redirect_uri",
		casLogin(casService+"?"+strings.Repeat("\x01", stateMax*2), ""): "/login?sso_error=invalid_redirect_uri", // 存下来放大 6 倍
		casLogin("https://test.example.local/other", ""):                "/login?sso_error=app_unavailable",      // 登记的是 OIDC
		casLogin(casService+"?a=1", "&gateway=true"):                    casService + "?a=1",
	} {
		if to := e.browse(t, "GET", path, "", ""); to.String() != want {
			t.Errorf("%s = %s，应为 %s", path, to, want)
		}
	}
	for _, more := range []string{"", "&gateway=true"} { // 不在可登录范围：去登录页说明原因
		if to := e.browse(t, "GET", casLogin(casService, more), "", others); !strings.HasPrefix(to.String(), "/login?sso_req=sr_") {
			t.Errorf("不在范围 = %s", to)
		}
	}
	e.casApp(t, "again", casService) // 两个应用登记了同一个地址，用没有停用的那个
	e.exec(t, "UPDATE apps SET status = 'disabled' WHERE app_id = 'cas'")
	if to := e.browse(t, "GET", casLogin(casService, ""), "", ""); to.Query().Get("sso_req") == "" {
		t.Errorf("同一个地址 = %s", to)
	}
	e.exec(t, "UPDATE apps SET status = 'disabled'")
	if to := e.browse(t, "GET", casLogin(casService, ""), "", ""); to.String() != "/login?sso_error=app_unavailable" {
		t.Errorf("停用后 = %s", to)
	}
}

func TestCASLogout(t *testing.T) {
	e := newLoginEnv(t)
	id := e.casApp(t, "cas", casService)
	cookie, _, _ := e.open(t, login{userID: li, via: viaChat, deviceID: "d1"})
	keep, _, _ := e.open(t, login{userID: li, via: viaChat, deviceID: "d2"})
	ticket := e.browse(t, "GET", casLogin(casService, ""), "", cookie).Query().Get("ticket")
	e.audits = nil
	for _, x := range []struct{ path, want string }{
		{"/cas/logout?service=" + url.QueryEscape(casService+"?bye=1"), casService + "?bye=1"}, {"/cas/logout?service=https://evil.example/", "/login"}, {"/cas/logout", "/login"},
	} {
		if to := e.browse(t, "GET", x.path, "", cookie); to.String() != x.want {
			t.Errorf("%s = %s", x.path, to)
		}
	}
	e.alive(t, false, cookie)
	e.alive(t, true, keep)
	e.validate(t, "/cas/serviceValidate", casService, ticket, "", "INVALID_TICKET") // 会话结束前签发的票据也不能再用
	if d := e.audits[0].Detail; d["app_id"] != id || d["protocol"] != "cas" {
		t.Errorf("要记从哪个系统退出的：%+v", e.audits[0])
	}
	e.ended(t, "cas_logout", false, 1)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest("GET", "/cas/logout", nil))
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Name != "im_sso" || c[0].MaxAge >= 0 { //nolint:bodyclose // 测试的响应没有连接
		t.Errorf("应清除 Cookie：%+v", c)
	}
}
