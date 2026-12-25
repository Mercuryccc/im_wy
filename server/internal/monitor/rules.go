package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/health"
	"im/server/internal/protocol"
)

// 告警规则（docs/api/http/monitor.md「告警规则」）。备份、集群的几条在 opsrules.go，AI 的三条在 airules.go。

// 判断的界限。
const (
	diskWarn, diskBad = 80, 90 // 百分比
	certWarn, certBad = 30 * 24 * time.Hour, 7 * 24 * time.Hour
	// 服务器证书剩 30 天时自动续期，每小时检查一次；给它留出时间，续上的不告警。
	certRenewing = 2 * time.Hour
	backlogMax   = 10 * time.Minute
	searchLagMax = 5 * time.Minute
	cpuMax       = 85
	cpuChecks    = int(5 * time.Minute / refreshEvery)
)

func toneOf(warn, bad bool) string {
	switch {
	case bad:
		return protocol.ToneBad
	case warn:
		return protocol.ToneWarn
	}
	return ""
}

// evaluate 按刚采集的概览 v 判断各条规则。failing 是没采集到的几项（见 collect）。
func (s *Service) evaluate(ctx context.Context, v *protocol.MonitorOverview, failing map[string]bool, now time.Time) round {
	r := round{skip: map[alertKey]bool{}}
	add := func(c check) { r.checks = append(r.checks, c) }

	if len(v.Host.Disks) == 0 {
		r.skipAll(protocol.MonitorAlertDiskUsage)
	} else {
		for _, d := range v.Host.Disks {
			add(check{kind: protocol.MonitorAlertDiskUsage, subject: d.Mount, tone: toneOf(d.UsedPercent > diskWarn, d.UsedPercent > diskBad),
				title: fmt.Sprintf("磁盘 %s 已用 %.0f%%", d.Mount, d.UsedPercent), detail: "请清理到期数据或扩容；可以在“消息与文件设置”里开启保留期清理"})
		}
	}
	if v.Host.CPUCores == 0 {
		r.skipAll(protocol.MonitorAlertCPUHigh)
	} else {
		add(check{kind: protocol.MonitorAlertCPUHigh, subject: v.Host.Name, tone: toneOf(v.Host.CPUPercent > cpuMax, false), fire: cpuChecks, clear: 2,
			title: strings.TrimSpace(v.Host.Name+" CPU 使用率 ") + fmt.Sprintf(" %.0f%%", v.Host.CPUPercent), detail: "已经持续 5 分钟以上，请登录服务器看是哪个程序占用"})
	}
	for _, c := range v.Certs {
		left := c.NotAfter.Sub(now)
		warn := certWarn
		detail := "请联系运维更换"
		if c.Name == protocol.MonitorCertHTTPS {
			warn, detail = certWarn-certRenewing, "服务器证书会自动续期，到现在还没有续上，请查看 im-server 的日志"
		}
		title := fmt.Sprintf("%s还有 %d 天到期", c.Label, c.DaysLeft)
		if left <= 0 {
			title = c.Label + "已经过期"
		}
		add(check{kind: protocol.MonitorAlertCertExpiring, subject: c.Name, tone: toneOf(left < warn, left < certBad), title: title, detail: detail})
	}
	for _, p := range s.Health.Check(ctx).Results {
		add(check{kind: protocol.MonitorAlertHealthCheckFailed, subject: p.Name, tone: toneOf(false, p.Err != nil), fire: 3, clear: 2,
			title: healthNames[p.Name] + " 不可用", detail: "连续 3 次检查失败，请在服务器上查看这个容器是否在运行"})
	}
	s.queueChecks(&r, v, failing)
	s.opsChecks(ctx, &r, v, failing, now)
	s.aiChecks(ctx, &r, now)
	if s.Index != nil && v.Search.Health != protocol.MonitorESGreen {
		c := check{kind: protocol.MonitorAlertSearchNotGreen, tone: protocol.ToneBad, fire: 2, title: "搜索服务不可用", detail: "搜索暂时用不了，聊天不受影响；请在服务器上查看 Elasticsearch 是否在运行"}
		if v.Search.Health == protocol.MonitorESYellow {
			c.tone, c.title, c.detail = protocol.ToneWarn, "搜索服务不健康", "Elasticsearch 是 yellow：有分片没有分配，搜索仍能用；请查看它的日志和磁盘空间"
		}
		add(c)
	}
	if failing["搜索"] {
		r.skipAll(protocol.MonitorAlertSearchNotGreen)
	}
	broken, known, err := s.chainBroken(ctx)
	if s.note(ctx, "哈希链校验结果", err); !known { // 从来没校验过的本来也没有告警，保持原样就是没有
		r.skipAll(protocol.MonitorAlertAuditChainBroken)
	} else if broken != 0 {
		add(check{kind: protocol.MonitorAlertAuditChainBroken, tone: protocol.ToneBad, title: "操作日志的哈希链断裂",
			detail: fmt.Sprintf("从第 %d 条日志起对不上，可能有人改动过数据库；请到“操作日志”查看校验记录", broken)})
	}
	return r
}

var healthNames = map[string]string{health.MySQL: "MySQL", health.Redis: "Redis", health.RabbitMQ: "RabbitMQ"}

// queueChecks 判断死信、积压和搜索索引的延迟。RabbitMQ 或 Redis 停着、统计不了各队列时，死信和没投递出去的照样判断。
func (s *Service) queueChecks(r *round, v *protocol.MonitorOverview, failing map[string]bool) {
	late := func(seconds int64, limit time.Duration) string {
		return toneOf(time.Duration(seconds)*time.Second > limit, false)
	}
	if failing["死信"] {
		r.skipAll(protocol.MonitorAlertDeadLetters)
	}
	for _, q := range v.Queues {
		if q.Dead > 0 {
			r.checks = append(r.checks, check{kind: protocol.MonitorAlertDeadLetters, subject: q.Name, tone: protocol.ToneWarn,
				title: fmt.Sprintf("“%s”有 %d 个任务失败", q.Label, q.Dead), detail: "重试用完仍然失败；请在概览页查看原因，再重新投递或放弃"})
		}
		r.checks = append(r.checks, check{kind: protocol.MonitorAlertQueueBacklog, subject: q.Name, tone: late(q.OldestSeconds, backlogMax),
			title: fmt.Sprintf("“%s”积压 %d 分钟", q.Label, q.OldestSeconds/60), detail: fmt.Sprintf("还有 %d 个任务没有做完；请查看 im-worker 和它用到的服务是否在运行", q.Ready+q.Unacked)})
		r.skip[alertKey{protocol.MonitorAlertQueueBacklog, q.Name}] = failing["任务队列"]
	}
	r.checks = append(r.checks, check{kind: protocol.MonitorAlertQueueBacklog, subject: "outbox", tone: late(v.Outbox.OldestSeconds, backlogMax),
		title: fmt.Sprintf("后台任务 %d 分钟没有投递出去", v.Outbox.OldestSeconds/60), detail: fmt.Sprintf("还有 %d 个任务没有投递；请查看 RabbitMQ 是否在运行", v.Outbox.Pending)})
	r.skip[alertKey{protocol.MonitorAlertQueueBacklog, "outbox"}] = failing["outbox"]
	if s.Index != nil {
		c := check{kind: protocol.MonitorAlertSearchLag, tone: late(v.Search.LagSeconds, searchLagMax),
			title: fmt.Sprintf("搜索索引落后 %d 分钟", v.Search.LagSeconds/60), detail: "新的消息和文件暂时搜不到；请查看 im-worker 和 Elasticsearch 是否在运行"}
		r.checks = append(r.checks, c)
		// 统计不了各队列时，延迟只算了还没投递的：已经超过的照样告警，没超过的不知道，保持原样
		r.skip[alertKey{kind: c.kind}] = failing["任务队列"] && c.tone == ""
	}
}

// chainBroken 返回最近一次有结论的哈希链校验发现的第一处断裂的日志 ID，没有断裂为 0；一次有结论的都没有时 known 为 false。
// 没做成的没有结论，一直往前找；查出了断裂、只是锚点没写进去的算有结论。
func (s *Service) chainBroken(ctx context.Context) (id int64, known bool, err error) {
	const batch = 20
	for before := int64(math.MaxInt64); ; {
		runs, err := s.q.AuditVerifyResults(ctx, db.AuditVerifyResultsParams{Before: before, Limit: batch})
		if err != nil {
			return 0, false, err
		}
		for _, r := range runs {
			var st struct {
				BrokenAt int64 `json:"broken_at_id"`
			}
			if err := json.Unmarshal(r.Stats, &st); err != nil {
				return 0, false, err
			}
			if st.BrokenAt != 0 || r.Status == protocol.MonitorRunSucceeded {
				return st.BrokenAt, true, nil
			}
			before = r.ID
		}
		if len(runs) < batch {
			return 0, false, nil
		}
	}
}

const (
	leaseKey = "monitor:alerts:lease"
	leaseTTL = 3 * refreshEvery
)

// leading 报告告警是不是由本进程判断：主备切换时可能短时间有两个 im-server，只让拿到 Redis 里租约的那个做。
// Redis 停着时照样做，否则 Redis 停了就没有人告警。
func (s *Service) leading(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, s.partTimeout) // Redis 不回应时也要留出时间判断
	defer cancel()
	got, err := s.Redis.SetNX(ctx, leaseKey, s.owner, leaseTTL)
	if err != nil || got {
		return true
	}
	if v, ok, err := s.Redis.Get(ctx, leaseKey); err == nil && ok && v != s.owner {
		return false
	}
	if err := s.Redis.Set(ctx, leaseKey, s.owner, leaseTTL); err != nil {
		s.Log.WarnContext(ctx, "续告警的租约失败", "err", err)
	}
	return true
}

// alert 按刚采集的概览判断告警，并把正在告警的填进概览。
func (s *Service) alert(ctx context.Context, v *protocol.MonitorOverview, now time.Time) error {
	if s.leading(ctx) {
		if err := s.alerts.step(ctx, s.evaluate(ctx, v, s.failing, now), now); err != nil {
			return err
		}
		s.note(ctx, "告警通知", s.notify(ctx))
	} else {
		s.alerts = tracker{q: s.q} // 别的进程在做；轮到自己时从表里重新读
	}
	rows, err := s.q.FiringAlerts(ctx)
	for _, a := range rows {
		v.Alerts = append(v.Alerts, alertView(a))
	}
	return err
}

func alertView(a db.Alert) protocol.MonitorAlert {
	return protocol.MonitorAlert{ID: a.ID, Kind: a.Kind, Subject: a.Subject, Tone: a.Tone, Title: a.Title, Detail: a.Detail, Status: a.Status,
		FiredAt: a.FiredAt, LastSeenAt: a.LastSeenAt, ResolvedAt: timePtr(a.ResolvedAt)}
}
