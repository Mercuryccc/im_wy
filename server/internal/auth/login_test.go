package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"im/server/internal/db"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// 验收：密码错误返回剩余次数，第 5 次锁定 15 分钟；锁定期间密码正确也拒绝；到期后计数清零。
func TestLoginLockout(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0021", "王强")
		for i := 1; i <= 4; i++ {
			err := wantErr(t, e.loginRec("IT0021", "bad-password", "windows"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
			if got := err.Details["remaining_attempts"]; got != float64(5-i) {
				t.Fatalf("第 %d 次：remaining_attempts = %v, want %d", i, got, 5-i)
			}
		}
		err := wantErr(t, e.loginRec("IT0021", "bad-password", "windows"), http.StatusForbidden, protocol.CodeAuthAccountLocked)
		if err.Details["retry_after"] != float64(900) {
			t.Errorf("retry_after = %v, want 900", err.Details["retry_after"])
		}
		if err.Details["locked_until"] != "2027-01-11T01:15:00Z" {
			t.Errorf("locked_until = %v, want 2027-01-11T01:15:00Z", err.Details["locked_until"])
		}
		e.clock.advance(14 * time.Minute)
		wantErr(t, e.loginRec("IT0021", testPassword, "windows"), http.StatusForbidden, protocol.CodeAuthAccountLocked)

		e.clock.advance(time.Minute) // 锁定到期，计数从 0 开始
		err = wantErr(t, e.loginRec("IT0021", "bad-password", "windows"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		if err.Details["remaining_attempts"] != float64(4) {
			t.Errorf("锁定到期后 remaining_attempts = %v, want 4", err.Details["remaining_attempts"])
		}
		e.login("IT0021", "windows", "") // 登录成功后计数清零
		err = wantErr(t, e.loginRec("IT0021", "bad-password", "windows"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		if err.Details["remaining_attempts"] != float64(4) {
			t.Errorf("登录成功后 remaining_attempts = %v, want 4", err.Details["remaining_attempts"])
		}
	})
}

// 工号不存在时结果与密码错误完全相同，也计数并锁定；只差大小写的工号按不存在处理。
func TestLoginUnknownUsername(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0021", "王强")
		for i := 1; i <= 4; i++ {
			err := wantErr(t, e.loginRec("NOBODY", "x", "web"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
			if err.Details["remaining_attempts"] != float64(5-i) {
				t.Fatalf("第 %d 次：remaining_attempts = %v", i, err.Details["remaining_attempts"])
			}
		}
		wantErr(t, e.loginRec("NOBODY", "x", "web"), http.StatusForbidden, protocol.CodeAuthAccountLocked)
		wantErr(t, e.loginRec("it0021", testPassword, "web"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	})
}

// Redis 停着时，不存在的工号和已有的工号输错密码，结果仍然一样；审核中的申请照样看得到。
func TestLoginWithoutRedis(t *testing.T) {
	m := newMemStore()
	e := newEnv(t, m, memSeeder{m})
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 100 * time.Millisecond, MaxRetries: -1})
	defer func() { _ = rdb.Close() }()
	e.svc.attempts = kv.New(rdb, "").Attempts()
	e.user("IT0021", "王强")
	if rec := e.register(application("IT0090")); rec.Code != http.StatusCreated {
		t.Fatalf("申请 = %d %s", rec.Code, rec.Body)
	}
	for i := 1; i <= 4; i++ {
		known, unknown := e.loginRec("IT0021", "x", "web"), e.loginRec("NOBODY", "x", "web")
		err := wantErr(t, unknown, http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		if err.Details["remaining_attempts"] != float64(5-i) || known.Code != unknown.Code || known.Body.String() != unknown.Body.String() {
			t.Fatalf("第 %d 次：%s，%s", i, known.Body, unknown.Body)
		}
	}
	for _, name := range []string{"IT0021", "NOBODY"} {
		wantErr(t, e.loginRec(name, "x", "web"), http.StatusForbidden, protocol.CodeAuthAccountLocked)
	}
	wantErr(t, e.loginRec("IT0090", "x", "web"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	wantErr(t, e.loginRec("IT0090", "Regpass88", "web"), http.StatusForbidden, protocol.CodeAuthRegistrationPending)
	if s := e.logs.String(); strings.Count(s, "失败计数用不了 Redis") != 7 { // 每次请求只连一次
		t.Errorf("日志 = %s", s)
	}
}

func TestLoginValidation(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		rec := e.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Device: protocol.AuthLoginDevice{Platform: "mac", Name: strings.Repeat("名", 65)}})
		err := wantErr(t, rec, http.StatusBadRequest, protocol.CodeInvalidRequest)
		fields := err.Details["fields"].(map[string]any)
		for _, f := range []string{"username", "password", "device.platform", "device.name"} {
			if fields[f] == nil {
				t.Errorf("fields 里没有 %s：%v", f, fields)
			}
		}
		// 工号过长：不当成一次失败的登录，也不进操作日志
		long := strings.Repeat("a", usernameMaxLen+1)
		for path, body := range map[string]any{
			"login":           protocol.AuthLoginRequest{Username: long, Password: "x", Device: protocol.AuthLoginDevice{Platform: "web"}},
			"register/status": protocol.AuthRegisterStatusRequest{Username: long, Password: "x"},
		} {
			err := wantErr(t, e.do("POST", "/api/v1/auth/"+path, body), http.StatusBadRequest, protocol.CodeInvalidRequest)
			if f, _ := err.Details["fields"].(map[string]any); len(f) != 1 || f["username"] != "too_long" {
				t.Errorf("%s 的工号过长：%v", path, err.Details)
			}
		}
		wantErr(t, e.do("POST", "/api/v1/auth/login", "{not json"), http.StatusBadRequest, protocol.CodeInvalidRequest)
		wantErr(t, e.do("POST", "/api/v1/auth/login", `{"username":"`+strings.Repeat("a", 70000)+`"}`),
			http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge)
	})
}

// 停用的账号先校验密码再提示停用；停用后令牌立即失效。
func TestDisabledAccount(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		id := e.user("IT0035", "陈静")
		res := e.login("IT0035", "windows", "")
		e.seed.setUserStatus(t, id, userDisabled)
		if code := e.me(res.AccessToken); code != http.StatusUnauthorized {
			t.Errorf("停用后 /me = %d, want 401", code)
		}
		rec := e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID})
		wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)
		wantErr(t, e.loginRec("IT0035", "bad", "windows"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		wantErr(t, e.loginRec("IT0035", testPassword, "windows"), http.StatusForbidden, protocol.CodeAuthAccountDisabled)
	})
}

// 验收：同类型第二台终端登录后第一台收到 kicked，令牌失效；安卓和鸿蒙算同一类型；不同类型互不影响。
func TestSamePlatformKick(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		win1 := e.login("IT0002", "windows", "")
		web := e.login("IT0002", "web", "")
		android := e.login("IT0002", "android", "")
		if k := e.notes.takeKicks(); len(k) != 0 {
			t.Fatalf("不同类型的终端不应互相挤掉：%v", k)
		}

		win2 := e.login("IT0002", "windows", "")
		kicks := e.notes.takeKicks()
		if len(kicks) != 1 || kicks[0].deviceID != win1.DeviceID || kicks[0].reason != protocol.WSKickSamePlatformLogin {
			t.Fatalf("kicks = %+v, want win1 same_platform_login", kicks)
		}
		if !strings.Contains(kicks[0].msg, "Windows") {
			t.Errorf("提示语 %q 应说明是 Windows 电脑", kicks[0].msg)
		}
		if e.me(win1.AccessToken) != http.StatusUnauthorized || e.me(win2.AccessToken) != http.StatusOK || e.me(web.AccessToken) != http.StatusOK {
			t.Error("挤下线后旧终端的令牌应失效，新终端和其他类型的终端不受影响")
		}
		rec := e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: win1.RefreshToken, DeviceID: win1.DeviceID})
		wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)

		harmony := e.login("IT0002", "harmony", "")
		kicks = e.notes.takeKicks()
		if len(kicks) != 1 || kicks[0].deviceID != android.DeviceID || !strings.Contains(kicks[0].msg, "手机") {
			t.Fatalf("鸿蒙登录后 kicks = %+v, want android 被挤下线", kicks)
		}
		if e.me(harmony.AccessToken) != http.StatusOK || e.me(android.AccessToken) != http.StatusUnauthorized {
			t.Error("安卓和鸿蒙共用一个名额")
		}
	})
}

// 同一设备重新登录沿用设备 ID，不挤自己；设备 ID 属于别人或类型不同时新建。
func TestReloginSameDevice(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		e.user("IT0012", "张伟")
		first := e.login("IT0002", "windows", "")
		again := e.login("IT0002", "windows", first.DeviceID)
		if again.DeviceID != first.DeviceID {
			t.Errorf("同一设备重新登录 device_id = %s, want %s", again.DeviceID, first.DeviceID)
		}
		if k := e.notes.takeKicks(); len(k) != 0 {
			t.Errorf("同一设备重新登录不应推 kicked：%v", k)
		}
		if e.me(first.AccessToken) != http.StatusUnauthorized || e.me(again.AccessToken) != http.StatusOK {
			t.Error("重新登录后旧令牌应失效")
		}
		if other := e.login("IT0012", "windows", first.DeviceID); other.DeviceID == first.DeviceID {
			t.Error("别人的设备 ID 不能沿用")
		}
		if web := e.login("IT0002", "web", first.DeviceID); web.DeviceID == first.DeviceID {
			t.Error("类型不同的设备 ID 不能沿用")
		}
	})
}

// 管理员设为“拒绝新登录”、上限调到 2 时的处理。
func TestDeviceLimitSettings(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		e.settings.OnExceed = protocol.AuthOnExceedReject
		first := e.login("IT0002", "web", "")
		err := wantErr(t, e.loginRec("IT0002", testPassword, "web"), http.StatusForbidden, protocol.CodeAuthDeviceLimitReached)
		if err.Details["device_class"] != "web" || err.Details["max"] != float64(1) {
			t.Errorf("details = %v", err.Details)
		}
		again := e.login("IT0002", "web", first.DeviceID) // 同一设备重新登录不占新名额
		if again.DeviceID != first.DeviceID {
			t.Error("同一设备重新登录应沿用设备 ID")
		}

		e.settings.OnExceed = protocol.AuthOnExceedKickOldest
		e.settings.DeviceLimits = []protocol.AuthDeviceLimit{{Class: "windows", Max: 2}, {Class: "web", Max: 1}, {Class: "mobile", Max: 1}}
		a := e.login("IT0002", "windows", "")
		e.clock.advance(time.Second)
		b := e.login("IT0002", "windows", "")
		if k := e.notes.takeKicks(); len(k) != 0 {
			t.Fatalf("上限 2 时第二台不应挤掉第一台：%v", k)
		}
		e.clock.advance(time.Second)
		e.login("IT0002", "windows", "")
		k := e.notes.takeKicks()
		if len(k) != 1 || k[0].deviceID != a.DeviceID {
			t.Fatalf("第三台应挤掉最早登录的 %s，kicks = %+v", a.DeviceID, k)
		}
		if e.me(b.AccessToken) != http.StatusOK {
			t.Error("第二台不应受影响")
		}
	})
}

// 登录的允许网段：名单为空不限制；有名单时只允许名单里的 IP，不信任 X-Forwarded-For。
func TestIPAllowlist(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		e.settings.IPAllowlist = []string{"::ffff:10.10.0.0/112", "192.168.1.7", "bad-entry"}
		body := protocol.AuthLoginRequest{Username: "IT0002", Password: testPassword, Device: protocol.AuthLoginDevice{Platform: "web"}}
		wantStatus(t, e.do("POST", "/api/v1/auth/login", body, withIP("10.10.200.1")), http.StatusOK)
		wantStatus(t, e.do("POST", "/api/v1/auth/login", body, withIP("192.168.1.7")), http.StatusOK)
		forged := func(r *http.Request) { r.Header.Set("X-Forwarded-For", "10.10.1.1") }
		wantErr(t, e.do("POST", "/api/v1/auth/login", body, withIP("172.16.0.9"), forged), http.StatusForbidden, protocol.CodeIPNotAllowed)
	})
}

// 带着已被远程擦除的设备 ID 登录或刷新，返回 device_wiped。
func TestWipedDevice(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		res := e.login("IT0002", "windows", "")
		e.seed.setWipe(t, res.DeviceID)
		if at, ok := e.seed.wipeDelivered(t, res.DeviceID); ok {
			t.Errorf("还没连上就算送达了：%s", at)
		}
		// 别人带着这个设备 ID 登录：一样拒绝，不算送达，日志写明是哪台设备。
		e.user("IT0003", "周敏")
		audit := &recAuditor{}
		e.svc.audit = audit
		rec := e.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Username: "IT0003", Password: testPassword,
			Device: protocol.AuthLoginDevice{Platform: "windows", ID: res.DeviceID}})
		wantErr(t, rec, http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		if at, ok := e.seed.wipeDelivered(t, res.DeviceID); ok {
			t.Errorf("别人登录算成送达了：%s", at)
		}
		if len(audit.got) != 2 || audit.got[0].Action != "auth.login_failed" || audit.got[0].Detail["device_id"] != res.DeviceID || audit.got[1].Action != "auth.device_wiped" ||
			audit.got[1].Summary != "周敏使用的终端收到了对李娜的 Windows 终端下达的清除指令" || audit.got[1].Detail["by_device_id"] != nil {
			t.Errorf("日志 = %+v", audit.got)
		}
		sent := e.clock.Now()
		rec = e.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Username: "IT0002", Password: testPassword,
			Device: protocol.AuthLoginDevice{Platform: "windows", ID: res.DeviceID}})
		err := wantErr(t, rec, http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		if err.Details["device_id"] != res.DeviceID {
			t.Errorf("details = %v", err.Details)
		}
		e.clock.advance(time.Minute)
		rec = e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID})
		wantErr(t, rec, http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		if at, ok := e.seed.wipeDelivered(t, res.DeviceID); !ok || !at.Equal(sent.Truncate(time.Millisecond)) {
			t.Errorf("送达时间 = %s %v，应为第一次返回 device_wiped 的时间 %s", at, ok, sent)
		}
		other := e.login("IT0002", "windows", "")
		e.seed.setWipe(t, other.DeviceID)
		// 只知道设备 ID、令牌不是这台终端的，不算送达：乱写的、格式对但没有这个会话的、别的终端的。
		mine := e.login("IT0002", "android", "")
		for name, token := range map[string]string{"乱写的": "x", "没有的会话": other.RefreshToken[:4] + "A" + mine.RefreshToken[5:], "别的终端的": mine.RefreshToken} {
			rec = e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: token, DeviceID: other.DeviceID})
			wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)
			if at, ok := e.seed.wipeDelivered(t, other.DeviceID); ok {
				t.Errorf("%s令牌刷新以后算成送达了：%s", name, at)
			}
		}
		rec = e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: other.RefreshToken, DeviceID: mine.DeviceID})
		wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)
		if _, ok := e.seed.wipeDelivered(t, other.DeviceID); ok {
			t.Error("设备 ID 对不上也算成送达了")
		}
		// 下达擦除时会话已经吊销，它自己的令牌照样得到 device_wiped。
		e.revoke(other.RefreshToken)
		rec = e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: other.RefreshToken, DeviceID: other.DeviceID})
		wantErr(t, rec, http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		if _, ok := e.seed.wipeDelivered(t, other.DeviceID); !ok {
			t.Error("刷新令牌时收到 device_wiped 也算送达")
		}
		if e.me(res.AccessToken) != http.StatusUnauthorized {
			t.Error("被擦除的终端的访问令牌应失效")
		}
		// 账号停用以后才清除的：密码对就告诉那台机器，密码不对的不说。
		late := e.login("IT0003", "windows", "")
		e.seed.setWipe(t, late.DeviceID)
		e.seed.setUserStatus(t, late.User.ID, "disabled")
		body := protocol.AuthLoginRequest{Username: "IT0003", Password: "Wrong1234", Device: protocol.AuthLoginDevice{Platform: "windows", ID: late.DeviceID}}
		wantErr(t, e.do("POST", "/api/v1/auth/login", body), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		if _, ok := e.seed.wipeDelivered(t, late.DeviceID); ok {
			t.Error("密码不对也算成送达了")
		}
		body.Password = testPassword
		wantErr(t, e.do("POST", "/api/v1/auth/login", body), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		if _, ok := e.seed.wipeDelivered(t, late.DeviceID); !ok {
			t.Error("停用的账号登录时收到 device_wiped 也算送达")
		}
		body.Device.ID = ""
		wantErr(t, e.do("POST", "/api/v1/auth/login", body), http.StatusForbidden, protocol.CodeAuthAccountDisabled)
	})
}

// 换过账号登录的电脑存着几个设备 ID：不管现在是谁在用，哪一个已下达远程擦除，登录和刷新都要先清数据。
func TestWipedOtherDevice(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		e.user("IT0003", "周敏")
		first := e.login("IT0002", "windows", "")
		now := e.login("IT0003", "windows", "") // 同一台电脑，后来是周敏在用
		login := func(no, id string, others ...string) *httptest.ResponseRecorder {
			return e.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Username: no, Password: testPassword,
				Device: protocol.AuthLoginDevice{Platform: "windows", ID: id, OtherIDs: others}})
		}
		refresh := func(r *protocol.AuthLoginResponse, others ...string) *httptest.ResponseRecorder {
			rec := e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: r.RefreshToken, DeviceID: r.DeviceID, OtherDeviceIDs: others})
			if rec.Code == http.StatusOK {
				r.RefreshToken = decode[protocol.AuthRefreshResponse](t, rec).RefreshToken
			}
			return rec
		}
		// 没有下达过的、不认识的、空的，都不影响。
		wantStatus(t, refresh(&now, first.DeviceID, "dv_nope", ""), http.StatusOK)

		e.seed.setWipe(t, first.DeviceID)
		wantStatus(t, refresh(&now), http.StatusOK) // 没有上报的不受影响
		for name, rec := range map[string]*httptest.ResponseRecorder{"刷新": refresh(&now, "dv_nope", first.DeviceID), "登录": login("IT0003", now.DeviceID, first.DeviceID)} {
			if err := wantErr(t, rec, http.StatusForbidden, protocol.CodeAdminDeviceWiped); err.Details["device_id"] != first.DeviceID {
				t.Errorf("%s时的 details = %v", name, err.Details)
			}
		}
		if at, ok := e.seed.wipeDelivered(t, first.DeviceID); ok { // 设备 ID 不保密，别人带着它来不算送达
			t.Errorf("别的账号来算成送达了：%s", at)
		}
		// 令牌不是这台终端的，不说；会话已经吊销的照样告诉它。
		wantErr(t, e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: now.RefreshToken, DeviceID: "dv_nope", OtherDeviceIDs: []string{first.DeviceID}}),
			http.StatusUnauthorized, protocol.CodeUnauthorized)
		e.revoke(now.RefreshToken)
		wantErr(t, refresh(&now), http.StatusUnauthorized, protocol.CodeUnauthorized)
		wantErr(t, refresh(&now, first.DeviceID), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		// 它自己的账号来才算送达，哪怕带的是别的设备 ID。
		wantErr(t, login("IT0002", "", first.DeviceID), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		if _, ok := e.seed.wipeDelivered(t, first.DeviceID); !ok {
			t.Error("自己的账号登录没有算送达")
		}

		many := make([]string, protocol.AuthOtherDevicesMax+1)
		for field, rec := range map[string]*httptest.ResponseRecorder{"device.other_ids": login("IT0003", "", many...), "other_device_ids": refresh(&now, many...)} {
			err := wantErr(t, rec, http.StatusBadRequest, protocol.CodeInvalidRequest)
			if fields, _ := err.Details["fields"].(map[string]any); fields[field] != "too_many" {
				t.Errorf("%s 太多时 = %v", field, err.Details)
			}
		}
		wantStatus(t, login("IT0003", "", many[1:]...), http.StatusOK)
	})
}

// 本机要因为别的账号清空数据时，正在用的人的登录一起失效，日志记在被清除的人名下。
func TestWipedOtherDeviceEndsSession(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		a := e.user("IT0002", "李娜")
		b := e.user("IT0003", "周敏")
		c := e.user("IT0004", "王芳")
		e.settings.OnExceed = protocol.AuthOnExceedReject // 登录留着的话，清空以后就登录不了
		first := e.login("IT0002", "windows", "")
		now := e.login("IT0003", "windows", "")
		phone := e.login("IT0003", "android", "")
		audit := &recAuditor{}
		e.svc.audit = audit
		refresh := func(token, id string, others ...string) *httptest.ResponseRecorder {
			return e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: token, DeviceID: id, OtherDeviceIDs: others})
		}
		login := func(no, id string, others ...string) *httptest.ResponseRecorder {
			return e.do("POST", "/api/v1/auth/login", protocol.AuthLoginRequest{Username: no, Password: testPassword,
				Device: protocol.AuthLoginDevice{Platform: "windows", ID: id, OtherIDs: others}})
		}
		logs := func(want ...string) { // “动作 操作人 对象 终端”，别人的后面还有收到指令的终端
			t.Helper()
			got := []string{}
			for _, x := range audit.got {
				line := fmt.Sprintf("%s %d %s %v", x.Action, x.ActorID, x.Target, x.Detail["device_id"])
				if x.Action == "auth.device_wiped" {
					line += fmt.Sprintf(" %v %s", x.Detail["by_device_id"], x.TargetLabel)
				}
				if got = append(got, line); x.IP != "10.10.3.21" {
					t.Errorf("%s 的 IP = %q", line, x.IP)
				}
			}
			if audit.got = nil; !slices.Equal(got, want) {
				t.Errorf("日志 = %q，应为 %q", got, want)
			}
		}
		names := map[int64]string{a: "李娜（IT0002）", b: "周敏（IT0003）"}
		wiped := func(by, of int64, id, on string) string {
			return fmt.Sprintf("auth.device_wiped %d user:%d %s %s %s", by, of, id, on, names[of])
		}
		e.seed.setWipe(t, first.DeviceID)

		wantErr(t, refresh(now.RefreshToken, now.DeviceID, first.DeviceID), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		if e.me(now.AccessToken) != http.StatusUnauthorized || e.me(phone.AccessToken) != http.StatusOK {
			t.Error("应只有这台电脑上的登录失效")
		}
		if n := e.notes.closes; len(n) != 1 || n[0] != (closeRec{now.DeviceID, protocol.WSCloseUnauthenticated}) {
			t.Errorf("断开的连接 = %+v", n)
		}
		logs(wiped(b, a, first.DeviceID, now.DeviceID))
		wantErr(t, refresh(now.RefreshToken, now.DeviceID, first.DeviceID), http.StatusForbidden, protocol.CodeAdminDeviceWiped) // 没清干净，再来一次
		logs(wiped(b, a, first.DeviceID, now.DeviceID))

		now = e.login("IT0003", "windows", "")
		audit.got = nil
		wantErr(t, login("IT0003", now.DeviceID, first.DeviceID), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		if e.me(now.AccessToken) != http.StatusUnauthorized || e.me(phone.AccessToken) != http.StatusOK {
			t.Error("登录被拒后，应只有这台电脑上的登录失效")
		}
		logs(fmt.Sprintf("auth.login_failed %d user:%d %s", b, b, first.DeviceID), wiped(b, a, first.DeviceID, now.DeviceID))

		// 已换发过的刷新令牌照样算重复使用，整个会话吊销。
		now = e.login("IT0003", "windows", "")
		r := decode[protocol.AuthRefreshResponse](t, refresh(now.RefreshToken, now.DeviceID))
		audit.got = nil
		wantErr(t, refresh(now.RefreshToken, now.DeviceID, first.DeviceID), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		if e.me(r.AccessToken) != http.StatusUnauthorized {
			t.Error("旧令牌再次出现，会话应吊销")
		}
		logs(fmt.Sprintf("auth.refresh_reused %d user:%d %s", b, b, now.DeviceID), wiped(b, a, first.DeviceID, now.DeviceID))

		// 两个账号的都下达了：别人的排在前面，自己的照样记成送达；别人的各写一条。
		e.seed.setWipe(t, now.DeviceID)
		if err := wantErr(t, login("IT0004", "", first.DeviceID, now.DeviceID), http.StatusForbidden, protocol.CodeAdminDeviceWiped); err.Details["device_id"] != first.DeviceID {
			t.Errorf("details = %v", err.Details)
		}
		logs(fmt.Sprintf("auth.login_failed %d user:%d %s", c, c, first.DeviceID), wiped(c, a, first.DeviceID, "<nil>"), wiped(c, b, now.DeviceID, "<nil>"))
		wantErr(t, login("IT0003", "", first.DeviceID, now.DeviceID), http.StatusForbidden, protocol.CodeAdminDeviceWiped)
		_, own := e.seed.wipeDelivered(t, now.DeviceID)
		if _, other := e.seed.wipeDelivered(t, first.DeviceID); !own || other {
			t.Errorf("送达：自己的 %v，别人的 %v", own, other)
		}
	})
}

// 验收：刷新后新的刷新令牌从刷新时起 30 天有效；用过的旧刷新令牌再用被拒绝，并吊销整个会话。
func TestRefresh(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		res := e.login("IT0002", "android", "")
		if res.AccessExpiresIn != 7200 || res.RefreshExpiresIn != 2592000 || !strings.HasPrefix(res.AccessToken, "at_") ||
			!strings.HasPrefix(res.RefreshToken, "rt_") || !strings.HasPrefix(res.DeviceID, "dv_") {
			t.Fatalf("登录响应 = %+v", res)
		}
		e.clock.advance(20 * 24 * time.Hour)
		rec := e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID})
		wantStatus(t, rec, http.StatusOK)
		r1 := decode[protocol.AuthRefreshResponse](t, rec)
		if r1.RefreshExpiresIn != 2592000 || r1.RefreshToken == res.RefreshToken || r1.AccessToken == res.AccessToken {
			t.Fatalf("刷新响应 = %+v", r1)
		}
		if exp := e.seed.sessionExpiry(t, res.DeviceID); !exp.Equal(e.clock.Now().Add(30 * 24 * time.Hour)) {
			t.Errorf("刷新后到期时间 = %v, want %v", exp, e.clock.Now().Add(30*24*time.Hour))
		}
		if e.me(res.AccessToken) != http.StatusUnauthorized || e.me(r1.AccessToken) != http.StatusOK {
			t.Error("刷新后旧的访问令牌应失效、新的可用")
		}

		// 第一次登录起已过 35 天，但刷新过，所以仍然有效。
		e.clock.advance(15 * 24 * time.Hour)
		rec = e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: r1.RefreshToken, DeviceID: res.DeviceID})
		wantStatus(t, rec, http.StatusOK)
		r2 := decode[protocol.AuthRefreshResponse](t, rec)

		// 旧令牌再次出现：拒绝，并吊销整个会话（新令牌也失效），以 4001 断开连接。
		rec = e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: r1.RefreshToken, DeviceID: res.DeviceID})
		wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)
		if e.me(r2.AccessToken) != http.StatusUnauthorized {
			t.Error("发现旧刷新令牌重复使用后，整个会话应被吊销")
		}
		rec = e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: r2.RefreshToken, DeviceID: res.DeviceID})
		wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)
		if len(e.notes.closes) != 1 || e.notes.closes[0] != (closeRec{res.DeviceID, protocol.WSCloseUnauthenticated}) {
			t.Errorf("closes = %+v, want 4001 on %s", e.notes.closes, res.DeviceID)
		}
		if !strings.Contains(e.logs.String(), "auth.refresh_reused") {
			t.Error("应写操作日志 auth.refresh_reused")
		}
	})
}

func TestRefreshRejects(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		res := e.login("IT0002", "windows", "")
		for name, req := range map[string]protocol.AuthRefreshRequest{
			"设备不符":  {RefreshToken: res.RefreshToken, DeviceID: "dv_other"},
			"格式不对":  {RefreshToken: "rt_garbage", DeviceID: res.DeviceID},
			"没有令牌":  {DeviceID: res.DeviceID},
			"会话不存在": {RefreshToken: "rt_" + b64.EncodeToString(make([]byte, 16)) + "." + b64.EncodeToString(make([]byte, 32)), DeviceID: res.DeviceID},
		} {
			rec := e.do("POST", "/api/v1/auth/refresh", req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s：status = %d, want 401", name, rec.Code)
			}
		}
		if e.me(res.AccessToken) != http.StatusOK {
			t.Error("设备不符、格式不对都不应吊销会话")
		}
		e.clock.advance(30 * 24 * time.Hour)
		rec := e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID})
		wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)
	})
}

// 访问令牌 2 小时后失效。
func TestAccessTokenExpiry(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		res := e.login("IT0002", "windows", "")
		e.clock.advance(2*time.Hour - time.Millisecond)
		if e.me(res.AccessToken) != http.StatusOK {
			t.Error("2 小时内应有效")
		}
		e.clock.advance(time.Millisecond)
		if e.me(res.AccessToken) != http.StatusUnauthorized {
			t.Error("2 小时后应失效")
		}
	})
}

// 浏览器端：刷新令牌放在 Cookie 里，不在响应体里；用 Cookie 刷新会换发新 Cookie。
func TestWebCookie(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		rec := e.loginRec("IT0002", testPassword, "web")
		wantStatus(t, rec, http.StatusOK)
		if strings.Contains(rec.Body.String(), "refresh_token") {
			t.Errorf("浏览器端的响应体不应带刷新令牌：%s", rec.Body.String())
		}
		ck := findCookie(t, rec, refreshCookie)
		if !ck.HttpOnly || !ck.Secure || ck.SameSite != http.SameSiteStrictMode || ck.Path != "/api/v1/auth/refresh" || ck.MaxAge != 2592000 {
			t.Errorf("Cookie 属性不对：%+v", ck)
		}
		rec = e.do("POST", "/api/v1/auth/refresh", nil, withCookie(refreshCookie, ck.Value))
		wantStatus(t, rec, http.StatusOK)
		if strings.Contains(rec.Body.String(), "refresh_token") {
			t.Error("浏览器端刷新的响应体不应带刷新令牌")
		}
		ck2 := findCookie(t, rec, refreshCookie)
		if ck2.Value == ck.Value || ck2.MaxAge != 2592000 {
			t.Errorf("应换发新的 Cookie：%+v", ck2)
		}
		// 旧 Cookie 再用：拒绝并清除 Cookie。
		rec = e.do("POST", "/api/v1/auth/refresh", nil, withCookie(refreshCookie, ck.Value))
		wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)
		if c := findCookie(t, rec, refreshCookie); c.MaxAge >= 0 {
			t.Errorf("刷新失败应清除 Cookie：%+v", c)
		}
	})
}

// downStore 在 down 时每个事务都出错，像数据库断开。
type downStore struct {
	Store
	down bool
}

func (s *downStore) InTx(ctx context.Context, fn func(Store) error) error {
	if s.down {
		return errors.New("连不上")
	}
	return s.Store.InTx(ctx, fn)
}

// 数据库短暂出错时不清 Cookie，恢复后凭原来的接着用。
func TestRefreshKeepsCookieOnError(t *testing.T) {
	m := newMemStore()
	st := &downStore{Store: m}
	e := newEnv(t, st, memSeeder{m})
	e.user("IT0002", "李娜")
	ck := findCookie(t, e.loginRec("IT0002", testPassword, "web"), refreshCookie)
	st.down = true
	rec := e.do("POST", "/api/v1/auth/refresh", nil, withCookie(refreshCookie, ck.Value))
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("出错时 = %d，Set-Cookie: %s", rec.Code, rec.Header().Get("Set-Cookie"))
	}
	st.down = false
	wantStatus(t, e.do("POST", "/api/v1/auth/refresh", nil, withCookie(refreshCookie, ck.Value)), http.StatusOK)
}

func findCookie(t *testing.T, rec interface{ Result() *http.Response }, name string) *http.Cookie {
	t.Helper()
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("响应里没有 Cookie %s", name)
	return nil
}

// 退出：吊销本终端，以 1000 断开连接，清除 Cookie；令牌无效时也返回 204。
func TestLogout(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		res := e.login("IT0002", "windows", "")
		rec := e.do("POST", "/api/v1/auth/logout", nil, withToken(res.AccessToken))
		wantStatus(t, rec, http.StatusNoContent)
		if c := findCookie(t, rec, refreshCookie); c.MaxAge >= 0 {
			t.Errorf("应清除 Cookie：%+v", c)
		}
		if e.me(res.AccessToken) != http.StatusUnauthorized {
			t.Error("退出后访问令牌应失效")
		}
		rec = e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID})
		wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)
		if len(e.notes.closes) != 1 || e.notes.closes[0] != (closeRec{res.DeviceID, 1000}) {
			t.Errorf("closes = %+v", e.notes.closes)
		}
		wantStatus(t, e.do("POST", "/api/v1/auth/logout", nil, withToken(res.AccessToken)), http.StatusNoContent)
		wantStatus(t, e.do("POST", "/api/v1/auth/logout", nil), http.StatusNoContent)

		// 访问令牌过期但会话还有效时，退出也要吊销刷新令牌。
		res = e.login("IT0002", "windows", res.DeviceID)
		e.clock.advance(3 * time.Hour)
		wantStatus(t, e.do("POST", "/api/v1/auth/logout", nil, withToken(res.AccessToken)), http.StatusNoContent)
		rec = e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID})
		wantErr(t, rec, http.StatusUnauthorized, protocol.CodeUnauthorized)
	})
}

// 验收：令牌不出现在 URL 和日志里；密码也不进日志。
func TestNoSecretsInLogs(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		res := e.login("IT0002", "windows", "")
		e.loginRec("IT0002", "Wrong-Pass-1", "windows")
		rec := e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID})
		r1 := decode[protocol.AuthRefreshResponse](t, rec)
		e.do("POST", "/api/v1/auth/refresh", protocol.AuthRefreshRequest{RefreshToken: res.RefreshToken, DeviceID: res.DeviceID}) // 盗用
		e.do("POST", "/api/v1/auth/password", protocol.AuthChangePasswordRequest{OldPassword: testPassword, NewPassword: "Newpass99"},
			withToken(r1.AccessToken))
		e.do("POST", "/api/v1/auth/logout", nil, withToken(r1.AccessToken))

		logs := e.logs.String()
		if !strings.Contains(logs, "auth.login") || !strings.Contains(logs, "auth.login_failed") {
			t.Fatalf("操作日志没写进服务日志：%s", logs)
		}
		secrets := []string{res.AccessToken, res.RefreshToken, r1.AccessToken, r1.RefreshToken, testPassword, "Wrong-Pass-1", "Newpass99"}
		for _, s := range secrets {
			if strings.Contains(logs, s) {
				t.Errorf("日志里出现了令牌或密码 %q", s)
			}
			_, rest, _ := strings.Cut(s, "_")
			if rest != "" && strings.Contains(logs, rest) {
				t.Errorf("日志里出现了令牌的随机部分 %q", rest)
			}
		}
	})
}

// 同一账号的同类终端同时登录：按账号行加锁串行处理，最后只剩一台登录有效。
func TestConcurrentLogin(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		e.user("IT0002", "李娜")
		const n = 6
		var wg sync.WaitGroup
		recs := make([]*httptest.ResponseRecorder, n)
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				recs[i] = e.loginRec("IT0002", testPassword, "android")
			}()
		}
		wg.Wait()
		valid := 0
		for _, rec := range recs {
			wantStatus(t, rec, http.StatusOK)
			if e.me(decode[protocol.AuthLoginResponse](t, rec).AccessToken) == http.StatusOK {
				valid++
			}
		}
		if valid != 1 || len(e.notes.takeKicks()) != n-1 {
			t.Errorf("有效的手机终端 %d 台，want 1", valid)
		}
	})
}

// 统一登录页的核对和聊天登录是同一套，失败次数一起算；不写登录失败的日志。
func TestVerifyLogin(t *testing.T) {
	e := newMySQLEnv(t)
	id := e.user("IT0021", "王强")
	if rec := e.register(application("IT0090")); rec.Code != http.StatusCreated {
		t.Fatal(rec.Body)
	}
	calls := 0
	verify := func(username, password, code string, then error) User {
		t.Helper()
		u, err := e.svc.VerifyLogin(context.Background(), username, password, "10.10.3.21", func(q *db.Queries, u User) error {
			calls++
			if u.ID != id || q == nil {
				t.Errorf("传给 then 的是 %+v", u)
			}
			return then
		})
		var got *Error
		if errors.As(err, &got); (got == nil && code != "") || (got != nil && got.Body.Code != code) || (code == "" && !errors.Is(err, then)) {
			t.Errorf("%s = %v，应为 %q", username, err, code)
		}
		return u
	}
	verify("", "", protocol.CodeInvalidRequest, nil)
	verify("NOBODY", "x", protocol.CodeAuthWrongPassword, nil)
	verify("IT0090", "Regpass88", protocol.CodeAuthRegistrationPending, nil)
	if u := verify("IT0021", testPassword, "", nil); calls != 1 || u.ID != id || u.Username != "IT0021" {
		t.Errorf("通过 = %+v，调了 %d 次", u, calls)
	}
	for range 2 {
		verify("IT0021", "x", protocol.CodeAuthWrongPassword, nil)
		wantErr(t, e.loginRec("IT0021", "x", "web"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
	}
	verify("IT0021", testPassword, "", errors.New("回滚")) // then 出错时回滚，失败次数还在
	failed := strings.Count(e.logs.String(), "auth.login_failed")
	if u := verify("IT0021", "x", protocol.CodeAuthAccountLocked, nil); u.ID != id {
		t.Errorf("失败时也应返回账号：%+v", u)
	}
	if s := e.logs.String(); strings.Count(s, "auth.login_failed") != failed || strings.Count(s, "auth.locked") != 1 {
		t.Errorf("日志 = %s", s)
	}
	e.clock.advance(time.Hour)
	e.seed.setUserStatus(t, id, "disabled")
	verify("IT0021", testPassword, protocol.CodeAuthAccountDisabled, nil)
	e.settings.IPAllowlist = []string{"10.20.0.0/16"}
	verify("IT0021", testPassword, protocol.CodeIPNotAllowed, nil)
	if calls != 2 {
		t.Errorf("then 调了 %d 次", calls)
	}
}
