package admin

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
	"im/server/internal/xlsx"
)

var t0 = time.Date(2027, 1, 11, 1, 20, 0, 0, time.UTC)

// 测试用的人。部门：1 本单位 ├ 3 信息技术部 └ 32 运维组，├ 4 财务部。
const (
	wang  = 9  // 运维组
	zhang = 17 // 信息技术部（主），兼财务部
	li    = 21 // 信息技术部，信息技术部的部门管理员
	qian  = 30 // 财务部（主），兼运维组
	chen  = 35 // 财务部，已停用
	liu   = 41 // 财务部
	root  = 60 // 信息技术部，系统管理员
	boss  = 61 // 本单位，系统管理员
)

type env struct {
	conn    *sql.DB
	org     *org.Service
	svc     *Service
	h       *Handler
	r       http.Handler
	now     time.Time
	auth    *auth.Service
	store   *auth.MySQLStore
	im      *im.Service
	spaces  []string // 收到的文件库通知
	entries int      // 部门空间里的目录项数
	shares  int64    // 停用账号时删掉几个文件夹共享

	shareErr error
	onKick   func()   // 踢下线时调用
	kicks    []string // 踢下线：“终端 原因”
	audits   []auth.AuditEntry
	orgN     int // 收到几次 org_changed
	kv       map[string]bool
	online   []gateway.Identity // 在线的终端
	frames   []string           // 直接推给终端的帧和断开：“终端 内容”
}

func (e *env) Record(_ context.Context, a auth.AuditEntry) { e.audits = append(e.audits, a) }

func (e *env) OrgChanged(context.Context) { e.orgN++ }

func (e *env) UserDisabled(ctx context.Context, userID int64) (int64, error) {
	e.spaces = append(e.spaces, fmt.Sprint("disabled ", userID))
	return e.shares, cmp.Or(ctx.Err(), e.shareErr)
}

func (e *env) DeptsChanged(_ context.Context, depts, users []int64) {
	depts = slices.Clone(depts)
	slices.Sort(depts)
	e.spaces = append(e.spaces, fmt.Sprint(slices.Compact(depts), users))
}

func (e *env) RemoveDept(context.Context, *db.Queries, int64) (int, error) { return e.entries, nil }

func (e *env) Push([]int64, string, any, *gateway.Conn) int        { return 0 }
func (e *env) PushWatchers(int64, string, func(int64) (any, bool)) {}

func (e *env) Online(id string) bool {
	return slices.ContainsFunc(e.online, func(d gateway.Identity) bool { return d.DeviceID == id })
}
func (e *env) OnlineDevices() []gateway.Identity { return e.online }

func (e *env) PushDevices(ids []string, t string, d any) {
	raw, _ := json.Marshal(d)
	e.frames = append(e.frames, fmt.Sprint(ids, t, string(raw)))
}

func (e *env) Close(id string, code int, reason string) {
	e.frames = append(e.frames, fmt.Sprint(id, " ", code, " ", reason))
}

func (e *env) RecallWindowChanged(context.Context) { e.frames = append(e.frames, "recall_window") }

func (e *env) Outdated(platform, version string) bool {
	return platform == "windows" && version == "1.0.3"
}

type kicker struct{ e *env }

func (k kicker) Kick(deviceID, reason, _ string) {
	k.e.kicks = append(k.e.kicks, deviceID+" "+reason)
	k.e.online = slices.DeleteFunc(k.e.online, func(d gateway.Identity) bool { return d.DeviceID == deviceID })
	if k.e.onKick != nil {
		k.e.onKick()
	}
}
func (kicker) Close(string, int, string) {}
func (k kicker) Online(id string) bool   { return k.e.Online(id) }

func (e *env) Set(_ context.Context, key, _ string, _ time.Duration) error {
	e.kv[key] = true
	return nil
}

func (e *env) SetNX(_ context.Context, key, _ string, _ time.Duration) (bool, error) {
	first := !e.kv[key]
	e.kv[key] = true
	return first, nil
}

func newEnv(t *testing.T) *env {
	t.Helper()
	t.Parallel()
	e := &env{conn: mysqltest.New(t), now: t0, kv: map[string]bool{}}
	for i, d := range []struct {
		id, parent int64
		name       string
	}{{1, 0, "本单位"}, {3, 1, "信息技术部"}, {4, 1, "财务部"}, {32, 3, "运维组"}} {
		e.exec(t, `INSERT INTO departments (id, parent_id, name, path, sort, source, created_at, updated_at)
			VALUES (?, NULLIF(?, 0), ?, '/', ?, 'manual', ?, ?)`, d.id, d.parent, d.name, i, t0, t0)
	}
	for _, u := range []struct {
		id     int64
		name   string
		status string
		depts  []int64
	}{{wang, "王强", "active", []int64{32}}, {zhang, "张伟", "active", []int64{3, 4}}, {li, "李娜", "active", []int64{3}},
		{qian, "钱敏", "active", []int64{4, 32}}, {chen, "陈静", "disabled", []int64{4}}, {liu, "刘洋", "active", []int64{4}},
		{root, "周管理", "active", []int64{3}}, {boss, "吴总", "active", []int64{1}}} {
		no := fmt.Sprintf("T%04d", u.id)
		e.exec(t, `INSERT INTO users (id, username, employee_no, display_name, password_hash, phone, status, source, last_login_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'x', ?, ?, 'manual', ?, ?, ?)`, u.id, no, no, u.name, fmt.Sprintf("137000000%02d", u.id), u.status, t0, t0, t0)
		for i, d := range u.depts {
			e.exec(t, "INSERT INTO user_departments (user_id, dept_id, title, is_primary, sort) VALUES (?, ?, '职员', ?, 1)", u.id, d, i == 0)
		}
	}
	e.exec(t, `INSERT INTO user_roles (user_id, role, dept_id, created_at)
		VALUES (?, 'dept_admin', 3, ?), (?, 'sysadmin', 0, ?), (?, 'sysadmin', 0, ?)`, li, t0, root, t0, boss, t0)
	e.exec(t, "INSERT INTO org_state (id, seq, full_seq) VALUES (1, 1, 1)")
	params := settings.New(e.conn)
	e.org = org.New(org.Config{Store: org.NewMySQLStore(e.conn), Settings: params})
	now := func() time.Time { return e.now }
	kek, err := file.NewKEK(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	e.store = auth.NewMySQLStore(e.conn)
	e.auth = auth.New(auth.Config{Store: e.store, Settings: params, Notifier: kicker{e}, Departments: e.org.Departments(),
		Hasher: &auth.Hasher{Time: 1, Memory: 64, Threads: 1}, Now: now})
	e.im = im.New(im.Config{Store: im.NewStore(e.conn), Directory: im.OrgDirectory{Org: e.org}, Pusher: e, Now: now, Org: e.org.Snapshot})
	e.svc = New(Config{DB: e.conn, Org: e.org, Notifier: e, Gateway: e, Versions: e, Accounts: e.auth, Groups: e.im, Spaces: e, Settings: params, Sealer: kek, KV: e, Auditor: e, Now: now})
	gin.SetMode(gin.TestMode)
	e.h = NewHandler(e.svc, func(*gin.Context) {}, func(c *gin.Context) (int64, string) {
		id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64)
		return id, "dv_" + c.GetHeader("X-User")
	})
	r := gin.New()
	e.h.Register(r)
	e.r = r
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

// call 以 user 的身份调用接口；body 不是 nil 时编成 JSON。out 不是 nil 时把成功的响应解进去。
// 返回 HTTP 状态和错误码（成功时为空），details 不为空时附在错误码后面。
func (e *env) call(t *testing.T, user int64, method, path string, body, out any) string {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	s, w := e.send(t, user, httptest.NewRequest(method, prefix+path, &buf))
	if out != nil && w.Code < 400 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s：%v %s", method, path, err, w.Body)
		}
	}
	return s
}

// send 以 user 的身份发请求，返回值的写法同 call。
func (e *env) send(t *testing.T, user int64, req *http.Request) (string, *httptest.ResponseRecorder) {
	t.Helper()
	req.Header.Set("X-User", strconv.FormatInt(user, 10))
	w := httptest.NewRecorder()
	before := len(e.audits)
	e.r.ServeHTTP(w, req)
	checkAudit(t, req, w.Code, e.audits[before:])
	if w.Code >= 400 {
		var b protocol.ErrorBody
		if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
			t.Fatalf("%s %s：%d %s", req.Method, req.URL, w.Code, w.Body)
		}
		s := fmt.Sprintf("%d %s", w.Code, b.Err.Code)
		if len(b.Err.Details) > 0 {
			d, _ := json.Marshal(b.Err.Details)
			s += " " + string(d)
		}
		return s, w
	}
	return strconv.Itoa(w.Code), w
}

// download 下载 Excel 文件，返回文件名和各行（单元格用“|”连起来）；失败时返回错误码。
func (e *env) download(t *testing.T, user int64, method, path string, body any, sheet string) (name string, rows []string) {
	t.Helper()
	raw, _ := json.Marshal(body)
	s, w := e.send(t, user, httptest.NewRequest(method, prefix+path, bytes.NewReader(raw)))
	if w.Code >= 400 {
		return s, nil
	}
	_, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if err != nil || w.Header().Get("Content-Type") != xlsx.MIME {
		t.Fatalf("%s：%v %v", path, w.Header(), err)
	}
	b, err := xlsx.Open(w.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	list, err := b.Rows(sheet, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list {
		rows = append(rows, strings.Join(r.Cells, "|"))
	}
	return params["filename"], rows
}

func want(t *testing.T, name, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s：%s，应为 %s", name, got, want)
	}
}

// logs 返回并清空记下的操作日志：“动作 对象”。
func (e *env) logs() []string {
	var out []string
	for _, a := range e.audits {
		out = append(out, strings.TrimSpace(a.Action+" "+a.Target))
	}
	e.audits = nil
	return out
}

func (e *env) wantLogs(t *testing.T, name string, want ...string) {
	t.Helper()
	if got := e.logs(); !slices.Equal(got, want) {
		t.Errorf("%s 的操作日志：%q，应为 %q", name, got, want)
	}
}

// 别的模块挂的接口：系统管理员才进得去，被拒绝的不执行，写一条 admin.denied。
func TestSysadminOnly(t *testing.T) {
	e := newEnv(t)
	ran := 0
	e.r.(*gin.Engine).Group(prefix, e.h.SysadminOnly()...).GET("/other", func(c *gin.Context) { ran++; c.Status(http.StatusNoContent) })
	for _, user := range []int64{wang, li} {
		want(t, "不是系统管理员", e.call(t, user, "GET", "/other", nil, nil), "403 forbidden")
		e.wantLogs(t, "不是系统管理员", "admin.denied")
	}
	want(t, "系统管理员", e.call(t, root, "GET", "/other", nil, nil), "204")
	e.wantLogs(t, "系统管理员")
	if ran != 1 {
		t.Errorf("执行了 %d 次", ran)
	}
}

// 路径里塞进一大段内容：日志里只留开头，只差后面的算同一路径，不重复写。
func TestDeniedLongPath(t *testing.T) {
	e := newEnv(t)
	for i := range 3 {
		want(t, "超长路径", e.call(t, wang, "GET", "/users/"+strings.Repeat("长", 5000)+fmt.Sprint(i), nil, nil), "403 forbidden")
	}
	if len(e.audits) != 1 || len([]rune(e.audits[0].Detail["path"].(string))) != pathMax+1 || len([]rune(e.audits[0].Summary)) > pathMax+20 {
		t.Errorf("日志 = %d 条", len(e.audits))
	}
}

// 每个接口：没有管理角色的人都被拒绝，只有系统管理员能用的接口部门管理员也被拒绝；被拒绝的写一条 admin.denied。
func TestRoutesNeedRole(t *testing.T) {
	e := newEnv(t)
	for _, rt := range e.h.routes() {
		path := rt.path
		for _, p := range []string{":user_id", ":dept_id", ":import_id", ":reg_id", ":rule_id", ":device_id"} {
			path = strings.ReplaceAll(path, p, "9")
		}
		want(t, "普通用户 "+rt.method+" "+rt.path, e.call(t, wang, rt.method, path, nil, nil), "403 forbidden")
		e.wantLogs(t, rt.method+" "+rt.path, "admin.denied")
		if rt.need == sysOnly {
			want(t, "部门管理员 "+rt.method+" "+rt.path, e.call(t, li, rt.method, path, nil, nil), "403 forbidden")
			e.wantLogs(t, rt.method+" "+rt.path, "admin.denied")
		}
	}
	// 同一人同一路径 1 分钟内只写一条；角色被撤销后立即不能用。
	e.call(t, li, "GET", "/settings/login", nil, nil)
	e.wantLogs(t, "重复的越权")
	e.exec(t, "DELETE FROM user_roles WHERE user_id = ?", root)
	want(t, "撤销角色后", e.call(t, root, "GET", "/settings/login", nil, nil), "403 forbidden")
	if a := e.audits; len(a) != 1 || a[0].Role != "user" || a[0].Detail["path"] != prefix+"/settings/login" {
		t.Errorf("越权日志 = %+v", a)
	}
}

func TestActorScope(t *testing.T) {
	e := newEnv(t)
	snap, err := e.org.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		user    int64
		role    string
		managed []int64
	}{{li, "dept_admin", []int64{3, 32}}, {root, "sysadmin", nil}, {wang, "user", nil}} {
		a := &Actor{UserID: c.user}
		if err := a.load(context.Background(), e.svc.q, snap); err != nil {
			t.Fatal(err)
		}
		var got []int64
		for d := range a.managed {
			got = append(got, d)
		}
		slices.Sort(got)
		if a.role() != c.role || !slices.Equal(got, c.managed) {
			t.Errorf("用户 %d：%s %v，应为 %s %v", c.user, a.role(), got, c.role, c.managed)
		}
	}
}
