package ai

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	"im/server/internal/httpapi"
	"im/server/internal/im"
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
	kv     *memKV
	chats  *im.Store
	frames frames
}

func (e *env) Record(_ context.Context, a auth.AuditEntry) { e.audits = append(e.audits, a) }

func newEnv(t *testing.T) *env {
	t.Helper()
	t.Parallel()
	e := &env{conn: mysqltest.New(t), now: t0, kv: &memKV{m: map[string]int64{}, text: map[string]string{}}}
	e.chats = im.NewStore(e.conn)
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
	e.svc = New(Config{DB: e.conn, Org: org.NewCache(org.NewMySQLStore(e.conn)), Sealer: kek, Settings: settings.New(e.conn), Auditor: e, Spaces: e, KV: e.kv, Now: func() time.Time { return e.now },
		Limiter: &e.frames, Sender: im.NewAppSender(e.chats, nil), Chats: im.Reader{Store: e.chats, Directory: people{}, Apps: people{}}, Pusher: &e.frames, Notices: e})
	user := func(c *gin.Context) auth.Principal {
		id, _ := strconv.ParseInt(c.GetHeader("X-Test-User"), 10, 64)
		return auth.Principal{UserID: id, DeviceID: fmt.Sprintf("dv_%d", id)}
	}
	h := NewHandler(e.svc, func(c *gin.Context) {
		if user(c).UserID == 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	}, []gin.HandlerFunc{func(c *gin.Context) {
		if user(c).UserID != boss {
			c.AbortWithStatus(http.StatusForbidden)
		}
	}}, user)
	e.h = httpapi.NewRouter(h.Register)
	return e
}

// memKV 是放在内存里的计数；down 为 true 时像 Redis 停了一样。
type memKV struct {
	mu   sync.Mutex
	m    map[string]int64
	text map[string]string
	down bool
}

var errDown = errors.New("redis 停了")

func (k *memKV) Get(_ context.Context, key string) (string, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.down {
		return "", false, errDown
	}
	if v, ok := k.text[key]; ok {
		return v, true, nil
	}
	v, ok := k.m[key]
	return strconv.FormatInt(v, 10), ok, nil
}

func (k *memKV) Set(ctx context.Context, key, value string, _ time.Duration) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if k.down {
		return errDown
	}
	k.text[key] = value
	return nil
}

func (k *memKV) SetNX(_ context.Context, key, value string, _ time.Duration) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.down {
		return false, errDown
	}
	if _, ok := k.m[key]; ok {
		return false, nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	k.m[key] = n
	return true, err
}

func (k *memKV) AddExisting(_ context.Context, key string, delta int64) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.down {
		return errDown
	}
	if _, ok := k.m[key]; ok {
		k.m[key] += delta
	}
	return nil
}

// usage 取出并清空调用记录，每条写成“人 能力 提供方:模型 输入+输出 结果”，触达上限的后面加“ 上限”。
func (e *env) usage(t *testing.T) []string {
	t.Helper()
	rows, err := e.conn.Query("SELECT CONCAT(user_id, ' ', feature, ' ', provider_id, ':', model, ' ', tokens_in, '+', tokens_out, ' ', status, IF(quota_hit, ' 上限', '')) FROM ai_usage ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "DELETE FROM ai_usage")
	return out
}

func (e *env) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// List 是假的文件库：每人能打开 4 个空间。
func (e *env) List(context.Context, int64, protocol.SpaceListQuery) (*protocol.SpaceListResponse, error) {
	return &protocol.SpaceListResponse{Items: make([]protocol.Space, 4)}, nil
}

// api 以系统管理员调后台接口，见 call。
func (e *env) api(t *testing.T, method, path, body string, want, out any) {
	t.Helper()
	e.call(t, boss, method, "/api/v1/admin/ai"+path, body, want, out)
}

// call 以 uid 调一个接口；want 是成功的状态码，或者“错误码 details 的 JSON”。
func (e *env) call(t *testing.T, uid int64, method, path, body string, want, out any) {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Test-User", strconv.FormatInt(uid, 10))
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if s := w.Body.String(); w.Code == http.StatusTooManyRequests && strings.Contains(s, "retry_after") && !strings.Contains(s, `"retry_after":`+w.Header().Get("Retry-After")+"}") {
		t.Errorf("Retry-After = %q，响应是 %s", w.Header().Get("Retry-After"), s)
	}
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

// CanPublish 是假的公告模块：只有周敏能发布公告。
func (e *env) CanPublish(_ context.Context, userID int64) (bool, error) { return userID == boss, nil }
