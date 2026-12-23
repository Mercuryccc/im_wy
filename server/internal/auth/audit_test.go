package auth

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"im/server/internal/protocol"
)

// recAuditor 记下写过的操作日志。
type recAuditor struct {
	mu  sync.Mutex
	got []AuditEntry
}

func (a *recAuditor) Record(_ context.Context, e AuditEntry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got = append(a.got, e)
}

// take 取出并清空记下的日志，每条写成“动作|对象|说明|摘要”。
func (a *recAuditor) take() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []string{}
	for _, e := range a.got {
		out = append(out, strings.Join([]string{e.Action, e.Target, e.TargetLabel, e.Summary}, "|"))
	}
	a.got = nil
	return out
}

// 登录相关的每个动作都写日志，对象、说明和摘要能看出是谁；没有账号的工号写在说明里。
func TestAuditEntries(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		rec := &recAuditor{}
		e.svc.audit = rec
		e.settings.Password.LockThreshold = 2
		id := e.user("IT0031", "孙悦")
		want := func(step string, lines ...string) {
			t.Helper()
			if got := rec.take(); strings.Join(got, "\n") != strings.Join(lines, "\n") {
				t.Errorf("%s：\n%s\n应为\n%s", step, strings.Join(got, "\n"), strings.Join(lines, "\n"))
			}
		}
		me := fmt.Sprintf("|user:%d|孙悦（IT0031）|孙悦 ", id)

		e.login("IT0031", "windows", "")
		want("登录", "auth.login"+me+"在 Windows 终端登录")
		second := e.login("IT0031", "windows", "")
		want("同类终端再登录", "auth.kicked"+me+"的 Windows 终端被挤下线", "auth.login"+me+"在 Windows 终端登录")
		web := e.login("IT0031", "web", "")
		e.do("POST", "/api/v1/auth/devices/"+web.DeviceID+"/logout", nil, withToken(second.AccessToken))
		want("让另一个终端下线", "auth.login"+me+"在浏览器终端登录", "auth.device_logout"+me+"让自己的浏览器终端下线")
		e.do("POST", "/api/v1/auth/password", protocol.AuthChangePasswordRequest{OldPassword: testPassword, NewPassword: "Newpass99"}, withToken(second.AccessToken))
		want("改密", "auth.password_changed"+me+"修改密码")
		e.do("POST", "/api/v1/auth/logout", nil, withToken(second.AccessToken))
		want("退出", "auth.logout"+me+"退出 Windows 终端的登录")

		e.loginRec("IT0031", "Wrong-Pass-1", "web")
		e.loginRec("IT0031", "Wrong-Pass-1", "web")
		want("输错到锁定", "auth.login_failed"+me+"登录失败：工号或密码不对", "auth.login_failed"+me+"登录失败：账号已锁定",
			"auth.locked"+me+"连续输错密码，账号锁定")
		e.loginRec("NO001", "Wrong-Pass-1", "web")
		e.loginRec("NO001", "Wrong-Pass-1", "web")
		want("工号不存在", "auth.login_failed||NO001|工号 NO001 登录失败：工号或密码不对", "auth.locked||NO001|工号 NO001 连续输错密码，已锁定",
			"auth.login_failed||NO001|工号 NO001 登录失败：账号已锁定")
		e.settings.IPAllowlist = []string{"10.9.0.0/16"}
		e.loginRec("IT0031", "Newpass99", "web")
		want("网段不允许", "auth.login_failed||IT0031|工号 IT0031 登录失败：来源 IP 不在允许的网段")
	})
}

// 操作日志在事务提交后写：写日志时账号行没有被锁着，也看得到提交了的锁定。
func TestAuditAfterCommit(t *testing.T) {
	e := newMySQLEnv(t)
	e.settings.Password.LockThreshold = 1
	id := e.user("IT0031", "孙悦")
	e.svc.audit = auditorFunc(func(ctx context.Context, a AuditEntry) {
		u, err := e.svc.store.UserByID(ctx, id)
		if a.Action == "auth.locked" && (err != nil || u.LockedUntil.IsZero()) {
			t.Errorf("写日志时锁定还没提交：%+v，%v", u, err)
		}
	})
	if rec := e.loginRec("IT0031", "Wrong-Pass-1", "web"); rec.Code != http.StatusForbidden {
		t.Errorf("锁定时返回 %d", rec.Code)
	}
}

type auditorFunc func(context.Context, AuditEntry)

func (f auditorFunc) Record(ctx context.Context, e AuditEntry) { f(ctx, e) }
