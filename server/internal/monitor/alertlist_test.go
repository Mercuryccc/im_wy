package monitor

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// 告警记录：正在告警的在前，再按开始时间从新到旧；翻页不重复、不遗漏；按状态和类型筛选。
func TestAlerts(t *testing.T) {
	e := newEnv(t)
	for i, a := range []struct {
		kind, status string
		ago          int
	}{{"disk_usage", "firing", 5}, {"cpu_high", "resolved", 1}, {"cpu_high", "resolved", 6}, {"cpu_high", "firing", 3}, {"dead_letters", "firing", 3}, {"disk_usage", "resolved", 6}} {
		at := t0.Add(-time.Duration(a.ago) * time.Hour)
		done := nullTime(at.Add(time.Minute))
		done.Valid = a.status == "resolved"
		e.exec(t, "INSERT INTO alerts (id, kind, tone, title, status, fired_at, last_seen_at, resolved_at) VALUES (?, ?, 'warn', '标题', ?, ?, ?, ?)", i+1, a.kind, a.status, at, at, done)
	}
	list := func(query string) (ids []int64) {
		t.Helper()
		cursor := ""
		for {
			var r protocol.MonitorAlertListResponse
			if code := e.call(t, "GET", "/alerts?limit=2&cursor="+cursor+query, "", &r); code != 200 || len(ids) > 10 {
				t.Fatalf("%s = %d %v", query, code, ids)
			}
			for _, a := range r.Items {
				if (a.ResolvedAt == nil) != (a.Status == "firing") {
					t.Errorf("恢复时间 = %+v", a)
				}
				ids = append(ids, a.ID)
			}
			if cursor = r.NextCursor; cursor == "" {
				return ids
			}
		}
	}
	for query, want := range map[string][]int64{"": {5, 4, 1, 2, 6, 3}, "&status=resolved": {2, 6, 3}, "&status=firing": {5, 4, 1}, "&kind=cpu_high": {4, 2, 3}} {
		if got := list(query); !slices.Equal(got, want) {
			t.Errorf("%q = %v，应为 %v", query, got, want)
		}
	}
}

// 规则是给管理员看的：不写字段名和英文状态，和 monitor.md 的“条件”列一样；恢复说明也不写字段名。
func TestRuleWording(t *testing.T) {
	doc, err := os.ReadFile("../../../docs/api/http/monitor.md")
	if err != nil {
		t.Fatal(err)
	}
	word := regexp.MustCompile(`[A-Za-z][\w.]*`)
	known := []string{"AI", "CPU", "MySQL", "Redis", "RabbitMQ", "Elasticsearch"}
	for _, r := range Rules {
		for _, w := range word.FindAllString(r.Label+" "+r.Condition+" "+r.BadCondition, -1) {
			if !slices.Contains(known, w) {
				t.Errorf("%s 露出了 %q", r.Kind, w)
			}
		}
		if !strings.Contains(string(doc), "| `"+r.Kind+"` | "+r.Condition+" |") {
			t.Errorf("monitor.md 里 %s 的条件不是 %q", r.Kind, r.Condition)
		}
	}
	if strings.Contains(RestoreGuide, "snapshot_id") || strings.Contains(RestoreGuide, "节点") {
		t.Errorf("恢复说明 = %s", RestoreGuide)
	}
}

// 规则清单和现在的收件人；告警的开始和恢复出现在最近事件里。
func TestAlertRulesAndEvents(t *testing.T) {
	e := newEnv(t)
	e.exec(t, "INSERT INTO user_roles (user_id, role, created_at) VALUES (9, 'sysadmin', ?)", t0)
	e.exec(t, "INSERT INTO alerts (kind, tone, title, detail, status, fired_at, last_seen_at, resolved_at) VALUES ('disk_usage', 'warn', '磁盘 /data 已用 83%', '请清理', 'resolved', ?, ?, ?)", t0.Add(-time.Hour), t0, t0)
	var rules protocol.MonitorAlertRuleListResponse
	if code := e.call(t, "GET", "/alert-rules", "", &rules); code != 200 || len(rules.Items) != 14 || len(rules.Recipients) != 1 || rules.Recipients[0].DisplayName != "王强" {
		t.Errorf("规则 = %d %+v", code, rules)
	}
	var ev protocol.MonitorEventListResponse
	if e.call(t, "GET", "/monitor/events", "", &ev); len(ev.Items) != 2 || ev.Items[0].Title != "已恢复：磁盘 /data 已用 83%" || ev.Items[0].Tone != "ok" || ev.Items[1].Source != "alert" || !ev.Items[1].At.Equal(t0.Add(-time.Hour)) {
		t.Errorf("最近事件 = %+v", ev.Items)
	}
}
