package open

import (
	"context"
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
	"im/server/internal/task"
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
	e.now = time.Now().UTC().Truncate(time.Millisecond) // 只查到现在：电脑忙时，上面几步要好几秒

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

// 单点登录和退出通知也算调用记录；退出通知可以立即重发。
func TestCallsSSO(t *testing.T) {
	e := newEnv(t)
	app := e.insert(t, "sso", "单点登录测试系统", t0, `["sso:login"]`, `{"all":true}`, `[]`)
	topo, reg := task.DefaultTopology(), task.NewRegistry()
	reg.AddQueue(task.QueueConfig{Name: "sso.logout", Label: "单点退出通知"})
	e.svc.SetRequeue(func(ctx context.Context, id, by int64) (bool, error) {
		done, _, err := task.Requeue(ctx, e.conn, topo, reg, task.DeadAction{IDs: []int64{id}}, by, e.now)
		return done > 0, err
	})
	id, at := 0, e.now
	add := func(action, target, detail, ip string) int {
		id++
		e.exec(t, `INSERT INTO audit_log (id, at, actor_role, actor_id, action, target, target_label, summary, detail, ip, prev_hash, hash) VALUES (?, ?, 'user', 21, ?, ?, '', ?, ?, ?, '', '')`,
			id, e.now.Add(time.Duration(id-60)*time.Minute), action, target, fmt.Sprintf("第 %d 条", id), detail, ip)
		return id
	}
	login := func(result string) {
		add("sso.login", fmt.Sprintf("app:%d", app), fmt.Sprintf(`{"result":%q}`, result), "10.10.3.21")
	}
	notice := func(n, attempts int, result string) int {
		return add("sso.logout_notify", fmt.Sprintf("sso_notice:%032x", n), fmt.Sprintf(`{"app_id":%d,"app_name":"早先的","attempts":%d,"http_status":500,"latency_ms":12,"result":%q}`, app, attempts, result), "")
	}
	dead := func(n int, status string) {
		at = at.Add(time.Second)
		e.exec(t, `INSERT INTO dead_tasks (queue, task_kind, task_id, payload, attempts, first_failed_at, dead_at, status) VALUES ('im.sso.logout', 'sso.logout_notify', UNHEX(?), '{"app_id":1}', 5, ?, ?, ?)`,
			fmt.Sprintf("%032x", n), t0, at, status)
	}
	login("success")
	login("wrong_password")
	login("out_of_scope")
	notice(1, 1, "success")
	notice(2, 1, "notify_retrying")
	failed := notice(3, 1, "notify_retrying")
	notice(3, 2, "notify_failed")
	dead(3, "discarded")
	dead(3, "pending")
	notice(4, 1, "notify_failed")
	dead(4, "requeued")
	gone := notice(5, 1, "notify_failed")
	dead(5, "discarded")

	var got protocol.OpenCallsResponse
	e.call(t, "GET", fmt.Sprintf("/calls?app_id=%d", app), "", 200, &got)
	var lines []string
	for _, v := range got.Items {
		lines = append(lines, fmt.Sprint(v.ID, " ", v.Event, " ", v.Result, " ", v.ErrorCode, " ", v.Attempts, " ", v.CanRetry, " ", v.HTTPStatus, " ", v.IP, " ", v.Summary, " ", v.App.ID == app && v.App.Name == "单点登录测试系统"))
	}
	want := []string{
		"9 slo_notify failed notify_failed 1 false 500  第 9 条 true",
		"8 slo_notify retrying notify_failed 1 false 500  第 8 条 true",
		"6 slo_notify failed notify_failed 2 true 500  第 7 条 true",
		"5 slo_notify retrying notify_retrying 1 false 500  第 5 条 true",
		"4 slo_notify success  1 false 500  第 4 条 true",
		"3 sso_login rejected out_of_scope 1 false 0 10.10.3.21 第 3 条 true",
		"2 sso_login failed wrong_password 1 false 0 10.10.3.21 第 2 条 true",
		"1 sso_login success  1 false 0 10.10.3.21 第 1 条 true",
	}
	if !slices.Equal(lines, want) || got.Total != 8 || got.Failed != 6 {
		t.Errorf("%d 条，%d 条没成功：\n%s", got.Total, got.Failed, strings.Join(lines, "\n"))
	}

	e.audits = nil
	var one protocol.OpenCallRecord
	e.call(t, "POST", fmt.Sprintf("/calls/%d/retry", failed), "", 200, &one)
	if one.ID != int64(failed) || one.Result != "retrying" || one.CanRetry || one.Attempts != 2 {
		t.Errorf("重发 = %+v", one)
	}
	var n int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM outbox WHERE task_id = UNHEX(?) AND kind = 'sso.logout_notify' AND queue = 'sso.logout'", fmt.Sprintf("%032x", 3)).Scan(&n); err != nil || n != 1 {
		t.Errorf("重新投递了 %d 个任务 %v", n, err)
	}
	if l := e.audits[0]; len(e.audits) != 1 || l.Action != "open.app.call_retry" || l.Detail["call_id"] != int64(failed) || l.Summary != "立即重发第 7 条" {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	for _, id := range []int{failed, gone, 1, 4, 5} { // 已经在重发、已放弃、不是失败的通知
		e.call(t, "POST", fmt.Sprintf("/calls/%d/retry", id), "", 409, nil)
	}
	e.call(t, "POST", "/calls/999/retry", "", 404, nil)

	// 重发之后仍合并在原来那条里，次数接着数；又用尽了可以再重发
	check := func(result string, attempts int, canRetry bool) {
		t.Helper()
		e.call(t, "GET", fmt.Sprintf("/calls?app_id=%d", app), "", 200, &got)
		if v := got.Items[2]; got.Total != 8 || len(got.Items) != 8 || v.ID != int64(failed) || v.Result != result || v.Attempts != attempts || v.CanRetry != canRetry {
			t.Errorf("重发之后 = 共 %d 条，%+v", got.Total, v)
		}
	}
	notice(3, 3, "notify_retrying")
	check("retrying", 3, false)
	notice(3, 4, "notify_failed")
	dead(3, "pending")
	check("failed", 4, true)
}
