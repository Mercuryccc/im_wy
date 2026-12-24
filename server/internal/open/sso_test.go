package open

import (
	"fmt"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func TestSSOApps(t *testing.T) {
	e := newEnv(t)
	id := e.insert(t, "test", "测试系统", t0, `["sso:login"]`, `{"all":false,"dept_ids":[3],"user_ids":[]}`, "[]")
	all := e.insert(t, "all", "全员", t0, `["msg:send"]`, `{"all":true,"dept_ids":[],"user_ids":[]}`, "[]")
	e.exec(t, "UPDATE apps SET sso_protocol = 'oidc'")
	e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at) VALUES (1, 'admin', '内置管理员', 'x', 'active', 'builtin', ?, ?)", t0, t0)
	ctx := t.Context()
	for appID, want := range map[string]int64{"test": id, "all": all, "Test": 0, "nobody": 0, "测试": 0, "": 0} {
		if a, err := e.svc.ClientApp(ctx, appID); err != nil || (a == nil) != (want == 0) || (a != nil && a.ID != want) {
			t.Errorf("%q = %+v %v", appID, a, err)
		}
	}
	for _, n := range []int64{0, -1, 2, 999} { // 2 是自带的公告助手
		if a, err := e.svc.RegisteredApp(ctx, n); err != nil || a != nil {
			t.Errorf("%d = %+v %v", n, a, err)
		}
	}
	test, _ := e.svc.RegisteredApp(ctx, id)
	everyone, _ := e.svc.RegisteredApp(ctx, all)
	in, err := e.svc.SignInScope(ctx, test)
	all2, err2 := e.svc.SignInScope(ctx, everyone)
	if err != nil || err2 != nil {
		t.Fatal(err, err2)
	}
	got := ""
	for _, u := range []int64{li, wang, 1, 999} {
		got += fmt.Sprint(in(u), all2(u), " ")
	}
	if got != "true true true true false true false true " { // 王强在信息技术部下面的运维组；内置管理员只在全部人员里
		t.Errorf("可登录范围 = %s", got)
	}
	if HasSSO(everyone, protocol.SSOProtocolOIDC) || !HasSSO(test, protocol.SSOProtocolOIDC) || HasSSO(test, protocol.SSOProtocolCAS) {
		t.Error("只有勾了单点登录、协议相同的能用")
	}
	for _, x := range []struct{ after, want time.Duration }{{0, 0}, {touchMinimum - 1, 0}, {touchMinimum, touchMinimum}} {
		a, _ := e.svc.RegisteredApp(ctx, id)
		e.svc.Touch(ctx, a, t0.Add(x.after))
		if a, _ = e.svc.RegisteredApp(ctx, id); a.LastCalledAt == nil || !a.LastCalledAt.Equal(t0.Add(x.want)) {
			t.Errorf("%s 后的最近调用时间 = %v", x.after, a.LastCalledAt)
		}
	}
}

func TestOnWorkbench(t *testing.T) {
	e := newEnv(t)
	add := func(appID, scopes, visible, home, status string) int64 {
		id := e.insert(t, appID, appID, t0, scopes, visible, "[]")
		e.exec(t, "UPDATE apps SET sso_protocol = 'oidc', home_url = ?, status = ? WHERE id = ?", home, status, id)
		return id
	}
	const sso, all, home = `["sso:login"]`, `{"all":true,"dept_ids":[],"user_ids":[]}`, "https://test.example.local/"
	everyone := add("everyone", sso, all, home, "active")
	add("no-home", sso, all, "", "active")
	add("off", sso, all, home, "disabled")
	add("server", `["msg:send"]`, all, home, "active")
	some := add("some", sso, fmt.Sprintf(`{"all":false,"dept_ids":[],"user_ids":[%d]}`, wang), home, "active")
	list := func(userID, appID int64) string {
		t.Helper()
		got, err := e.svc.OnWorkbench(t.Context(), userID, appID)
		if err != nil {
			t.Fatal(err)
		}
		ids := []int64{}
		for _, a := range got {
			ids = append(ids, a.ID)
		}
		return fmt.Sprint(ids)
	}
	for _, x := range []struct {
		userID, appID int64
		want          []int64
	}{{wang, 0, []int64{everyone, some}}, {li, 0, []int64{everyone}}, {wang, some, []int64{some}}, {li, some, []int64{}}, {li, some - 1, []int64{}}, {li, 999, []int64{}}} {
		if got := list(x.userID, x.appID); got != fmt.Sprint(x.want) {
			t.Errorf("%d 的 %d = %s，应为 %v", x.userID, x.appID, got, x.want)
		}
	}
}
