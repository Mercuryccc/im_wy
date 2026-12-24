package sso

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// 事务里只能用自己的那条连接：又向连接池要一条的话，同时登录的人一多就把连接占满、互相等死，整个服务停住。
// 连接池只留一条，这样的写法会在第一次用到时就卡住。
func TestOneConnection(t *testing.T) {
	const ip = "10.10.3.21"
	e := newLoginEnv(t)
	e.s.settings = settings.New(e.conn)
	id := e.app(t, "test", false) // 可登录范围按部门，要读组织数据
	e.exec(t, "UPDATE apps SET home_url = ?", home)
	e.casApp(t, "cas", casService)
	e.conn.SetMaxOpenConns(1)
	h := e.h
	e.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		h.ServeHTTP(w, r.WithContext(ctx))
	})

	web := e.login(t, "IT0021", "web", "", "") // 登录聊天
	c := client{e, "test", "secret-test", false, "10.10.2.15"}
	c.code(t, web.sso, "")                                                                              // 有会话时打开授权入口
	page := e.api(t, "POST", "login", loginBody(e.request(t, "", ""), "IT0021", password), "", "", nil) // 统一登录页
	other := e.login(t, "IT0035", "web", "", web.sso)                                                   // 换了别人登录
	e.api(t, "GET", "requests/"+e.request(t, other.sso, ""), "", other.sso, "", nil)
	e.browse(t, "GET", casLogin(casService, ""), "", "") // CAS：没有会话、有会话、校验票据、退出
	ticket := e.browse(t, "GET", casLogin(casService, ""), "", page.Value).Query().Get("ticket")
	e.validate(t, "/cas/p3/serviceValidate", casService, ticket, "", "")
	e.browse(t, "GET", "/cas/logout", "", other.sso)
	win := e.login(t, "IT0021", "windows", "", "")
	_, path, err := e.svc.IssueWorkbenchCode(httptest.NewRequest("POST", "/", nil), WorkbenchCode{UserID: li, AppID: id, DeviceID: win.device, IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	if _, sso := e.visit(t, path, page.Value, ip); sso == "" { // 从工作台打开
		t.Error("没有建立会话")
	}
	e.chat(t, "refresh", "", "", map[string]string{"im_rt": other.refresh}, &struct{}{})
	e.chat(t, "refresh", "", "", map[string]string{"im_rt": other.refresh}, nil) // 刷新令牌被重复使用
	e.chat(t, "password", `{"old_password":"`+password+`","new_password":"Newpass99"}`, win.token, nil, nil)
	e.chat(t, "logout", "", win.token, map[string]string{"im_sso": page.Value}, nil)
	e.audits = nil
	if err := e.force(t, e.svc.Accounts.(*auth.Service), "", protocol.WSKickAdmin); err != nil { // 管理员强制下线
		t.Error(err)
	}
	if s := e.logs.String(); strings.Contains(s, "level=ERROR") {
		t.Errorf("服务日志 = %s", s)
	}
}
