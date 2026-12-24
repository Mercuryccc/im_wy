package search

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

// adminAPI 返回调后台接口的函数：结果是状态码，200 时解析到 out，出错时返回错误码。
func (e *kbEnv) adminAPI(t *testing.T) func(method, path, body string, out any) string {
	t.Helper()
	names := func(_ context.Context, ids []int64) (map[int64]string, error) {
		out := map[int64]string{}
		for _, id := range ids {
			out[id] = fmt.Sprint("空间", id)
		}
		return out, nil
	}
	k := &KBAdmin{DB: e.conn, Names: names}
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
	call := e.adminAPI(t)
	at := func(minute int) time.Time { return t0.Add(time.Duration(minute) * time.Minute) }
	b := e.blob(t, "x")
	var ids []int64
	for i, j := range []struct {
		status, reason, why string
		space               int64
		chunks, minute      int
	}{{"done", "", "", 7, 3, 5}, {"done", "", "", 8, 4, 5}, {"pending", "", "", 7, 0, 9}, {"pending", "", "", 7, 0, 2}, {"failed", "", "读不出文字", 7, 0, 7},
		{"skipped", "encrypted", "", 7, 0, 1}, {"done", "", "", 7, 50, 8}, {"done", "", "", 7, 50, 8}} {
		id := e.entry(t, j.space, "/", fmt.Sprintf("%d.pdf", i), &b)
		e.exec(t, `INSERT INTO ai_index_jobs (entry_id, space_id, file_id, version, status, skip_reason, chunks, error, queued_at, updated_at) VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?)`,
			id, j.space, e.fileOf(t, id), j.status, j.reason, j.chunks, j.why, at(j.minute-1), at(j.minute))
		ids = append(ids, id)
	}
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", ids[6]) // 都不算：正等着删除
	e.exec(t, "UPDATE ai_index_jobs SET file_id = 1 WHERE entry_id = ?", ids[7])

	var st protocol.AIKBStats
	if fail := call("GET", "/stats", "", &st); fail != "" || st.Done != 2 || st.Pending != 2 || st.Failed != 1 || st.Skipped != 1 || st.Chunks != 7 ||
		st.OldestPendingAt == nil || !st.OldestPendingAt.Equal(at(1)) || st.Rebuilding || st.RebuildStartedAt != nil {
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
				names = append(names, strings.TrimSuffix(j.FileName, ".pdf"))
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
	var resp protocol.AIKBJobListResponse
	call("GET", "/jobs?status=failed", "", &resp)
	if j := resp.Items[0]; j.FileID != e.fileOf(t, ids[4]) || j.Space != (protocol.AISpaceRef{ID: 7, Name: "空间7"}) || j.Error != "读不出文字" || !j.UpdatedAt.Equal(at(7)) {
		t.Errorf("失败的 = %+v", j)
	}
}
