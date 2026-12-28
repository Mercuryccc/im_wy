package search

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/file"
	"im/server/internal/gotenberg"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

type kbAudit []string

func (a *kbAudit) Record(_ context.Context, e auth.AuditEntry) {
	*a = append(*a, fmt.Sprint(e.Action, " ", e.ActorID, " ", e.Summary))
}

// adminAPI 返回调后台接口的函数：结果是状态码，200 时解析到 out，出错时返回错误码。
func (e *kbEnv) adminAPI(t *testing.T, log *kbAudit) func(method, path, body string, out any) string {
	t.Helper()
	reg := task.NewRegistry()
	e.in.RegisterTasks(reg)
	names := func(_ context.Context, ids []int64) (map[int64]string, error) {
		out := map[int64]string{}
		for _, id := range ids {
			out[id] = fmt.Sprint("空间", id)
		}
		return out, nil
	}
	k := &KBAdmin{DB: e.conn, retryBatch: 3, Registry: reg, Names: names, Auditor: log, User: func(*gin.Context) auth.Principal { return auth.Principal{UserID: 9} }}
	r := httpapi.NewRouter(k.Register)
	return func(method, path, body string, out any) string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/admin/ai/kb"+path, strings.NewReader(body)))
		if w.Code != http.StatusOK {
			var fail struct{ Err protocol.Error }
			_ = json.Unmarshal(w.Body.Bytes(), &fail)
			return fmt.Sprint(w.Code, " ", fail.Err.Code)
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
		return ""
	}
}

func TestKBAdminJobs(t *testing.T) {
	e := newKBEnv(t)
	call := e.adminAPI(t, &kbAudit{})
	at := func(minute int) time.Time { return t0.Add(time.Duration(minute) * time.Minute) }
	b := e.blob(t, "x")
	e.exec(t, "INSERT INTO spaces (id, kind, owner_ref, quota_bytes, created_at) VALUES (7, 'dept', 1, 1, ?), (8, 'personal', 1, 1, ?), (9, 'group', 1, 1, ?)", t0, t0, t0)
	var ids []int64
	byFile := map[int64]string{}
	for i, j := range []struct {
		status, reason, why string
		space               int64
		chunks, minute      int
	}{{"done", "", "", 7, 3, 5}, {"done", "", "", 8, 4, 5}, {"pending", "", "", 7, 0, 9}, {"pending", "", "", 7, 0, 2}, {"failed", "", "读不出文字", 7, 0, 7},
		{"skipped", "encrypted", "", 7, 0, 1}, {"done", "", "", 7, 50, 8}, {"done", "", "", 7, 50, 8}} {
		id := e.entry(t, j.space, "/", fmt.Sprintf("%d.pdf", i), &b)
		e.exec(t, `INSERT INTO ai_index_jobs (entry_id, space_id, file_id, version, status, skip_reason, chunks, error, queued_at, updated_at) VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?)`,
			id, j.space, e.fileOf(t, id), j.status, j.reason, j.chunks, j.why, at(j.minute-1), at(j.minute))
		ids, byFile[e.fileOf(t, id)] = append(ids, id), strconv.Itoa(i)
	}
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", ids[6]) // 都不算：正等着删除
	e.exec(t, "UPDATE ai_index_jobs SET file_id = 1 WHERE entry_id = ?", ids[7])

	var st protocol.AIKBStats
	if fail := call("GET", "/stats", "", &st); fail != "" || st.Done != 2 || st.Pending != 2 || st.Failed != 1 || st.Skipped != 1 || st.Chunks != 7 ||
		st.OldestPendingAt == nil || !st.OldestPendingAt.Equal(at(1)) || st.Rebuilding || st.RebuildStartedAt != nil || !st.Available || st.RebuildStatus != "" {
		t.Errorf("统计 = %s %+v", fail, st)
	}

	list := func(query string) string {
		t.Helper()
		var names []string
		for next := ""; ; {
			var resp protocol.AIKBJobListResponse
			if fail := call("GET", "/jobs?"+query+"&cursor="+next, "", &resp); fail != "" {
				return fail
			}
			for _, j := range resp.Items {
				if names = append(names, byFile[j.FileID]); j.Space.ID == 7 && j.FileName != byFile[j.FileID]+".pdf" || j.Space.ID != 7 && j.FileName != "" {
					t.Errorf("文件名只给部门空间的 = %+v", j)
				}
			}
			if next = resp.NextCursor; next == "" {
				return strings.Join(names, " ")
			}
		}
	}
	for query, want := range map[string]string{"": "2 4 1 0 3 5", "limit=1": "2 4 1 0 3 5", "limit=2": "2 4 1 0 3 5", "limit=200": "2 4 1 0 3 5", "status=done": "1 0",
		"space_id=8": "1", "status=pending&space_id=8": "", "status=x": "400 invalid_request", "limit=201": "400 invalid_request",
		"limit=-1": "400 invalid_request", "space_id=x": "400 invalid_request"} {
		if got := list(query); got != want {
			t.Errorf("%s = %q，应为 %q", query, got, want)
		}
	}
	if got := call("GET", "/jobs?cursor=x", "", nil); got != "400 invalid_request" {
		t.Errorf("游标不对 = %s", got)
	}
	e.exec(t, "UPDATE spaces SET kind = 'group', owner_ref = 2 WHERE id = 8")
	list("space_id=8")
	var resp protocol.AIKBJobListResponse
	call("GET", "/jobs?status=failed", "", &resp)
	if j := resp.Items[0]; j.FileID != e.fileOf(t, ids[4]) || j.Space != (protocol.AISpaceRef{ID: 7, Name: "空间7"}) || j.Error != "读不出文字" || !j.UpdatedAt.Equal(at(7)) {
		t.Errorf("失败的 = %+v", j)
	}
}

// 重试：没抽出文字的从抽取重来，写入出错的直接重写；指定文件时只重试这些。
func TestKBAdminRetry(t *testing.T) {
	e := newKBEnv(t)
	log := &kbAudit{}
	call := e.adminAPI(t, log)
	broken, office, written := e.blob(t, "坏的"), e.blob(t, "没转成"), e.blob(t, "原文")
	e.exec(t, "UPDATE blobs SET text_status = 'failed' WHERE id = ?", broken[:])
	e.exec(t, "UPDATE blobs SET text_status = 'failed', preview_status = 'timeout' WHERE id = ?", office[:])
	a, b, c := e.entry(t, 7, "/", "坏的.pdf", &broken), e.entry(t, 7, "/", "转换超时.docx", &office), e.entry(t, 7, "/", "写不进去.txt", &written)
	b2 := e.entry(t, 7, "/", "同一内容.docx", &office)
	e.entriesChanged(t, a, b, c, b2)
	e.setText(t, written, "写不进去")
	e.es.reject = "写不进去"
	_ = e.run(t)
	for _, id := range []int64{a, b, c, b2} {
		if got := e.job(t, id); !strings.HasPrefix(got, "failed") {
			t.Fatalf("%d = %q，应先失败", id, got)
		}
	}
	e.es.reject = ""
	var got protocol.AIKBQueuedResponse
	if fail := call("POST", "/jobs/retry", fmt.Sprintf(`{"file_ids": [%d, 99999]}`, e.fileOf(t, c)), &got); fail != "" || got.Queued != 1 || e.job(t, c) != "pending  0" {
		t.Errorf("重试一个 = %s %+v %s", fail, got, e.job(t, c))
	}
	if err := e.run(t); err != nil || e.job(t, c) != "done  1" || !strings.HasPrefix(e.job(t, a), "failed") {
		t.Errorf("重试以后 = %v %s，%s", err, e.job(t, c), e.job(t, a))
	}
	if fail := call("POST", "/jobs/retry", "", &got); fail != "" || got.Queued != 3 || e.job(t, a) != "pending  0" {
		t.Errorf("全部重试 = %s %+v", fail, got)
	}
	e.exec(t, "DELETE FROM outbox WHERE queue = 'file.text_slow'")
	if err := e.run(t); err != nil || e.job(t, a) != "pending  0" || len(e.take(t, "file.text_slow")) != 1 {
		t.Errorf("没抽出文字的要重新抽取：%v，%s", err, e.job(t, a))
	}
	var text, preview string
	if err := e.conn.QueryRow("SELECT text_status, COALESCE(preview_status, 'unset') FROM blobs WHERE id = ?", office[:]).Scan(&text, &preview); err != nil || text != file.TextNone || preview != "unset" {
		t.Errorf("没转成的 = %s %s，%v", text, preview, err)
	}
	e.withOffice(t)
	e.entriesChanged(t, b, b2)
	if err := e.run(t); err != nil || e.job(t, b) != "pending  0" || e.job(t, b2) != "pending  0" || len(e.take(t, "file.preview_slow")) != 1 {
		t.Errorf("转换超时的要重新转换，同一内容只转一次：%v，%s，%s", err, e.job(t, b), e.job(t, b2))
	}
	e.exec(t, "UPDATE blobs SET text_status = 'failed', preview_status = 'ready', preview_blob_id = id WHERE id = ?", office[:]) // 转好了，没抽出来
	e.entriesChanged(t, b, b2)
	if err := e.run(t); err != nil || !strings.HasPrefix(e.job(t, b), "failed") {
		t.Errorf("没抽出文字 = %v，%s", err, e.job(t, b))
	}
	if fail := call("POST", "/jobs/retry", "", &got); fail != "" || got.Queued != 2 {
		t.Errorf("再重试 = %s %+v", fail, got)
	}
	if err := e.run(t); err != nil || e.job(t, b) != "pending  0" || e.job(t, b2) != "pending  0" || len(e.take(t, "file.text_slow")) != 1 || len(e.take(t, "file.preview_slow")) != 0 {
		t.Errorf("转好了的只重新抽取：%v，%s，%s", err, e.job(t, b), e.job(t, b2))
	}
	e.exec(t, "UPDATE ai_index_jobs SET status = 'done'")
	if fail := call("POST", "/jobs/retry", "{}", &got); fail != "" || got.Queued != 0 {
		t.Errorf("没有失败的 = %s %+v", fail, got)
	}
	if fail := call("POST", "/jobs/retry", "[", &got); fail != "400 invalid_request" {
		t.Errorf("请求体不对 = %s", fail)
	}
	// 第二批出错：第一批已经重新排队，照样记日志
	e.exec(t, "UPDATE ai_index_jobs SET status = 'failed'")
	e.exec(t, fmt.Sprintf("ALTER TABLE ai_index_jobs ADD CONSTRAINT stop CHECK (entry_id <> %d OR status <> 'pending')", b2))
	if fail := call("POST", "/jobs/retry", "", &got); fail != "500 internal" || e.job(t, a) != "pending  0" || e.job(t, b2) != "failed  0" {
		t.Errorf("第二批出错 = %s，%s，%s", fail, e.job(t, a), e.job(t, b2))
	}
	if want := []string{"ai.kb.retry 9 重试知识库里失败的 1 个文件", "ai.kb.retry 9 重试知识库里失败的 3 个文件", "ai.kb.retry 9 重试知识库里失败的 2 个文件",
		"ai.kb.retry 9 重试知识库里失败的 3 个文件"}; !slices.Equal(*log, want) {
		t.Errorf("操作日志 = %q", *log)
	}
}

// withOffice 接上转换服务，不会真的用到。
func (e *kbEnv) withOffice(t *testing.T) {
	t.Helper()
	e.in = NewIndexer(e.conn, e.x, file.New(file.Config{DB: e.conn, Disk: e.disk, Office: gotenberg.New("http://127.0.0.1:1")}), nil, nil)
}

func TestKBAdminRebuild(t *testing.T) {
	e := newKBEnv(t)
	log := &kbAudit{}
	call := e.adminAPI(t, log)
	txt := e.blob(t, "txt")
	a := e.entry(t, 7, "/", "a.txt", &txt)
	e.setText(t, txt, "巡检安排")
	gone := e.entry(t, 7, "/", "b.txt", &txt)
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", gone)
	var got protocol.AIKBQueuedResponse
	if fail := call("POST", "/rebuild", "", &got); fail != "" || got.Queued != 1 {
		t.Fatalf("重建 = %s %+v", fail, got)
	}
	if fail := call("POST", "/rebuild", "", &got); fail != "409 conflict" {
		t.Errorf("正在重建时 = %s", fail)
	}
	var st protocol.AIKBStats
	if call("GET", "/stats", "", &st); !st.Rebuilding || st.RebuildStartedAt == nil || st.RebuildStatus != "running" {
		t.Errorf("正在重建的统计 = %+v", st)
	}
	var kind, trigger string
	var by int64
	if err := e.conn.QueryRow("SELECT kind, `trigger`, operator_id FROM job_runs").Scan(&kind, &trigger, &by); err != nil || kind != "ai_kb_rebuild" || trigger != "manual" || by != 9 {
		t.Errorf("运行记录 = %s %s %d，%v", kind, trigger, by, err)
	}
	e.x.grace = 0
	if res, err := e.in.rebuildKB(context.Background(), task.NewJobRun(e.conn, 1)); err != nil || res.Summary != "重建了 1 个文件" || res.Stats["new_index"] != "im-kb-all-r1" || e.job(t, a) != "done  1" {
		t.Errorf("重建的结果 = %+v，%v", res, err)
	}
	e.exec(t, "UPDATE job_runs SET status = 'succeeded'")
	st = protocol.AIKBStats{}
	if call("GET", "/stats", "", &st); st.Rebuilding || st.RebuildStartedAt == nil || st.Done != 1 {
		t.Errorf("重建完的统计 = %+v", st)
	}
	e.exec(t, "UPDATE job_runs SET status = 'failed'")
	if call("GET", "/stats", "", &st); st.Rebuilding || st.RebuildStatus != "failed" {
		t.Errorf("没有完成的统计 = %+v", st)
	}
	if want := []string{"ai.kb.rebuild 9 发起知识库全量重建，共 1 个文件"}; !slices.Equal(*log, want) {
		t.Errorf("操作日志 = %q", *log)
	}

	// 没接 Elasticsearch：只能看
	k := &KBAdmin{DB: e.conn, Registry: task.NewRegistry(), Auditor: log}
	if err := k.ready(); err == nil {
		t.Error("没接搜索服务时应不能重试、重建")
	}
	if v, err := k.stats(t.Context()); err != nil || v.Available {
		t.Errorf("没接搜索服务时的统计 = %+v，%v", v, err)
	}
}
