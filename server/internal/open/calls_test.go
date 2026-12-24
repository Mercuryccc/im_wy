package open

import (
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/protocol"
)

func TestCalls(t *testing.T) {
	e := newEnv(t)
	e.now = time.Now().UTC().Truncate(time.Millisecond) // 操作日志用真的写，记的是现在的时间
	logs := audit.New(e.conn, slog.Default())
	e.svc.Auditor = logs
	first, token := e.register(t, uploader)
	second, other := e.register(t, strings.Replace(uploader, "上传", "备份", 1))
	e.sendTo(t, token, "1", toAlarm, "text", `{"text":"\"result\":\"success\" 不会认错"}`, 201, "")
	e.open(t, "GET", "/contacts/departments", token, "", 403, "scope_required", nil)
	e.sendTo(t, other, "1", strings.Replace(toWang, "9", "35", 1), "text", hello, 403, "receiver_not_allowed")
	logs.Record(t.Context(), auth.AuditEntry{Action: "open.app.update", ActorID: first.App.ID, Role: protocol.AuditActorSysadmin, Summary: "不算调用"})
	e.exec(t, `INSERT INTO audit_log (id, at, actor_role, actor_id, action, target, target_label, summary, detail, ip, prev_hash, hash) VALUES
		(1000, ?, 'app', 77, 'open.token.issue', '', '', '前天的', '{"app_name":"早先的名字","event":"token","result":"success"}', '', '', ''),
		(1001, ?, 'app', 77, 'open.token.issue', '', '', '太早的', '{}', '', '', ''), (1002, ?, 'app', 77, 'open.token.issue', '', '', '坏了的', 'x', '', '', '')`,
		e.now.AddDate(0, 0, -2), e.now.AddDate(0, 0, -91), e.now.AddDate(0, 0, -3))

	list := func(query string) (out protocol.OpenCallsResponse) {
		t.Helper()
		e.call(t, "GET", "/calls?"+query, "", 200, &out)
		return out
	}
	summaries := func(l protocol.OpenCallsResponse) (out []string) {
		for _, c := range l.Items {
			out = append(out, c.Summary)
		}
		return out
	}
	all := list("")
	want := []string{"发消息给个人 · 接收人不允许", "读取通讯录 · 部门 · 缺少权限", "发消息给群 · 监控告警群", "换访问令牌", "换访问令牌"}
	if got := summaries(all); !slices.Equal(got, want) || all.Total != 5 || all.Failed != 2 || all.NextCursor != "" {
		t.Fatalf("最近 24 小时 = %q %+v", got, all)
	}
	if c := all.Items[1]; c.App.ID != first.App.ID || c.App.Name != "上传" || c.Event != "contact_read" || c.Result != "rejected" || c.ErrorCode != "scope_required" ||
		c.HTTPStatus != 403 || c.IP != "10.10.2.15" || !strings.HasPrefix(c.RequestID, "req_") || c.Attempts != 1 || c.CanRetry {
		t.Errorf("被拒绝的 = %+v", c)
	}
	if c := all.Items[2]; c.Result != "success" || c.ErrorCode != "" || c.HTTPStatus != 201 || c.Event != "send_group" {
		t.Errorf("成功的 = %+v", c)
	}
	for query, n := range map[string][2]int{
		"result=failed": {2, 2}, "result=success": {3, 0}, fmt.Sprintf("app_id=%d", second.App.ID): {2, 1},
		fmt.Sprintf("app_id=%d&result=success", first.App.ID): {2, 0}, "app_id=5": {0, 0},
		"to=" + url.QueryEscape(e.now.Add(-time.Hour).Format(time.RFC3339)):                    {0, 0}, // 往前 24 小时
		"to=" + url.QueryEscape(e.now.AddDate(0, 0, -2).Add(time.Minute).Format(time.RFC3339)): {1, 0},
		"from=2020-01-01T00:00:00Z": {7, 3}, // 最早 90 天前
	} {
		if got := list(query); got.Total != n[0] || got.Failed != n[1] || len(got.Items) != n[0] {
			t.Errorf("%s = %d 条，%d 条没成功，应为 %v", query, got.Total, got.Failed, n)
		}
	}
	old := list("from=2020-01-01T00:00:00Z&app_id=77").Items
	if old[0].App.Name != "早先的名字" || old[1].Summary != "坏了的" || old[1].App.ID != 77 {
		t.Errorf("应用不在了的、日志坏了的 = %+v", old)
	}

	var pages []string
	var views int
	for next := "first"; next != "" && len(pages) < 10; {
		p := list("limit=2&cursor=" + strings.TrimPrefix(next, "first"))
		pages, next = append(pages, summaries(p)...), p.NextCursor
	}
	if !slices.Equal(pages, want) {
		t.Errorf("翻页 = %q", pages)
	}
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM audit_log WHERE action = 'open.call.query' AND detail LIKE '%\"limit\":2%'").Scan(&views); err != nil || views != 1 {
		t.Errorf("翻三页写了 %d 条查看日志 %v", views, err)
	}
	for _, q := range []string{"app_id=-1", "app_id=x", "result=rejected", "limit=201", "limit=-1", "cursor=x", "from=x"} {
		e.call(t, "GET", "/calls?"+q, "", 400, nil)
	}
	e.call(t, "POST", fmt.Sprintf("/calls/%d/retry", all.Items[0].ID), "", 409, nil)
	e.call(t, "POST", "/calls/999999/retry", "", 404, nil)
}
