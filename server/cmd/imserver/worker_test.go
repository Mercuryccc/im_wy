package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/admin"
	"im/server/internal/audit"
	"im/server/internal/file"
	"im/server/internal/kv/kvtest"
	"im/server/internal/mq/mqtest"
	"im/server/internal/notice"
	"im/server/internal/protocol"
	"im/server/internal/retention"
	"im/server/internal/search"
	"im/server/internal/space"
	"im/server/internal/sso"
	"im/server/internal/task"
	"im/server/internal/xlsx"
)

// 验收：im-server 和 im-worker 一起跑，消息、公告、文件、导入人员和退出通知的任务有做成的、有失败的，
// 日志里没有消息、公告和文件的正文，没有初始密码，也没有退出令牌。搜索服务和接入系统出错时把收到的内容放进错误说明。
func TestWorkerLogsHaveNoSecrets(t *testing.T) {
	const key, text, file1, notice1 = "First-Key-41", "绝密甲乙丙丁", "文件正文戊己庚", "公告正文子丑寅"
	logout := make(chan string, 10)
	a := newLogEnv(t, key, func(w http.ResponseWriter, r *http.Request, body []byte) bool {
		switch r.URL.Path {
		case "/logout":
			v, _ := url.ParseQuery(string(body))
			logout <- v.Get("logout_token")
			return false
		case "/forms/libreoffice/convert": // 真的不会把文件内容放进来
			http.Error(w, "LibreOffice 打不开这个文件", http.StatusBadRequest)
		case "/_bulk": // 每份文档都没写进去，说明里带着收到的内容
			var items []any
			for range bytes.Count(body, []byte(`"_index":`)) {
				items = append(items, map[string]any{"index": map[string]any{"status": 400, "error": map[string]any{"type": "document_parsing_exception", "reason": string(body)}}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			_, _ = io.WriteString(w, "{}")
		}
		return true
	})
	a.secrets = append(a.secrets, text, file1, notice1)
	conn, prefix := mqtest.New(t)
	a.cfg.RabbitMQURL = mqtest.URL(t)
	a.cfg.RedisAddr, a.cfg.RedisPassword = kvtest.Addr(t)
	a.cfg.GotenbergURL, a.cfg.SSOIssuer = a.outside.URL, "https://im.example"
	old := topology
	topology.Prefix = prefix
	t.Cleanup(func() {
		if ch, err := conn.Channel(context.Background()); err == nil {
			for _, q := range allTasks().Queues() {
				_ = topology.DeleteQueues(ch, q.Name)
			}
			_, _ = ch.QueueDelete(topology.DeadQueue(), false, false, false)
			_ = ch.Close()
		}
		topology = old
	})
	skipJobs(a)
	stopServer, stopWorker := a.start(serve), a.start(worker)
	defer stopServer()
	defer stopWorker()
	a.signIn(key)

	// 消息写索引时出错；公告发卡片；文件抽取正文、转换失败、写索引时出错。
	var app protocol.OpenAppCreateResponse
	a.must(http.StatusCreated, "POST", "/api/v1/admin/apps", protocol.OpenAppCreateRequest{Name: "考勤", Scopes: []string{protocol.OpenScopeMsgSend, protocol.OpenScopeSSOLogin}, VisibleScope: &protocol.OpenVisibleScope{All: true},
		IPAllowlist: []string{"127.0.0.1"}, RedirectURIs: []string{"https://oa.example/back"}, SSOProtocol: protocol.SSOProtocolOIDC}, &app)
	outer := &apiClient{t: t, addr: a.addr}
	var token protocol.OpenTokenResponse
	outer.do("POST", "/open/v1/auth/token", protocol.OpenTokenRequest{AppID: app.App.AppID, AppSecret: app.AppSecret}, &token)
	outer.token = token.AccessToken
	a.secrets = append(a.secrets, app.AppSecret, token.AccessToken)
	content, _ := json.Marshal(map[string]string{"text": text})
	if code := outer.do("POST", "/open/v1/messages", protocol.OpenSendRequest{RequestID: "r1", To: protocol.OpenReceiver{Type: "user", ID: 2}, Kind: "text", Content: content}, nil); code != http.StatusCreated {
		t.Fatalf("应用发消息 = %d", code)
	}
	a.must(http.StatusCreated, "POST", "/api/v1/notices", protocol.NoticeCreateRequest{Title: "停电", BodyHTML: "<p>" + notice1 + "</p>", Scope: protocol.NoticeScope{Kind: "all"}, PublishDeptID: 1}, nil)
	var spaces protocol.SpaceListResponse
	a.must(http.StatusOK, "GET", "/api/v1/spaces", nil, &spaces)
	for name, data := range map[string][]byte{"a.txt": []byte(file1), "名单.xlsx": xlsx.Write(xlsx.Sheet{Name: "一", Rows: [][]string{{file1}}})} {
		id := a.upload(protocol.UploadCreateRequest{Name: name, Purpose: "space", SpaceID: spaces.Items[0].ID}, data)
		a.must(http.StatusCreated, "POST", fmt.Sprintf("/api/v1/spaces/%d/files", spaces.Items[0].ID), protocol.SpaceAddFileRequest{FileID: id}, nil)
		a.must(http.StatusOK, "GET", fmt.Sprintf("/api/v1/files/%d/preview", id), nil, nil)
	}

	// 导入人员：初始密码在 im-worker 里生成。
	a.must(http.StatusCreated, "POST", "/api/v1/admin/import", importForm(t), nil)
	var done protocol.AdminImport
	a.must(http.StatusAccepted, "POST", "/api/v1/admin/import/1/confirm", nil, nil)
	a.until("导入完", func() bool {
		a.do("GET", "/api/v1/admin/import/1", nil, &done)
		return done.Status == protocol.AdminImportDone
	})
	a.must(http.StatusOK, "GET", "/api/v1/admin/import/1/passwords", nil, nil)
	book, err := xlsx.Open(a.last)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := book.Rows("初始密码", 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("初始密码 = %v %v", rows, err)
	}
	a.secrets = append(a.secrets, rows[1].Cell(3))

	// 退出通知：对方返回出错。
	if _, err := a.conn.Exec("UPDATE apps SET logout_url = ? WHERE id = ?", a.outside.URL+"/logout", app.App.ID); err != nil {
		t.Fatal(err)
	}
	tx, err := a.conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = task.Enqueue(t.Context(), tx, sso.NoticeKind(app.App.ID), map[string]any{"session_id": strings.Repeat("ab", 16), "app_id": app.App.ID, "user_id": 2}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-logout:
		a.secrets = append(a.secrets, v[:60]) // 每次重试都新签一个，错误说明又会截短，所以只比开头
	case <-time.After(30 * time.Second):
		t.Fatalf("没有收到退出通知，日志 %s", a.logs)
	}

	want := []string{`"msg":"im-worker started"`, "对方返回 400", "office convert failed"}
	for _, kind := range []string{search.KindMessage.Name, search.KindKB.Name, sso.NoticeKind(app.App.ID).Name} {
		want = append(want, `"kind":"`+kind+`"`)
	}
	a.until("失败的任务都记进日志", func() bool {
		got := a.logs.String()
		return !slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(got, w) })
	})
	a.until("公告卡片和文件正文", func() (ok bool) {
		_ = a.conn.QueryRow("SELECT (SELECT COUNT(*) FROM notice_cards) = 2 AND (SELECT COUNT(*) FROM blobs WHERE text_status = 'ready') = 1").Scan(&ok)
		return ok
	})
	stopWorker()
	stopServer()
	a.check(want...)
}

func allTasks() *task.Registry {
	return tasks(new(file.Service), new(space.Service), new(admin.Service), new(audit.Chain), new(notice.Cards), new(retention.Cleaner), new(sso.Service), new(search.Indexer))
}

// skipJobs 把前后几天的定时任务都记成做过了：im-worker 启动时会补跑 6 小时内错过的，用例的结果不能随运行的时刻变。
func skipJobs(e *logEnv) {
	e.t.Helper()
	for _, j := range allTasks().Jobs() {
		for day := -1; day <= 1; day++ {
			if _, err := e.conn.Exec("INSERT INTO job_runs (kind, `trigger`, scheduled_for, status, started_at, finished_at, stats) VALUES (?, 'schedule', ?, 'succeeded', NOW(3), NOW(3), '{}')",
				j.Kind, time.Now().AddDate(0, 0, day).Format(time.DateOnly)); err != nil {
				e.t.Fatal(err)
			}
		}
	}
}

// importForm 是导入一个人的表单。
func importForm(t *testing.T) form {
	t.Helper()
	var buf bytes.Buffer
	m := multipart.NewWriter(&buf)
	w, err := m.CreateFormFile("file", "名单.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(xlsx.Write(xlsx.Sheet{Name: "人员", Rows: [][]string{{"姓名", "工号", "手机号", "部门", "职务", "邮箱", "入职日期", "办公室"}, {"赵新", "IT0009", "13900000009", "后勤处", "司机", "", "", ""}}},
		xlsx.Sheet{Name: "部门", Rows: [][]string{{"部门路径", "部门编号"}, {"后勤处", ""}}}))
	_ = m.Close()
	return form{m.FormDataContentType(), buf.Bytes()}
}
