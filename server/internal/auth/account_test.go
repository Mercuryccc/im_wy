package auth

import (
	"context"
	"net/http"
	"strings"
	"testing"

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

// 管理后台用的强制下线。
func TestForceLogout(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		id := e.user("IT0002", "李娜")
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
		if err := e.svc.ForceLogoutUser(ctx, id, protocol.WSKickAdmin); err != nil {
			t.Fatal(err)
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
