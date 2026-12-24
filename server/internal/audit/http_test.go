package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 测试用的人：王强是系统管理员，李娜是部门管理员，张伟是普通用户。
const (
	wang  int64 = 9
	li    int64 = 21
	zhang int64 = 17
)

// memKV 是进程内的 Redis，keys 是各个键的到期时间；now 不改时键不会到期。
type memKV struct {
	mu   sync.Mutex
	keys map[string]time.Time
	now  time.Time
}

func (k *memKV) Set(_ context.Context, key, _ string, ttl time.Duration) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.keys[key] = k.now.Add(ttl)
	return nil
}

func (k *memKV) SetNX(ctx context.Context, key, v string, ttl time.Duration) (bool, error) {
	k.mu.Lock()
	held := k.keys[key].After(k.now)
	k.mu.Unlock()
	if held {
		return false, nil
	}
	return true, k.Set(ctx, key, v, ttl)
}

// 10 分钟从最近一次写日志算起：又打开第一页时重新计时，接着翻页不会多记一条。
func TestNewView(t *testing.T) {
	kv := &memKV{keys: map[string]time.Time{}, now: time.Unix(0, 0)}
	for i, c := range []struct {
		at    time.Duration
		first bool
		want  bool
	}{
		{0, true, true}, {9 * time.Minute, true, true}, {10*time.Minute + 30*time.Second, false, false},
		{19*time.Minute + time.Second, false, true}, {20 * time.Minute, false, false},
	} {
		kv.now = time.Unix(0, 0).Add(c.at)
		if got := NewView(context.Background(), kv, c.first, wang, "admin.user.query", []any{"张"}); got != c.want {
			t.Errorf("第 %d 次（%v）= %v", i+1, c.at, got)
		}
	}
}

// apiEnv 是挂上接口的 chainEnv。
type apiEnv struct {
	*chainEnv
	h     http.Handler
	now   time.Time
	kicks int
}

func newAPI(t *testing.T) *apiEnv {
	t.Helper()
	e := &apiEnv{chainEnv: newChain(t, 0), now: time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)}
	e.exec(`INSERT INTO users (id, username, display_name, password_hash, source, created_at, updated_at) VALUES
		(9, 'IT0021', '王强', 'x', 'manual', NOW(), NOW()), (17, 'IT0012', '张伟', 'x', 'manual', NOW(), NOW()), (21, 'IT0015', '李娜', 'x', 'manual', NOW(), NOW())`)
	e.exec("INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (9, 'sysadmin', 0, NOW()), (21, 'dept_admin', 3, NOW())")
	svc := NewService(e.db, e.l, e.c, func() { e.kicks++ }, &memKV{keys: map[string]time.Time{}}, nil)
	svc.clock = func() time.Time { return e.now }
	user := func(c *gin.Context) int64 { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); return id }
	e.h = httpapi.NewRouter(NewHandler(svc, func(*gin.Context) {}, user).Register)
	return e
}

// call 以 user 的身份调接口，状态码不对时测试失败；out 可空。
func (e *apiEnv) call(user int64, method, path string, status int, out any) {
	e.t.Helper()
	r := httptest.NewRequestWithContext(context.Background(), method, "/api/v1/audit"+path, nil)
	r.Header.Set("X-User", strconv.FormatInt(user, 10))
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if w.Code != status {
		e.t.Fatalf("%s %s = %d %s，应为 %d", method, path, w.Code, w.Body, status)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			e.t.Fatal(err)
		}
	}
}

// 只有系统管理员能调；其他人被拒绝并记一条 audit.denied，1 分钟内同一路径只记一条。
func TestOnlySysadmin(t *testing.T) {
	e := newAPI(t)
	for _, rt := range [][2]string{{"GET", "/logs"}, {"GET", "/actions"}, {"GET", "/chain"}, {"POST", "/chain/verify"}} {
		for _, u := range []int64{li, zhang, li} {
			e.call(u, rt[0], rt[1], http.StatusForbidden, nil)
		}
	}
	rows := readAll(t, e.db)
	if len(rows) != 8 {
		t.Fatalf("记了 %d 条，应为 8", len(rows))
	}
	for i, r := range rows {
		want := []string{protocol.AuditActorDeptAdmin, protocol.AuditActorUser}[i%2]
		if r.action != "audit.denied" || r.role != want || !strings.Contains(r.detail, `"path":"/api/v1/audit/`) {
			t.Errorf("第 %d 条 %+v，身份应为 %s", i+1, r, want)
		}
	}
	if e.kicks != 0 {
		t.Error("被拒绝的请求发起了校验")
	}
	e.call(wang, http.MethodGet, "/actions", http.StatusOK, nil)
	e.call(wang, http.MethodGet, "/chain", http.StatusOK, nil)
	if n := len(readAll(t, e.db)); n != 8 {
		t.Errorf("读动作表和校验状态也写了日志：%d 条", n)
	}
}

// 发起校验：返回 running，进行中再发起回 409；执行后状态、历史和日志都对，改过日志后变成 broken。
func TestChainAPI(t *testing.T) {
	e := newAPI(t)
	var st protocol.AuditChainStatus
	e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st)
	if st.State != protocol.AuditChainUnknown || st.LatestID != 0 || st.LatestHash != zeroHash || st.LatestAnchor != nil || st.History == nil {
		t.Errorf("还没有日志时 %+v", st)
	}
	e.write(10)
	e.daily()
	run := func() *protocol.AuditChainVerify {
		t.Helper()
		var v protocol.AuditChainVerify
		e.call(wang, http.MethodPost, "/chain/verify", http.StatusAccepted, &v)
		if v.Status != protocol.AuditChainRunning || v.Trigger != protocol.MonitorTriggerManual || v.Operator == nil || v.Operator.DisplayName != "王强" || v.FromID != 1 {
			t.Errorf("发起校验 %+v", v)
		}
		var body protocol.ErrorBody
		e.call(wang, http.MethodPost, "/chain/verify", http.StatusConflict, &body)
		if got := fmt.Sprint(body.Err.Code, body.Err.Details["verify_id"]); got != fmt.Sprint(protocol.CodeAuditVerifyRunning, v.ID) {
			t.Errorf("进行中再发起：%s", got)
		}
		e.runJob(v.ID)
		e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st)
		if st.Running != nil || len(st.History) == 0 || st.History[0].ID != v.ID {
			t.Fatalf("执行后 %+v", st)
		}
		return &st.History[0]
	}
	h := run()
	if st.State != protocol.AuditChainOK || h.Status != protocol.AuditChainOK || h.Checked != h.ToID || h.FinishedAt == nil || h.BrokenAtID != nil ||
		st.LatestAnchor == nil || st.LatestAnchor.LogID != 10 || e.kicks != 1 {
		t.Errorf("完整时 %+v，记录 %+v", st, h)
	}
	e.exec("UPDATE audit_log SET actor_id = 10 WHERE id = 4")
	if h = run(); st.State != protocol.AuditChainBroken || h.BrokenAtID == nil || *h.BrokenAtID != 4 || h.BrokenReason != protocol.AuditBreakHashMismatch ||
		!strings.Contains(h.Msg, "第 4 条") {
		t.Errorf("改过之后 %+v，记录 %+v", st, h)
	}
	e.exec("INSERT INTO job_runs (kind, `trigger`, status, started_at, finished_at, stats, error) VALUES ('audit_verify', 'schedule', 'failed', NOW(3), NOW(3), '{}', '连不上')")
	e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st)
	if st.State != protocol.AuditChainBroken || len(st.History) != 3 || st.History[0].Status != protocol.AuditChainFailed {
		t.Errorf("没能完成的校验不改变状态 %+v", st)
	}
	var mine, system int
	for _, r := range readAll(t, e.db) {
		if r.action != "audit.chain.verify" {
			continue
		}
		switch {
		case r.role == "sysadmin" && r.actorID == wang && strings.Contains(r.detail, `"verify_id"`):
			mine++
		case r.role == "system":
			system++
		}
	}
	if mine != 2 || system != 3 {
		t.Errorf("发起记了 %d 条，结果记了 %d 条，应为 2 和 3", mine, system)
	}
}

// runJob 代替 im-worker 执行运行记录 id。
func (e *apiEnv) runJob(id int64) {
	e.t.Helper()
	r := task.NewJobRun(e.db, id)
	r.Trigger = protocol.MonitorTriggerManual
	res, err := e.c.run(context.Background(), r)
	if err != nil {
		e.t.Fatal(err)
	}
	stats, err := json.Marshal(res.Stats)
	if err != nil {
		e.t.Fatal(err)
	}
	e.exec("UPDATE job_runs SET status = 'succeeded', finished_at = NOW(3), summary = ?, stats = ? WHERE id = ?", res.Summary, stats, id)
}

// 锚点文件被改坏：状态和历史照常返回，看得到校验失败的原因；仍能发起校验。
// 查出了断裂、但锚点写不进文件：仍然显示断裂，操作日志照写。
func TestBrokenWithoutAnchor(t *testing.T) {
	e := newAPI(t)
	e.write(3)
	e.daily()
	e.exec("INSERT INTO job_runs (kind, `trigger`, status, started_at, finished_at, stats) VALUES ('audit_verify', 'schedule', 'succeeded', NOW(3), NOW(3), '{}')")
	e.exec("UPDATE audit_log SET summary = '改过' WHERE id = 2")
	if err := os.Chmod(string(e.c.anchors), 0o400); err != nil {
		t.Fatal(err)
	}
	r := task.NewJobRun(e.db, 2)
	r.Trigger = protocol.MonitorTriggerSchedule
	res, err := e.c.run(context.Background(), r)
	if err == nil {
		t.Skip("只读的文件也能写（用 root 运行），测不了")
	}
	if last := e.row(5); last.Action != "audit.chain.verify" || !strings.Contains(last.Summary, "第 2 条的内容与哈希不符") || !strings.HasSuffix(last.Summary, "锚点没有写进文件") {
		t.Errorf("操作日志 = %+v", last)
	}
	stats, _ := json.Marshal(res.Stats)
	e.exec("INSERT INTO job_runs (kind, `trigger`, status, started_at, finished_at, error, stats) VALUES ('audit_verify', 'schedule', 'failed', NOW(3), NOW(3), ?, ?)", err.Error(), stats)
	var st protocol.AuditChainStatus
	e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st)
	if h := st.History[0]; st.State != protocol.AuditChainBroken || h.Status != protocol.AuditChainBroken || h.BrokenAtID == nil || *h.BrokenAtID != 2 ||
		!strings.Contains(h.Msg, "可能被修改；另外，写锚点文件") {
		t.Errorf("校验记录 = %+v", st)
	}
}

// 查出断裂以后一直没做成：结论仍是断裂，校验记录的末尾看得到断在哪里。
func TestBrokenThenFailing(t *testing.T) {
	e := newAPI(t)
	e.write(3)
	const add = "INSERT INTO job_runs (kind, `trigger`, status, started_at, finished_at, error, stats) VALUES ('audit_verify', 'schedule', ?, NOW(3), NOW(3), ?, ?)"
	e.exec(add, "succeeded", "", `{"from_id":1,"to_id":3,"checked":1,"broken_at_id":2,"broken_reason":"content"}`)
	for n := 1; n <= 80; n++ {
		e.exec(add, "failed", "第 9 行不对", "{}")
		if n != 29 && n != 30 && n != 40 && n != 80 {
			continue
		}
		var st protocol.AuditChainStatus
		e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st)
		if last := st.History[len(st.History)-1]; st.State != protocol.AuditChainBroken || len(st.History) != min(n, 30)+1 || last.BrokenAtID == nil || *last.BrokenAtID != 2 {
			t.Errorf("没做成 %d 次以后 = %s，%d 条，最后一条 %+v", n, st.State, len(st.History), last)
		}
	}
}

func TestChainAPIWithBadAnchors(t *testing.T) {
	e := newAPI(t)
	e.write(3)
	e.daily()
	if err := os.WriteFile(string(e.c.anchors), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.exec("INSERT INTO job_runs (kind, `trigger`, status, started_at, finished_at, error, stats) VALUES ('audit_verify', 'schedule', 'failed', NOW(3), NOW(3), '第 1 行不对', '{}')")
	var st protocol.AuditChainStatus
	e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st)
	if st.LatestID != 4 || st.LatestAnchor != nil || !st.AnchorUnreadable || len(st.History) != 1 || !strings.Contains(st.History[0].Msg, "没能完成校验：第 1 行不对") {
		t.Errorf("锚点文件不对时 %+v", st)
	}
	var v protocol.AuditChainVerify
	e.call(wang, http.MethodPost, "/chain/verify", http.StatusAccepted, &v)
	if v.Status != protocol.AuditChainRunning || e.kicks != 1 {
		t.Errorf("发起校验 %+v", v)
	}

	// 前面的行都对，后面有一段读不完的内容：读出来的一半也不能用
	good := `{"at":"2026-12-14T19:00:00Z","log_id":%d,"hash":"` + zeroHash + `"%s}` + "\n"
	raw := fmt.Sprintf(good, 1, `,"pruned":true`) + fmt.Sprintf(good, 2, "") + strings.Repeat("\x00", 70000)
	if err := os.WriteFile(string(e.c.anchors), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	st = protocol.AuditChainStatus{}
	e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st)
	if st.LatestAnchor != nil || st.PrunedBeforeID != 0 || !st.AnchorUnreadable {
		t.Errorf("锚点文件读到一半出错时 %+v", st)
	}

	// 文件不见了：每日任务没做完过的说不准，做完过的就是被删了
	if err := os.Remove(string(e.c.anchors)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{false, true} {
		st = protocol.AuditChainStatus{}
		e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st)
		if st.AnchorUnreadable != want || st.LatestAnchor != nil {
			t.Errorf("锚点文件不见了，想要 %v，得到 %+v", want, st)
		}
		e.exec("INSERT INTO job_runs (kind, `trigger`, status, started_at, finished_at, stats) VALUES ('audit_verify', 'schedule', 'succeeded', NOW(3), NOW(3), '{\"from_id\":1,\"to_id\":3,\"checked\":3}')")
	}

	// 清理过日志以后文件丢了，下一次每日任务又新建了一个：一直说不准有没有清理过
	e.exec("DELETE FROM audit_log WHERE id <= 2")
	e.daily()
	st = protocol.AuditChainStatus{}
	e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st)
	if st.LatestAnchor == nil || st.PrunedBeforeID != 0 || !st.AnchorUnreadable {
		t.Errorf("文件丢过又新建以后 = %+v", st)
	}
	if err := e.c.anchors.add(anchor{At: time.Now(), LogID: 2, Hash: zeroHash, Pruned: true}); err != nil {
		t.Fatal(err)
	}
	st = protocol.AuditChainStatus{}
	if e.call(wang, http.MethodGet, "/chain", http.StatusOK, &st); st.PrunedBeforeID != 3 || st.AnchorUnreadable {
		t.Errorf("有清理记录时 = %+v", st)
	}
}
