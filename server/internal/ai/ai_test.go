package ai

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

var t0 = time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)

const (
	boss = int64(9)  // 系统管理员
	li   = int64(21) // 信息技术部下面的开发组
	wang = int64(35) // 综合办公室
)

type env struct {
	conn   *sql.DB
	svc    *Service
	h      http.Handler
	now    time.Time
	audits []auth.AuditEntry
}

func (e *env) Record(_ context.Context, a auth.AuditEntry) { e.audits = append(e.audits, a) }

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{conn: mysqltest.New(t), now: t0}
	e.exec(t, `INSERT INTO departments (id, parent_id, name, path, source, created_at, updated_at) VALUES (1, NULL, '本单位', '/', 'manual', ?, ?), (3, 1, '信息技术部', '/', 'manual', ?, ?),
		(4, 1, '综合办公室', '/', 'manual', ?, ?), (32, 3, '开发组', '/', 'manual', ?, ?)`, t0, t0, t0, t0, t0, t0, t0, t0)
	for id, u := range map[int64]struct {
		name string
		dept int64
	}{boss: {"周敏", 1}, li: {"李想", 32}, wang: {"王强", 4}} {
		e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, source, created_at, updated_at) VALUES (?, ?, ?, '', 'manual', ?, ?)", id, fmt.Sprintf("IT%04d", id), u.name, t0, t0)
		e.exec(t, "INSERT INTO user_departments (user_id, dept_id, is_primary) VALUES (?, ?, TRUE)", id, u.dept)
	}
	kek, err := file.NewKEK(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	e.svc = New(Config{DB: e.conn, Org: org.NewCache(org.NewMySQLStore(e.conn)), Sealer: kek, Settings: settings.New(e.conn), Auditor: e, Now: func() time.Time { return e.now }})
	h := NewHandler(e.svc, []gin.HandlerFunc{func(c *gin.Context) {
		if c.GetHeader("X-Test-User") != "9" {
			c.AbortWithStatus(http.StatusForbidden)
		}
	}}, func(*gin.Context) int64 { return boss })
	e.h = httpapi.NewRouter(h.Register)
	return e
}

func (e *env) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// api 以系统管理员调后台接口；want 是成功的状态码，或者“错误码 details 的 JSON”。
func (e *env) api(t *testing.T, method, path, body string, want, out any) {
	t.Helper()
	r := httptest.NewRequest(method, "/api/v1/admin/ai"+path, strings.NewReader(body))
	r.Header.Set("X-Test-User", "9")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if code, ok := want.(int); ok {
		if w.Code != code {
			t.Fatalf("%s %s %s = %d %s，应为 %d", method, path, body, w.Code, w.Body, code)
		}
	} else {
		var v protocol.ErrorBody
		_ = json.Unmarshal(w.Body.Bytes(), &v)
		details, _ := json.Marshal(v.Err.Details)
		if got := v.Err.Code + " " + string(details); got != want {
			t.Fatalf("%s %s %s = %s，应为 %s", method, path, body, got, want)
		}
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

// logs 取出并清空操作日志，写成“动作 对象 内容”。
func (e *env) logs() []string {
	var out []string
	for _, a := range e.audits {
		raw, _ := json.Marshal(a.Detail)
		out = append(out, a.Action+" "+a.Target+" "+string(raw))
	}
	e.audits = nil
	return out
}

func TestParseRef(t *testing.T) {
	for in, want := range map[string]ref{"3:deepseek-chat": {3, "deepseek-chat"}, "12:qwen2.5:72b": {12, "qwen2.5:72b"}, "": {}, "3": {}, "3:": {}, "0:m": {}, "-1:m": {}, "x:m": {}} {
		if got := parseRef(in); got != want || want != (ref{}) && got.id() != in {
			t.Errorf("%q = %+v", in, got)
		}
	}
}
