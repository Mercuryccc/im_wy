package monitor

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 集群状态（docs/api/http/monitor.md「集群」）：主节点上的 imctl 每分钟上报一次，只存最新的一份；是否有冗余在读的时候算。

const (
	reportStale = 3 * time.Minute // 超过这么久没收到上报就是过期
	eventsKeep  = 30 * 24 * time.Hour
	nodesMax    = 2
)

// clusterCommands 是集群页上的命令提示，只读展示。
var clusterCommands = []protocol.MonitorCommandHint{
	{Label: "查看集群状态", Command: "imctl status"},
	{Label: "计划内主备切换", Command: "imctl switchover", Note: "服务中断约 1–2 分钟，客户端自动重连"},
	{Label: "解锁重启后的服务器", Command: "imctl unlock"},
}

// storedReport 是存进表里的上报。
type storedReport struct {
	protocol.MonitorClusterReport
	// BackupSince 是每个备份钟点第一次出现在上报里的时间，在它以前的不算漏做；以前存下的没有这一项。
	BackupSince map[string]time.Time `json:"backup_since,omitempty"`
}

// parseReport 解析存下来的上报；first 是第一次收到上报的时间。
func parseReport(raw json.RawMessage, first time.Time) (r storedReport, err error) {
	if err := json.Unmarshal(raw, &r); err != nil {
		return r, fmt.Errorf("集群状态：%w", err)
	}
	if r.Backup.Times == nil { // imctl 没有配置自动备份
		r.Backup.Times = []string{}
	}
	if r.BackupSince == nil {
		r.BackupSince = map[string]time.Time{}
		for _, hm := range r.Backup.Times {
			r.BackupSince[hm] = first
		}
	}
	return r, nil
}

// clusterRow 是读出来的上报。
type clusterRow struct {
	report   storedReport
	received time.Time // 最近一次收到上报
}

// loadCluster 读最近一次上报，从没收到过时返回 nil。
func (s *Service) loadCluster(ctx context.Context) (*clusterRow, error) {
	r, err := s.q.ClusterStatus(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	report, err := parseReport(r.Report, r.FirstAt)
	if err != nil {
		return nil, err
	}
	return &clusterRow{report: report, received: r.ReceivedAt}, nil
}

// view 是后台看到的集群状态；c 为 nil 表示从没收到过上报。
func (c *clusterRow) view(now time.Time) protocol.MonitorCluster {
	v := protocol.MonitorCluster{Nodes: []protocol.MonitorClusterNode{}, Issues: []string{}, Commands: clusterCommands}
	if c == nil {
		return v
	}
	r := c.report
	v.Reported, v.VIP, v.Nodes, v.DRBD, v.Quorum, v.CollectedAt = true, r.VIP, r.Nodes, &r.DRBD, &r.Quorum, &r.CollectedAt
	v.Issues = clusterIssues(r.MonitorClusterReport)
	v.Redundant = len(v.Issues) == 0
	v.SwitchoverReady = v.Redundant
	v.Stale = now.Sub(c.received) > reportStale
	return v
}

// clusterIssues 列出失去冗余的原因，有冗余时为空。
func clusterIssues(r protocol.MonitorClusterReport) []string {
	issues := []string{}
	if len(r.Nodes) < nodesMax {
		issues = append(issues, "集群里只有一台服务器")
	}
	for _, n := range r.Nodes {
		if n.Status != protocol.MonitorNodeRunning {
			issues = append(issues, nodeLabel(n)+" "+nodeStatus[n.Status])
		}
	}
	if d := r.DRBD; d.Connection != "Connected" {
		issues = append(issues, "两台服务器的数据同步没有连上（DRBD "+orUnknown(d.Connection)+"）")
	} else if d.LocalDisk != "UpToDate" || d.PeerDisk != "UpToDate" {
		issues = append(issues, fmt.Sprintf("两台服务器的数据还不一致（DRBD 本机 %s，对端 %s）", orUnknown(d.LocalDisk), orUnknown(d.PeerDisk)))
	}
	if !r.Quorum.Reachable {
		issues = append(issues, "仲裁机 "+orUnknown(r.Quorum.Name)+" 连不上")
	}
	return issues
}

func orUnknown(s string) string {
	if s == "" {
		return "未知"
	}
	return s
}

var nodeStatus = map[string]string{protocol.MonitorNodeRunning: "运行中", protocol.MonitorNodeLocked: "等待解锁",
	protocol.MonitorNodeSyncing: "正在同步数据", protocol.MonitorNodeOffline: "离线"}

var nodeRole = map[string]string{protocol.MonitorNodePrimary: "主机", protocol.MonitorNodeStandby: "备机", protocol.MonitorNodeUnknown: "服务器"}

func nodeLabel(n protocol.MonitorClusterNode) string { return nodeRole[n.Role] + " " + n.Name }

// cluster 把集群状态填进概览。主机名以上报的为准，没收到过上报才用 HostName；这次没读到时沿用上一次的：
// 告警按主机名区分，名字一变，还在持续的 CPU 告警会被当成已经恢复。
func (s *Service) cluster(ctx context.Context, v *protocol.MonitorOverview, now time.Time) error {
	row, err := s.loadCluster(ctx)
	v.Cluster = row.view(now)
	if err == nil {
		s.reporter = s.HostName
		if row != nil {
			s.reporter = row.report.Reporter
		}
	}
	v.Host.Name = cmp.Or(s.reporter, s.HostName)
	return err
}

// Cluster 是集群状态。
func (s *Service) Cluster(ctx context.Context) (*protocol.MonitorCluster, error) {
	row, err := s.loadCluster(ctx)
	if err != nil {
		return nil, err
	}
	v := row.view(s.Now())
	return &v, nil
}

// ReportCluster 保存 imctl 上报的集群状态，节点的角色或状态有变化时记进最近事件。
func (s *Service) ReportCluster(ctx context.Context, r protocol.MonitorClusterReport) error {
	if err := checkReport(r); err != nil {
		return err
	}
	now := s.Now().UTC()
	return s.inTx(ctx, func(q *db.Queries) error {
		var old storedReport
		prev, err := q.LockClusterStatus(ctx)
		if err == nil {
			old, err = parseReport(prev.Report, prev.FirstAt)
		} else if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		if err != nil {
			return err
		}
		next := storedReport{MonitorClusterReport: r, BackupSince: map[string]time.Time{}}
		for _, hm := range r.Backup.Times {
			next.BackupSince[hm] = now
			if since, ok := old.BackupSince[hm]; ok {
				next.BackupSince[hm] = since
			}
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if err := q.SaveClusterStatus(ctx, db.SaveClusterStatusParams{Report: raw, Now: now}); err != nil {
			return err
		}
		for _, ev := range nodeChanges(old.MonitorClusterReport, r) {
			if _, err := q.InsertMonitorEvent(ctx, db.InsertMonitorEventParams{At: now, Source: protocol.MonitorEventCluster, Tone: ev.Tone, Title: ev.Title}); err != nil {
				return err
			}
		}
		return nil
	})
}

// inTx 在一个事务里做 fn。
func (s *Service) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(s.q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}

// nodeChanges 是两次上报之间角色或状态有变化的节点；第一次上报、换了主机名的没有可比的。
func nodeChanges(old, now protocol.MonitorClusterReport) []protocol.MonitorEvent {
	var out []protocol.MonitorEvent
	for _, n := range now.Nodes {
		i := slices.IndexFunc(old.Nodes, func(o protocol.MonitorClusterNode) bool { return o.Name == n.Name })
		if i < 0 || (old.Nodes[i].Role == n.Role && old.Nodes[i].Status == n.Status) {
			continue
		}
		ev := protocol.MonitorEvent{Tone: protocol.ToneOK, Title: nodeLabel(n) + " " + nodeStatus[n.Status]}
		if n.Role != old.Nodes[i].Role && n.Role != protocol.MonitorNodeUnknown {
			ev.Title = fmt.Sprintf("%s 成为%s，%s", n.Name, nodeRole[n.Role], nodeStatus[n.Status])
		}
		switch n.Status {
		case protocol.MonitorNodeOffline:
			ev.Tone = protocol.ToneBad
		case protocol.MonitorNodeLocked, protocol.MonitorNodeSyncing:
			ev.Tone = protocol.ToneWarn
		}
		out = append(out, ev)
	}
	return out
}

// checkReport 检查上报的内容；长度限制保证拼出来的标题写得进表里。
func checkReport(r protocol.MonitorClusterReport) error {
	c := checker{}
	c.text("reporter", r.Reporter, 1, 64)
	c.text("vip", r.VIP, 0, 64)
	c.ok("nodes", len(r.Nodes) >= 1 && len(r.Nodes) <= nodesMax && (len(r.Nodes) == 1 || r.Nodes[0].Name != r.Nodes[1].Name))
	for _, n := range r.Nodes {
		c.text("nodes.name", n.Name, 1, 64)
		c.text("nodes.addr", n.Addr, 0, 64)
		c.text("nodes.version", n.Version, 0, 64)
		c.ok("nodes.role", nodeRole[n.Role] != "")
		c.ok("nodes.status", nodeStatus[n.Status] != "")
	}
	c.text("drbd.connection", r.DRBD.Connection, 0, 32)
	c.text("drbd.local_disk", r.DRBD.LocalDisk, 0, 32)
	c.text("drbd.peer_disk", r.DRBD.PeerDisk, 0, 32)
	c.text("quorum.name", r.Quorum.Name, 0, 64)
	c.text("quorum.addr", r.Quorum.Addr, 0, 64)
	c.ok("backup.times", len(r.Backup.Times) <= 24)
	for _, hm := range r.Backup.Times {
		_, err := time.Parse("15:04", hm)
		c.ok("backup.times", err == nil && len(hm) == 5)
	}
	c.ok("backup.keep", r.Backup.Keep >= 0)
	c.text("backup.target", r.Backup.Target, 0, 200)
	c.ok("collected_at", !r.CollectedAt.IsZero())
	return c.err
}

// checker 逐项检查请求的字段，err 是第一个不对的。
type checker struct{ err error }

func (c *checker) ok(field string, ok bool) {
	if c.err == nil && !ok {
		c.err = invalid(field, "invalid")
	}
}

// text 检查 v 的字数在 [lo, hi] 里。
func (c *checker) text(field, v string, lo, hi int) {
	n := utf8.RuneCountInString(v)
	c.ok(field, n >= lo && n <= hi)
}

// CleanupEvents 每天删除过期的最近事件，由 im-worker 的调度器执行。
func CleanupEvents(conn *sql.DB) task.Cleanup {
	return func(ctx context.Context, now time.Time) (int64, error) {
		return db.New(conn).DeleteMonitorEventsBefore(ctx, now.Add(-eventsKeep))
	}
}

// storedEvents 是记在表里的最近事件。
func (s *Service) storedEvents(ctx context.Context, since time.Time, limit int) ([]protocol.MonitorEvent, error) {
	rows, err := s.q.MonitorEventsSince(ctx, db.MonitorEventsSinceParams{At: since, Limit: int32(limit)}) //nolint:gosec // 不超过 pageMax
	if err != nil {
		return nil, err
	}
	out := make([]protocol.MonitorEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, protocol.MonitorEvent{At: r.At, Source: r.Source, Tone: r.Tone, Title: r.Title, Detail: r.Detail})
	}
	return out, nil
}
