package stub

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
	"im/server/internal/version"
)

// monitorFixedNow 让接口桩的时间停在测试开始时，示例曲线里当前小时的折算不随测试耗时变化。
func monitorFixedNow(s *Server) {
	now := time.Now()
	s.now = func() time.Time { return now }
}

// monitorGet 以 token 调 GET path，要求 200 并解码。
func monitorGet[T any](t *testing.T, srv *httptest.Server, token, path string) T {
	t.Helper()
	r := call(t, srv, http.MethodGet, path, token, "", nil)
	if r.status != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, r.status, r.body)
	}
	return decode[T](t, r.body)
}

// monitorBadField 要求 400 invalid_request，且 details.fields 里有 field。
func monitorBadField(t *testing.T, r result, field string) {
	t.Helper()
	e := apiErr(t, r, http.StatusBadRequest, protocol.CodeInvalidRequest)
	if fields, _ := e.Details["fields"].(map[string]any); fields[field] == nil {
		t.Fatalf("details = %v, want fields.%s", e.Details, field)
	}
}

func monitorAdminToken(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	return login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
}

func TestMonitorReadyzAndOpsHidden(t *testing.T) {
	_, srv := newTestServer(t)
	r := call(t, srv, http.MethodGet, "/readyz", "", "", nil)
	if r.status != http.StatusOK || decode[protocol.MonitorReadyResponse](t, r.body).Status != protocol.MonitorReady {
		t.Fatalf("readyz = %d %s", r.status, r.body)
	}
	tok := monitorAdminToken(t, srv)
	for _, p := range [][2]string{
		{http.MethodGet, "/api/v1/ops/health"}, {http.MethodGet, "/api/v1/ops/metrics"}, {http.MethodPut, "/api/v1/ops/cluster"},
		{http.MethodPost, "/api/v1/ops/backups"}, {http.MethodPatch, "/api/v1/ops/backups/88"}, {http.MethodPost, "/api/v1/ops/events"},
	} {
		apiErr(t, call(t, srv, p[0], p[1], tok, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	}
}

func TestMonitorOnlySysadmin(t *testing.T) {
	_, srv := newTestServer(t)
	paths := [][2]string{
		{http.MethodGet, "/api/v1/admin/monitor/overview"}, {http.MethodGet, "/api/v1/admin/monitor/online-history"},
		{http.MethodGet, "/api/v1/admin/monitor/events"}, {http.MethodGet, "/api/v1/admin/alerts"},
		{http.MethodGet, "/api/v1/admin/alert-rules"}, {http.MethodGet, "/api/v1/admin/dead-tasks"},
		{http.MethodPost, "/api/v1/admin/dead-tasks/requeue"}, {http.MethodPost, "/api/v1/admin/dead-tasks/discard"},
		{http.MethodGet, "/api/v1/admin/jobs"}, {http.MethodGet, "/api/v1/admin/jobs/schedules"},
		{http.MethodGet, "/api/v1/admin/search/status"}, {http.MethodGet, "/api/v1/admin/cluster"},
		{http.MethodGet, "/api/v1/admin/backups"}, {http.MethodGet, "/api/v1/admin/backups/88"},
	}
	deptAdmin := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken
	plain := login(t, srv, "IT0012", protocol.PlatformWeb).AccessToken
	mustChange := login(t, srv, "IT0031", protocol.PlatformWeb).AccessToken
	body := protocol.MonitorDeadTaskActionRequest{IDs: []int64{301}}
	for _, p := range paths {
		apiErr(t, call(t, srv, p[0], p[1], "", "", body), http.StatusUnauthorized, protocol.CodeUnauthorized)
		apiErr(t, call(t, srv, p[0], p[1], deptAdmin, "", body), http.StatusForbidden, protocol.CodeForbidden)
		apiErr(t, call(t, srv, p[0], p[1], plain, "", body), http.StatusForbidden, protocol.CodeForbidden)
		apiErr(t, call(t, srv, p[0], p[1], mustChange, "", body), http.StatusForbidden, protocol.CodePasswordChangeRequired)
	}
	// 部门管理员的尝试没有改动死信。
	tok := monitorAdminToken(t, srv)
	if got := monitorGet[protocol.MonitorDeadTaskListResponse](t, srv, tok, "/api/v1/admin/dead-tasks").Items; len(got) != 3 {
		t.Fatalf("pending dead tasks = %d, want 3", len(got))
	}
}

func TestMonitorOverview(t *testing.T) {
	_, srv := newTestServer(t, monitorFixedNow)
	tok := monitorAdminToken(t, srv)
	const path = "/api/v1/admin/monitor/overview"
	r := call(t, srv, http.MethodGet, path, tok, "", nil)
	for _, want := range []string{`"by_platform":[]`, `"issues":[]`, `"outbox":{"pending":0,"oldest_seconds":0}`} {
		if !strings.Contains(string(r.body), want) {
			t.Fatalf("overview missing %s: %s", want, r.body)
		}
	}
	ov := decode[protocol.MonitorOverview](t, r.body)
	if ov.Version != version.Version || ov.Online.Users != 0 || ov.Online.Devices != 0 || ov.Online.PeakUsersToday <= 0 {
		t.Fatalf("version/online = %s %+v", ov.Version, ov.Online)
	}
	if a := ov.Accounts; a.Total != 8 || a.Disabled != 1 || a.NotActivated != 1 ||
		fmt.Sprint(a.BySource) != "[{import 8}]" {
		t.Fatalf("accounts = %+v", a)
	}
	if ov.Todos != (protocol.MonitorTodos{PendingRegistrations: 2, DeadTasks: 3}) { // IT0041、BW0052
		t.Fatalf("todos = %+v", ov.Todos)
	}
	if len(ov.Alerts) != 2 || ov.Alerts[0].Kind != protocol.MonitorAlertDeadLetters || ov.Alerts[0].Status != protocol.MonitorAlertFiring {
		t.Fatalf("alerts = %+v", ov.Alerts)
	}
	dead := map[string]int64{}
	for _, q := range ov.Queues {
		dead[q.Name] = q.Dead
	}
	if dead["im.search.index"] != 2 || dead["im.file.preview"] != 1 || dead["im.ai.kb_index"] != 0 {
		t.Fatalf("queues = %+v", ov.Queues)
	}
	if b := ov.LastBackup; b == nil || b.ID != 88 || b.Status != protocol.MonitorBackupSucceeded || b.LogTail != "" || b.SnapshotID == "" {
		t.Fatalf("last_backup = %+v", b)
	}
	if cl := ov.Cluster; !cl.Reported || !cl.Redundant || !cl.SwitchoverReady || cl.Stale || len(cl.Nodes) != 2 || len(cl.Commands) != 3 {
		t.Fatalf("cluster = %+v", cl)
	}
	if len(ov.Certs) != 3 || ov.Certs[0].DaysLeft < 342 || ov.Certs[0].DaysLeft > 343 {
		t.Fatalf("certs = %+v", ov.Certs)
	}
	if len(ov.Host.Disks) != 2 || ov.Host.Disks[1].Mount != "/data" || ov.Host.Disks[1].UsedPercent != 26.3 {
		t.Fatalf("host = %+v", ov.Host)
	}
	if ov.Search.Health != protocol.MonitorESGreen || ov.Search.DocCount == 0 {
		t.Fatalf("search = %+v", ov.Search)
	}

	// 两个终端在线、一个账号被锁定、发一条消息之后，概览随之变化。
	c := connect(t, srv, "IT0021", protocol.PlatformWindows)
	connect(t, srv, "IT0012", protocol.PlatformAndroid)
	for i := 0; i < 5; i++ {
		postLogin(t, srv, "IT0019", "Wrong123", protocol.PlatformWindows)
	}
	ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, textReq(1101, 1, protocol.TextContent{Text: "监控联调"})))
	ov2 := monitorGet[protocol.MonitorOverview](t, srv, tok, path)
	if ov2.Online.Users != 2 || ov2.Online.Devices != 2 || fmt.Sprint(ov2.Online.ByPlatform) != "[{windows 1} {android 1}]" {
		t.Fatalf("online = %+v", ov2.Online)
	}
	if ov2.Messages.Today != ov.Messages.Today+1 || ov2.Todos.LockedUsers != 1 {
		t.Fatalf("today %d → %d, locked %d", ov.Messages.Today, ov2.Messages.Today, ov2.Todos.LockedUsers)
	}
}

func TestMonitorOnlineHistory(t *testing.T) {
	s, srv := newTestServer(t, monitorFixedNow)
	tok := monitorAdminToken(t, srv)
	items := monitorGet[protocol.MonitorOnlineHistoryResponse](t, srv, tok, "/api/v1/admin/monitor/online-history").Items
	cur := s.now().UTC().Truncate(time.Hour)
	if len(items) != 24 || !items[23].At.Equal(cur) {
		t.Fatalf("history = %d items, last %v, want 24 ending %v", len(items), items[len(items)-1].At, cur)
	}
	for i := 1; i < len(items); i++ {
		if items[i].At.Sub(items[i-1].At) != time.Hour || items[i].PeakDevices < items[i].PeakUsers {
			t.Fatalf("items[%d] = %+v after %+v", i, items[i], items[i-1])
		}
	}
	if n := len(monitorGet[protocol.MonitorOnlineHistoryResponse](t, srv, tok, "/api/v1/admin/monitor/online-history?hours=168").Items); n != 168 {
		t.Fatalf("hours=168: %d items", n)
	}
	for _, q := range []string{"0", "169", "abc"} {
		monitorBadField(t, call(t, srv, http.MethodGet, "/api/v1/admin/monitor/online-history?hours="+q, tok, "", nil), "hours")
	}
}

func TestMonitorEvents(t *testing.T) {
	s, srv := newTestServer(t)
	tok := monitorAdminToken(t, srv)
	const path = "/api/v1/admin/monitor/events"
	all := monitorGet[protocol.MonitorEventListResponse](t, srv, tok, path+"?days=30&limit=200").Items
	sources := map[string]bool{}
	for i, ev := range all {
		sources[ev.Source] = true
		if ev.Title == "" || (i > 0 && ev.At.After(all[i-1].At)) {
			t.Fatalf("events[%d] = %+v", i, ev)
		}
	}
	if len(sources) != 5 {
		t.Fatalf("sources = %v, want alert, backup, cluster, job, ops", sources)
	}
	week := monitorGet[protocol.MonitorEventListResponse](t, srv, tok, path).Items
	day := monitorGet[protocol.MonitorEventListResponse](t, srv, tok, path+"?days=1").Items
	since := s.now().Add(-24 * time.Hour)
	if len(week) == 0 || len(week) > 50 || len(day) >= len(week) || day[len(day)-1].At.Before(since) {
		t.Fatalf("week %d, day %d (last %v)", len(week), len(day), day[len(day)-1].At)
	}
	if got := monitorGet[protocol.MonitorEventListResponse](t, srv, tok, path+"?limit=3").Items; len(got) != 3 || got[0] != week[0] {
		t.Fatalf("limit=3: %+v", got)
	}
	monitorBadField(t, call(t, srv, http.MethodGet, path+"?days=31", tok, "", nil), "days")
	monitorBadField(t, call(t, srv, http.MethodGet, path+"?limit=201", tok, "", nil), "limit")
}

func TestMonitorAlertsAndRules(t *testing.T) {
	_, srv := newTestServer(t)
	tok := monitorAdminToken(t, srv)
	const path = "/api/v1/admin/alerts"
	all := monitorGet[protocol.MonitorAlertListResponse](t, srv, tok, path).Items
	if len(all) != 8 || all[0].Status != protocol.MonitorAlertFiring || all[1].Status != protocol.MonitorAlertFiring ||
		all[2].Status != protocol.MonitorAlertResolved || all[2].ResolvedAt == nil || all[0].ResolvedAt != nil {
		t.Fatalf("alerts = %+v", all)
	}
	for i := 3; i < len(all); i++ {
		if all[i].FiredAt.After(all[i-1].FiredAt) {
			t.Fatalf("resolved alerts not newest first: %+v", all)
		}
	}
	count := func(q string) int {
		return len(monitorGet[protocol.MonitorAlertListResponse](t, srv, tok, path+q).Items)
	}
	if count("?status=firing") != 2 || count("?kind=dead_letters") != 4 || count("?status=resolved&kind=cpu_high") != 1 {
		t.Fatal("alert filters")
	}
	var ids []int64
	for cursor := ""; ; {
		pg := monitorGet[protocol.MonitorAlertListResponse](t, srv, tok, path+"?limit=3&cursor="+cursor)
		for _, a := range pg.Items {
			ids = append(ids, a.ID)
		}
		if cursor = pg.NextCursor; cursor == "" {
			break
		}
	}
	if len(ids) != 8 || ids[0] != all[0].ID || ids[7] != all[7].ID {
		t.Fatalf("paged ids = %v", ids)
	}
	monitorBadField(t, call(t, srv, http.MethodGet, path+"?status=open", tok, "", nil), "status")
	monitorBadField(t, call(t, srv, http.MethodGet, path+"?kind=disk", tok, "", nil), "kind")
	monitorBadField(t, call(t, srv, http.MethodGet, path+"?limit=0", tok, "", nil), "limit")

	rules := monitorGet[protocol.MonitorAlertRuleListResponse](t, srv, tok, "/api/v1/admin/alert-rules")
	if len(rules.Items) != 14 || fmt.Sprint(rules.Recipients) != "[{9 王强}]" {
		t.Fatalf("rules = %+v", rules)
	}
	twoLevel := map[string]string{protocol.MonitorAlertDiskUsage: "超过 90%", protocol.MonitorAlertCertExpiring: "7 天内到期",
		protocol.MonitorAlertSearchNotGreen: "有主分片不可用或连不上"}
	for _, r := range rules.Items {
		if r.Label == "" || r.Condition == "" || (r.Tone != protocol.ToneWarn && r.Tone != protocol.ToneBad) ||
			r.BadCondition != twoLevel[r.Kind] || (r.BadCondition != "" && r.Tone != protocol.ToneWarn) {
			t.Fatalf("rule = %+v", r)
		}
	}
}

func TestMonitorDeadTasks(t *testing.T) {
	_, srv := newTestServer(t)
	tok := monitorAdminToken(t, srv)
	const path = "/api/v1/admin/dead-tasks"
	list := func(q string) protocol.MonitorDeadTaskListResponse {
		return monitorGet[protocol.MonitorDeadTaskListResponse](t, srv, tok, path+q)
	}
	ids := func(items []protocol.MonitorDeadTask) string {
		var v []int64
		for _, d := range items {
			v = append(v, d.ID)
		}
		return fmt.Sprint(v)
	}
	l := list("")
	if ids(l.Items) != "[302 301 303]" || fmt.Sprint(l.PendingByQueue) != "[{im.file.preview 1} {im.search.index 2}]" {
		t.Fatalf("pending = %s %+v", ids(l.Items), l.PendingByQueue)
	}
	if ids(list("?status=discarded").Items) != "[304]" || ids(list("?status=requeued&queue=im.search.index").Items) != "[305]" {
		t.Fatal("status/queue filters")
	}
	monitorBadField(t, call(t, srv, http.MethodGet, path+"?status=done", tok, "", nil), "status")

	act := func(action string, req protocol.MonitorDeadTaskActionRequest) result {
		return call(t, srv, http.MethodPost, path+"/"+action, tok, "", req)
	}
	monitorBadField(t, act("requeue", protocol.MonitorDeadTaskActionRequest{IDs: []int64{301}, Queue: "im.search.index"}), "ids")
	monitorBadField(t, act("requeue", protocol.MonitorDeadTaskActionRequest{}), "queue")
	monitorBadField(t, act("discard", protocol.MonitorDeadTaskActionRequest{IDs: make([]int64, 501)}), "ids")
	monitorBadField(t, act("discard", protocol.MonitorDeadTaskActionRequest{IDs: []int64{0}}), "ids")

	r := act("requeue", protocol.MonitorDeadTaskActionRequest{IDs: []int64{301, 304, 999}})
	if got := decode[protocol.MonitorDeadTaskActionResponse](t, r.body); r.status != http.StatusOK || got.Done != 1 || got.Skipped != 2 {
		t.Fatalf("requeue = %d %s", r.status, r.body)
	}
	requeued := list("?status=requeued").Items
	if ids(requeued) != "[301 305]" || requeued[0].HandledBy == nil || requeued[0].HandledBy.DisplayName != "王强" || requeued[0].HandledAt == nil {
		t.Fatalf("requeued = %+v", requeued)
	}
	// 搜索索引队列还有一条待处理，告警还在。
	left := monitorGet[protocol.MonitorAlertListResponse](t, srv, tok, "/api/v1/admin/alerts?status=firing").Items
	if len(left) != 2 || !slices.ContainsFunc(left, func(a protocol.MonitorAlert) bool { return a.Title == "“搜索索引”有 1 个任务失败" }) {
		t.Fatalf("firing = %+v", left)
	}

	r = act("discard", protocol.MonitorDeadTaskActionRequest{Queue: "im.search.index"})
	if got := decode[protocol.MonitorDeadTaskActionResponse](t, r.body); got.Done != 1 || got.Skipped != 0 {
		t.Fatalf("discard = %d %s", r.status, r.body)
	}
	firing := monitorGet[protocol.MonitorAlertListResponse](t, srv, tok, "/api/v1/admin/alerts?status=firing").Items
	if len(firing) != 1 || firing[0].Subject != "im.file.preview" {
		t.Fatalf("firing after discard = %+v", firing)
	}
	ev := monitorGet[protocol.MonitorEventListResponse](t, srv, tok, "/api/v1/admin/monitor/events?limit=1").Items
	if len(ev) != 1 || ev[0].Source != protocol.MonitorEventAlert || ev[0].Tone != protocol.ToneOK || !strings.HasPrefix(ev[0].Title, "已恢复：“搜索索引”") {
		t.Fatalf("latest event = %+v", ev)
	}
	ov := monitorGet[protocol.MonitorOverview](t, srv, tok, "/api/v1/admin/monitor/overview")
	if ov.Todos.DeadTasks != 1 || ov.Queues[0].Dead != 0 || len(ov.Alerts) != 1 {
		t.Fatalf("overview after discard: todos %+v, queues %+v, alerts %d", ov.Todos, ov.Queues, len(ov.Alerts))
	}

	act("discard", protocol.MonitorDeadTaskActionRequest{IDs: []int64{303}})
	l = list("")
	if len(l.Items) != 0 || len(l.PendingByQueue) != 0 {
		t.Fatalf("after all handled: %+v", l)
	}
	if raw := call(t, srv, http.MethodGet, "/api/v1/admin/monitor/overview", tok, "", nil).body; !strings.Contains(string(raw), `"alerts":[]`) {
		t.Fatalf("overview alerts should be []: %s", raw)
	}
}

func TestMonitorJobs(t *testing.T) {
	s, srv := newTestServer(t)
	tok := monitorAdminToken(t, srv)
	const path = "/api/v1/admin/jobs"
	all := monitorGet[protocol.MonitorJobListResponse](t, srv, tok, path+"?limit=200").Items
	if len(all) < 40 {
		t.Fatalf("runs = %d", len(all))
	}
	for i, r := range all {
		if r.Label == "" || r.FinishedAt == nil || r.Summary == "" || (i > 0 && r.StartedAt.After(all[i-1].StartedAt)) {
			t.Fatalf("runs[%d] = %+v", i, r)
		}
	}
	pg := monitorGet[protocol.MonitorJobListResponse](t, srv, tok, path+"?limit=10")
	if len(pg.Items) != 10 || pg.NextCursor == "" || pg.Items[0].ID != all[0].ID {
		t.Fatalf("page = %+v", pg)
	}
	for _, r := range monitorGet[protocol.MonitorJobListResponse](t, srv, tok, path+"?kind=blob_gc").Items {
		if r.Kind != protocol.MonitorJobBlobGC {
			t.Fatalf("kind filter: %+v", r)
		}
	}
	failed := monitorGet[protocol.MonitorJobListResponse](t, srv, tok, path+"?status=failed").Items
	if len(failed) != 1 || failed[0].Kind != protocol.MonitorJobBlobGC || failed[0].Error == "" {
		t.Fatalf("failed = %+v", failed)
	}
	if raw := call(t, srv, http.MethodGet, path+"?kind=spaces_trash", tok, "", nil).body; string(raw) != `{"items":[]}` {
		t.Fatalf("unknown kind = %s", raw)
	}
	monitorBadField(t, call(t, srv, http.MethodGet, path+"?status=done", tok, "", nil), "status")

	sch := monitorGet[protocol.MonitorJobScheduleListResponse](t, srv, tok, "/api/v1/admin/jobs/schedules").Items
	var kinds []string
	for _, it := range sch {
		kinds = append(kinds, it.Kind)
	}
	if !slices.Equal(kinds, []string{"retention", "blob_gc", "search_reconcile", "search_reindex", "audit_verify"}) {
		t.Fatalf("schedules = %v", kinds)
	}
	if r := sch[0]; r.Enabled || r.NextRunAt != nil || r.LastRun != nil {
		t.Fatalf("retention = %+v", r)
	}
	now := s.now()
	if g := sch[1]; !g.Enabled || g.NextRunAt == nil || !g.NextRunAt.After(now) || g.NextRunAt.Sub(now) > 24*time.Hour ||
		g.LastRun == nil || g.LastRun.Kind != protocol.MonitorJobBlobGC {
		t.Fatalf("blob_gc = %+v", g)
	}
	if r := sch[3]; r.NextRunAt != nil || r.LastRun == nil || r.LastRun.Trigger != protocol.MonitorTriggerImctl {
		t.Fatalf("search_reindex = %+v", r)
	}
}

func TestMonitorSearchStatus(t *testing.T) {
	_, srv := newTestServer(t)
	tok := monitorAdminToken(t, srv)
	st := monitorGet[protocol.MonitorSearchStatus](t, srv, tok, "/api/v1/admin/search/status")
	var docs, missing int64
	reindexed := ""
	for i, ix := range st.Indices {
		docs += ix.DocCount
		if strings.HasSuffix(ix.Name, "-r1") {
			reindexed = ix.Name
		}
		if i > 0 && ix.Name < st.Indices[i-1].Name {
			t.Fatalf("indices not sorted: %+v", st.Indices)
		}
	}
	for _, it := range st.ReconcileItems {
		missing += it.Missing
	}
	if len(st.Indices) != 12 || st.Search.DocCount != docs || len(st.ReconcileItems) != 12 || reindexed == "" {
		t.Fatalf("search status = %+v", st)
	}
	if r := st.LastReconcile; r == nil || r.Kind != protocol.MonitorJobSearchReconcile || r.Stats["missing"] != float64(missing) {
		t.Fatalf("last_reconcile = %+v, items missing %d", r, missing)
	}
	if r := st.LastReindex; r == nil || r.Stats["new_index"] != reindexed {
		t.Fatalf("last_reindex = %+v", r)
	}
}

func TestMonitorCluster(t *testing.T) {
	_, srv := newTestServer(t)
	tok := monitorAdminToken(t, srv)
	r := call(t, srv, http.MethodGet, "/api/v1/admin/cluster", tok, "", nil)
	cl := decode[protocol.MonitorCluster](t, r.body)
	if !cl.Reported || cl.VIP != "10.10.1.100" || !cl.Redundant || !cl.SwitchoverReady || cl.Stale || cl.CollectedAt == nil ||
		len(cl.Nodes) != 2 || cl.Nodes[0].Role != protocol.MonitorNodePrimary || cl.Nodes[1].BootedAt == nil ||
		cl.DRBD == nil || cl.DRBD.PeerDisk != "UpToDate" || cl.Quorum == nil || cl.Quorum.Name != "qdevice" ||
		!strings.Contains(string(r.body), `"issues":[]`) || cl.Commands[1].Command != "imctl switchover" {
		t.Fatalf("cluster = %s", r.body)
	}
}

func TestMonitorBackups(t *testing.T) {
	s, srv := newTestServer(t)
	tok := monitorAdminToken(t, srv)
	const path = "/api/v1/admin/backups"
	l := monitorGet[protocol.MonitorBackupListResponse](t, srv, tok, path)
	if len(l.Items) != 11 || l.NextCursor != "" || l.Items[0].ID != 88 || l.Items[10].ID != 78 {
		t.Fatalf("backups = %d items, next %q", len(l.Items), l.NextCursor)
	}
	kinds := map[string]int{}
	for i, b := range l.Items {
		kinds[b.Kind+"/"+b.Status]++
		if b.LogTail != "" || b.FinishedAt == nil || (i > 0 && b.CreatedAt.After(l.Items[i-1].CreatedAt)) {
			t.Fatalf("items[%d] = %+v", i, b)
		}
		if b.Status == protocol.MonitorBackupFailed && (b.Error == "" || b.SnapshotID != "") {
			t.Fatalf("failed backup = %+v", b)
		}
	}
	if kinds["scheduled/failed"] != 1 || kinds["pre_upgrade/succeeded"] != 1 || kinds["scheduled/succeeded"] != 9 {
		t.Fatalf("kinds = %v", kinds)
	}
	p := l.Policy
	if p == nil || !slices.Equal(p.Times, []string{"02:00"}) || p.Keep != 7 || p.TargetFreeBytes == nil {
		t.Fatalf("policy = %+v", p)
	}
	if n := l.NextRunAt; n == nil || !n.After(s.now()) || n.Sub(s.now()) > 24*time.Hour || n.In(monitorZone).Hour() != 2 {
		t.Fatalf("next_run_at = %v", n)
	}
	if !strings.Contains(l.RestoreGuide, "imctl search reindex") || len(l.Commands) != 4 {
		t.Fatalf("guide/commands = %q %+v", l.RestoreGuide, l.Commands)
	}

	var ids []int64
	for cursor := ""; ; {
		pg := monitorGet[protocol.MonitorBackupListResponse](t, srv, tok, path+"?limit=4&cursor="+cursor)
		for _, b := range pg.Items {
			ids = append(ids, b.ID)
		}
		if cursor = pg.NextCursor; cursor == "" {
			break
		}
	}
	if fmt.Sprint(ids) != "[88 87 86 85 84 83 82 81 80 79 78]" {
		t.Fatalf("paged ids = %v", ids)
	}
	monitorBadField(t, call(t, srv, http.MethodGet, path+"?limit=101", tok, "", nil), "limit")
	monitorBadField(t, call(t, srv, http.MethodGet, path+"?cursor=x", tok, "", nil), "cursor")

	b := monitorGet[protocol.MonitorBackup](t, srv, tok, path+"/88")
	if b.ID != 88 || !strings.Contains(b.LogTail, b.SnapshotID) {
		t.Fatalf("detail = %+v", b)
	}
	apiErr(t, call(t, srv, http.MethodGet, path+"/12345", tok, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodGet, path+"/abc", tok, "", nil), http.StatusNotFound, protocol.CodeNotFound)
}
