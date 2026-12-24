package auth

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

func TestMe(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		id := e.user("IT0001", "管理员")
		e.seed.addRole(t, id, protocol.AuthRoleSysadmin, 0)
		e.seed.addRole(t, id, protocol.AuthRoleDeptAdmin, 3)
		e.seed.addRole(t, id, protocol.AuthRoleDeptAdmin, 99) // 部门已不存在，不列
		res := e.login("IT0001", "web", "")
		rec := e.do("GET", "/api/v1/auth/me", nil, withToken(res.AccessToken))
		wantStatus(t, rec, http.StatusOK)
		me := decode[protocol.AuthMeResponse](t, rec)
		if me.ID != id || me.Username != "IT0001" || me.DisplayName != "管理员" || len(me.Roles) != 2 {
			t.Fatalf("me = %+v", me)
		}
		// 按角色名、部门 ID 排序。
		if me.Roles[0].Role != protocol.AuthRoleDeptAdmin || me.Roles[0].Dept == nil || me.Roles[0].Dept.Name != "信息技术部" ||
			me.Roles[1].Role != protocol.AuthRoleSysadmin || me.Roles[1].Dept != nil {
			t.Errorf("roles = %+v", me.Roles)
		}

		e.user("IT0002", "李娜")
		res = e.login("IT0002", "web", "")
		rec = e.do("GET", "/api/v1/auth/me", nil, withToken(res.AccessToken))
		if body := rec.Body.String(); !strings.Contains(body, `"roles":[]`) {
			t.Errorf("普通用户的 roles 应为空列表：%s", body)
		}
		wantErr(t, e.do("GET", "/api/v1/auth/me", nil), http.StatusUnauthorized, protocol.CodeUnauthorized)
		wantErr(t, e.do("GET", "/api/v1/auth/me", nil, withToken("at_nope")), http.StatusUnauthorized, protocol.CodeUnauthorized)
	})
}

func TestPasswordPolicy(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		rec := e.do("GET", "/api/v1/auth/password-policy", nil)
		wantStatus(t, rec, http.StatusOK)
		p := decode[protocol.AuthPasswordPolicy](t, rec)
		if p.MinLength != 8 || !slices.Equal(p.Rules, []string{"upper_lower", "digit", "not_username"}) || p.MinCharClasses != 0 {
			t.Errorf("policy = %+v", p)
		}
	})
}

// 首次登录强制改密：改密前只能调 /me 和 /password；改密后标记清除。
func TestMustChangePassword(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		hash, err := e.svc.hasher.Hash(testPassword)
		if err != nil {
			t.Fatal(err)
		}
		e.seed.addUser(t, "IT0050", "新员工", hash, true)
		res := e.login("IT0050", "windows", "")
		if !res.MustChangePassword {
			t.Fatal("登录响应应带 must_change_password")
		}
		wantStatus(t, e.do("GET", "/api/v1/auth/me", nil, withToken(res.AccessToken)), http.StatusOK)
		wantErr(t, e.do("GET", "/api/v1/auth/devices", nil, withToken(res.AccessToken)), http.StatusForbidden, protocol.CodePasswordChangeRequired)
		p, err := e.svc.Authenticate(context.Background(), res.AccessToken)
		if err != nil || !p.MustChangePassword {
			t.Fatalf("Authenticate = %+v, %v；其他模块据此拒绝", p, err)
		}

		rec := e.do("POST", "/api/v1/auth/password", protocol.AuthChangePasswordRequest{OldPassword: testPassword, NewPassword: "Newpass99"},
			withToken(res.AccessToken))
		wantStatus(t, rec, http.StatusNoContent)
		wantStatus(t, e.do("GET", "/api/v1/auth/devices", nil, withToken(res.AccessToken)), http.StatusOK)
		me := decode[protocol.AuthMeResponse](t, e.do("GET", "/api/v1/auth/me", nil, withToken(res.AccessToken)))
		if me.MustChangePassword {
			t.Error("改密后 must_change_password 应为 false")
		}
	})
}

// 修改密码：当前密码输错计入失败次数；新密码按规则校验；成功后其他终端下线，当前终端保持登录。
func TestChangePassword(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		web := e.login("IT0002", "web", "")
		win := e.login("IT0002", "windows", "")
		change := func(old, nw string) *httptest.ResponseRecorder {
			return e.do("POST", "/api/v1/auth/password", protocol.AuthChangePasswordRequest{OldPassword: old, NewPassword: nw}, withToken(win.AccessToken))
		}

		err := wantErr(t, change("", ""), http.StatusBadRequest, protocol.CodeInvalidRequest)
		if f := err.Details["fields"].(map[string]any); f["old_password"] != "required" || f["new_password"] != "required" {
			t.Errorf("fields = %v", f)
		}
		err = wantErr(t, change("wrong", "Newpass99"), http.StatusBadRequest, protocol.CodeAuthWrongOldPassword)
		if err.Details["remaining_attempts"] != float64(4) {
			t.Errorf("remaining_attempts = %v", err.Details["remaining_attempts"])
		}
		// 当前密码和登录共用失败次数。
		err = wantErr(t, e.loginRec("IT0002", "wrong", "android"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		if err.Details["remaining_attempts"] != float64(3) {
			t.Errorf("登录 remaining_attempts = %v, want 3", err.Details["remaining_attempts"])
		}

		err = wantErr(t, change(testPassword, "abc"), http.StatusBadRequest, protocol.CodeAuthWeakPassword)
		fr := err.Details["failed_rules"].([]any)
		if !slices.Equal(fr, []any{"min_length", "upper_lower", "digit"}) || err.Details["min_length"] != float64(8) {
			t.Errorf("details = %v", err.Details)
		}
		err = wantErr(t, change(testPassword, "It0002"), http.StatusBadRequest, protocol.CodeAuthWeakPassword)
		if fr := err.Details["failed_rules"].([]any); !slices.Equal(fr, []any{"min_length", "not_username"}) {
			t.Errorf("failed_rules = %v", fr)
		}

		wantStatus(t, change(testPassword, "Newpass99"), http.StatusNoContent)
		kicks := e.notes.takeKicks()
		if len(kicks) != 1 || kicks[0].deviceID != web.DeviceID || kicks[0].reason != protocol.WSKickPasswordChanged {
			t.Errorf("kicks = %+v", kicks)
		}
		if e.me(web.AccessToken) != http.StatusUnauthorized || e.me(win.AccessToken) != http.StatusOK {
			t.Error("改密后其他终端应下线，当前终端保持登录")
		}
		wantErr(t, e.loginRec("IT0002", testPassword, "web"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		rec := e.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Username: "IT0002", Password: "Newpass99",
			Device: protocol.AuthLoginDevice{Platform: "web"}})
		wantStatus(t, rec, http.StatusOK)
	})
}

// 本人终端列表、让另一个终端下线、退出其他全部终端。
func TestDevices(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		web := e.login("IT0002", "web", "")
		e.clock.advance(time.Minute)
		android := e.login("IT0002", "android", "")
		e.clock.advance(time.Minute)
		win := e.login("IT0002", "windows", "")
		e.notes.online[android.DeviceID] = true

		rec := e.do("GET", "/api/v1/auth/devices", nil, withToken(web.AccessToken))
		wantStatus(t, rec, http.StatusOK)
		list := decode[protocol.AuthDeviceListResponse](t, rec)
		var ids []string
		for _, d := range list.Items {
			ids = append(ids, d.ID)
		}
		if !slices.Equal(ids, []string{web.DeviceID, win.DeviceID, android.DeviceID}) {
			t.Fatalf("顺序应为本机在前、其余从新到旧：%v", ids)
		}
		if !list.Items[0].Current || list.Items[1].Current || list.Items[0].Name != "PC-web" || list.Items[0].IP != "10.10.3.21" {
			t.Errorf("items[0] = %+v", list.Items[0])
		}
		if !list.Items[2].Online || list.Items[2].LastSeenAt == nil || list.Items[1].Online || list.Items[1].LastSeenAt != nil {
			t.Errorf("在线状态不对：%+v", list.Items)
		}
		if list.OnExceed != protocol.AuthOnExceedKickOldest || len(list.Limits) != 3 || list.Limits[2] != (protocol.AuthDeviceLimit{Class: "mobile", Max: 1}) {
			t.Errorf("limits = %+v, on_exceed = %s", list.Limits, list.OnExceed)
		}

		err := wantErr(t, e.do("POST", "/api/v1/auth/devices/"+web.DeviceID+"/logout", nil, withToken(web.AccessToken)),
			http.StatusBadRequest, protocol.CodeInvalidRequest)
		if f := err.Details["fields"].(map[string]any); f["device_id"] != "current" {
			t.Errorf("fields = %v", f)
		}
		wantErr(t, e.do("POST", "/api/v1/auth/devices/dv_nope/logout", nil, withToken(web.AccessToken)), http.StatusNotFound, protocol.CodeNotFound)

		wantStatus(t, e.do("POST", "/api/v1/auth/devices/"+android.DeviceID+"/logout", nil, withToken(web.AccessToken)), http.StatusNoContent)
		kicks := e.notes.takeKicks()
		if len(kicks) != 1 || kicks[0].deviceID != android.DeviceID || kicks[0].reason != protocol.WSKickSelfLogout {
			t.Errorf("kicks = %+v", kicks)
		}
		if e.me(android.AccessToken) != http.StatusUnauthorized {
			t.Error("被下线的终端令牌应失效")
		}
		wantErr(t, e.do("POST", "/api/v1/auth/devices/"+android.DeviceID+"/logout", nil, withToken(web.AccessToken)), http.StatusNotFound, protocol.CodeNotFound)

		// 别人的终端当作不存在。
		e.user("IT0012", "张伟")
		other := e.login("IT0012", "windows", "")
		wantErr(t, e.do("POST", "/api/v1/auth/devices/"+other.DeviceID+"/logout", nil, withToken(web.AccessToken)), http.StatusNotFound, protocol.CodeNotFound)

		wantStatus(t, e.do("POST", "/api/v1/auth/logout-others", nil, withToken(web.AccessToken)), http.StatusNoContent)
		kicks = e.notes.takeKicks()
		if len(kicks) != 1 || kicks[0].deviceID != win.DeviceID {
			t.Errorf("kicks = %+v", kicks)
		}
		if e.me(web.AccessToken) != http.StatusOK || e.me(win.AccessToken) != http.StatusUnauthorized || e.me(other.AccessToken) != http.StatusOK {
			t.Error("退出其他终端只影响本人的其他终端")
		}
		wantStatus(t, e.do("POST", "/api/v1/auth/logout-others", nil, withToken(web.AccessToken)), http.StatusNoContent)
	})
}

// 管理后台用的强制下线。
func TestForceLogout(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		web := e.login("IT0002", "web", "")
		win := e.login("IT0002", "windows", "")
		ctx := context.Background()

		ok, err := e.svc.ForceLogoutDevice(ctx, web.DeviceID, protocol.WSKickDeviceRemoved)
		if err != nil || !ok {
			t.Fatalf("ForceLogoutDevice = %v, %v", ok, err)
		}
		if ok, _ := e.svc.ForceLogoutDevice(ctx, web.DeviceID, protocol.WSKickDeviceRemoved); ok {
			t.Error("已下线的终端再次下线应返回 false")
		}
		if ok, _ := e.svc.ForceLogoutDevice(ctx, "dv_nope", protocol.WSKickAdmin); ok {
			t.Error("不存在的终端应返回 false")
		}
		if ok, err := e.svc.ForceLogoutDevice(ctx, win.DeviceID, protocol.WSKickAdmin); err != nil || !ok {
			t.Fatalf("ForceLogoutDevice = %v, %v", ok, err)
		}
		kicks := e.notes.takeKicks()
		if len(kicks) != 2 || kicks[0] != (kickRec{web.DeviceID, protocol.WSKickDeviceRemoved, kickMsg(protocol.WSKickDeviceRemoved, "web")}) ||
			kicks[1].deviceID != win.DeviceID || kicks[1].reason != protocol.WSKickAdmin {
			t.Errorf("kicks = %+v", kicks)
		}
		if e.me(web.AccessToken) != http.StatusUnauthorized || e.me(win.AccessToken) != http.StatusUnauthorized {
			t.Error("强制下线后令牌应失效")
		}
		e.login("IT0002", "windows", win.DeviceID) // 强制下线后可以重新登录
	})
}

// 后台在自己的事务里让账号下线：事务回滚时什么都没发生，提交后令牌失效、终端收到 kicked。
func TestForceLogoutInTx(t *testing.T) {
	e := newMySQLEnv(t)
	id := e.user("IT0002", "李娜")
	web, win := e.login("IT0002", "web", ""), e.login("IT0002", "windows", "")
	e.notes.takeKicks()
	conn := e.svc.store.(*MySQLStore).db
	logout := func(deviceID string, commit bool) *ForcedLogout {
		t.Helper()
		tx, err := conn.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		f, err := e.svc.ForceLogout(context.Background(), db.New(tx), id, deviceID, protocol.WSKickAccountDisabled)
		if err != nil {
			t.Fatal(err)
		}
		if commit {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			f.Done(true)
		}
		return f
	}
	if f := logout("", false); len(f.Devices) != 2 || e.me(web.AccessToken) != http.StatusOK {
		t.Errorf("回滚后令牌应还能用：%v", f.Devices)
	}
	if f := logout(web.DeviceID, true); !slices.Equal(f.Devices, []string{web.DeviceID}) || e.me(web.AccessToken) != http.StatusUnauthorized ||
		e.me(win.AccessToken) != http.StatusOK {
		t.Errorf("只下线一个终端：%v", f.Devices)
	}
	logout("", true)
	if kicks := e.notes.takeKicks(); len(kicks) != 2 || kicks[1].deviceID != win.DeviceID || kicks[1].reason != protocol.WSKickAccountDisabled ||
		e.me(win.AccessToken) != http.StatusUnauthorized {
		t.Errorf("kicks = %+v", kicks)
	}
}

// 锁定账号列表要显示的时间和来源 IP；登录成功后清掉锁定时间。
func TestLockedAt(t *testing.T) {
	e := newMySQLEnv(t)
	e.user("IT0002", "李娜")
	row := func() (at sql.NullTime, ip string, n int) {
		t.Helper()
		if err := e.svc.store.(*MySQLStore).db.QueryRow("SELECT locked_at, failed_ip, failed_count FROM users WHERE username = 'IT0002'").
			Scan(&at, &ip, &n); err != nil {
			t.Fatal(err)
		}
		return at, ip, n
	}
	for i := 1; i <= 5; i++ {
		_, _ = e.svc.Login(context.Background(), protocol.AuthLoginRequest{Username: "IT0002", Password: "wrong",
			Device: protocol.AuthLoginDevice{Platform: "web"}}, "192.0.2.77", "")
		if at, ip, n := row(); n != i || ip != "192.0.2.77" || at.Valid != (i == 5) || i == 5 && !at.Time.Equal(e.svc.now()) {
			t.Fatalf("输错 %d 次：%v %s %d", i, at, ip, n)
		}
	}
	e.clock.advance(16 * time.Minute)
	e.login("IT0002", "web", "")
	if at, _, n := row(); at.Valid || n != 0 {
		t.Errorf("登录成功后 = %v %d", at, n)
	}
}
