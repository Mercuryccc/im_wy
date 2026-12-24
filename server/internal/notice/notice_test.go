package notice

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/space"
)

var t0 = time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)

// 测试用的人。部门：1 本单位 ├ 3 信息技术部 └ 32 运维组，├ 4 财务部，├ 5 已删除的部门。
const (
	wang  = 9  // 运维组
	zhang = 17 // 信息技术部
	li    = 21 // 信息技术部，信息技术部的部门管理员
	qian  = 30 // 财务部，也在运维组
	chen  = 35 // 信息技术部，已停用
	sun   = 40 // 没有部门
	zhou  = 45 // 财务部，已删除的部门的部门管理员
	admin = 60 // 财务部，系统管理员，也是信息技术部的部门管理员
	root  = 61 // 没有部门，系统管理员
)

type env struct {
	conn   *sql.DB
	svc    *Service
	h      http.Handler
	now    time.Time
	disk   *file.Disk
	files  *file.Service
	spaces *space.Service
	mu     sync.Mutex
	audits []auth.AuditEntry
	pushes []pushed
	others []string // 推给本人其他终端的 notice_state
}

type pushed struct {
	users []int64
	d     any
}

func (e *env) Push(users []int64, _ string, d any, _ *gateway.Conn) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pushes = append(e.pushes, pushed{users, d})
	return len(users)
}

func (e *env) PushOthers(user int64, device, _ string, d any) {
	ev := d.(protocol.NoticeStateEvent)
	e.others = append(e.others, fmt.Sprintf("%d 不含 %s：公告 %d 已阅 %v", user, device, ev.NoticeID, ev.AckedAt != nil))
}

func (e *env) Record(_ context.Context, a auth.AuditEntry) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.audits = append(e.audits, a)
}

type orgCache struct{ *org.Cache }

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{conn: mysqltest.New(t), now: t0}
	for _, d := range []struct {
		id, parent int64
		name       string
	}{{1, 0, "本单位"}, {3, 1, "信息技术部"}, {4, 1, "财务部"}, {5, 1, "旧部门"}, {32, 3, "运维组"}} {
		e.exec(t, `INSERT INTO departments (id, parent_id, name, path, source, created_at, updated_at)
			VALUES (?, NULLIF(?, 0), ?, '/', 'manual', ?, ?)`, d.id, d.parent, d.name, t0, t0)
	}
	for _, u := range []struct {
		id, dept int64
		name     string
	}{{wang, 32, "王强"}, {zhang, 3, "张伟"}, {li, 3, "李娜"}, {qian, 4, "钱敏"}, {chen, 3, "陈静"}, {sun, 0, "孙悦"},
		{zhou, 4, "周婷"}, {admin, 4, "赵磊"}, {root, 0, "管理员"}} {
		e.exec(t, `INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at)
			VALUES (?, ?, ?, 'x', 'active', 'manual', ?, ?)`, u.id, fmt.Sprintf("T%04d", u.id), u.name, t0, t0)
		if u.dept != 0 {
			e.exec(t, "INSERT INTO user_departments (user_id, dept_id, is_primary) VALUES (?, ?, TRUE)", u.id, u.dept)
		}
	}
	e.exec(t, "INSERT INTO user_departments (user_id, dept_id, is_primary) VALUES (?, 32, FALSE)", qian)
	e.exec(t, `INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, 'dept_admin', 3, ?), (?, 'dept_admin', 5, ?),
		(?, 'sysadmin', 0, ?), (?, 'dept_admin', 3, ?), (?, 'sysadmin', 0, ?)`, li, t0, zhou, t0, admin, t0, admin, t0, root, t0)
	e.exec(t, "UPDATE departments SET deleted_at = ? WHERE id = 5", t0)
	e.org(t, "UPDATE users SET status = 'disabled' WHERE id = ?", chen)
	kek, err := file.NewKEK(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if e.disk, err = file.NewDisk(t.TempDir(), kek); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return e.now }
	cache := orgCache{org.NewCache(org.NewMySQLStore(e.conn))}
	e.files = file.New(file.Config{DB: e.conn, Disk: e.disk, Now: now})
	e.spaces = space.New(space.Config{DB: e.conn, Files: e.files, Org: cache, Now: now})
	e.files.SetSpaces(e.spaces)
	e.svc = New(Config{DB: e.conn, Org: cache, Files: e.files, Spaces: e.spaces, Pusher: e, Auditor: e, Now: now})
	e.files.SetNotices(e.svc)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewHandler(e.svc, func(*gin.Context) {}, func(c *gin.Context) (int64, string) {
		id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64)
		return id, "d1"
	}, func(*http.Request) string { return "https://im.example.local" }).Register(r)
	e.h = r
	return e
}

func (e *env) exec(t *testing.T, q string, args ...any) int64 {
	t.Helper()
	res, err := e.conn.ExecContext(context.Background(), q, args...)
	if err != nil {
		t.Fatalf("%s：%v", q, err)
	}
	id, _ := res.LastInsertId()
	return id
}

// org 改组织数据，并让快照重新载入。
func (e *env) org(t *testing.T, q string, args ...any) {
	t.Helper()
	e.exec(t, q, args...)
	e.exec(t, "INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1) ON DUPLICATE KEY UPDATE seq = seq + 1")
}

// call 以 user 的身份调接口；want 是 HTTP 状态，out 不为 nil 时解析成功响应。返回失败响应里的错误。
func (e *env) call(t *testing.T, user int64, method, path string, body any, want int, out any) protocol.Error {
	t.Helper()
	raw, isText := body.(string)
	if !isText && body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	req := httptest.NewRequestWithContext(context.Background(), method, "/api/v1/notices"+path, strings.NewReader(raw))
	req.Header.Set("X-User", strconv.FormatInt(user, 10))
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s（%d）= %d %s，应为 %d", method, path, user, w.Code, w.Body, want)
	}
	var eb protocol.ErrorBody
	if want >= 400 {
		out = &eb
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	return eb.Err
}

func wantCode(t *testing.T, got protocol.Error, code, details string) {
	t.Helper()
	d, _ := json.Marshal(got.Details)
	if got.Code != code || !strings.Contains(string(d), details) {
		t.Errorf("错误 = %s %s，应为 %s %s", got.Code, d, code, details)
	}
}
