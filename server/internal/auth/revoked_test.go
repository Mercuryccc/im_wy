package auth

import (
	"context"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// imctl 在别的进程里吊销内置管理员的登录后，im-server 断开还在线的终端；别人的、不在线的、又重新登录了的不动。
func TestKickRevoked(t *testing.T) {
	e := newMySQLEnv(t)
	st := e.svc.store.(*MySQLStore)
	ctx := context.Background()
	adminID, other := e.user("admin", "系统管理员"), e.user("IT0002", "李娜")
	if _, err := st.db.Exec("UPDATE users SET source = 'builtin' WHERE id = ?", adminID); err != nil {
		t.Fatal(err)
	}
	win, theirs := e.login("admin", "windows", ""), e.login("IT0002", "windows", "")
	e.login("admin", "web", "") // 不在线
	e.notes.online[win.DeviceID], e.notes.online[theirs.DeviceID] = true, true
	e.notes.takeKicks()
	check := func(what string, want ...string) {
		t.Helper()
		if err := e.svc.kickRevoked(ctx, st, e.clock.Now().Add(-revokedMargin)); err != nil {
			t.Fatal(err)
		}
		kicks := e.notes.takeKicks()
		if len(kicks) != len(want) {
			t.Fatalf("%s：断开 %+v，应为 %v", what, kicks, want)
		}
		for i, k := range kicks {
			if k.deviceID != want[i] || k.reason != protocol.WSKickAdmin || k.msg == "" {
				t.Errorf("%s：%+v", what, k)
			}
		}
	}
	revoke := func() {
		t.Helper()
		for _, id := range []int64{adminID, other} {
			if _, err := e.svc.ForceLogout(ctx, db.New(st.db), id, "", protocol.WSKickAdmin); err != nil { // 不调用 Done：不在这个进程里
				t.Fatal(err)
			}
		}
	}

	check("还没有重置")
	revoke()
	check("重置后", win.DeviceID)
	e.login("admin", "windows", win.DeviceID)
	check("重新登录后")
	revoke()
	e.clock.advance(revokedMargin + time.Second)
	check("早就断开过的")
}
