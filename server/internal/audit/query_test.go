package audit

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

// ids 查询操作日志，返回日志 ID。
func (e *apiEnv) ids(query string) []int64 {
	e.t.Helper()
	var resp protocol.AuditLogListResponse
	e.call(wang, http.MethodGet, "/logs?"+query, http.StatusOK, &resp)
	out := []int64{}
	for _, l := range resp.Items {
		out = append(out, l.ID)
	}
	return out
}

// 各个条件单独和组合都查得对。
func TestLogFilters(t *testing.T) {
	e := newAPI(t)
	ctx := context.Background()
	for i, x := range []struct {
		ago time.Duration
		e   auth.AuditEntry
	}{
		{40 * 24 * time.Hour, auth.AuditEntry{Action: "admin.user.disable", ActorID: wang, Role: "sysadmin", Target: "user:17", TargetLabel: "张伟（IT0012）", Summary: "禁用账号 张伟（IT0012）", IP: "10.0.0.1"}},
		{10 * 24 * time.Hour, auth.AuditEntry{Action: "admin.user.enable", ActorID: li, Role: "dept_admin", Target: "user:17", TargetLabel: "张伟（IT0012）", Summary: "恢复账号", IP: "10.0.0.2"}},
		{5 * time.Hour, auth.AuditEntry{Action: "auth.login", ActorID: wang, Target: "user:9", Summary: "王强 在浏览器登录", IP: "10.0.0.1"}},
		{4 * time.Hour, auth.AuditEntry{Action: "auth.login_failed", Summary: "工号 X1 登录失败"}},
		{3 * time.Hour, auth.AuditEntry{Action: "open.message.send", ActorID: wang, Role: "app", Summary: "发消息"}},
		{2 * time.Hour, auth.AuditEntry{Action: "search.reconcile.run", Role: "system"}},
		{time.Hour, auth.AuditEntry{Action: "ops.audit_prune", Role: "ops", Detail: map[string]any{"to_id": int64(1) << 60}}},
	} {
		e.l.clock = func() time.Time { return e.now.Add(-x.ago) }
		e.l.Record(ctx, x.e)
		if n := len(readAll(t, e.db)); n != i+1 {
			t.Fatalf("写了 %d 条", n)
		}
	}
	if _, err := e.db.Exec(`INSERT INTO apps (id, app_id, name, scopes, visible_scope, group_ids, ip_allowlist, redirect_uris, status, secret_enc, secret_last4, created_by, created_at, updated_at)
		VALUES (9, 'app_x', '监控告警', '[]', '{}', '[]', '[]', '[]', 'active', '', '', 1, ?, ?)`, e.now, e.now); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO robots (id, conv_id, name, format, ip_allowlist, created_by, created_at, updated_at) VALUES (9, 1, '构建通知', 'native', '[]', 1, ?, ?)`, e.now, e.now); err != nil {
		t.Fatal(err)
	}
	e.l.clock = func() time.Time { return e.now.Add(time.Hour) }
	at := func(ago time.Duration) string { return url.QueryEscape(e.now.Add(-ago).Format(time.RFC3339Nano)) }
	to := "&to=" + at(0) // 不算上测试自己的查询
	for q, want := range map[string][]int64{
		"":                                       {7, 6, 5, 4, 3, 2, 1},
		"actor_id=9":                             {3, 1}, // 不给身份时只找人，应用 9 不算
		"actor_id=9&actor_role=app":              {5},
		"actor_id=9&actor_role=user":             {3},
		"actor_id=0":                             {4},
		"actor_role=system":                      {6},
		"action=auth.login":                      {3},
		"action_prefix=auth.":                    {4, 3},
		"action_prefix=auth.login_":              {4},
		"target=user:17":                         {2, 1},
		"ip=10.0.0.1":                            {3, 1},
		"q=" + url.QueryEscape("张伟"):             {2, 1},
		"q=it0012&actor_id=21":                   {2},
		"from=" + at(5*time.Hour):                {7, 6, 5, 4, 3},
		"actor_id=9&action_prefix=admin.&ip=::1": {},
	} {
		if got := e.ids(q + to); !slices.Equal(got, want) {
			t.Errorf("%s：%v，应为 %v", q, got, want)
		}
	}
	if got := e.ids("to=" + at(5*time.Hour)); !slices.Equal(got, []int64{2, 1}) {
		t.Errorf("时间范围含起点不含终点：%v", got)
	}
	if got := e.ids("q=" + url.QueryEscape("张伟")); !slices.Equal(got, []int64{2}) {
		t.Errorf("只给 q 时查最近 30 天：%v", got)
	}

	var resp protocol.AuditLogListResponse
	e.call(wang, http.MethodGet, "/logs?limit=7"+to, http.StatusOK, &resp)
	names := []string{}
	for _, l := range resp.Items {
		names = append(names, l.ActorName)
	}
	if want := []string{"运维（imctl）", "系统", "监控告警", "未登录", "王强", "李娜", "王强"}; !slices.Equal(names, want) || resp.NextCursor != "" {
		t.Errorf("操作人 %v，应为 %v", names, want)
	}
	if l := resp.Items[6]; l.ActionLabel != "禁用账号" || l.TargetLabel != "张伟（IT0012）" || l.IP != "10.0.0.1" || !l.At.Equal(e.now.Add(-40*24*time.Hour)) {
		t.Errorf("日志 %+v", l)
	}
	// 机器人和应用的 ID 各编各的，同号时不能认错。
	e.l.Record(ctx, auth.AuditEntry{Action: "open.robot.push", ActorID: wang, Role: "app", Summary: "推送"})
	e.call(wang, http.MethodGet, "/logs?action=open.robot.push&to="+at(-2*time.Hour), http.StatusOK, &resp)
	if len(resp.Items) != 1 || resp.Items[0].ActorName != "构建通知" {
		t.Errorf("机器人的推送 = %+v", resp.Items)
	}
	for _, q := range []string{"actor_id=-1", "actor_id=x", "actor_role=auditor", "action=A", "action_prefix=%25", "ip=1.2", "from=x", "cursor=x", "limit=201", "limit=-1",
		"q=" + strings.Repeat("a", 101)} {
		e.call(wang, http.MethodGet, "/logs?"+q, http.StatusBadRequest, nil)
	}
}

// 翻页不重不漏，同一毫秒的也一样；接着翻页不再写日志，自己拼游标、换了条件时照写，记下全部条件。
func TestLogPaging(t *testing.T) {
	e := newAPI(t)
	e.l.clock = func() time.Time { return e.now }
	e.write(25)
	var got []int64
	next := ""
	for page := 0; ; page++ {
		var resp protocol.AuditLogListResponse
		e.call(wang, http.MethodGet, "/logs?action=file.download&limit=10&cursor="+next, http.StatusOK, &resp)
		for _, l := range resp.Items {
			got = append(got, l.ID)
		}
		if next = resp.NextCursor; next == "" || page > 5 {
			break
		}
	}
	want := []int64{}
	for id := int64(25); id > 0; id-- {
		want = append(want, id)
	}
	if !slices.Equal(got, want) {
		t.Errorf("翻页得到 %v", got)
	}
	rows := readAll(t, e.db)
	if len(rows) != 26 || rows[25].action != "audit.log.query" || rows[25].role != "sysadmin" || rows[25].detail != `{"action":"file.download","limit":10}` {
		t.Errorf("查询的日志 %+v", rows[25:])
	}
	cursor := base64.RawURLEncoding.EncodeToString([]byte(`{"at":253402300799000,"id":999}`))
	for range 2 {
		e.call(wang, http.MethodGet, "/logs?limit=1&cursor="+cursor, http.StatusOK, nil)
	}
	if rows = readAll(t, e.db); len(rows) != 27 || !strings.Contains(rows[26].detail, `"cursor":"`+cursor) {
		t.Errorf("自己拼游标查询的日志 %+v", rows[26:])
	}
}
