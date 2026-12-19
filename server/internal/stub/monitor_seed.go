package stub

// 运行监控接口桩（monitor.go）的示例数据：两台服务器 server-a、server-b 和仲裁机 qdevice，约 200 人的单位。
// 时间都从接口桩启动时往前推；计划时间按服务器本地时间（UTC+8）。

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"im/server/internal/protocol"
	"im/server/internal/version"
)

// 各任务队列；dead 在查询时按死信计算。除 im.search.index 外，队列名是接口桩自拟的。
var monitorQueues = []protocol.MonitorQueue{
	{Name: "im.search.index", Label: "搜索索引", Unacked: 1, Consumers: 2},
	{Name: "im.file.preview", Label: "文件预览转换", Consumers: 2},
	{Name: "im.ai.kb_index", Label: "知识库索引", Consumers: 1},
}

// 告警规则，condition 照抄 monitor.md「告警规则」的“条件”列；有两级的规则 tone 取先触发的一级。
var monitorAlertRules = []protocol.MonitorAlertRule{
	{Kind: protocol.MonitorAlertDiskUsage, Label: "磁盘空间", Condition: "任一挂载点使用超过 80%", Tone: protocol.ToneWarn,
		BadCondition: "超过 90%"},
	{Kind: protocol.MonitorAlertBackupFailed, Label: "备份失败",
		Condition: "最近一次备份失败；或计划时间过了 2 小时还没有成功的自动备份", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertCertExpiring, Label: "证书到期", Condition: "证书 30 天内到期", Tone: protocol.ToneWarn,
		BadCondition: "7 天内到期"},
	{Kind: protocol.MonitorAlertHealthCheckFailed, Label: "健康检查失败",
		Condition: "MySQL、Redis、RabbitMQ 任一连续 3 次检查失败；或超过 3 分钟没收到 imctl 的集群状态", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertAuditChainBroken, Label: "操作日志哈希链断裂", Condition: "哈希链校验发现断裂", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertDeadLetters, Label: "死信", Condition: "有待处理的死信", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertQueueBacklog, Label: "任务队列积压",
		Condition: "任一队列最早的等待任务超过 10 分钟，或 outbox 最早的未投递事件超过 10 分钟", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertSearchLag, Label: "搜索索引延迟", Condition: "搜索索引延迟超过 5 分钟", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertSearchNotGreen, Label: "搜索服务不健康", Condition: "Elasticsearch 不是 green，连续 2 次检查", Tone: protocol.ToneWarn,
		BadCondition: "red 或连不上"},
	{Kind: protocol.MonitorAlertRedundancyLost, Label: "失去冗余",
		Condition: "imctl 上报：备机不是 running、DRBD 没连上或任一边不是 UpToDate、仲裁不可达", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertCPUHigh, Label: "CPU 使用率高", Condition: "主节点 CPU 使用率（host.cpu_percent）超过 85%，持续 5 分钟", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertAIQueueBacklog, Label: "AI 排队过长", Condition: "AI 排队超过 20 人（排队的请求数 queue_len），持续 5 分钟", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertAIProvidersDown, Label: "AI 模型不可用",
		Condition: "已配置模型的某项 AI 能力，首选和备选模型都不可用（提问会返回 ai_unavailable，reason 为 provider_down）", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertAIKBBacklog, Label: "知识库索引积压",
		Condition: "知识库索引积压超过 10 分钟：积压里最早一个文件入队超过 10 分钟（oldest_pending_at）", Tone: protocol.ToneWarn},
}

var monitorJobLabels = map[string]string{
	protocol.MonitorJobRetention:       "保留期清理",
	protocol.MonitorJobBlobGC:          "回收没有引用的 blob",
	protocol.MonitorJobSearchReconcile: "搜索索引对账",
	protocol.MonitorJobSearchReindex:   "搜索索引重建",
	protocol.MonitorJobAuditVerify:     "操作日志哈希链校验与每日锚定",
}

// monitorSchedule 是本模块负责的一个定时任务的计划。
type monitorSchedule struct {
	kind    string
	text    string
	daily   bool // 每天 hh:mm 运行；false 表示不定时
	hh, mm  int
	enabled bool
}

// 保留期默认不清理（admin.md「消息与文件设置」），接口桩不读那里的设置，retention 总是未开启。
var monitorSchedules = []monitorSchedule{
	{kind: protocol.MonitorJobRetention, text: "每天 01:00", daily: true, hh: 1},
	{kind: protocol.MonitorJobBlobGC, text: "每天 03:30", daily: true, hh: 3, mm: 30, enabled: true},
	{kind: protocol.MonitorJobSearchReconcile, text: "每天 04:00", daily: true, hh: 4, enabled: true},
	{kind: protocol.MonitorJobSearchReindex, text: "不定时，由 imctl search reindex 触发", enabled: true},
	{kind: protocol.MonitorJobAuditVerify, text: "每天 04:30", daily: true, hh: 4, mm: 30, enabled: true},
}

var monitorClusterCommands = []protocol.MonitorCommandHint{
	{Label: "查看集群状态", Command: "imctl status"},
	{Label: "计划内主备切换", Command: "imctl switchover", Note: "服务中断约 1–2 分钟，客户端自动重连"},
	{Label: "解锁重启后的服务器", Command: "imctl unlock"},
}

var monitorBackupCommands = []protocol.MonitorCommandHint{
	{Label: "立即备份", Command: "imctl backup"},
	{Label: "从备份恢复", Command: "imctl restore <snapshot_id>", Note: "会丢失快照之后的数据，先看恢复说明"},
	{Label: "升级", Command: "imctl upgrade <离线包>", Note: "升级前自动完整备份"},
	{Label: "回滚到上一版本", Command: "imctl rollback"},
}

const monitorRestoreGuide = `## 从备份恢复

恢复只能在主节点上用 imctl 执行，网页上不能恢复。

1. 在备份记录里选定要恢复的那次成功备份，记下它的快照 ID（snapshot_id）。
2. 登录主节点，执行 ` + "`imctl restore <snapshot_id>`" + `，按提示输入恢复密钥；没有恢复密钥无法恢复。
3. 恢复前 imctl 会自动对当前数据做一次“恢复前”备份，恢复出了问题可以用它回到恢复前的状态。
4. 恢复完成后执行 ` + "`imctl search reindex`" + ` 重建搜索索引；重建期间搜索可能不全。

注意：恢复会丢失快照之后的全部数据（消息、文件、设置和操作日志），快照之后的备份记录也会消失，由 imctl 补登本次恢复和恢复前备份的记录。`

// 示例单位逐小时的在线人数峰值和消息数，下标是本地时间的钟点。
var (
	monitorWorkUsers    = [24]int64{6, 5, 5, 4, 4, 5, 9, 38, 121, 146, 151, 148, 97, 118, 143, 149, 145, 131, 62, 28, 19, 15, 11, 8}
	monitorWorkMsgs     = [24]int64{2, 0, 0, 0, 0, 1, 4, 61, 388, 512, 547, 463, 152, 301, 498, 532, 471, 345, 96, 31, 18, 12, 7, 3}
	monitorWeekendUsers = [24]int64{5, 4, 4, 4, 4, 4, 5, 8, 14, 18, 20, 19, 15, 16, 18, 17, 15, 12, 10, 9, 8, 7, 6, 5}
	monitorWeekendMsgs  = [24]int64{0, 0, 0, 0, 0, 0, 0, 3, 21, 38, 44, 35, 12, 18, 31, 29, 22, 14, 6, 4, 2, 1, 1, 0}
)

// monitorSeed 装入示例数据：集群、备份、搜索索引、定时任务、死信、证书，以及由它们产生的告警和最近事件。
func monitorSeed(s *Server) {
	st := modState[monitorState](s, monitorModule)
	now := s.now().UTC().Truncate(time.Minute)
	st.seedCluster(now)
	st.seedBackups(now)
	st.seedIndices(now)
	st.seedJobs(now)
	st.seedDead(s, now)
	st.seedCerts(now)

	st.addAlert(protocol.MonitorAlertCPUHigh, "server-a", protocol.ToneWarn, "server-a CPU 使用率 91%",
		"持续 5 分钟超过 85%；看看是否有导入、重建索引等耗时操作，长期偏高需要扩容",
		monitorLocalAt(now, -9, 10, 5), monitorLocalAt(now, -9, 10, 26))
	st.addAlert(protocol.MonitorAlertSearchLag, "", protocol.ToneWarn, "搜索索引延迟 7 分钟",
		"检查 Elasticsearch 和搜索索引队列；新消息暂时搜不到，聊天不受影响",
		monitorLocalAt(now, -4, 15, 10), monitorLocalAt(now, -4, 15, 22))

	// 告警 ID 按开始时间从 41 起编号。
	sort.SliceStable(st.alerts, func(i, j int) bool { return st.alerts[i].FiredAt.Before(st.alerts[j].FiredAt) })
	for i, a := range st.alerts {
		a.ID = int64(41 + i)
	}
}

// seedCluster：两台服务器都在运行、DRBD 已同步、仲裁可达。备机 server-b 今天早上因系统更新重启过，解锁后恢复冗余。
func (st *monitorState) seedCluster(now time.Time) {
	reboot := monitorLastAt(now.Add(-time.Hour), 6, 12)
	bootA, bootB := monitorT(monitorLocalAt(now, -22, 8, 10)), monitorT(reboot)
	free := int64(3_298_534_883_328)
	st.report = protocol.MonitorClusterReport{
		Reporter: "server-a",
		VIP:      "10.10.1.100",
		Nodes: []protocol.MonitorClusterNode{
			{Name: "server-a", Addr: "10.10.1.11", Role: protocol.MonitorNodePrimary, Status: protocol.MonitorNodeRunning,
				ContainersUp: 7, ContainersTotal: 7, FencingReady: true, BootedAt: &bootA, Version: version.Version},
			{Name: "server-b", Addr: "10.10.1.12", Role: protocol.MonitorNodeStandby, Status: protocol.MonitorNodeRunning,
				ContainersUp: 0, ContainersTotal: 7, FencingReady: true, BootedAt: &bootB, Version: version.Version},
		},
		DRBD:        protocol.MonitorDRBD{Connection: "Connected", LocalDisk: "UpToDate", PeerDisk: "UpToDate"},
		Quorum:      protocol.MonitorQuorum{Name: "qdevice", Addr: "10.10.1.13", Reachable: true},
		Backup:      protocol.MonitorBackupPolicy{Times: []string{"02:00"}, Keep: 7, Target: "备份主机 10.10.1.50", TargetFreeBytes: &free},
		CollectedAt: monitorT(now),
	}
	st.addEvent(reboot, protocol.MonitorEventCluster, protocol.ToneWarn, "备机 server-b 重启，等待解锁",
		"因系统更新重启；在 server-b 上执行 imctl unlock 解锁")
	st.addAlert(protocol.MonitorAlertRedundancyLost, "", protocol.ToneBad, "失去冗余：备机 server-b 等待解锁",
		"在 server-b 上执行 imctl unlock；解锁并同步完成前不能做计划内切换", reboot.Add(time.Minute), reboot.Add(28*time.Minute))
	st.addEvent(reboot.Add(25*time.Minute), protocol.MonitorEventOps, protocol.ToneInfo, "server-b 已解锁",
		"在 server-b 上执行 imctl unlock（系统账号 opsadmin）")
	st.addEvent(reboot.Add(27*time.Minute), protocol.MonitorEventCluster, protocol.ToneOK, "备机 server-b 同步完成，恢复冗余",
		"DRBD 已连接，两边都是 UpToDate")
}

// seedBackups：最近 10 天每天 02:00 的自动备份（3 天前那次因空间不足失败），以及 6 天前升级前的备份。
func (st *monitorState) seedBackups(now time.Time) {
	target := st.report.Backup.Target
	last := monitorLastAt(now.Add(-30*time.Minute), 2, 0)
	total := int64(2_290_000_000_000)
	var failedAt time.Time
	add := func(kind string, start time.Time, dur time.Duration, added int64, failed bool) {
		fin := monitorT(start.Add(dur))
		b := &protocol.MonitorBackup{Kind: kind, Host: "server-a", CreatedAt: monitorT(start), StartedAt: monitorT(start), FinishedAt: &fin}
		title := "每日自动备份"
		if kind == protocol.MonitorBackupPreUpgrade {
			title = "升级前备份"
		}
		if failed {
			b.Status, b.Progress, b.Phase, b.Error = protocol.MonitorBackupFailed, 47, "写入文件", "备份目标空间不足"
			failedAt = fin
			st.addEvent(fin, protocol.MonitorEventBackup, protocol.ToneBad, title+"失败", "备份目标空间不足；清理备份主机的空间后在服务器上执行 imctl backup")
		} else {
			total += added
			b.Status, b.Progress, b.AddedBytes, b.TotalBytes, b.Verified = protocol.MonitorBackupSucceeded, 100, added, total, true
			b.SnapshotID = fmt.Sprintf("%08x", start.Unix()/60*2654435761&0xffffffff)
			st.addEvent(fin, protocol.MonitorEventBackup, protocol.ToneOK, title+"完成",
				"新增 "+monitorBytes(added)+"，已校验，已复制到"+target)
			if !failedAt.IsZero() {
				st.addAlert(protocol.MonitorAlertBackupFailed, "", protocol.ToneBad, "自动备份失败：备份目标空间不足",
					"清理备份主机的空间或更换备份目标后，在服务器上执行 imctl backup；下一次备份成功后自动恢复", failedAt, fin)
				failedAt = time.Time{}
			}
		}
		b.LogTail = monitorBackupLog(b, target)
		st.backups = append(st.backups, b)
	}
	for i := 9; i >= 0; i-- {
		start := last.AddDate(0, 0, -i).Add(2 * time.Second)
		if i == 3 {
			add(protocol.MonitorBackupScheduled, start, 9*time.Minute+12*time.Second, 0, true)
			continue
		}
		add(protocol.MonitorBackupScheduled, start, 21*time.Minute+time.Duration(i*17)*time.Second,
			3_300_000_000+int64(i*7919%600)*1_000_000, false)
		if i == 6 {
			up := monitorLocalAt(last, -6, 20, 30)
			add(protocol.MonitorBackupPreUpgrade, up, 8*time.Minute+40*time.Second, 431_000_000, false)
			st.addEvent(up.Add(11*time.Minute), protocol.MonitorEventOps, protocol.ToneInfo, "升级 1.0.2 → 1.0.3",
				"在 server-a 上执行 imctl upgrade（系统账号 opsadmin），升级前已自动完整备份")
		}
	}
	// 备份 ID 按创建时间编号，最新的一次是 88。
	for i, b := range st.backups {
		b.ID = int64(88 - len(st.backups) + 1 + i)
	}
}

// monitorBackupLog 生成示例的 imctl 日志（本地时间）。
func monitorBackupLog(b *protocol.MonitorBackup, target string) string {
	ts := func(t time.Time) string { return t.In(monitorZone).Format("2006-01-02 15:04:05") }
	start, fin := b.StartedAt, *b.FinishedAt
	lines := []string{
		ts(start) + " 开始备份（" + b.Kind + "，" + b.Host + "）",
		ts(start.Add(time.Second)) + " 导出数据库：mysqlsh util.dumpInstance",
		ts(start.Add(4*time.Minute+31*time.Second)) + " 数据库导出完成",
		ts(start.Add(4*time.Minute+32*time.Second)) + " restic backup /data → " + target,
	}
	if b.Status == protocol.MonitorBackupFailed {
		lines = append(lines, ts(fin)+" 写入失败：备份目标空间不足", ts(fin)+" 备份失败，之前的快照不受影响")
	} else {
		lines = append(lines,
			ts(fin.Add(-100*time.Second))+" 快照 "+b.SnapshotID+" 已保存，新增 "+monitorBytes(b.AddedBytes),
			ts(fin.Add(-99*time.Second))+" 校验：restic check --read-data-subset=1%",
			ts(fin)+" 校验通过；保留最近 7 份快照")
	}
	return strings.Join(lines, "\n")
}

// seedIndices：最近 12 个月的消息索引 im-msg-YYYY.MM（别名 im-msg），20 天前重建过一次的那个月带 -r1 后缀。
func (st *monitorState) seedIndices(now time.Time) {
	l := now.In(monitorZone)
	reindexed := now.AddDate(0, 0, -20).In(monitorZone)
	for i := 11; i >= 0; i-- {
		m := time.Date(l.Year(), l.Month()-time.Month(i), 1, 0, 0, 0, 0, monitorZone)
		name := fmt.Sprintf("im-msg-%04d.%02d", m.Year(), int(m.Month()))
		if m.Year() == reindexed.Year() && m.Month() == reindexed.Month() {
			name += "-r1"
		}
		docs := 231_000 + int64(i*7919%17_000)
		if i == 0 {
			docs = docs * int64(l.Day()) / 31
		}
		st.indices = append(st.indices, protocol.MonitorSearchIndex{Name: name, Alias: "im-msg", Health: protocol.MonitorESGreen,
			DocCount: docs, Bytes: docs * 1480})
	}
}

// seedJobs：最近 14 天每天的 blob 回收、搜索对账、哈希链校验，2 天前系统管理员手动校验一次哈希链，20 天前用 imctl 重建过一个索引。
// 5 天前的 blob 回收失败；2 天前的对账补写了缺失的文档。最近一次对账的逐索引结果与它的 stats 一致。
func (st *monitorState) seedJobs(now time.Time) {
	for _, ix := range st.indices {
		if strings.HasSuffix(ix.Name, "-r1") {
			start := monitorLocalAt(now, -20, 22, 10)
			st.addRun(protocol.MonitorJobSearchReindex, protocol.MonitorTriggerImctl, protocol.MonitorRunSucceeded, start,
				2*time.Hour+14*time.Minute, fmt.Sprintf("重建 %s，写入 %d 条，已切换别名", ix.Name, ix.DocCount), "",
				map[string]any{"new_index": ix.Name, "docs_indexed": ix.DocCount})
		}
	}
	toID := int64(182_000)
	for d := 13; d >= 0; d-- {
		if start := monitorLocalAt(now, -d, 3, 30); start.Add(2 * time.Minute).Before(now) {
			if d == 5 {
				st.addRun(protocol.MonitorJobBlobGC, protocol.MonitorTriggerSchedule, protocol.MonitorRunFailed, start, 10*time.Minute,
					"读取 /data/blobs 超时", "读取 /data/blobs 超时，次日继续", map[string]any{"blobs_deleted": 0, "bytes_freed": 0})
			} else {
				n := int64(20 + d*13%40)
				st.addRun(protocol.MonitorJobBlobGC, protocol.MonitorTriggerSchedule, protocol.MonitorRunSucceeded, start, 2*time.Minute,
					fmt.Sprintf("删除 %d 个 blob，释放 %s", n, monitorBytes(n*11_000_000)), "",
					map[string]any{"blobs_deleted": n, "bytes_freed": n * 11_000_000})
			}
		}
		if start := monitorLocalAt(now, -d, 4, 0); start.Add(6 * time.Minute).Before(now) {
			var missing, extra int64
			switch d {
			case 2:
				missing, extra = 12, 3
			case 0, 1:
				missing = 3
			}
			summary := fmt.Sprintf("检查 %d 个索引，全部一致", len(st.indices))
			if missing+extra > 0 {
				summary = fmt.Sprintf("检查 %d 个索引，补写 %d 条、删除 %d 条", len(st.indices), missing, extra)
			}
			st.addRun(protocol.MonitorJobSearchReconcile, protocol.MonitorTriggerSchedule, protocol.MonitorRunSucceeded, start, 6*time.Minute,
				summary, "", map[string]any{"indices_checked": len(st.indices), "missing": missing, "extra": extra,
					"repaired": missing + extra, "reindex_needed": 0})
			st.reconcile = monitorReconcileItems(st.indices, missing, extra)
		}
		if start := monitorLocalAt(now, -d, 4, 30); start.Add(time.Minute).Before(now) {
			toID += 640 + int64(d*37%200)
			st.addRun(protocol.MonitorJobAuditVerify, protocol.MonitorTriggerSchedule, protocol.MonitorRunSucceeded, start, time.Minute,
				fmt.Sprintf("校验 %d 条，哈希链完整", toID), "", map[string]any{"from_id": 1, "to_id": toID, "checked": toID})
		}
		if d == 2 {
			start := monitorLocalAt(now, -2, 15, 20)
			st.addRun(protocol.MonitorJobAuditVerify, protocol.MonitorTriggerManual, protocol.MonitorRunSucceeded, start, time.Minute,
				fmt.Sprintf("校验 %d 条，哈希链完整", toID+212), "", map[string]any{"from_id": 1, "to_id": toID + 212, "checked": toID + 212})
		}
	}
	sort.SliceStable(st.runs, func(i, j int) bool { return st.runs[i].StartedAt.Before(st.runs[j].StartedAt) })
	for i, r := range st.runs {
		r.ID = int64(1001 + i)
	}
}

// monitorReconcileItems 是一次对账的逐索引结果：缺失和多余的都算在最新的月索引上。
func monitorReconcileItems(indices []protocol.MonitorSearchIndex, missing, extra int64) []protocol.MonitorReconcileItem {
	items := make([]protocol.MonitorReconcileItem, 0, len(indices))
	for i, ix := range indices {
		it := protocol.MonitorReconcileItem{Index: ix.Name, MySQLCount: ix.DocCount, ESCount: ix.DocCount, Action: protocol.MonitorReconcileOK}
		if i == len(indices)-1 && missing+extra > 0 {
			it.ESCount, it.Missing, it.Extra, it.Action = ix.DocCount-missing+extra, missing, extra, protocol.MonitorReconcileRepaired
		}
		items = append(items, it)
	}
	return items
}

// seedDead：搜索索引队列有 2 条、文件预览队列有 1 条待处理的死信（正在告警）；另有 1 条已放弃、1 条已重新投递（告警已恢复）。
func (st *monitorState) seedDead(s *Server, now time.Time) {
	const retry = 36*time.Minute + 10*time.Second // 按 10 秒、1 分钟、5 分钟、30 分钟重试之后进入死信
	add := func(id int64, queue, kind, summary, errMsg string, first time.Time) *protocol.MonitorDeadTask {
		t := &protocol.MonitorDeadTask{ID: id, Queue: queue, TaskKind: kind, Summary: summary, Attempts: 5, LastError: errMsg,
			FirstFailedAt: monitorT(first), DeadAt: monitorT(first.Add(retry)), Status: protocol.MonitorDeadPending}
		st.dead = append(st.dead, t)
		return t
	}
	handled := func(t *protocol.MonitorDeadTask, status string, at time.Time) {
		by, at := s.userRef(9), monitorT(at)
		t.Status, t.HandledBy, t.HandledAt = status, &by, &at
	}
	esBusy := "Elasticsearch 返回 429：es_rejected_execution_exception（写入队列已满）"
	t305 := add(305, "im.search.index", "search.index_message", "消息 2048:77", "连接 Elasticsearch 超时（10 秒）", now.Add(-6*24*time.Hour-2*time.Hour))
	handled(t305, protocol.MonitorDeadRequeued, t305.DeadAt.Add(5*time.Hour))
	t304 := add(304, "im.ai.kb_index", "ai.kb_index", "文件 5201", "抽取正文失败：PDF 没有文本层", now.Add(-3*24*time.Hour))
	handled(t304, protocol.MonitorDeadDiscarded, now.Add(-2*24*time.Hour))
	add(303, "im.file.preview", "file.preview", "文件 5200", "Gotenberg 转换超时（120 秒）", now.Add(-26*time.Hour))
	add(301, "im.search.index", "search.index_message", "消息 1024:342", esBusy, now.Add(-3*time.Hour-12*time.Minute))
	add(302, "im.search.index", "search.index_message", "消息 1101:11", esBusy, now.Add(-3*time.Hour-11*time.Minute))

	detail := "在后台“死信”里查看失败原因，修复后重新投递或放弃"
	for _, t := range st.dead {
		if t.Status != protocol.MonitorDeadPending {
			st.addAlert(protocol.MonitorAlertDeadLetters, t.Queue, protocol.ToneWarn, monitorDeadTitle(t.Queue), detail, t.DeadAt, *t.HandledAt)
		}
	}
	for _, q := range monitorQueues {
		var first time.Time
		for _, t := range st.dead {
			if t.Queue == q.Name && t.Status == protocol.MonitorDeadPending && (first.IsZero() || t.DeadAt.Before(first)) {
				first = t.DeadAt
			}
		}
		if !first.IsZero() {
			st.addAlert(protocol.MonitorAlertDeadLetters, q.Name, protocol.ToneWarn, monitorDeadTitle(q.Name), detail, first, time.Time{})
		}
	}
}

func monitorDeadTitle(queue string) string {
	for _, q := range monitorQueues {
		if q.Name == queue {
			return q.Label + "队列有待处理的死信"
		}
	}
	return "队列 " + queue + " 有待处理的死信"
}

// seedCerts：三张证书都还早到期。
func (st *monitorState) seedCerts(now time.Time) {
	day := func(days int) time.Time { return now.Truncate(24*time.Hour).AddDate(0, 0, days) }
	st.certs = []protocol.MonitorCert{
		{Name: protocol.MonitorCertHTTPS, Label: "服务器 HTTPS 证书", Subject: "CN=im.corp.local", NotAfter: day(343)},
		{Name: protocol.MonitorCertRootCA, Label: "内网根证书", Subject: "CN=本单位内网根证书", NotAfter: day(3285)},
		{Name: protocol.MonitorCertDeviceCA, Label: "终端证书 CA", Subject: "CN=本单位终端证书 CA", NotAfter: day(1460)},
	}
}
