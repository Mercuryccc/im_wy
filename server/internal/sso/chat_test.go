package sso

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
)

// chat 调登录模块的接口，返回响应里的 Cookie。
func (e *sessionEnv) chat(t *testing.T, path, body, token string, cookies map[string]string, out any) map[string]*http.Cookie {
	t.Helper()
	r := httptest.NewRequest("POST", "/api/v1/auth/"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	r.RemoteAddr = "10.10.3.21:40000"
	for k, v := range cookies {
		r.AddCookie(&http.Cookie{Name: k, Value: v}) //nolint:gosec // 请求里带的 Cookie，没有这些属性
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if (w.Code >= 300) != (out == nil && (path == "refresh" || path == "login")) {
		t.Fatalf("%s = %d %s", path, w.Code, w.Body)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]*http.Cookie{}
	for _, c := range w.Result().Cookies() { //nolint:bodyclose // 测试的响应没有连接
		got[c.Name] = c
	}
	return got
}

// browser 是登录了聊天的一个终端。
type browser struct {
	token, device, sso, refresh string
}

// login 在一个终端登录聊天；device、cookie 是它带来的终端编号和 im_sso。
func (e *sessionEnv) login(t *testing.T, username, platform, device, cookie string) browser {
	t.Helper()
	body, _ := json.Marshal(protocol.AuthLoginRequest{Username: username, Password: password, Device: protocol.AuthLoginDevice{Platform: platform, ID: device}}) //nolint:gosec // 测试账号的密码，要发给登录接口
	var res protocol.AuthLoginResponse
	got := e.chat(t, "login", string(body), "", map[string]string{"im_sso": cookie}, &res)
	b := browser{token: res.AccessToken, device: res.DeviceID, refresh: res.RefreshToken}
	if c := got["im_rt"]; c != nil {
		b.refresh = c.Value
	}
	if c := got["im_sso"]; c != nil {
		if b.sso = c.Value; !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != 8*3600 {
			t.Errorf("Cookie = %+v", c)
		}
	}
	return b
}

func (e *sessionEnv) alive(t *testing.T, want bool, cookies ...string) {
	t.Helper()
	for i, c := range cookies {
		if got := e.find(t, c) != nil; got != want {
			t.Errorf("第 %d 个会话有效 = %v", i+1, got)
		}
	}
}

// ended 检查上次以来写的 sso.logout：原因，是不是管理员引起的，条数。
func (e *sessionEnv) ended(t *testing.T, reason string, byAdmin bool, n int) {
	t.Helper()
	for _, a := range e.audits {
		if a.Action != "sso.logout" {
			continue
		}
		n--
		if a.Detail["reason"] != reason || strings.HasSuffix(a.Summary, "：") || a.Target != "user:21" || (a.Role == "system" && a.ActorID == 0) != byAdmin || (a.ActorID == li && a.IP == "10.10.3.21") == byAdmin {
			t.Errorf("日志 = %+v，应为 %s", a, reason)
		}
	}
	if n != 0 {
		t.Errorf("%s 的 sso.logout 差 %d 条", reason, n)
	}
	e.audits = nil
}

// 浏览器端登录聊天时建立会话，打开接入系统不用再输密码；桌面端、要改密码的不建立。
func TestChatLogin(t *testing.T) {
	e := newLoginEnv(t)
	e.app(t, "test", false)
	b := e.login(t, "IT0021", "web", "", "")
	client{e, "test", "secret-test", false, "10.10.2.15"}.code(t, b.sso, "")
	if via, device := e.device(t, e.find(t, b.sso)); via != viaChat || device != b.device {
		t.Errorf("会话 = %s %s", via, device)
	}
	if d := e.login(t, "IT0021", "windows", "", b.sso); d.sso != "" {
		t.Error("桌面端不应建立会话")
	}
	e.ended(t, "", false, 0)

	// 清了本地数据的同一个浏览器：终端编号换了，会话沿用，不因为挤掉原来的终端而结束。
	again := e.login(t, "IT0021", "web", "", b.sso)
	if again.sso != b.sso || again.device == b.device {
		t.Errorf("再次登录 = %+v", again)
	}
	e.alive(t, true, b.sso)
	if e.login(t, "IT0021", "web", again.device, b.sso).sso != b.sso {
		t.Error("同一终端重新登录应沿用会话")
	}
	e.ended(t, "", false, 0)

	other := e.login(t, "IT0035", "web", "", b.sso) // 换了别人
	e.alive(t, false, b.sso)
	e.alive(t, true, other.sso)
	e.ended(t, "switched", false, 1)

	e.chat(t, "logout", "", other.token, nil, nil)
	e.audits = nil
	b = e.login(t, "IT0021", "web", "", "")
	e.exec(t, "UPDATE users SET must_change_password = 1 WHERE id = ?", wang)
	if e.login(t, "IT0035", "web", "", b.sso).sso != "" {
		t.Error("要先改密码的不应建立会话")
	}
	e.alive(t, true, b.sso) // 也不动浏览器里原有的
	e.ended(t, "", false, 0)
}

// 别的网站的页面只能发表单，发不出 JSON：不能让人的浏览器登录成别人，连单点登录会话也换掉。
func TestChatLoginForged(t *testing.T) {
	e := newLoginEnv(t)
	r := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"IT0035","password":"`+password+`","device":{"platform":"web"},"x":"="}`))
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || w.Header().Get("Set-Cookie") != "" || !strings.Contains(w.Body.String(), `"content_type":"must_be_json"`) {
		t.Errorf("表单 = %d %s %v", w.Code, w.Body, w.Header())
	}
}

// 触发单点退出的各种情况（docs/api/sso.md「单点退出 · 触发」）。
func TestChatLogout(t *testing.T) {
	e := newLoginEnv(t)
	var web, page string // 浏览器登录聊天的会话，和同一个人在统一登录页建立的会话
	var win browser      // 桌面端
	var desk string      // 从桌面端的工作台建立的会话
	reset := func() browser {
		e.now = e.now.Add(time.Minute)
		e.exec(t, "DELETE FROM sso_sessions")
		b := e.login(t, "IT0021", "web", "", "")
		win = e.login(t, "IT0021", "windows", "", "")
		web = b.sso
		page, _, _ = e.open(t, login{userID: li, via: protocol.SSOMethodPassword})
		desk, _, _ = e.open(t, login{userID: li, via: protocol.SSOMethodWorkbench, deviceID: win.device})
		e.audits = nil
		return b
	}

	b := reset()
	if got := e.chat(t, "logout", "", b.token, nil, nil); got["im_sso"] == nil || got["im_sso"].MaxAge >= 0 || got["im_rt"].MaxAge >= 0 {
		t.Errorf("退出应清除两个 Cookie：%v", got)
	}
	e.alive(t, false, web)
	e.alive(t, true, page, desk)
	e.ended(t, "logout", false, 1)
	e.chat(t, "logout", "", b.token, map[string]string{"im_sso": page}, nil) // 令牌已经失效
	e.alive(t, false, page)
	e.ended(t, "logout", false, 1)
	e.chat(t, "logout", "", win.token, nil, nil)
	e.alive(t, false, desk)
	e.ended(t, "logout", false, 1)

	b = reset()
	e.chat(t, "devices/"+win.device+"/logout", "", b.token, nil, nil)
	e.alive(t, false, desk)
	e.alive(t, true, web, page)
	e.ended(t, "self_logout", false, 1)

	reset()
	e.chat(t, "logout-others", "", win.token, nil, nil)
	e.alive(t, false, web)
	e.alive(t, true, desk, page)
	e.ended(t, "self_logout", false, 1)

	reset()
	e.login(t, "IT0021", "web", "", "") // 另一个浏览器登录，把原来的挤下线
	e.alive(t, false, web)
	e.alive(t, true, desk, page)
	e.ended(t, "same_platform_login", false, 1)

	b = reset()
	rt := map[string]string{"im_rt": b.refresh}
	e.chat(t, "refresh", "", "", rt, &struct{}{})
	e.alive(t, true, web)
	e.chat(t, "refresh", "", "", rt, nil) // 换发过的刷新令牌又出现
	e.alive(t, false, web)
	e.alive(t, true, desk, page)
	e.ended(t, "refresh_reused", false, 1)

	// 别的账号在这台电脑上的终端被擦除：登录、刷新被拒时，只结束记在这台电脑下的。
	other := e.login(t, "IT0035", "windows", "", "")
	e.exec(t, "UPDATE devices SET wipe_pending = TRUE WHERE id = ?", other.device)
	for _, path := range []string{"login", "refresh"} {
		reset()
		var body any = protocol.AuthRefreshRequest{RefreshToken: win.refresh, DeviceID: win.device, OtherDeviceIDs: []string{other.device}}
		if path == "login" {
			body = protocol.AuthLoginRequest{Username: "IT0021", Password: password, Device: protocol.AuthLoginDevice{Platform: "windows", ID: win.device, OtherIDs: []string{other.device}}} //nolint:gosec // 测试账号的密码
		}
		raw, _ := json.Marshal(body)
		e.chat(t, path, string(raw), "", nil, nil)
		e.alive(t, false, desk)
		e.alive(t, true, web, page)
		e.ended(t, protocol.CARevokeDeviceWiped, false, 1)
	}

	accounts := e.svc.Accounts.(*auth.Service)
	for _, x := range []struct {
		reason string
		run    func() error
	}{
		{protocol.WSKickAdmin, func() error { return e.force(t, accounts, "", protocol.WSKickAdmin) }},
		{protocol.WSKickAccountDisabled, func() error {
			e.exec(t, "UPDATE users SET status = 'disabled' WHERE id = ?", li) // 停用账号时先改状态
			defer e.exec(t, "UPDATE users SET status = 'active' WHERE id = ?", li)
			return e.force(t, accounts, "", protocol.WSKickAccountDisabled)
		}},
		{protocol.CARevokeDeviceWiped, func() error { return e.force(t, accounts, win.device, protocol.CARevokeDeviceWiped) }},
		{protocol.WSKickDeviceRemoved, func() error {
			_, err := accounts.ForceLogoutDevice(t.Context(), win.device, protocol.WSKickDeviceRemoved)
			return err
		}},
	} {
		reset()
		if err := x.run(); err != nil {
			t.Fatal(err)
		}
		e.alive(t, false, web, page, desk)
		e.ended(t, x.reason, true, 3)
	}
	reset()
	if ok, err := accounts.ForceLogoutDevice(t.Context(), "dv_none", protocol.WSKickDeviceRemoved); ok || err != nil {
		t.Errorf("终端不存在 = %v %v", ok, err)
	}
	e.alive(t, true, web, page, desk)

	e.chat(t, "password", `{"old_password":"`+password+`","new_password":"Newpass99"}`, win.token, nil, nil)
	e.alive(t, false, web, page, desk)
	e.ended(t, "password_changed", false, 3)
}

// force 像后台那样在事务里让账号的终端下线。
func (e *sessionEnv) force(t *testing.T, accounts *auth.Service, device, reason string) error {
	t.Helper()
	var out *auth.ForcedLogout
	err := e.svc.inTx(t.Context(), func(q *db.Queries) (err error) {
		out, err = accounts.ForceLogout(t.Context(), q, li, device, reason)
		return err
	})
	if err == nil {
		if len(e.audits) > 0 {
			t.Error("提交以前不应写日志")
		}
		out.Done(false)
	}
	return err
}
