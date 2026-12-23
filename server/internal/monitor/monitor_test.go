package monitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/httpapi"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

var t0 = time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC)

type auditor struct{ got []auth.AuditEntry }

func (a *auditor) Record(_ context.Context, e auth.AuditEntry) { a.got = append(a.got, e) }

type env struct {
	conn  *sql.DB
	audit *auditor
	h     *gin.Engine
	kicks int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{conn: mysqltest.New(t), audit: &auditor{}}
	reg := task.NewRegistry()
	run := func(context.Context, *task.JobRun) (task.Result, error) { return task.Result{}, nil }
	reg.AddJob(task.Job{Kind: "retention", Label: "保留期清理", At: "01:00", Run: run, Enabled: func(context.Context, time.Time) (bool, error) { return false, nil }})
	reg.AddJob(task.Job{Kind: "blob_gc", Label: "回收没有引用的文件", At: "03:30", Run: run})
	reg.AddJob(task.Job{Kind: "search_reindex", Label: "搜索索引重建", Run: run})
	svc := New(Config{DB: e.conn, Registry: reg, Topology: task.DefaultTopology(), Kick: func() { e.kicks++ }, Auditor: e.audit, Now: func() time.Time { return t0 }})
	e.h = httpapi.NewRouter(NewHandler(svc, nil, func(*gin.Context) int64 { return 9 }).Register)
	e.exec(t, "INSERT INTO users (id, username, display_name, source, password_hash, status, created_at, updated_at) VALUES (9, 'it0009', '王强', 'manual', '', 'active', ?, ?)", t0, t0)
	return e
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func (e *env) dead(t *testing.T, id int, queue string, at time.Time) {
	t.Helper()
	tid := task.NewID()
	e.exec(t, "INSERT INTO dead_tasks (id, queue, task_kind, task_id, payload, summary, attempts, last_error, first_failed_at, dead_at) VALUES (?, ?, 'file.thumb', ?, '{\"id\":1}', ?, 5, '超时', ?, ?)",
		id, queue, tid[:], fmt.Sprintf("文件 %d", id), at, at)
}

// call 发请求，把结果解析到 out，返回状态码。
func (e *env) call(t *testing.T, method, path, body string, out any) int {
	t.Helper()
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/admin"+path, strings.NewReader(body)))
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatalf("%s %s：%s", method, path, w.Body)
	}
	return w.Code
}

// 死信：从新到旧翻页，按状态和队列筛选；重新投递用原来的任务编号；处理过的、不存在的跳过；都写操作日志。
func TestDeadTasks(t *testing.T) {
	e := newEnv(t)
	for i := 1; i <= 3; i++ {
		e.dead(t, i, "im.file", t0) // 时间相同的按编号
	}
	e.dead(t, 4, "im.search.index", t0.Add(time.Second))
	list := func(q string) (ids []int64, r protocol.MonitorDeadTaskListResponse) {
		t.Helper()
		if code := e.call(t, "GET", "/dead-tasks"+q, "", &r); code != 200 {
			t.Fatalf("GET %s = %d", q, code)
		}
		for _, it := range r.Items {
			ids = append(ids, it.ID)
		}
		return ids, r
	}
	ids, r := list("?limit=2")
	if !slices.Equal(ids, []int64{4, 3}) || r.NextCursor == "" || fmt.Sprint(r.PendingByQueue) != "[{im.file 3} {im.search.index 1}]" {
		t.Errorf("第一页 = %v %+v", ids, r)
	}
	if ids, r = list("?limit=2&cursor=" + r.NextCursor); !slices.Equal(ids, []int64{2, 1}) || r.NextCursor != "" || r.Items[0].HandledBy != nil {
		t.Errorf("第二页 = %v %+v", ids, r)
	}

	var done protocol.MonitorDeadTaskActionResponse
	if code := e.call(t, "POST", "/dead-tasks/requeue", `{"ids":[1,99]}`, &done); code != 200 || done.Done != 1 || done.Skipped != 1 || e.kicks != 1 {
		t.Errorf("重新投递 = %d %+v，催了 %d 次", code, done, e.kicks)
	}
	var same bool
	if err := e.conn.QueryRow("SELECT o.task_id = d.task_id AND o.queue = 'file' AND o.kind = 'file.thumb' FROM outbox o, dead_tasks d WHERE d.id = 1").Scan(&same); err != nil || !same {
		t.Errorf("投递的不是原来的任务：%v %v", same, err)
	}
	if code := e.call(t, "POST", "/dead-tasks/discard", `{"queue":"im.file"}`, &done); code != 200 || done.Done != 2 || done.Skipped != 0 {
		t.Errorf("放弃整个队列 = %d %+v", code, done)
	}
	if ids, r = list("?status=discarded&queue=im.file"); !slices.Equal(ids, []int64{3, 2}) || r.Items[0].HandledBy == nil || r.Items[0].HandledBy.DisplayName != "王强" || !r.Items[0].HandledAt.Equal(t0) {
		t.Errorf("放弃的 = %v %+v", ids, r.Items)
	}
	if len(e.audit.got) != 2 || e.audit.got[0].Action != "admin.dead_task.requeue" || e.audit.got[1].Action != "admin.dead_task.discard" || e.audit.got[1].Detail["queue"] != "im.file" || e.audit.got[1].Detail["done"] != 2 {
		t.Errorf("日志 = %+v", e.audit.got)
	}
}

// 一个队列超过 500 条时分几批全部处理完。
func TestDeadTasksWholeQueue(t *testing.T) {
	e := newEnv(t)
	e.dead(t, 1, "im.file", t0)
	for range 10 { // 1024 条
		e.exec(t, "INSERT INTO dead_tasks (queue, task_kind, task_id, payload, summary, attempts, last_error, first_failed_at, dead_at) SELECT queue, task_kind, UUID_TO_BIN(UUID()), payload, '', 5, '', first_failed_at, dead_at FROM dead_tasks")
	}
	var done protocol.MonitorDeadTaskActionResponse
	if code := e.call(t, "POST", "/dead-tasks/requeue", `{"queue":"im.file"}`, &done); code != 200 || done.Done != 1024 || len(e.audit.got) != 1 {
		t.Errorf("= %d %+v，日志 %d 条", code, done, len(e.audit.got))
	}
}

func TestBadRequests(t *testing.T) {
	e := newEnv(t)
	for _, c := range [][3]string{
		{"GET", "/dead-tasks?status=x", ""}, {"GET", "/dead-tasks?limit=201", ""}, {"GET", "/dead-tasks?cursor=x", ""}, {"GET", "/jobs?status=x", ""}, {"GET", "/jobs?limit=x", ""},
		{"POST", "/dead-tasks/requeue", ""}, {"POST", "/dead-tasks/requeue", "{}"}, {"POST", "/dead-tasks/discard", `{"ids":[1],"queue":"im.file"}`},
	} {
		var b protocol.ErrorBody
		if code := e.call(t, c[0], c[1], c[2], &b); code != 400 || b.Err.Code != protocol.CodeInvalidRequest {
			t.Errorf("%v = %d %+v", c, code, b)
		}
	}
	if len(e.audit.got) != 0 {
		t.Errorf("出错的也写了日志：%+v", e.audit.got)
	}
}

// 运行记录翻页和筛选；计划带下一次和最近一次；没开启的没有下一次。
func TestJobs(t *testing.T) {
	e := newEnv(t)
	insert := func(kind, status string, at time.Time, stats string) {
		e.exec(t, "INSERT INTO job_runs (kind, `trigger`, status, started_at, finished_at, progress, summary, stats) VALUES (?, 'manual', ?, ?, ?, ?, '一句话', ?)", kind, status, at,
			sql.NullTime{Time: at, Valid: status != "running"}, sql.NullInt32{Int32: 40, Valid: status == "running"}, stats)
	}
	insert("blob_gc", "failed", t0, `{}`)
	insert("blob_gc", "succeeded", t0.Add(time.Hour), `{"blobs_deleted": 3}`)
	insert("search_reindex", "running", t0.Add(2*time.Hour), `{}`)
	insert("old_kind", "succeeded", t0.Add(-time.Hour), `{}`)

	var all, page, failed protocol.MonitorJobListResponse
	if code := e.call(t, "GET", "/jobs", "", &all); code != 200 || len(all.Items) != 4 || all.NextCursor != "" {
		t.Fatalf("全部 = %d %+v", code, all)
	}
	if r := all.Items[0]; r.Label != "搜索索引重建" || r.FinishedAt != nil || r.Progress == nil || *r.Progress != 40 {
		t.Errorf("运行中 = %+v", r)
	}
	if r := all.Items[1]; r.Stats["blobs_deleted"] != 3.0 || r.Progress != nil || r.FinishedAt == nil || r.Trigger != "manual" {
		t.Errorf("成功的 = %+v", r)
	}
	if all.Items[3].Label != "old_kind" {
		t.Errorf("没有登记的 = %+v", all.Items[3])
	}
	if e.call(t, "GET", "/jobs?limit=3", "", &page); len(page.Items) != 3 || page.NextCursor == "" {
		t.Errorf("一页 = %+v", page)
	}
	if e.call(t, "GET", "/jobs?kind=blob_gc&status=failed", "", &failed); len(failed.Items) != 1 {
		t.Errorf("筛选 = %+v", failed)
	}

	var plan protocol.MonitorJobScheduleListResponse
	if code := e.call(t, "GET", "/jobs/schedules", "", &plan); code != 200 || len(plan.Items) != 3 {
		t.Fatalf("计划 = %d %+v", code, plan)
	}
	if p := plan.Items[0]; p.Enabled || p.NextRunAt != nil || p.LastRun != nil || p.Schedule != "每天 01:00" {
		t.Errorf("没开启的 = %+v", p)
	}
	if p := plan.Items[1]; !p.Enabled || p.NextRunAt == nil || !p.NextRunAt.After(t0) || p.NextRunAt.Sub(t0) > 24*time.Hour || p.LastRun == nil || p.LastRun.Status != "succeeded" {
		t.Errorf("每天的 = %+v", p)
	}
	if p := plan.Items[2]; !p.Enabled || p.NextRunAt != nil || p.LastRun == nil || p.LastRun.Status != "running" {
		t.Errorf("不定时的 = %+v", p)
	}
}
