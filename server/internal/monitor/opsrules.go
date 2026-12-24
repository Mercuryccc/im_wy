package monitor

import (
	"context"
	"strings"
	"time"

	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 按 imctl 的上报判断的告警（docs/api/http/monitor.md「告警规则」）：备份失败、收不到集群状态、失去冗余。
// 从没收到过上报的是没有装 imctl 的单机环境，不判断后两条。

const (
	backupLate    = 2 * time.Hour   // 计划时间过了这么久还没有成功的备份就告警
	backupGrace   = 5 * time.Minute // im-server 启动后等 imctl 补发备份记录的时间
	clusterReport = "cluster_report"
)

func (s *Service) opsChecks(ctx context.Context, r *round, v *protocol.MonitorOverview, failing map[string]bool, now time.Time) {
	row, err := s.loadCluster(ctx)
	if s.note(ctx, "集群的告警", err); err != nil {
		r.skip[alertKey{protocol.MonitorAlertHealthCheckFailed, clusterReport}] = true
		r.skipAll(protocol.MonitorAlertRedundancyLost)
		r.skipAll(protocol.MonitorAlertBackupFailed) // 不知道计划时间
		return
	}
	if row != nil {
		silent := now.Sub(row.received) > reportStale
		if silent && now.Sub(s.started) <= reportStale { // im-server 停着的时候收不到上报，刚启动时还不知道
			r.skip[alertKey{protocol.MonitorAlertHealthCheckFailed, clusterReport}] = true
		} else {
			r.checks = append(r.checks, check{kind: protocol.MonitorAlertHealthCheckFailed, subject: clusterReport, tone: toneOf(false, silent), clear: 2,
				title: "收不到集群状态", detail: "超过 3 分钟没有收到 imctl 的上报，不知道现在有没有冗余；请在主节点上执行 imctl status，查看定时上报是否在运行"})
		}
		if silent {
			r.skipAll(protocol.MonitorAlertRedundancyLost)
		} else if issues := clusterIssues(row.report.MonitorClusterReport); len(issues) > 0 {
			r.checks = append(r.checks, check{kind: protocol.MonitorAlertRedundancyLost, tone: protocol.ToneBad, title: "失去冗余，主机再出故障时服务会中断", detail: cut500(strings.Join(issues, "；"))})
		}
	}
	if failing["备份"] {
		r.skipAll(protocol.MonitorAlertBackupFailed)
		return
	}
	c := check{kind: protocol.MonitorAlertBackupFailed, tone: protocol.ToneBad}
	const fix = "处理后在主节点上执行 imctl backup；下一次备份成功后自动恢复"
	if b := v.LastBackup; b != nil && b.Status == protocol.MonitorBackupFailed {
		c.title, c.detail = backupKinds[b.Kind]+"失败", cut500(b.Error+"。"+fix)
		r.checks = append(r.checks, c)
		return
	}
	due := lastDue(row, now)
	if due.IsZero() {
		return
	}
	if now.Sub(s.started) < backupGrace { // 从备份恢复以后，那次备份的结果要等 imctl 补发
		r.skipAll(protocol.MonitorAlertBackupFailed)
		return
	}
	ok, err := s.q.BackupSucceededSince(ctx, due.UTC())
	if s.note(ctx, "备份的告警", err); err != nil {
		r.skipAll(protocol.MonitorAlertBackupFailed)
	} else if !ok {
		c.title, c.detail = "计划在 "+due.Format("01-02 15:04")+" 的备份没有完成", "过了 2 小时还没有成功的备份；请在主节点上查看 imctl 的日志。"+fix
		r.checks = append(r.checks, c)
	}
}

// lastDue 是已经过了 backupLate 的最近一次计划备份时间；没有计划，或者那时上报里还没有这个钟点的，返回零值。
func lastDue(row *clusterRow, now time.Time) (due time.Time) {
	if row == nil {
		return due
	}
	for _, hm := range row.report.Backup.Times {
		if at, ok := task.NextRun(task.Job{At: hm}, now.Add(-backupLate-24*time.Hour)); ok && at.After(row.report.BackupSince[hm]) && at.After(due) {
			due = at
		}
	}
	return due
}
