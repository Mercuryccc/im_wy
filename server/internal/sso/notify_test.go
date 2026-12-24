package sso

import (
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// notices 取出并清空等着投递的退出通知。
func (e *sessionEnv) notices(t *testing.T) []*task.Task {
	t.Helper()
	rows, err := e.conn.Query("SELECT task_id, kind, queue, payload FROM outbox ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []*task.Task
	for rows.Next() {
		var id, payload []byte
		var queue string
		v := &task.Task{}
		if err := rows.Scan(&id, &v.Kind, &queue, &payload); err != nil {
			t.Fatal(err)
		}
		if v.Kind != "sso.logout_notify" || queue != "sso.logout" {
			t.Errorf("任务 = %s %s", v.Kind, queue)
		}
		v.ID, v.Payload = task.ID(id), payload
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "DELETE FROM outbox")
	return out
}

// system 是接入系统的后端，记下收到的表单。
type system struct {
	*httptest.Server
	status int
	got    []url.Values
}

func (e *sessionEnv) system(t *testing.T) *system {
	s := &system{status: 200}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Method != "POST" || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Errorf("请求 = %s %s %v", r.Method, r.URL, r.Header)
		}
		s.got = append(s.got, r.PostForm)
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(s.status)
	}))
	t.Cleanup(s.Close)
	e.svc.Notices = NoticeClient(s.Certificate())
	e.st.v.SLOEnabled = true
	return s
}

func (e *sessionEnv) end(t *testing.T, v auth.SSOEnd) {
	t.Helper()
	v.At = e.now
	if err := e.svc.inTx(t.Context(), func(q *db.Queries) error {
		_, err := e.s.End(t.Context(), q, v)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *sessionEnv) used(t *testing.T, cookie string, app int64, ticket string) {
	t.Helper()
	if err := e.s.use(t.Context(), e.q, e.find(t, cookie), app, ticket, e.now); err != nil {
		t.Fatal(err)
	}
}

func TestNotify(t *testing.T) {
	e := newOIDCEnv(t)
	s := e.system(t)
	oidc, cas, silent := e.app(t, "test", false), e.casApp(t, "cas", casService), e.app(t, "silent", false)
	e.exec(t, "UPDATE apps SET logout_url = ? WHERE id <> ?", s.URL+"/logout", silent)
	e.exec(t, "UPDATE apps SET status = 'disabled' WHERE id = ?", cas) // 停用了也要通知，那边的登录还在
	cookie, sess, _ := e.open(t, login{userID: li, via: protocol.SSOMethodPassword})
	e.used(t, cookie, cas, "ST-1<")
	e.used(t, cookie, oidc, "")
	e.used(t, cookie, silent, "")
	e.used(t, cookie, cas, "ST-2")
	e.open(t, login{userID: li, via: viaChat}) // 没有登录过接入系统的会话

	e.end(t, auth.SSOEnd{UserID: li, Reason: "logout"})
	list := e.notices(t)
	if len(list) != 2 {
		t.Fatalf("应有 2 个通知：%d", len(list))
	}
	if v := string(list[1].Payload); strings.Contains(v, "ST-") || KindNotify.Summary(list[1].Payload) != fmt.Sprintf("应用 %d，单点登录会话 %s", cas, sess.sid()) {
		t.Errorf("任务内容 = %s", v)
	}
	for _, v := range list {
		if err := e.svc.notify(t.Context(), v); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.got) != 3 {
		t.Fatalf("收到 %d 个请求", len(s.got))
	}
	var c protocol.SSOLogoutTokenClaims
	if typ := e.verify(t, s.got[0].Get("logout_token"), &c); typ != "logout+jwt" {
		t.Errorf("typ = %s", typ)
	}
	if ev, ok := c.Events["http://schemas.openid.net/event/backchannel-logout"]; !ok || len(ev) != 0 || len(c.Events) != 1 ||
		c.Iss != "https://im.local" || c.Aud != "test" || c.Sub != "21" || c.Sid != sess.sid() || c.Iat != t0.Unix() || c.Exp != t0.Unix()+120 || len(c.Jti) < 20 {
		t.Errorf("退出令牌 = %+v", c)
	}
	for i, ticket := range []string{"ST-1<", "ST-2"} {
		var got struct {
			XMLName xml.Name `xml:"urn:oasis:names:tc:SAML:2.0:protocol LogoutRequest"`
			Version string   `xml:"Version,attr"`
			Name    string   `xml:"urn:oasis:names:tc:SAML:2.0:assertion NameID"`
			Ticket  string   `xml:"urn:oasis:names:tc:SAML:2.0:protocol SessionIndex"`
		}
		raw := s.got[i+1].Get("logoutRequest")
		if err := xml.Unmarshal([]byte(raw), &got); err != nil || got.Version != "2.0" || got.Name != "IT0021" || got.Ticket != ticket || !strings.HasPrefix(raw, "<samlp:LogoutRequest ") {
			t.Errorf("退出请求 = %s %v", raw, err)
		}
	}
	if l := e.audits[len(e.audits)-1]; l.Action != "sso.logout_notify" || l.Role != "system" || l.IP != "" || l.Target != "sso_notice:"+list[1].ID.String() || l.TargetLabel != "测试系统 cas" ||
		l.Summary != "单点退出通知 · 李想" || l.Detail["result"] != "success" || l.Detail["http_status"] != 200 || l.Detail["app_id"] != cas || strings.Contains(fmt.Sprint(e.audits), "ST-") {
		t.Errorf("操作日志 = %+v", l)
	}

	// 换人登录也通知；关了单点退出、空闲超时的不通知。
	c1, _, _ := e.open(t, login{userID: li, via: viaChat})
	e.used(t, c1, oidc, "")
	c2, _, _ := e.open(t, login{userID: wang, cookie: c1, via: viaChat})
	if n := len(e.notices(t)); n != 1 {
		t.Errorf("换人登录有 %d 个通知", n)
	}
	e.used(t, c2, oidc, "")
	e.st.v.SLOEnabled = false
	if e.end(t, auth.SSOEnd{Cookie: c2}); len(e.notices(t)) != 0 || e.find(t, c2) != nil {
		t.Error("关闭后只结束会话")
	}
	e.st.v.SLOEnabled = true
	c1, _, _ = e.open(t, login{userID: li, via: viaChat})
	e.used(t, c1, oidc, "")
	e.now = e.now.Add(3 * time.Hour)
	if e.end(t, auth.SSOEnd{UserID: li}); len(e.notices(t)) != 0 {
		t.Error("已超时的会话不通知")
	}
}

func TestNotifyRetry(t *testing.T) {
	e := newOIDCEnv(t)
	s := e.system(t)
	e.svc.Auditor = audit.New(e.conn, e.svc.Log)
	oidc, cas := e.app(t, "test", false), e.casApp(t, "cas", casService)
	e.exec(t, "UPDATE apps SET logout_url = ?", s.URL+"/logout")
	cookie, _, _ := e.open(t, login{userID: li, via: viaChat})
	e.used(t, cookie, oidc, "")
	e.used(t, cookie, cas, "ST-1")
	e.end(t, auth.SSOEnd{UserID: li})
	list := e.notices(t)

	send := func(v *task.Task, wantErr string, gone bool) {
		t.Helper()
		err := e.svc.notify(t.Context(), v)
		if fmt.Sprint(err) != wantErr && (wantErr == "" || err == nil || !strings.HasPrefix(err.Error(), wantErr)) || err != nil && v.GivesUp(err) != gone {
			t.Errorf("第 %d 次 = %v，应为 %q", v.Attempts+1, err, wantErr)
		}
	}
	s.status = 302 // 不跟着跳转
	send(list[0], "对方返回 302", false)
	s.status = 500
	list[0].Attempts = 4
	send(list[0], "对方返回 500", true)
	if len(s.got) != 2 {
		t.Errorf("收到 %d 个请求", len(s.got))
	}
	s.status = 204
	list[0].Attempts = 0 // 手动重发
	send(list[0], "<nil>", false)
	var got string
	if err := e.conn.QueryRow(`SELECT GROUP_CONCAT(CONCAT_WS(' ', detail->>'$.attempts', detail->>'$.result', detail->>'$.http_status', summary) ORDER BY id SEPARATOR '\n')
		FROM audit_log WHERE action = 'sso.logout_notify' AND target = ?`, "sso_notice:"+list[0].ID.String()).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "1 notify_retrying 302 单点退出通知 · 李想 · 对方返回 302\n2 notify_failed 500 单点退出通知 · 李想 · 对方返回 500\n3 success 204 单点退出通知 · 李想" {
		t.Errorf("操作日志 = %s", got)
	}

	// 证书不受信任、连不上：要重试，原因里不带地址。
	e.svc.Notices = NoticeClient(nil)
	send(list[0], "连不上：", false)
	e.svc.Notices = NoticeClient(s.Certificate())
	s.Close()
	send(list[0], "连不上：", false)
	var last string
	if err := e.conn.QueryRow("SELECT summary FROM audit_log ORDER BY id DESC LIMIT 1").Scan(&last); err != nil || strings.Contains(last, "/logout") {
		t.Errorf("日志 = %s %v", last, err)
	}

	// 重试也没用的直接放弃。
	e.exec(t, "DELETE FROM sso_sessions")
	send(list[1], "找不到登录时的票据", true)
	e.exec(t, "UPDATE apps SET logout_url = ''")
	send(list[1], "应用已去掉单点退出地址", true)
	list[1].Payload = json.RawMessage(`{"session_id":"00","app_id":1,"user_id":21}`)
	send(list[1], "应用或账号不存在", true)
	var null sql.NullString
	if err := e.conn.QueryRow("SELECT MAX(detail) FROM audit_log WHERE detail LIKE '%ST-%'").Scan(&null); err != nil || null.Valid {
		t.Errorf("日志里有票据：%v %v", null, err)
	}
}
