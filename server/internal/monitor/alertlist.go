package monitor

import (
	"context"
	"slices"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// Rules 是告警规则，condition 照抄 monitor.md「告警规则」的“条件”列：给管理员看的，用中文说法，不写字段名和英文状态。
// 有两级的规则 tone 取先触发的一级。
var Rules = []protocol.MonitorAlertRule{
	{Kind: protocol.MonitorAlertDiskUsage, Label: "磁盘空间", Condition: "任一挂载点使用超过 80%", Tone: protocol.ToneWarn,
		BadCondition: "超过 90%"},
	{Kind: protocol.MonitorAlertBackupFailed, Label: "备份失败",
		Condition: "最近一次备份失败；或计划时间过了 2 小时还没有成功的自动备份", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertCertExpiring, Label: "证书到期", Condition: "证书 30 天内到期", Tone: protocol.ToneWarn,
		BadCondition: "7 天内到期"},
	{Kind: protocol.MonitorAlertHealthCheckFailed, Label: "健康检查失败",
		Condition: "MySQL、Redis、RabbitMQ 任一连续 3 次检查失败；或超过 3 分钟没有收到集群状态", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertAuditChainBroken, Label: "操作日志哈希链断裂", Condition: "哈希链校验发现断裂", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertDeadLetters, Label: "失败的后台任务", Condition: "有后台任务重试用完仍然失败，还没有处理", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertQueueBacklog, Label: "任务队列积压",
		Condition: "任一队列里最早的任务等了超过 10 分钟，或有后台任务超过 10 分钟没有投递出去", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertSearchLag, Label: "搜索索引延迟", Condition: "搜索索引延迟超过 5 分钟", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertSearchNotGreen, Label: "搜索服务不健康", Condition: "Elasticsearch 连续 2 次检查不健康：有分片没有分配，搜索仍能用", Tone: protocol.ToneWarn,
		BadCondition: "有主分片不可用或连不上"},
	{Kind: protocol.MonitorAlertRedundancyLost, Label: "失去冗余",
		Condition: "备机没有运行、两台服务器的数据没有连上或没有同步完，或者仲裁机连不上", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertCPUHigh, Label: "CPU 使用率高", Condition: "主机 CPU 使用率超过 85%，持续 5 分钟", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertAIQueueBacklog, Label: "AI 排队过长", Condition: "AI 排队超过 20 人，持续 5 分钟", Tone: protocol.ToneWarn},
	{Kind: protocol.MonitorAlertAIProvidersDown, Label: "AI 模型不可用",
		Condition: "已配置模型的某项 AI 能力，首选和备选模型都不可用，或者内网模型不可用、只有开放了公网的部门还能用", Tone: protocol.ToneBad},
	{Kind: protocol.MonitorAlertAIKBBacklog, Label: "知识库索引积压",
		Condition: "知识库索引积压超过 10 分钟，按等得最久的文件算", Tone: protocol.ToneWarn},
}

// AlertRules 是全部规则和现在的收件人。
func (s *Service) AlertRules(ctx context.Context) (*protocol.MonitorAlertRuleListResponse, error) {
	users, err := s.q.AlertRecipients(ctx)
	if err != nil {
		return nil, err
	}
	resp := &protocol.MonitorAlertRuleListResponse{Items: Rules, Recipients: make([]protocol.UserRef, 0, len(users))}
	for _, u := range users {
		resp.Recipients = append(resp.Recipients, protocol.UserRef{ID: u.ID, DisplayName: u.DisplayName})
	}
	return resp, nil
}

// Alerts 是告警记录：正在告警的在前，然后按开始时间从新到旧。
func (s *Service) Alerts(ctx context.Context, q protocol.MonitorAlertListRequest) (*protocol.MonitorAlertListResponse, error) {
	if !slices.Contains([]string{"", protocol.MonitorAlertFiring, protocol.MonitorAlertResolved}, q.Status) {
		return nil, invalid("status", "invalid")
	}
	if q.Kind != "" && !slices.ContainsFunc(Rules, func(r protocol.MonitorAlertRule) bool { return r.Kind == q.Kind }) {
		return nil, invalid("kind", "invalid")
	}
	from, limit, err := window(q.Cursor, q.Limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.PageAlerts(ctx, db.PageAlertsParams{Kind: q.Kind, Status: q.Status, Past: from.Past, CursorAt: from.time(), CursorID: from.ID, Limit: int32(limit) + 1}) //nolint:gosec // 不超过 pageMax
	if err != nil {
		return nil, err
	}
	resp := &protocol.MonitorAlertListResponse{Items: []protocol.MonitorAlert{}}
	rows, resp.NextCursor = cut(rows, limit, func(a db.Alert) position {
		p := after(a.FiredAt, a.ID)
		p.Past = a.Status == protocol.MonitorAlertResolved
		return p
	})
	for _, a := range rows {
		resp.Items = append(resp.Items, alertView(a))
	}
	return resp, nil
}

// alertEvents 是告警的开始和恢复，用在最近事件里。
func (s *Service) alertEvents(ctx context.Context, since time.Time, limit int) ([]protocol.MonitorEvent, error) {
	fired, err := s.q.AlertsFiredSince(ctx, db.AlertsFiredSinceParams{FiredAt: since, Limit: int32(limit)}) //nolint:gosec // 不超过 pageMax
	if err != nil {
		return nil, err
	}
	resolved, err := s.q.AlertsResolvedSince(ctx, db.AlertsResolvedSinceParams{ResolvedAt: nullTime(since), Limit: int32(limit)}) //nolint:gosec // 同上
	if err != nil {
		return nil, err
	}
	out := make([]protocol.MonitorEvent, 0, len(fired)+len(resolved))
	for _, a := range fired {
		out = append(out, protocol.MonitorEvent{At: a.FiredAt, Source: protocol.MonitorEventAlert, Tone: a.Tone, Title: a.Title, Detail: a.Detail})
	}
	for _, a := range resolved {
		out = append(out, protocol.MonitorEvent{At: a.ResolvedAt.Time, Source: protocol.MonitorEventAlert, Tone: protocol.ToneOK, Title: resolvedTitle(a)})
	}
	return out, nil
}
