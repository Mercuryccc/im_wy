package open

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/httpapi"
	"im/server/internal/im"
	"im/server/internal/kv"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// 测试用的人和群。部门：1 本单位 ├ 3 信息技术部 └ 32 运维组，├ 4 财务部，├ 5 已删除的部门。
const (
	wang  = 9    // 运维组，也在财务部
	li    = 21   // 信息技术部，系统管理员
	chen  = 35   // 信息技术部，已停用
	alarm = 1031 // 监控告警群：王强、李娜
	gone  = 1032 // 已解散的群
	chat  = 1033 // 王强和李娜的单聊
)

type env struct {
	mu     sync.Mutex // 只有 https 用
	conn   *sql.DB
	svc    *Service
	h      http.Handler
	now    time.Time
	audits []auth.AuditEntry
	me     int64 // 当前用户
	kv     map[string]string
	busy   string         // 频率限制拒绝的规则名
	down   error          // Redis 出错
	hits   map[string]int // 不为 nil 时按次数限制

	counted []string // 按接收方计过的数
	race    func()   // 下一次 Get 查完、返回之前运行
	pushed  []any
}

func (e *env) Record(_ context.Context, a auth.AuditEntry) { e.audits = append(e.audits, a) }

func (e *env) SetNX(_ context.Context, key, value string, _ time.Duration) (bool, error) {
	if _, ok := e.kv[key]; ok || e.down != nil {
		return false, e.down
	}
	e.kv[key] = value
	return true, nil
}

func (e *env) Set(_ context.Context, key, value string, _ time.Duration) error {
	if e.down == nil {
		e.kv[key] = value
	}
	return e.down
}

func (e *env) Get(_ context.Context, key string) (string, bool, error) {
	v, ok := e.kv[key]
	if f := e.race; f != nil {
		e.race = nil
		f()
	}
	return v, ok && e.down == nil, e.down
}

func (e *env) Window(_ context.Context, name, subject string, l kv.Limit, _ time.Time) (bool, time.Duration, error) {
	e.counted = append(e.counted, subject)
	if e.hits != nil {
		e.hits["win "+name+" "+subject]++
		return e.hits["win "+name+" "+subject] <= l.Count, 30 * time.Second, nil
	}
	return name != e.busy, 30 * time.Second, e.down
}

func (e *env) Push(users []int64, t string, d any, _ *gateway.Conn) int {
	e.pushed = append(e.pushed, users, t, d)
	return len(users)
}

func (e *env) Allow(_ context.Context, name, subject string, l kv.Limit, _ time.Time) (bool, time.Duration, error) {
	if e.hits != nil {
		e.hits[name+" "+subject]++
		return e.hits[name+" "+subject] <= l.Count, time.Second, nil
	}
	return name != e.busy, 1500 * time.Millisecond, e.down
}

type orgCache struct{ *org.Cache }

func (e *env) exec(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	r, err := e.conn.Exec(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	return id
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{conn: mysqltest.New(t), now: t0, me: li, kv: map[string]string{}}
	e.exec(t, `INSERT INTO departments (id, parent_id, name, path, source, created_at, updated_at, deleted_at) VALUES (1, NULL, '本单位', '/', 'manual', ?, ?, NULL),
		(3, 1, '信息技术部', '/', 'manual', ?, ?, NULL), (4, 1, '财务部', '/', 'manual', ?, ?, NULL), (5, 1, '旧部门', '/', 'manual', ?, ?, ?),
		(32, 3, '运维组', '/', 'manual', ?, ?, NULL)`, t0, t0, t0, t0, t0, t0, t0, t0, t0, t0, t0)
	e.exec(t, `INSERT INTO users (id, username, display_name, phone, email, password_hash, status, source, created_at, updated_at) VALUES
		(?, 'IT0009', '王强', '13800000009', 'wang.qiang@example.local', 'x', 'active', 'manual', ?, ?), (?, 'IT0002', '李娜', '', NULL, 'x', 'active', 'manual', ?, ?),
		(?, 'IT0035', '陈静', '', NULL, 'x', 'disabled', 'manual', ?, ?)`, wang, t0, t0, li, t0, t0, chen, t0, t0)
	e.exec(t, "INSERT INTO user_departments (user_id, dept_id, is_primary) VALUES (?, 32, TRUE), (?, 4, FALSE), (?, 3, TRUE), (?, 3, TRUE)", wang, wang, li, chen)
	e.exec(t, `INSERT INTO conversations (id, type, name, owner_id, created_at, updated_at) VALUES (?, 'group', '监控告警群', ?, ?, ?), (?, 'group', '旧项目群', ?, ?, ?),
		(?, 'direct', '', NULL, ?, ?)`, alarm, wang, t0, t0, gone, wang, t0, t0, chat, t0, t0)
	e.exec(t, `INSERT INTO conversation_members (conv_id, user_id, role, status, joined_at) VALUES (?, ?, 'owner', 'active', ?), (?, ?, 'member', 'active', ?),
		(?, ?, 'owner', 'dissolved', ?), (?, ?, 'member', 'active', ?), (?, ?, 'member', 'active', ?)`,
		alarm, wang, t0, alarm, li, t0, gone, wang, t0, chat, wang, t0, chat, li, t0)
	kek, err := file.NewKEK(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	disk, err := file.NewDisk(t.TempDir(), kek)
	if err != nil {
		t.Fatal(err)
	}
	e.svc = New(Config{DB: e.conn, Org: orgCache{org.NewCache(org.NewMySQLStore(e.conn))}, Sealer: kek, Auditor: e, KV: e, Limiter: e,
		Sender: im.NewAppSender(im.NewStore(e.conn), func() time.Time { return e.now }), Pusher: e, Files: file.New(file.Config{DB: e.conn, Disk: disk, Settings: settings.New(e.conn), Now: func() time.Time { return e.now }}), Settings: settings.New(e.conn), Now: func() time.Time { return e.now }})
	gin.SetMode(gin.TestMode)
	sysadmin := func(c *gin.Context) {
		if c.GetHeader("X-User") != "" {
			c.AbortWithStatus(http.StatusForbidden)
		}
	}
	e.h = httpapi.NewRouter(NewHandler(e.svc, func(*gin.Context) {}, []gin.HandlerFunc{sysadmin}, func(*gin.Context) int64 { return e.me }).Register)
	return e
}

// call 以系统管理员的身份调 /api/v1/admin/apps 下的接口，检查状态码，把响应解到 out（可空）并返回响应体。
func (e *env) call(t *testing.T, method, path, body string, want int, out any) string {
	t.Helper()
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/admin/apps"+path, strings.NewReader(body)))
	if w.Code != want {
		t.Fatalf("%s %s %s = %d %s，应为 %d", method, path, body, w.Code, w.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	return w.Body.String()
}

// insert 直接在库里加一个应用。
func (e *env) insert(t *testing.T, appID, name string, at time.Time, scopes, visible, groups string) int64 {
	t.Helper()
	return e.exec(t, `INSERT INTO apps (app_id, name, description, scopes, visible_scope, group_ids, ip_allowlist, redirect_uris, status, secret_enc, secret_last4, created_by,
		created_at, updated_at) VALUES (?, ?, '说明', ?, ?, ?, '["10.10.2.0/24"]', '[]', 'active', 'x', '1a2b', ?, ?, ?)`, appID, name, scopes, visible, groups, li, at, at)
}

func TestAppView(t *testing.T) {
	e := newEnv(t)
	first := e.insert(t, "inspect", "巡检脚本", t0, `["msg:send","sso:login"]`, `{"all":false,"dept_ids":[3,5],"user_ids":[35]}`, `[1031,1032]`)
	second := e.insert(t, "upload", "上传", t0.Add(time.Hour), `["file:upload"]`, `{"all":true,"dept_ids":[],"user_ids":[]}`, `[]`)
	e.exec(t, "UPDATE apps SET old_secret_enc = 'y', old_secret_expires_at = ? WHERE id = ?", t0.Add(24*time.Hour), first)

	var list protocol.OpenAppListResponse
	e.call(t, "GET", "", "", 200, &list)
	if len(list.Items) != 2 || list.Items[0].ID != second || list.Items[1].ID != first {
		t.Fatalf("新登记的在前：%+v", list.Items)
	}
	if a := list.Items[0]; fmt.Sprint(a.Kinds) != "[server]" || !a.VisibleScope.All || a.GroupIDs == nil || a.RedirectURIs == nil || len(*a.VisibleScope.Depts) != 0 {
		t.Errorf("上传 = %+v", a)
	}
	var a protocol.OpenApp
	body := e.call(t, "GET", fmt.Sprintf("/%d", first), "", 200, &a)
	if a.AppID != "inspect" || fmt.Sprint(a.Kinds) != "[server sso]" || a.CreatedBy.DisplayName != "李娜" || a.SecretLast4 != "1a2b" || a.IconURL != "" || a.LastCalledAt != nil {
		t.Errorf("应用 = %+v", a)
	}
	if got := fmt.Sprint(*a.VisibleScope.Depts, *a.VisibleScope.Users, a.Groups); got != "[{3 信息技术部} {5 旧部门}] [{35 陈静}] [{1031 监控告警群} {1032 旧项目群}]" {
		t.Errorf("名称 = %s", got)
	}
	if a.OldSecretExpiresAt == nil || !a.OldSecretExpiresAt.Equal(t0.Add(24*time.Hour)) {
		t.Errorf("旧凭证的失效时间 = %v", a.OldSecretExpiresAt)
	}
	if strings.Contains(body, "secret_enc") {
		t.Errorf("响应里有凭证：%s", body)
	}
	e.now = t0.Add(24 * time.Hour)
	if e.call(t, "GET", fmt.Sprintf("/%d", first), "", 200, &a); a.OldSecretExpiresAt != nil {
		t.Error("旧凭证失效后不再显示")
	}
	for _, id := range []string{"999", "2", "0", "x"} { // 2 是自带的公告助手
		e.call(t, "GET", "/"+id, "", 404, nil)
	}
	w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/admin/apps", nil)
	r.Header.Set("X-User", "9")
	if e.h.ServeHTTP(w, r); w.Code != 403 {
		t.Errorf("不是系统管理员 = %d", w.Code)
	}
}
