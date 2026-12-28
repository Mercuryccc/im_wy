package stub

// 就绪检查、运行概览、告警、死信、定时任务、搜索状态、集群与备份：docs/api/http/monitor.md 的接口桩。
// /healthz 在 httpapi 里；/api/v1/ops/* 只经宿主机 Unix 套接字访问，443 上返回 404，接口桩不挂这些路由。
// 示例数据见 monitor_seed.go。

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/monitor"
	"im/server/internal/protocol"
	"im/server/internal/version"
)

const monitorModule = "monitor"

func init() {
	registerModule(module{name: monitorModule, seed: monitorSeed, routes: monitorRoutes})
}

// monitorState 是本模块的状态：示例数据和动作造成的变化（死信的处理、告警的恢复、新的最近事件）。
type monitorState struct {
	alerts    []*protocol.MonitorAlert
	events    []protocol.MonitorEvent
	dead      []*protocol.MonitorDeadTask
	runs      []*protocol.MonitorJobRun
	backups   []*protocol.MonitorBackup // 按创建时间从早到晚
	indices   []protocol.MonitorSearchIndex
	reconcile []protocol.MonitorReconcileItem // 最近一次对账的逐索引结果
	report    protocol.MonitorClusterReport   // imctl 最近一次上报的集群状态
	certs     []protocol.MonitorCert          // days_left 在查询时按当前时间计算
}

func monitorRoutes(s *Server, pub, authed *gin.RouterGroup) {
	pub.GET("/readyz", s.monitorReadyz)
	authed.GET("/api/v1/admin/monitor/overview", s.monitorAdmin(s.monitorOverview))
	authed.GET("/api/v1/admin/monitor/online-history", s.monitorAdmin(s.monitorOnlineHistory))
	authed.GET("/api/v1/admin/monitor/events", s.monitorAdmin(s.monitorEvents))
	authed.GET("/api/v1/admin/alerts", s.monitorAdmin(s.monitorAlerts))
	authed.GET("/api/v1/admin/alert-rules", s.monitorAdmin(s.monitorAlertRules))
	authed.GET("/api/v1/admin/dead-tasks", s.monitorAdmin(s.monitorDeadTasks))
	authed.POST("/api/v1/admin/dead-tasks/requeue", s.monitorAdmin(s.monitorDeadAction(protocol.MonitorDeadRequeued)))
	authed.POST("/api/v1/admin/dead-tasks/discard", s.monitorAdmin(s.monitorDeadAction(protocol.MonitorDeadDiscarded)))
	authed.GET("/api/v1/admin/jobs", s.monitorAdmin(s.monitorJobs))
	authed.GET("/api/v1/admin/jobs/schedules", s.monitorAdmin(s.monitorSchedules))
	authed.GET("/api/v1/admin/search/status", s.monitorAdmin(s.monitorSearchStatus))
	authed.GET("/api/v1/admin/cluster", s.monitorAdmin(s.monitorCluster))
	authed.GET("/api/v1/admin/backups", s.monitorAdmin(s.monitorBackups))
	authed.GET("/api/v1/admin/backups/:backup_id", s.monitorAdmin(s.monitorBackup))
}

// monitorAdmin 只让系统管理员调用 h；部门管理员和普通用户返回 forbidden。
func (s *Server) monitorAdmin(h func(*gin.Context, *monitorState)) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !isSysadmin(s.curUser(c)) {
			reply(c, 0, nil, forbidden("只有系统管理员能查看运行监控和处理后台任务"))
			return
		}
		h(c, modState[monitorState](s, monitorModule))
	}
}

// ---- 健康与就绪 ----

// monitorReadyz 总是就绪：接口桩没有 MySQL、Redis、RabbitMQ。
func (s *Server) monitorReadyz(c *gin.Context) {
	reply(c, http.StatusOK, protocol.MonitorReadyResponse{Status: protocol.MonitorReady}, nil)
}

// ---- 运行概览 ----

func (s *Server) monitorOverview(c *gin.Context, st *monitorState) {
	now := s.now()
	users, devices, byPlatform := s.monitorOnlineNow()
	var today, peak int64
	for _, p := range s.monitorPoints(now, monitorLocalAt(now, 0, 0, 0)) {
		today += p.Messages
		peak = max(peak, p.PeakUsers)
	}
	_, _, sample := monitorSample(now.UTC().Truncate(time.Hour))
	perMin := float64(sample)/60 + float64(s.monitorRealMsgs(now.Add(-5*time.Minute), now.Add(time.Nanosecond)))/5

	reply(c, http.StatusOK, protocol.MonitorOverview{
		GeneratedAt: monitorT(now),
		Version:     version.Version,
		Accounts:    s.monitorAccounts(),
		Online:      protocol.MonitorOnline{Users: users, Devices: devices, ByPlatform: byPlatform, PeakUsersToday: peak},
		Messages:    protocol.MonitorMessages{Today: today, PerMinute: math.Round(perMin*10) / 10},
		Host:        monitorHost(),
		MySQL:       protocol.MonitorStore{Status: protocol.MonitorComponentOK, UsedBytes: 6_442_450_944},
		Redis:       protocol.MonitorStore{Status: protocol.MonitorComponentOK, UsedBytes: 52_428_800, MaxBytes: 2 << 30},
		Search:      st.searchSummary(),
		Outbox:      protocol.MonitorOutbox{},
		Queues:      st.queues(),
		LastBackup:  st.lastBackup(),
		Certs:       st.certsAt(now),
		Cluster:     st.cluster(now),
		Alerts:      st.firingAlerts(now),
		Todos:       s.monitorTodos(st, now),
	}, nil)
}

// monitorOnlineNow 按当前的 WebSocket 连接计算在线人数、终端数和终端类型分布。调用方持有 mu。
func (s *Server) monitorOnlineNow() (users, devices int64, byPlatform []protocol.MonitorCount) {
	seen := map[int64]bool{}
	counts := map[string]int64{}
	for id, conn := range s.conns {
		if conn.closing {
			continue
		}
		seen[conn.userID] = true
		devices++
		if sess := s.sessions[id]; sess != nil {
			counts[sess.platform]++
		}
	}
	byPlatform = []protocol.MonitorCount{}
	for _, p := range []string{protocol.PlatformWindows, protocol.PlatformWeb, protocol.PlatformAndroid, protocol.PlatformHarmony} {
		if counts[p] > 0 {
			byPlatform = append(byPlatform, protocol.MonitorCount{Key: p, Count: counts[p]})
		}
	}
	return int64(len(seen)), devices, byPlatform
}

// monitorAccounts 按示例人员计算账号数。人员没有来源字段：示例人员算 import，运行中新建的（ID 大于 100000）算 manual。
func (s *Server) monitorAccounts() protocol.MonitorAccounts {
	loggedIn := map[int64]bool{}
	for _, sess := range s.sessions {
		loggedIn[sess.userID] = true
	}
	var a protocol.MonitorAccounts
	bySource := map[string]int64{}
	for _, u := range s.users {
		if u.disabled {
			a.Disabled++
			continue
		}
		a.Total++
		if u.id > 100000 {
			bySource[protocol.AdminSourceManual]++
		} else {
			bySource[protocol.AdminSourceImport]++
		}
		if u.mustChange && !loggedIn[u.id] {
			a.NotActivated++
		}
	}
	a.BySource = []protocol.MonitorCount{}
	for _, k := range []string{protocol.AdminSourceBuiltin, protocol.AdminSourceManual, protocol.AdminSourceImport, protocol.AdminSourceRegister} {
		if bySource[k] > 0 {
			a.BySource = append(a.BySource, protocol.MonitorCount{Key: k, Count: bySource[k]})
		}
	}
	return a
}

// monitorTodos 计算待处理数量；终端的客户端版本没有记录，outdated_devices 总是 0。
func (s *Server) monitorTodos(st *monitorState, now time.Time) protocol.MonitorTodos {
	var t protocol.MonitorTodos
	for _, r := range s.regs {
		if r.status == protocol.AuthRegStatusPending {
			t.PendingRegistrations++
		}
	}
	for name, f := range s.failures {
		if s.byName[name] != nil && now.Before(f.lockedUntil) {
			t.LockedUsers++
		}
	}
	t.DeadTasks = st.pendingDead("")
	return t
}

func monitorHost() protocol.MonitorHost {
	disk := func(mount string, used, total int64) protocol.MonitorDisk {
		return protocol.MonitorDisk{Mount: mount, UsedBytes: used, TotalBytes: total,
			UsedPercent: math.Round(float64(used)/float64(total)*1000) / 10}
	}
	return protocol.MonitorHost{
		Name: "server-a", CPUPercent: 23, CPUCores: 16, MemUsedBytes: 19_756_849_561, MemTotalBytes: 64 << 30,
		Disks: []protocol.MonitorDisk{disk("/", 45_097_156_608, 200<<30), disk("/data", 2_309_084_401_664, 8<<40)},
	}
}

func (st *monitorState) queues() []protocol.MonitorQueue {
	qs := make([]protocol.MonitorQueue, 0, len(monitorQueues))
	for _, q := range monitorQueues {
		q.Dead = st.pendingDead(q.Name)
		qs = append(qs, q)
	}
	return qs
}

// lastBackup 返回最近一次已结束的备份（不含 log_tail），没有时为 nil。
func (st *monitorState) lastBackup() *protocol.MonitorBackup {
	for i := len(st.backups) - 1; i >= 0; i-- {
		if b := *st.backups[i]; b.Status != protocol.MonitorBackupRunning {
			b.LogTail = ""
			return &b
		}
	}
	return nil
}

func (st *monitorState) certsAt(now time.Time) []protocol.MonitorCert {
	cs := make([]protocol.MonitorCert, 0, len(st.certs))
	for _, c := range st.certs {
		c.DaysLeft = int(math.Floor(c.NotAfter.Sub(now).Hours() / 24))
		cs = append(cs, c)
	}
	return cs
}

// ---- 在线人数和消息量的曲线 ----

func (s *Server) monitorOnlineHistory(c *gin.Context, _ *monitorState) {
	hours, e := monitorIntQuery(c, "hours", 24, 1, 168)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	now := s.now()
	first := now.UTC().Truncate(time.Hour).Add(-time.Duration(hours-1) * time.Hour)
	reply(c, http.StatusOK, protocol.MonitorOnlineHistoryResponse{Items: s.monitorPoints(now, first)}, nil)
}

// monitorPoints 返回从整点 first 到 now 所在小时的逐小时统计。在线人数和终端数是示例曲线，当前小时不低于实际在线数；
// 消息量是示例曲线（当前小时按已过的分钟折算）加上接口桩里实际的消息数。调用方持有 mu。
func (s *Server) monitorPoints(now, first time.Time) []protocol.MonitorOnlinePoint {
	cur := now.UTC().Truncate(time.Hour)
	users, devices, _ := s.monitorOnlineNow()
	points := []protocol.MonitorOnlinePoint{}
	for h := first.UTC(); !h.After(cur); h = h.Add(time.Hour) {
		pu, pd, msgs := monitorSample(h)
		if h.Equal(cur) {
			msgs = msgs * int64(now.Sub(cur)/time.Minute) / 60
			pu, pd = max(pu, users), max(pd, devices)
		}
		msgs += s.monitorRealMsgs(h, h.Add(time.Hour))
		points = append(points, protocol.MonitorOnlinePoint{At: h, PeakUsers: pu, PeakDevices: pd, Messages: msgs})
	}
	return points
}

// monitorRealMsgs 统计接口桩里 [from, to) 之间写入的消息数，不含 system 消息。调用方持有 mu。
func (s *Server) monitorRealMsgs(from, to time.Time) int64 {
	var n int64
	for _, c := range s.convs {
		for i := range c.msgs {
			m := &c.msgs[i]
			if m.SenderKind == protocol.SenderSystem || m.Kind == protocol.MsgKindSystem {
				continue
			}
			if !m.CreatedAt.Before(from) && m.CreatedAt.Before(to) {
				n++
			}
		}
	}
	return n
}

// monitorSample 是示例单位（约 200 人）在整点 h 这一小时的在线人数峰值、终端数峰值和消息数，按本地时间的钟点和是否周末取值。
func monitorSample(h time.Time) (users, devices, msgs int64) {
	l := h.In(monitorZone)
	if l.Weekday() == time.Saturday || l.Weekday() == time.Sunday {
		users, msgs = monitorWeekendUsers[l.Hour()], monitorWeekendMsgs[l.Hour()]
	} else {
		users, msgs = monitorWorkUsers[l.Hour()], monitorWorkMsgs[l.Hour()]
	}
	return users, users + (users+7)/8, msgs
}

// ---- 最近事件 ----

func (s *Server) monitorEvents(c *gin.Context, st *monitorState) {
	days, e := monitorIntQuery(c, "days", 7, 1, 30)
	var limit int
	if e == nil {
		limit, e = monitorIntQuery(c, "limit", pageDefaultLimit, 1, pageMaxLimit)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	since := s.now().Add(-time.Duration(days) * 24 * time.Hour)
	items := []protocol.MonitorEvent{}
	for _, ev := range st.events {
		if !ev.At.Before(since) {
			items = append(items, ev)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].At.After(items[j].At) })
	if len(items) > limit {
		items = items[:limit]
	}
	reply(c, http.StatusOK, protocol.MonitorEventListResponse{Items: items}, nil)
}

func (st *monitorState) addEvent(at time.Time, source, tone, title, detail string) {
	st.events = append(st.events, protocol.MonitorEvent{At: monitorT(at), Source: source, Tone: tone, Title: title, Detail: detail})
}

// ---- 告警 ----

func (s *Server) monitorAlerts(c *gin.Context, st *monitorState) {
	status, kind := c.Query("status"), c.Query("kind")
	fields := map[string]any{}
	if status != "" && status != protocol.MonitorAlertFiring && status != protocol.MonitorAlertResolved {
		fields["status"] = "invalid"
	}
	if kind != "" && monitorRuleOf(kind) == nil {
		fields["kind"] = "invalid"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	now := s.now()
	items := []protocol.MonitorAlert{}
	for _, a := range st.alerts {
		if (status == "" || a.Status == status) && (kind == "" || a.Kind == kind) {
			items = append(items, monitorAlertView(a, now))
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if fi, fj := items[i].Status == protocol.MonitorAlertFiring, items[j].Status == protocol.MonitorAlertFiring; fi != fj {
			return fi
		}
		return items[i].FiredAt.After(items[j].FiredAt)
	})
	pg, next, e := page(c, items)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.MonitorAlertListResponse{Items: pg, NextCursor: next}, nil)
}

// firingAlerts 返回正在告警的项目，按开始时间从新到旧。
func (st *monitorState) firingAlerts(now time.Time) []protocol.MonitorAlert {
	items := []protocol.MonitorAlert{}
	for i := len(st.alerts) - 1; i >= 0; i-- {
		if a := st.alerts[i]; a.Status == protocol.MonitorAlertFiring {
			items = append(items, monitorAlertView(a, now))
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].FiredAt.After(items[j].FiredAt) })
	return items
}

// monitorAlertView 复制一条告警；正在告警的，last_seen_at 取最近一次 30 秒检查的时间。
func monitorAlertView(a *protocol.MonitorAlert, now time.Time) protocol.MonitorAlert {
	v := *a
	if v.Status == protocol.MonitorAlertFiring {
		if seen := monitorT(now.Truncate(30 * time.Second)); seen.After(v.LastSeenAt) {
			v.LastSeenAt = seen
		}
	}
	return v
}

// addAlert 记一条告警和它的“开始”事件；resolved 不为零值时同时记恢复。
func (st *monitorState) addAlert(kind, subject, tone, title, detail string, fired, resolved time.Time) {
	a := &protocol.MonitorAlert{Kind: kind, Subject: subject, Tone: tone, Title: title, Detail: detail,
		Status: protocol.MonitorAlertFiring, FiredAt: monitorT(fired), LastSeenAt: monitorT(fired)}
	st.addEvent(fired, protocol.MonitorEventAlert, tone, title, detail)
	if !resolved.IsZero() {
		st.resolveAlert(a, resolved)
	}
	st.alerts = append(st.alerts, a)
}

// resolveAlert 把告警标为已恢复，并记一条恢复事件。
func (st *monitorState) resolveAlert(a *protocol.MonitorAlert, at time.Time) {
	at = monitorT(at)
	a.Status, a.ResolvedAt = protocol.MonitorAlertResolved, &at
	if seen := at.Add(-30 * time.Second); seen.After(a.FiredAt) {
		a.LastSeenAt = seen
	}
	st.addEvent(at, protocol.MonitorEventAlert, protocol.ToneOK, "已恢复："+a.Title, "持续 "+monitorDuration(at.Sub(a.FiredAt)))
}

func (s *Server) monitorAlertRules(c *gin.Context, _ *monitorState) {
	recipients := []protocol.UserRef{}
	for _, u := range s.sortedUsers() {
		if !u.disabled && isSysadmin(u) {
			recipients = append(recipients, s.userRef(u.id))
		}
	}
	reply(c, http.StatusOK, protocol.MonitorAlertRuleListResponse{Items: monitor.Rules, Recipients: recipients}, nil)
}

func monitorRuleOf(kind string) *protocol.MonitorAlertRule {
	for i := range monitor.Rules {
		if monitor.Rules[i].Kind == kind {
			return &monitor.Rules[i]
		}
	}
	return nil
}

// ---- 死信 ----

func (s *Server) monitorDeadTasks(c *gin.Context, st *monitorState) {
	status, queue := c.Query("status"), c.Query("queue")
	switch status {
	case "":
		status = protocol.MonitorDeadPending
	case protocol.MonitorDeadPending, protocol.MonitorDeadRequeued, protocol.MonitorDeadDiscarded:
	default:
		reply(c, 0, nil, badField("status", "invalid"))
		return
	}
	items := []protocol.MonitorDeadTask{}
	for _, t := range st.dead {
		if t.Status == status && (queue == "" || t.Queue == queue) {
			items = append(items, *t)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].DeadAt.After(items[j].DeadAt) })
	pg, next, e := page(c, items)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	byQueue := map[string]int64{}
	for _, t := range st.dead {
		if t.Status == protocol.MonitorDeadPending {
			byQueue[t.Queue]++
		}
	}
	pending := []protocol.MonitorCount{}
	for q, n := range byQueue {
		pending = append(pending, protocol.MonitorCount{Key: q, Count: n})
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].Key < pending[j].Key })
	reply(c, http.StatusOK, protocol.MonitorDeadTaskListResponse{Items: pg, NextCursor: next, PendingByQueue: pending}, nil)
}

// monitorDeadAction 是重新投递（to 为 requeued）和放弃（to 为 discarded）：把选中的待处理死信改成 to，
// 记下处理人和时间；某个队列的死信都处理完时，它的 dead_letters 告警随即恢复。
func (s *Server) monitorDeadAction(to string) func(*gin.Context, *monitorState) {
	return func(c *gin.Context, st *monitorState) {
		var req protocol.MonitorDeadTaskActionRequest
		if !bindJSON(c, &req) {
			return
		}
		if e := monitorCheckDeadAction(req); e != nil {
			reply(c, 0, nil, e)
			return
		}
		now := monitorT(s.now())
		by := s.userRef(s.curUser(c).id)
		var resp protocol.MonitorDeadTaskActionResponse
		handle := func(t *protocol.MonitorDeadTask) {
			at := now
			t.Status, t.HandledBy, t.HandledAt = to, &by, &at
			resp.Done++
		}
		if len(req.IDs) > 0 {
			for _, id := range req.IDs {
				if t := st.deadTask(id); t != nil && t.Status == protocol.MonitorDeadPending {
					handle(t)
				} else {
					resp.Skipped++ // 不是待处理的、不存在的都跳过
				}
			}
		} else {
			for _, t := range st.dead {
				if t.Queue == req.Queue && t.Status == protocol.MonitorDeadPending {
					handle(t)
				}
			}
		}
		for _, a := range st.alerts {
			if a.Kind != protocol.MonitorAlertDeadLetters || a.Status != protocol.MonitorAlertFiring {
				continue
			}
			if n := st.pendingDead(a.Subject); n > 0 {
				a.Title = monitorDeadTitle(a.Subject, n)
			} else {
				st.resolveAlert(a, now)
			}
		}
		reply(c, http.StatusOK, resp, nil)
	}
}

// monitorCheckDeadAction 校验 ids 和 queue 二选一、ids 最多 500 个且都是正整数。
func monitorCheckDeadAction(req protocol.MonitorDeadTaskActionRequest) *apiError {
	switch {
	case len(req.IDs) > 0 && req.Queue != "":
		return invalidRequest(map[string]any{"ids": "exclusive", "queue": "exclusive"})
	case len(req.IDs) == 0 && req.Queue == "":
		return invalidRequest(map[string]any{"ids": "required", "queue": "required"})
	case len(req.IDs) > 500:
		return badField("ids", "too_many")
	}
	for _, id := range req.IDs {
		if id <= 0 {
			return badField("ids", "invalid")
		}
	}
	return nil
}

func (st *monitorState) deadTask(id int64) *protocol.MonitorDeadTask {
	for _, t := range st.dead {
		if t.ID == id {
			return t
		}
	}
	return nil
}

// pendingDead 返回队列 queue 待处理的死信数；queue 为空时是全部队列。
func (st *monitorState) pendingDead(queue string) int64 {
	var n int64
	for _, t := range st.dead {
		if t.Status == protocol.MonitorDeadPending && (queue == "" || t.Queue == queue) {
			n++
		}
	}
	return n
}

// ---- 定时任务 ----

func (s *Server) monitorJobs(c *gin.Context, st *monitorState) {
	kind, status := c.Query("kind"), c.Query("status")
	switch status {
	case "", protocol.MonitorRunRunning, protocol.MonitorRunSucceeded, protocol.MonitorRunPartial, protocol.MonitorRunFailed:
	default:
		reply(c, 0, nil, badField("status", "invalid"))
		return
	}
	items := []protocol.MonitorJobRun{}
	for _, r := range st.runs {
		if (kind == "" || r.Kind == kind) && (status == "" || r.Status == status) {
			items = append(items, *r)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].StartedAt.After(items[j].StartedAt) })
	pg, next, e := page(c, items)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.MonitorJobListResponse{Items: pg, NextCursor: next}, nil)
}

func (s *Server) monitorSchedules(c *gin.Context, st *monitorState) {
	now := s.now()
	items := make([]protocol.MonitorJobSchedule, 0, len(monitorSchedules))
	for _, sc := range monitorSchedules {
		it := protocol.MonitorJobSchedule{Kind: sc.kind, Label: monitorJobLabels[sc.kind], Schedule: sc.text, Enabled: sc.enabled,
			LastRun: st.lastRun(sc.kind)}
		if sc.enabled && sc.daily {
			next := monitorT(monitorNextAt(now, sc.hh, sc.mm))
			it.NextRunAt = &next
		}
		items = append(items, it)
	}
	reply(c, http.StatusOK, protocol.MonitorJobScheduleListResponse{Items: items}, nil)
}

// lastRun 返回 kind 最近一次运行记录的副本，没有时为 nil。
func (st *monitorState) lastRun(kind string) *protocol.MonitorJobRun {
	var last *protocol.MonitorJobRun
	for _, r := range st.runs {
		if r.Kind == kind && (last == nil || r.StartedAt.After(last.StartedAt)) {
			last = r
		}
	}
	if last == nil {
		return nil
	}
	v := *last
	return &v
}

// addRun 记一条已结束的运行记录和它的“定时任务结束”事件。
func (st *monitorState) addRun(kind, trigger, status string, start time.Time, dur time.Duration,
	summary, errMsg string, stats map[string]any) {
	fin := monitorT(start.Add(dur))
	r := &protocol.MonitorJobRun{Kind: kind, Label: monitorJobLabels[kind], Trigger: trigger, Status: status,
		StartedAt: monitorT(start), FinishedAt: &fin, Summary: summary, Stats: stats, Error: errMsg}
	st.runs = append(st.runs, r)
	switch status {
	case protocol.MonitorRunFailed:
		st.addEvent(fin, protocol.MonitorEventJob, protocol.ToneBad, r.Label+"失败", errMsg)
	case protocol.MonitorRunPartial:
		st.addEvent(fin, protocol.MonitorEventJob, protocol.ToneWarn, r.Label+"部分完成", summary)
	default:
		st.addEvent(fin, protocol.MonitorEventJob, protocol.ToneOK, r.Label+"完成", summary)
	}
}

// ---- 全文搜索状态 ----

func (s *Server) monitorSearchStatus(c *gin.Context, st *monitorState) {
	indices := append([]protocol.MonitorSearchIndex{}, st.indices...)
	sort.Slice(indices, func(i, j int) bool { return indices[i].Name < indices[j].Name })
	reply(c, http.StatusOK, protocol.MonitorSearchStatus{
		Search:         st.searchSummary(),
		Indices:        indices,
		LastReconcile:  st.lastRun(protocol.MonitorJobSearchReconcile),
		ReconcileItems: append([]protocol.MonitorReconcileItem{}, st.reconcile...),
		LastReindex:    st.lastRun(protocol.MonitorJobSearchReindex),
	}, nil)
}

func (st *monitorState) searchSummary() protocol.MonitorSearch {
	sum := protocol.MonitorSearch{Health: protocol.MonitorESGreen}
	for _, ix := range st.indices {
		sum.IndexBytes += ix.Bytes
		sum.DocCount += ix.DocCount
	}
	return sum
}

// ---- 集群 ----

func (s *Server) monitorCluster(c *gin.Context, st *monitorState) {
	reply(c, http.StatusOK, st.cluster(s.now()), nil)
}

// cluster 由最近一次上报计算集群状态。接口桩没有 imctl，按每分钟都收到上报处理：collected_at 是当前的整分钟。
func (st *monitorState) cluster(now time.Time) protocol.MonitorCluster {
	r := st.report
	collected := monitorT(now.Truncate(time.Minute))
	drbd, quorum := r.DRBD, r.Quorum
	issues := monitorIssues(r)
	return protocol.MonitorCluster{
		Reported:        true,
		VIP:             r.VIP,
		Nodes:           append([]protocol.MonitorClusterNode{}, r.Nodes...),
		DRBD:            &drbd,
		Quorum:          &quorum,
		Redundant:       len(issues) == 0,
		Issues:          issues,
		SwitchoverReady: len(issues) == 0,
		CollectedAt:     &collected,
		Stale:           now.Sub(collected) > 3*time.Minute,
		Commands:        monitorClusterCommands,
	}
}

// monitorIssues 按 monitor.md「集群」的冗余条件列出失去冗余的原因；有冗余时为空。
func monitorIssues(r protocol.MonitorClusterReport) []string {
	issues := []string{}
	for _, n := range r.Nodes {
		who := "备机"
		if n.Role == protocol.MonitorNodePrimary {
			who = "主机"
		}
		switch n.Status {
		case protocol.MonitorNodeLocked:
			issues = append(issues, fmt.Sprintf("%s %s 等待解锁", who, n.Name))
		case protocol.MonitorNodeSyncing:
			issues = append(issues, fmt.Sprintf("%s %s 正在同步数据", who, n.Name))
		case protocol.MonitorNodeOffline:
			issues = append(issues, fmt.Sprintf("%s %s 离线", who, n.Name))
		}
	}
	if r.DRBD.Connection != "Connected" {
		issues = append(issues, "DRBD 未连接（"+r.DRBD.Connection+"）")
	} else if r.DRBD.LocalDisk != "UpToDate" || r.DRBD.PeerDisk != "UpToDate" {
		issues = append(issues, fmt.Sprintf("DRBD 数据未同步（本机 %s，对端 %s）", r.DRBD.LocalDisk, r.DRBD.PeerDisk))
	}
	if !r.Quorum.Reachable {
		issues = append(issues, "仲裁机 "+r.Quorum.Name+" 不可达")
	}
	return issues
}

// ---- 备份 ----

func (s *Server) monitorBackups(c *gin.Context, st *monitorState) {
	items := make([]protocol.MonitorBackup, 0, len(st.backups))
	for i := len(st.backups) - 1; i >= 0; i-- {
		b := *st.backups[i]
		b.LogTail = ""
		items = append(items, b)
	}
	pg, next, e := monitorPage(c, items, 20, 100)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	policy := st.report.Backup
	policy.Times = append([]string{}, policy.Times...)
	var nextRun *time.Time
	for _, hm := range policy.Times {
		var hh, mm int
		if _, err := fmt.Sscanf(hm, "%d:%d", &hh, &mm); err != nil {
			continue
		}
		if at := monitorT(monitorNextAt(s.now(), hh, mm)); nextRun == nil || at.Before(*nextRun) {
			nextRun = &at
		}
	}
	reply(c, http.StatusOK, protocol.MonitorBackupListResponse{
		Items: pg, NextCursor: next, Policy: &policy, NextRunAt: nextRun,
		RestoreGuide: monitor.RestoreGuide, Commands: monitor.BackupCommands,
	}, nil)
}

func (s *Server) monitorBackup(c *gin.Context, st *monitorState) {
	id, e := pathID(c, "backup_id")
	if e == nil {
		for _, b := range st.backups {
			if b.ID == id {
				reply(c, http.StatusOK, *b, nil)
				return
			}
		}
		e = notFoundMsg("备份记录不存在")
	}
	reply(c, 0, nil, e)
}

// ---- 参数与格式 ----

// monitorIntQuery 读整数查询参数；不传时为 def，不是整数时 invalid，不在 [lo, hi] 时 out_of_range。
func monitorIntQuery(c *gin.Context, name string, def, lo, hi int) (int, *apiError) {
	v := c.Query(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, badField(name, "invalid")
	}
	if n < lo || n > hi {
		return 0, badField(name, "out_of_range")
	}
	return n, nil
}

// monitorPage 同 core.go 的 page（游标格式也相同），但每页默认条数和上限由调用方给：备份列表默认 20、最大 100。
func monitorPage[T any](c *gin.Context, items []T, def, maxLimit int) ([]T, string, *apiError) {
	limit := def
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLimit {
			return nil, "", badField("limit", "out_of_range")
		}
		limit = n
	}
	start := 0
	if v := c.Query("cursor"); v != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(v, "c"))
		if err != nil || !strings.HasPrefix(v, "c") || n < 0 {
			return nil, "", badField("cursor", "invalid")
		}
		start = n
	}
	if start >= len(items) {
		return []T{}, "", nil
	}
	end := min(start+limit, len(items))
	next := ""
	if end < len(items) {
		next = "c" + strconv.Itoa(end)
	}
	return items[start:end], next, nil
}

// monitorZone 是服务器的本地时间（UTC+8）：定时任务、备份的计划时间和“今天”都按它算。
var monitorZone = time.FixedZone("UTC+8", 8*60*60)

// monitorT 把时间转成 UTC 并截到毫秒。
func monitorT(t time.Time) time.Time {
	return t.UTC().Truncate(time.Millisecond)
}

// monitorLocalAt 返回 t 所在的本地日往后 days 天的 hh:mm（UTC）。
func monitorLocalAt(t time.Time, days, hh, mm int) time.Time {
	l := t.In(monitorZone)
	return time.Date(l.Year(), l.Month(), l.Day()+days, hh, mm, 0, 0, monitorZone).UTC()
}

// monitorLastAt 返回不晚于 t 的最近一个本地 hh:mm。
func monitorLastAt(t time.Time, hh, mm int) time.Time {
	if at := monitorLocalAt(t, 0, hh, mm); !at.After(t) {
		return at
	}
	return monitorLocalAt(t, -1, hh, mm)
}

// monitorNextAt 返回晚于 t 的下一个本地 hh:mm。
func monitorNextAt(t time.Time, hh, mm int) time.Time {
	if at := monitorLocalAt(t, 0, hh, mm); at.After(t) {
		return at
	}
	return monitorLocalAt(t, 1, hh, mm)
}

// monitorBytes 把字节数写成“3.4 GB”这样的中文界面用的写法。
func monitorBytes(n int64) string {
	switch {
	case n >= 1<<40:
		return fmt.Sprintf("%.1f TB", float64(n)/(1<<40))
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	default:
		return fmt.Sprintf("%d MB", n>>20)
	}
}

// monitorDuration 把时长写成“28 分钟”“2 小时 5 分钟”“3 天”。
func monitorDuration(d time.Duration) string {
	m := int64(d / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%d 分钟", max(m, 1))
	case m < 24*60:
		return fmt.Sprintf("%d 小时 %d 分钟", m/60, m%60)
	default:
		return fmt.Sprintf("%d 天", m/(24*60))
	}
}
