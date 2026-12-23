package stub

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// auditGet 查一页操作日志。
func auditGet(t *testing.T, srv *httptest.Server, token, query string) protocol.AuditLogListResponse {
	t.Helper()
	return adminWant[protocol.AuditLogListResponse](t, adminDo(t, srv, token, http.MethodGet, "/api/v1/audit/logs"+query, nil), http.StatusOK)
}

func auditIDs(items []protocol.AuditLogEntry) []int64 {
	ids := []int64{}
	for _, e := range items {
		ids = append(ids, e.ID)
	}
	return ids
}

func TestAuditAccess(t *testing.T) {
	s, srv := newTestServer(t)
	dept := adminToken(t, srv, "IT0002")
	plain := adminToken(t, srv, "IT0012")
	for _, path := range []string{"/logs", "/actions", "/chain"} {
		apiErr(t, adminDo(t, srv, dept, http.MethodGet, "/api/v1/audit"+path, nil), http.StatusForbidden, protocol.CodeForbidden)
	}
	apiErr(t, adminDo(t, srv, dept, http.MethodGet, "/api/v1/audit/logs", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, adminDo(t, srv, plain, http.MethodPost, "/api/v1/audit/chain/verify", nil), http.StatusForbidden, protocol.CodeForbidden)
	d := adminLogs(s, "audit.denied")
	if len(d) != 4 || d[0].ActorRole != protocol.AuditActorDeptAdmin || d[3].ActorRole != protocol.AuditActorUser ||
		d[3].Detail["method"] != http.MethodPost || d[3].ActionLabel != "操作日志接口拒绝访问" {
		t.Fatalf("audit.denied = %+v", d)
	}
	// 1 分钟后同一路径再记一条。
	adminLocked(s, func() { s.now = func() time.Time { return time.Now().Add(61 * time.Second) } })
	apiErr(t, adminDo(t, srv, dept, http.MethodGet, "/api/v1/audit/logs", nil), http.StatusForbidden, protocol.CodeForbidden)
	if n := len(adminLogs(s, "audit.denied")); n != 5 {
		t.Fatalf("audit.denied x%d", n)
	}
}

func TestAuditLogs(t *testing.T) {
	s, srv := newTestServer(t)
	sys := adminToken(t, srv, "IT0021")

	all := auditGet(t, srv, sys, "")
	if got := auditIDs(all.Items); !slices.Equal(got, []int64{11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}) || all.NextCursor != "" {
		t.Fatalf("logs = %v", got)
	}
	first := all.Items[10]
	if first.ActorRole != protocol.AuditActorDeptAdmin || first.ActorName != "李娜" || first.Action != "admin.registration.approve" ||
		first.ActionLabel != "通过注册申请" || first.Target != "registration:7000" || first.Detail["user_id"] != float64(19) {
		t.Fatalf("first = %+v", first)
	}
	if sys := all.Items[8]; sys.ActorRole != protocol.AuditActorSystem || sys.ActorName != "系统" || sys.IP != "" || sys.ActionLabel != "清理过期的单点登录会话" {
		t.Fatalf("system entry = %+v", sys)
	}
	q := adminLogs(s, "audit.log.query")
	if len(q) != 1 || q[0].ID != 12 || len(q[0].Detail) != 0 || q[0].ActorID != 9 {
		t.Fatalf("audit.log.query = %+v", q)
	}

	// 每次查询都写一条 audit.log.query（王强、sysadmin），下面的条件都排除了它们。
	for query, want := range map[string][]int64{
		"?action=admin.user.disable":                            {2},
		"?action_prefix=admin.registration.":                    {5, 1},
		"?actor_role=system":                                    {8, 3},
		"?actor_id=21":                                          {1},
		"?actor_id=9&actor_role=sysadmin&action_prefix=admin.":  {10, 7, 6, 5, 2},
		"?actor_id=9&actor_role=user":                           {9},
		"?target=user:17":                                       {10},
		"?ip=10.10.20.22":                                       {1},
		"?q=IT0031&action_prefix=admin.":                        nil,
		"?q=" + url.QueryEscape("吴昊"):                           {4, 1},
		"?q=" + url.QueryEscape("吴昊") + "&action_prefix=admin.": {1},
		"?to=" + url.QueryEscape(time.Now().Add(-8*24*time.Hour).Format(time.RFC3339)): {3, 2, 1},
	} {
		if got := auditIDs(auditGet(t, srv, sys, query).Items); !slices.Equal(got, want) {
			t.Fatalf("%s = %v, want %v", query, got, want)
		}
	}
	recent := auditIDs(auditGet(t, srv, sys, "?from="+url.QueryEscape(time.Now().Add(-4*time.Hour).Format(time.RFC3339Nano))).Items)
	if len(recent) < 3 || !slices.Equal(recent[len(recent)-3:], []int64{11, 10, 9}) {
		t.Fatalf("from = %v", recent)
	}

	page := auditGet(t, srv, sys, "?limit=3&action_prefix=admin.")
	if len(page.Items) != 3 || page.NextCursor == "" {
		t.Fatalf("page 1 = %+v", page)
	}
	n := len(adminLogs(s, "audit.log.query"))
	next := auditGet(t, srv, sys, "?limit=3&action_prefix=admin.&cursor="+page.NextCursor)
	if len(next.Items) == 0 || next.Items[0].ID >= page.Items[2].ID || len(adminLogs(s, "audit.log.query")) != n {
		t.Fatalf("page 2 = %+v", next)
	}
	last := adminLogs(s, "audit.log.query")
	if d := last[len(last)-1].Detail; d["action_prefix"] != "admin." || d["limit"] != float64(3) {
		t.Fatalf("query detail = %v", d)
	}

	for _, query := range []string{"?actor_role=auditor", "?actor_id=x", "?from=yesterday", "?limit=201", "?cursor=zz",
		"?ip=10.10", "?action=A", "?q=" + strings.Repeat("a", 101)} {
		apiErr(t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/audit/logs"+query, nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}

	// 只给 q 时只查最近 30 天：把时钟拨后 2 天，30 天前的第 1 条就查不到了，加了其他条件仍能查到。
	adminLocked(s, func() { s.now = func() time.Time { return time.Now().Add(2 * 24 * time.Hour) } })
	sys = adminToken(t, srv, "IT0021") // 原来的访问令牌按新时钟已过期
	if got := auditIDs(auditGet(t, srv, sys, "?q="+url.QueryEscape("通过 吴昊")).Items); len(got) != 0 {
		t.Fatalf("q only = %v", got)
	}
	if got := auditIDs(auditGet(t, srv, sys, "?q="+url.QueryEscape("通过 吴昊")+"&actor_role=dept_admin").Items); !slices.Equal(got, []int64{1}) {
		t.Fatalf("q + role = %v", got)
	}

	acts := adminWant[protocol.AuditActionListResponse](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/audit/actions", nil), http.StatusOK)
	if !slices.IsSortedFunc(acts.Items, func(a, b protocol.AuditAction) int { return strings.Compare(a.Action, b.Action) }) || len(acts.Items) < 100 {
		t.Fatalf("actions = %d", len(acts.Items))
	}
	for _, a := range acts.Items {
		if a.Label == "" || a.Module == "" {
			t.Fatalf("action %+v", a)
		}
		if a.Action == "admin.user.disable" && (a.Label != "禁用账号" || a.Module != "管理后台") {
			t.Fatalf("action %+v", a)
		}
	}
}

func TestAuditHashChain(t *testing.T) {
	s, srv := newTestServer(t, func(s *Server) { s.auditDB().verifyDelay = 100 * time.Millisecond })
	sys := adminToken(t, srv, "IT0021")

	// 第一条按文档的方法手算。
	adminLocked(s, func() {
		rec := s.auditDB().logs[0]
		content := `[1,"` + rec.entry.At.UTC().Format("2006-01-02T15:04:05") + `.000000Z","dept_admin",21,"admin.registration.approve",` +
			`"registration:7000","吴昊（IT0019）","通过 吴昊（IT0019） 的注册申请",{"dept_id":33,"name":"吴昊","user_id":19,"username":"IT0019"},"10.10.20.22"]`
		sum := sha256.Sum256([]byte(auditZeroHash + "\n" + content))
		if rec.prevHash != auditZeroHash || rec.hash != hex.EncodeToString(sum[:]) {
			t.Errorf("hash of #1: got %s, content %s", rec.hash, auditContent(rec.entry))
		}
		for i, r := range s.auditDB().logs[1:] {
			if r.prevHash != s.auditDB().logs[i].hash {
				t.Errorf("#%d prev_hash mismatch", r.entry.ID)
			}
		}
	})

	st := adminWant[protocol.AuditChainStatus](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/audit/chain", nil), http.StatusOK)
	if st.State != protocol.AuditChainOK || st.LatestID != 11 || len(st.LatestHash) != 64 || st.LatestAnchor == nil || st.LatestAnchor.LogID != 7 ||
		st.Running != nil || len(st.History) != 1 || st.History[0].Trigger != protocol.MonitorTriggerSchedule || st.History[0].Operator != nil {
		t.Fatalf("chain = %+v", st)
	}
	if v := adminLogs(s, "audit.chain.verify"); len(v) != 1 || v[0].ActorRole != protocol.AuditActorSystem || v[0].Detail["anchor"] == nil {
		t.Fatalf("seed verify log = %+v", v)
	}

	run := adminWant[protocol.AuditChainVerify](t, adminDo(t, srv, sys, http.MethodPost, "/api/v1/audit/chain/verify", nil), http.StatusAccepted)
	if run.Status != protocol.AuditChainRunning || run.Trigger != protocol.MonitorTriggerManual || run.Operator == nil || run.Operator.ID != 9 ||
		run.FromID != 1 || run.ToID != 11 || run.FinishedAt != nil || run.BrokenAtID != nil {
		t.Fatalf("verify = %+v", run)
	}
	e := apiErr(t, adminDo(t, srv, sys, http.MethodPost, "/api/v1/audit/chain/verify", nil), http.StatusConflict, protocol.CodeAuditVerifyRunning)
	if e.Details["verify_id"] != float64(run.ID) {
		t.Fatalf("verify_running = %v", e.Details)
	}
	if st = adminWant[protocol.AuditChainStatus](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/audit/chain", nil), http.StatusOK); st.Running == nil || st.Running.ID != run.ID {
		t.Fatalf("running = %+v", st.Running)
	}
	chain := func() protocol.AuditChainStatus {
		t.Helper()
		return adminWant[protocol.AuditChainStatus](t, adminDo(t, srv, sys, http.MethodGet, "/api/v1/audit/chain", nil), http.StatusOK)
	}
	adminWaitFor(t, "verify", func() bool { return chain().Running == nil })
	st = chain()
	if h := st.History[0]; h.ID != run.ID || h.Status != protocol.AuditChainOK || h.Checked != 11 || h.FinishedAt == nil || st.State != protocol.AuditChainOK {
		t.Fatalf("after verify = %+v", st)
	}
	v := adminLogs(s, "audit.chain.verify")
	if len(v) != 3 || v[1].ActorRole != protocol.AuditActorSysadmin || v[1].ActorID != 9 || v[1].IP == "" || v[1].Detail["status"] != nil ||
		v[2].ActorRole != protocol.AuditActorSystem || v[2].IP != "" || v[2].Detail["status"] != protocol.AuditChainOK || v[2].Detail["verify_id"] != v[1].Detail["verify_id"] {
		t.Fatalf("verify log = %+v", v)
	}

	// 改第 4 条的内容：hash_mismatch。
	adminLocked(s, func() { s.auditDB().logs[3].entry.Target = "user:1" })
	adminWant[protocol.AuditChainVerify](t, adminDo(t, srv, sys, http.MethodPost, "/api/v1/audit/chain/verify", nil), http.StatusAccepted)
	adminWaitFor(t, "verify", func() bool { return chain().Running == nil })
	st = chain()
	if h := st.History[0]; st.State != protocol.AuditChainBroken || h.Status != protocol.AuditChainBroken || h.BrokenAtID == nil ||
		*h.BrokenAtID != 4 || h.BrokenReason != protocol.AuditBreakHashMismatch || h.Checked != 4 || !strings.Contains(h.Msg, "第 4 条") {
		t.Fatalf("tampered = %+v", h)
	}
}

// TestAuditCheckBreaks 直接改链，检查每种断裂都能发现。
func TestAuditCheckBreaks(t *testing.T) {
	cases := []struct {
		name   string
		tamper func(st *auditStore)
		at     int64
		reason string
	}{
		{"删除中间一条", func(st *auditStore) { st.logs = slices.Delete(st.logs, 4, 5) }, 6, protocol.AuditBreakIDGap},
		{"删除第一条", func(st *auditStore) { st.logs = st.logs[1:] }, 2, protocol.AuditBreakIDGap},
		{"删除后重编号重算本条", func(st *auditStore) {
			st.logs = slices.Delete(st.logs, 4, 5)
			r := st.logs[4]
			r.entry.ID = 5
			r.hash = auditHash(r.prevHash, r.entry)
		}, 5, protocol.AuditBreakPrevMismatch},
		{"整段重算", func(st *auditStore) {
			prev := auditZeroHash
			for _, r := range st.logs {
				r.entry.IP = "10.0.0.1"
				r.prevHash, r.hash = prev, auditHash(prev, r.entry)
				prev = r.hash
			}
		}, 7, protocol.AuditBreakAnchorMismatch},
		{"截掉链尾（含锚点）", func(st *auditStore) { st.logs = st.logs[:5] }, 7, protocol.AuditBreakAnchorMismatch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := New()
			st := s.auditDB()
			if checked, _, reason := s.auditCheck(11); reason != "" || checked != 11 {
				t.Fatalf("intact chain: %d %s", checked, reason)
			}
			c.tamper(st)
			if _, at, reason := s.auditCheck(11); at != c.at || reason != c.reason {
				t.Fatalf("got %d %s, want %d %s", at, reason, c.at, c.reason)
			}
		})
	}
}
