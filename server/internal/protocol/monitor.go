package protocol

import "time"

// 就绪检查、运行概览、告警、后台任务与死信、保留期清理、全文搜索状态、集群与备份（后台只读），
// 以及给 imctl 回写用的运维接口（/api/v1/ops）。规则和示例见 docs/api/http/monitor.md。
// 本模块没有新增错误码；后台不提供任何触发运维操作的接口。模型服务指标见 ai.go 的 AIMetrics，不在本文件。

// event.push 的 kind：保留期清理的截止时间，终端删除更早的本地缓存。
const EventRetention = "retention"

// MonitorRetentionEvent 是 event.push 里 kind 为 retention 的 d。
// 某一类没有开启清理时对应字段为 null，终端不删除这一类缓存。
type MonitorRetentionEvent struct {
	// Kind 固定为 retention。
	Kind string `json:"kind"`
	// MessagesBefore 是消息的截止时间：created_at 早于它的消息已在服务端删除。
	MessagesBefore *time.Time `json:"messages_before"`
	// FilesBefore 是聊天文件的截止时间：上传时间早于它的聊天文件已在服务端删除；文件库文件和公告附件不受影响。
	FilesBefore *time.Time `json:"files_before"`
}

// ---------------------------------------------------------------------------
// 健康与就绪
// ---------------------------------------------------------------------------

// 就绪状态（MonitorReadyResponse.Status、MonitorHealthResponse.Status）。
const (
	MonitorReady    = "ready"     // 能处理请求：MySQL、Redis、RabbitMQ 都可用
	MonitorNotReady = "not_ready" // 有必需的依赖不可用
)

// 依赖组件的状态（MonitorComponent.Status）。
const (
	MonitorComponentOK       = "ok"       // 正常
	MonitorComponentDegraded = "degraded" // 能用但不健康，例如 Elasticsearch 为 yellow
	MonitorComponentDown     = "down"     // 不可用
)

// MonitorReadyResponse 是 GET /readyz 的响应；不带任何内部细节。
type MonitorReadyResponse struct {
	// Status 是 ready 或 not_ready。
	Status string `json:"status"`
}

// MonitorComponent 是一个依赖组件的检查结果。
type MonitorComponent struct {
	// Name 是组件：mysql、redis、rabbitmq、elasticsearch、data_disk。
	Name string `json:"name"`
	// Status 是 ok、degraded、down。
	Status string `json:"status"`
	// Required 为 true 表示计入就绪检查（mysql、redis、rabbitmq）。
	Required bool `json:"required"`
	// LatencyMs 是本次检查的耗时，毫秒。
	LatencyMs int `json:"latency_ms"`
	// Msg 是不正常时的说明，不含密码、地址以外的内部细节。
	Msg string `json:"msg,omitempty"`
}

// MonitorHealthResponse 是 GET /api/v1/ops/health 的响应：逐项的健康检查。
type MonitorHealthResponse struct {
	// Status 是 ready 或 not_ready，与 /readyz 一致。
	Status string `json:"status"`
	// Version 是服务端版本。
	Version string `json:"version"`
	// Components 是各组件的检查结果。
	Components []MonitorComponent `json:"components"`
	// CheckedAt 是检查时间。
	CheckedAt time.Time `json:"checked_at"`
}

// ---------------------------------------------------------------------------
// 运行概览
// ---------------------------------------------------------------------------

// MonitorCount 是按某个维度分组的计数。
type MonitorCount struct {
	// Key 是分组的取值，例如账号来源 import、终端类型 windows。
	Key string `json:"key"`
	// Count 是数量。
	Count int64 `json:"count"`
}

// MonitorAccounts 是账号数量。
type MonitorAccounts struct {
	// Total 是未禁用的账号数。
	Total int64 `json:"total"`
	// BySource 是未禁用账号按来源分组：builtin、manual、import、register。
	BySource []MonitorCount `json:"by_source"`
	// NotActivated 是待激活（从未登录）的账号数。
	NotActivated int64 `json:"not_activated"`
	// Disabled 是已禁用的账号数。
	Disabled int64 `json:"disabled"`
}

// MonitorOnline 是当前在线情况。
type MonitorOnline struct {
	// Users 是在线人数。
	Users int64 `json:"users"`
	// Devices 是在线终端数。
	Devices int64 `json:"devices"`
	// ByPlatform 是在线终端按类型分组：windows、web、android、harmony。
	ByPlatform []MonitorCount `json:"by_platform"`
	// PeakUsersToday 是今天的在线人数峰值（按 5 分钟采样）。
	PeakUsersToday int64 `json:"peak_users_today"`
}

// MonitorMessages 是消息量。
type MonitorMessages struct {
	// Today 是今天 0 点以来写入的消息数（不含 system 消息）。
	Today int64 `json:"today"`
	// PerMinute 是最近 5 分钟平均每分钟写入的消息数。
	PerMinute float64 `json:"per_minute"`
}

// MonitorDisk 是一个挂载点的磁盘用量。
type MonitorDisk struct {
	// Mount 是挂载点，例如 /data。
	Mount string `json:"mount"`
	// UsedBytes 是已用字节数。
	UsedBytes int64 `json:"used_bytes"`
	// TotalBytes 是总字节数。
	TotalBytes int64 `json:"total_bytes"`
	// UsedPercent 是已用百分比，0–100，保留一位小数。
	UsedPercent float64 `json:"used_percent"`
}

// MonitorHost 是当前主机（主节点）的资源用量。
type MonitorHost struct {
	// Name 是主机名，例如 server-a。
	Name string `json:"name"`
	// CPUPercent 是最近 1 分钟的 CPU 使用率，0–100。
	CPUPercent float64 `json:"cpu_percent"`
	// CPUCores 是 CPU 核数。
	CPUCores int `json:"cpu_cores"`
	// MemUsedBytes 是已用内存字节数（不含缓存）。
	MemUsedBytes int64 `json:"mem_used_bytes"`
	// MemTotalBytes 是总内存字节数。
	MemTotalBytes int64 `json:"mem_total_bytes"`
	// Disks 是各挂载点，至少有 /data。
	Disks []MonitorDisk `json:"disks"`
}

// MonitorStore 是 MySQL 或 Redis 的状态。
type MonitorStore struct {
	// Status 是 ok、degraded、down。
	Status string `json:"status"`
	// UsedBytes 是占用：MySQL 为数据和索引的总字节数，Redis 为 used_memory。
	UsedBytes int64 `json:"used_bytes"`
	// MaxBytes 是上限：Redis 为 maxmemory；MySQL 不出现。
	MaxBytes int64 `json:"max_bytes,omitempty"`
}

// Elasticsearch 集群健康（MonitorSearch.Health、MonitorSearchIndex.Health）。
const (
	MonitorESGreen       = "green"       // 正常
	MonitorESYellow      = "yellow"      // 有副本分片没分配（单节点部署把副本数设为 0，正常时是 green）
	MonitorESRed         = "red"         // 有主分片不可用
	MonitorESUnavailable = "unavailable" // 连不上
)

// MonitorSearch 是全文搜索的状态。
type MonitorSearch struct {
	// Health 是 green、yellow、red、unavailable。
	Health string `json:"health"`
	// IndexBytes 是全部索引的磁盘占用字节数。
	IndexBytes int64 `json:"index_bytes"`
	// DocCount 是全部索引的文档数。
	DocCount int64 `json:"doc_count"`
	// LagSeconds 是索引延迟：最早一条还没写进索引的变更（含文件的正文）距今的秒数，没有积压为 0。
	LagSeconds int64 `json:"lag_seconds"`
}

// MonitorOutbox 是 outbox 表里还没投递到 RabbitMQ 的事件。
type MonitorOutbox struct {
	// Pending 是未投递的事件数。
	Pending int64 `json:"pending"`
	// OldestSeconds 是最早一条未投递事件距今的秒数，没有为 0。
	OldestSeconds int64 `json:"oldest_seconds"`
}

// MonitorQueue 是一个 RabbitMQ 任务队列。
type MonitorQueue struct {
	// Name 是队列名，例如 im.search.index。
	Name string `json:"name"`
	// Label 是中文名，例如“搜索索引”。
	Label string `json:"label"`
	// Ready 是等待消费的任务数。
	Ready int64 `json:"ready"`
	// Unacked 是已取走、还没确认的任务数。
	Unacked int64 `json:"unacked"`
	// Retrying 是在重试等待队列里的任务数。
	Retrying int64 `json:"retrying"`
	// Consumers 是消费者数。
	Consumers int `json:"consumers"`
	// OldestSeconds 是最早一条等待中的任务距今的秒数，没有为 0。
	OldestSeconds int64 `json:"oldest_seconds"`
	// Dead 是本队列在死信里、还没处理的任务数。
	Dead int64 `json:"dead"`
}

// 证书（MonitorCert.Name）。
const (
	MonitorCertHTTPS    = "https"     // 服务器 HTTPS 证书
	MonitorCertRootCA   = "root_ca"   // 内网根证书
	MonitorCertDeviceCA = "device_ca" // 签发终端证书的 CA（降级模式用）
)

// MonitorCert 是一张证书的到期情况。
type MonitorCert struct {
	// Name 是证书：https、root_ca、device_ca。
	Name string `json:"name"`
	// Label 是中文名。
	Label string `json:"label"`
	// Subject 是证书主题。
	Subject string `json:"subject"`
	// NotAfter 是到期时间。
	NotAfter time.Time `json:"not_after"`
	// DaysLeft 是剩余天数，向下取整；已过期为负数。
	DaysLeft int `json:"days_left"`
}

// MonitorTodos 是后台概览上的待处理数量。
type MonitorTodos struct {
	// PendingRegistrations 是待审核的注册申请数。
	PendingRegistrations int64 `json:"pending_registrations"`
	// LockedUsers 是当前锁定的账号数。
	LockedUsers int64 `json:"locked_users"`
	// OutdatedDevices 是客户端版本低于当前发布版本的在线终端数。
	OutdatedDevices int64 `json:"outdated_devices"`
	// DeadTasks 是还没处理的死信任务数。
	DeadTasks int64 `json:"dead_tasks"`
}

// MonitorOverview 是 GET /api/v1/admin/monitor/overview 和 GET /api/v1/ops/metrics 的响应。
type MonitorOverview struct {
	// GeneratedAt 是数据的生成时间；服务端每 30 秒刷新一次缓存。
	GeneratedAt time.Time `json:"generated_at"`
	// Version 是服务端版本。
	Version string `json:"version"`
	// Accounts 是账号数量。
	Accounts MonitorAccounts `json:"accounts"`
	// Online 是在线情况。
	Online MonitorOnline `json:"online"`
	// Messages 是消息量。
	Messages MonitorMessages `json:"messages"`
	// Host 是主节点的资源用量。
	Host MonitorHost `json:"host"`
	// MySQL 是数据库状态和大小。
	MySQL MonitorStore `json:"mysql"`
	// Redis 是 Redis 状态和内存。
	Redis MonitorStore `json:"redis"`
	// Search 是全文搜索状态。
	Search MonitorSearch `json:"search"`
	// Outbox 是未投递的事件。
	Outbox MonitorOutbox `json:"outbox"`
	// Queues 是各任务队列。
	Queues []MonitorQueue `json:"queues"`
	// LastBackup 是最近一次已结束的备份，从没备份过为 null。
	LastBackup *MonitorBackup `json:"last_backup"`
	// Certs 是各证书的到期情况。
	Certs []MonitorCert `json:"certs"`
	// Cluster 是集群状态。
	Cluster MonitorCluster `json:"cluster"`
	// Alerts 是正在告警的项目。
	Alerts []MonitorAlert `json:"alerts"`
	// Todos 是待处理数量。
	Todos MonitorTodos `json:"todos"`
}

// MonitorOnlineHistoryRequest 是 GET /api/v1/admin/monitor/online-history 的查询参数。
type MonitorOnlineHistoryRequest struct {
	// Hours 是最近几小时，默认 24，最大 168。
	Hours int `json:"hours,omitempty" form:"hours"`
}

// MonitorOnlinePoint 是一个小时的统计。
type MonitorOnlinePoint struct {
	// At 是这一小时的开始时间。
	At time.Time `json:"at"`
	// PeakUsers 是这一小时的在线人数峰值。
	PeakUsers int64 `json:"peak_users"`
	// PeakDevices 是这一小时的在线终端数峰值。
	PeakDevices int64 `json:"peak_devices"`
	// Messages 是这一小时写入的消息数。
	Messages int64 `json:"messages"`
}

// MonitorOnlineHistoryResponse 是在线人数和消息量的逐小时曲线，按时间从早到晚。
type MonitorOnlineHistoryResponse struct {
	// Items 是每小时一项，没有数据的小时也列出（数值为 0）。
	Items []MonitorOnlinePoint `json:"items"`
}

// 事件来源（MonitorEvent.Source）。
const (
	MonitorEventAlert   = "alert"   // 告警开始或恢复
	MonitorEventBackup  = "backup"  // 备份结束
	MonitorEventCluster = "cluster" // 主备切换、节点上下线等集群事件
	MonitorEventJob     = "job"     // 定时任务结束
	MonitorEventOps     = "ops"     // imctl 的升级、回滚、恢复等运维操作
)

// MonitorEvent 是后台概览“最近事件”里的一条。
type MonitorEvent struct {
	// At 是发生时间。
	At time.Time `json:"at"`
	// Source 是来源：alert、backup、cluster、job、ops。
	Source string `json:"source"`
	// Tone 是显示色调：ok、info、warn、bad。
	Tone string `json:"tone"`
	// Title 是一句话标题，例如“自动备份完成”。
	Title string `json:"title"`
	// Detail 是补充说明，可空。
	Detail string `json:"detail,omitempty"`
}

// MonitorEventListRequest 是 GET /api/v1/admin/monitor/events 的查询参数。
type MonitorEventListRequest struct {
	// Days 是最近几天，默认 7，最大 30。
	Days int `json:"days,omitempty" form:"days"`
	// Limit 是最多几条，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// MonitorEventListResponse 是最近事件，按时间从新到旧。
type MonitorEventListResponse struct {
	// Items 是事件。
	Items []MonitorEvent `json:"items"`
}

// ---------------------------------------------------------------------------
// 告警
// ---------------------------------------------------------------------------

// 告警类型（MonitorAlert.Kind、MonitorAlertRule.Kind）。
const (
	MonitorAlertDiskUsage         = "disk_usage"          // 磁盘使用超过 80%
	MonitorAlertBackupFailed      = "backup_failed"       // 备份失败
	MonitorAlertCertExpiring      = "cert_expiring"       // 证书 30 天内到期
	MonitorAlertHealthCheckFailed = "health_check_failed" // 健康检查失败
	MonitorAlertAuditChainBroken  = "audit_chain_broken"  // 操作日志哈希链断裂
	MonitorAlertDeadLetters       = "dead_letters"        // 有死信
	MonitorAlertQueueBacklog      = "queue_backlog"       // 队列积压超过 10 分钟
	MonitorAlertSearchLag         = "search_lag"          // 搜索索引延迟超过 5 分钟
	MonitorAlertSearchNotGreen    = "search_not_green"    // Elasticsearch 不是 green
	MonitorAlertRedundancyLost    = "redundancy_lost"     // 失去冗余：备机不在、DRBD 没同步或仲裁不可达
	MonitorAlertCPUHigh           = "cpu_high"            // 主节点 CPU 超过 85%，持续 5 分钟
	MonitorAlertAIQueueBacklog    = "ai_queue_backlog"    // AI 排队超过 20 人，持续 5 分钟
	MonitorAlertAIProvidersDown   = "ai_providers_down"   // 某项 AI 能力的首选和备选模型都不可用
	MonitorAlertAIKBBacklog       = "ai_kb_backlog"       // 知识库索引积压超过 10 分钟
)

// 告警状态（MonitorAlert.Status）。
const (
	MonitorAlertFiring   = "firing"   // 正在告警
	MonitorAlertResolved = "resolved" // 已恢复
)

// MonitorAlert 是一次告警：从条件成立到恢复为一条。
type MonitorAlert struct {
	// ID 是告警 ID。
	ID int64 `json:"id"`
	// Kind 是告警类型。
	Kind string `json:"kind"`
	// Subject 是同类告警里的具体对象，例如 /data、https、im.search.index、mysql；没有时为空。
	Subject string `json:"subject,omitempty"`
	// Tone 是严重程度：warn 或 bad。
	Tone string `json:"tone"`
	// Title 是一句话标题，例如“磁盘 /data 已用 83%”。
	Title string `json:"title"`
	// Detail 是说明和处理建议。
	Detail string `json:"detail"`
	// Status 是 firing 或 resolved。
	Status string `json:"status"`
	// FiredAt 是开始告警的时间。
	FiredAt time.Time `json:"fired_at"`
	// LastSeenAt 是最近一次检查仍然成立的时间。
	LastSeenAt time.Time `json:"last_seen_at"`
	// ResolvedAt 是恢复时间，未恢复为 null。
	ResolvedAt *time.Time `json:"resolved_at"`
}

// MonitorAlertListRequest 是 GET /api/v1/admin/alerts 的查询参数。
type MonitorAlertListRequest struct {
	// Status 是 firing 或 resolved；不传表示全部。
	Status string `json:"status,omitempty" form:"status"`
	// Kind 是按告警类型筛选。
	Kind string `json:"kind,omitempty" form:"kind"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// MonitorAlertListResponse 是告警列表：正在告警的在前，然后按开始时间从新到旧。
type MonitorAlertListResponse struct {
	// Items 是本页告警。
	Items []MonitorAlert `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// MonitorAlertRule 是一条告警规则（V1 固定，不能在后台修改）。
type MonitorAlertRule struct {
	// Kind 是告警类型。
	Kind string `json:"kind"`
	// Label 是中文名，例如“磁盘空间”。
	Label string `json:"label"`
	// Condition 是触发条件的中文说明，例如“任一挂载点使用超过 80%”。
	Condition string `json:"condition"`
	// Tone 是触发时的严重程度：warn 或 bad。
	Tone string `json:"tone"`
	// BadCondition 只在分两级的规则里出现：从 warn 升为 bad 的条件，例如“超过 90%”。
	BadCondition string `json:"bad_condition,omitempty"`
}

// MonitorAlertRuleListResponse 是 GET /api/v1/admin/alert-rules 的响应。
type MonitorAlertRuleListResponse struct {
	// Items 是全部规则。
	Items []MonitorAlertRule `json:"items"`
	// Recipients 是接收告警的人（全部系统管理员），由“系统通知”发送。
	Recipients []UserRef `json:"recipients"`
}

// ---------------------------------------------------------------------------
// 死信
// ---------------------------------------------------------------------------

// 死信状态（MonitorDeadTask.Status）。
const (
	MonitorDeadPending   = "pending"   // 待处理
	MonitorDeadRequeued  = "requeued"  // 已重新投递
	MonitorDeadDiscarded = "discarded" // 已放弃
)

// MonitorDeadTask 是一条重试用尽、进了死信的任务。
type MonitorDeadTask struct {
	// ID 是死信记录 ID。
	ID int64 `json:"id"`
	// Queue 是原队列名。
	Queue string `json:"queue"`
	// TaskKind 是任务类型，例如 search.index_message、file.preview、ai.kb_index。
	TaskKind string `json:"task_kind"`
	// Summary 是任务对象的说明，只含 ID，例如“消息 2048:5531”；不含消息正文和文件名。
	Summary string `json:"summary"`
	// Attempts 是已经尝试的次数。
	Attempts int `json:"attempts"`
	// LastError 是最后一次失败的原因（截断到 500 字）。
	LastError string `json:"last_error"`
	// FirstFailedAt 是第一次失败的时间。
	FirstFailedAt time.Time `json:"first_failed_at"`
	// DeadAt 是进入死信的时间。
	DeadAt time.Time `json:"dead_at"`
	// Status 是 pending、requeued、discarded。
	Status string `json:"status"`
	// HandledBy 是处理人，未处理为 null。
	HandledBy *UserRef `json:"handled_by"`
	// HandledAt 是处理时间，未处理为 null。
	HandledAt *time.Time `json:"handled_at"`
}

// MonitorDeadTaskListRequest 是 GET /api/v1/admin/dead-tasks 的查询参数。
type MonitorDeadTaskListRequest struct {
	// Status 是按状态筛选，默认 pending。
	Status string `json:"status,omitempty" form:"status"`
	// Queue 是按队列筛选。
	Queue string `json:"queue,omitempty" form:"queue"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// MonitorDeadTaskListResponse 是死信列表，按进入死信的时间从新到旧。
type MonitorDeadTaskListResponse struct {
	// Items 是本页死信。
	Items []MonitorDeadTask `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
	// PendingByQueue 是各队列待处理的死信数。
	PendingByQueue []MonitorCount `json:"pending_by_queue"`
}

// MonitorDeadTaskActionRequest 是重新投递和放弃死信的请求；ids 和 queue 二选一。
type MonitorDeadTaskActionRequest struct {
	// IDs 是要处理的死信，最多 500 个。
	IDs []int64 `json:"ids,omitempty"`
	// Queue 是处理这个队列全部待处理的死信。
	Queue string `json:"queue,omitempty"`
}

// MonitorDeadTaskActionResponse 是处理结果。
type MonitorDeadTaskActionResponse struct {
	// Done 是本次处理的条数。
	Done int `json:"done"`
	// Skipped 是不是 pending、跳过的条数。
	Skipped int `json:"skipped"`
}

// ---------------------------------------------------------------------------
// 定时任务
// ---------------------------------------------------------------------------

// 本模块负责的定时任务类型（MonitorJobRun.Kind）；其他模块的定时任务各自登记，见 monitor.md。
const (
	MonitorJobRetention       = "retention"        // 保留期清理，每天 01:00
	MonitorJobBlobGC          = "blob_gc"          // 回收没有引用的 blob（宽限 24 小时）
	MonitorJobSearchReconcile = "search_reconcile" // 搜索索引对账
	MonitorJobSearchReindex   = "search_reindex"   // 搜索索引重建（imctl search reindex）
	MonitorJobAuditVerify     = "audit_verify"     // 操作日志哈希链校验与每日锚定
	MonitorJobAIKBRebuild     = "ai_kb_rebuild"    // AI 知识库全量重建，后台手动发起
)

// 任务的触发方式（MonitorJobRun.Trigger）。
const (
	MonitorTriggerSchedule = "schedule" // 定时
	MonitorTriggerManual   = "manual"   // 后台手动，例如系统管理员立即校验哈希链
	MonitorTriggerImctl    = "imctl"    // 服务器上的 imctl 命令
)

// 任务运行状态（MonitorJobRun.Status）。
const (
	MonitorRunRunning   = "running"   // 运行中
	MonitorRunSucceeded = "succeeded" // 成功
	MonitorRunPartial   = "partial"   // 部分成功，有对象处理失败，下次继续
	MonitorRunFailed    = "failed"    // 失败
)

// MonitorJobRun 是定时任务的一次运行。
type MonitorJobRun struct {
	// ID 是运行记录 ID。
	ID int64 `json:"id"`
	// Kind 是任务类型。
	Kind string `json:"kind"`
	// Label 是中文名，例如“保留期清理”。
	Label string `json:"label"`
	// Trigger 是触发方式：schedule、manual、imctl。
	Trigger string `json:"trigger"`
	// Status 是 running、succeeded、partial、failed。
	Status string `json:"status"`
	// StartedAt 是开始时间。
	StartedAt time.Time `json:"started_at"`
	// FinishedAt 是结束时间，运行中为 null。
	FinishedAt *time.Time `json:"finished_at"`
	// Progress 是进度百分比 0–100，只在能估算进度的任务运行中出现。
	Progress *int `json:"progress,omitempty"`
	// Summary 是一句话结果，例如“删除消息 12,031 条、文件 418 个”。
	Summary string `json:"summary"`
	// Stats 是各项数字，键随任务类型不同，见 monitor.md「定时任务」。
	Stats map[string]any `json:"stats,omitempty" tstype:"{ [key: string]: unknown }"`
	// Error 是失败原因。
	Error string `json:"error,omitempty"`
}

// MonitorJobListRequest 是 GET /api/v1/admin/jobs 的查询参数。
type MonitorJobListRequest struct {
	// Kind 是按任务类型筛选。
	Kind string `json:"kind,omitempty" form:"kind"`
	// Status 是按状态筛选。
	Status string `json:"status,omitempty" form:"status"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// MonitorJobListResponse 是任务运行记录，按开始时间从新到旧。
type MonitorJobListResponse struct {
	// Items 是本页记录。
	Items []MonitorJobRun `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// MonitorJobSchedule 是一个定时任务的计划和最近一次运行。
type MonitorJobSchedule struct {
	// Kind 是任务类型。
	Kind string `json:"kind"`
	// Label 是中文名。
	Label string `json:"label"`
	// Schedule 是计划的中文说明，例如“每天 01:00”。
	Schedule string `json:"schedule"`
	// Enabled 为 false 表示当前不运行，例如保留期没有开启。
	Enabled bool `json:"enabled"`
	// NextRunAt 是下一次运行时间，不运行时为 null。
	NextRunAt *time.Time `json:"next_run_at"`
	// LastRun 是最近一次运行，没运行过为 null。
	LastRun *MonitorJobRun `json:"last_run"`
}

// MonitorJobScheduleListResponse 是 GET /api/v1/admin/jobs/schedules 的响应。
type MonitorJobScheduleListResponse struct {
	// Items 是全部定时任务。
	Items []MonitorJobSchedule `json:"items"`
}

// ---------------------------------------------------------------------------
// 全文搜索状态
// ---------------------------------------------------------------------------

// MonitorSearchIndex 是一个 Elasticsearch 索引。
type MonitorSearchIndex struct {
	// Name 是索引名，例如 im-msg-2027.01。
	Name string `json:"name"`
	// Alias 是所属别名，例如 im-msg。
	Alias string `json:"alias"`
	// Health 是 green、yellow、red。
	Health string `json:"health"`
	// DocCount 是文档数。
	DocCount int64 `json:"doc_count"`
	// Bytes 是磁盘占用字节数。
	Bytes int64 `json:"bytes"`
}

// 对账处理结果（MonitorReconcileItem.Action）。
const (
	MonitorReconcileOK       = "ok"       // 数量一致
	MonitorReconcileRepaired = "repaired" // 已补写缺失的文档、删除多余的文档
	MonitorReconcileReindex  = "reindex"  // 差异太大，需要在服务器上执行 imctl search reindex
)

// MonitorReconcileItem 是一次对账里一个索引的结果。
type MonitorReconcileItem struct {
	// Index 是索引名。
	Index string `json:"index"`
	// MySQLCount 是 MySQL 里应该被索引的记录数。
	MySQLCount int64 `json:"mysql_count"`
	// ESCount 是索引里的文档数。
	ESCount int64 `json:"es_count"`
	// Missing 是索引里缺少的文档数。
	Missing int64 `json:"missing"`
	// Extra 是索引里多出的文档数（MySQL 已删除）。
	Extra int64 `json:"extra"`
	// Action 是处理结果：ok、repaired、reindex。
	Action string `json:"action"`
}

// MonitorSearchStatus 是 GET /api/v1/admin/search/status 的响应。
type MonitorSearchStatus struct {
	// Search 是总体状态。
	Search MonitorSearch `json:"search"`
	// Indices 是全部索引，按名称排列。
	Indices []MonitorSearchIndex `json:"indices"`
	// LastReconcile 是最近一次对账，没做过为 null。
	LastReconcile *MonitorJobRun `json:"last_reconcile"`
	// ReconcileItems 是最近一次对账的逐索引结果。
	ReconcileItems []MonitorReconcileItem `json:"reconcile_items"`
	// LastReindex 是最近一次重建（含正在进行的），没做过为 null。
	LastReindex *MonitorJobRun `json:"last_reindex"`
}

// ---------------------------------------------------------------------------
// 集群
// ---------------------------------------------------------------------------

// 节点角色（MonitorClusterNode.Role）。
const (
	MonitorNodePrimary = "primary" // 主节点：挂着 /data、VIP，运行全部容器
	MonitorNodeStandby = "standby" // 备节点
	MonitorNodeUnknown = "unknown" // 不在线或状态未知
)

// 节点状态（MonitorClusterNode.Status）。
const (
	MonitorNodeRunning = "running" // 运行中：在集群里，已解锁
	MonitorNodeLocked  = "locked"  // 等待解锁：重启后加密盘还没解锁，需在服务器上执行 imctl unlock
	MonitorNodeSyncing = "syncing" // 已解锁，正在同步重启期间的差异数据
	MonitorNodeOffline = "offline" // 不在线
)

// MonitorClusterNode 是一个服务器节点。
type MonitorClusterNode struct {
	// Name 是主机名，例如 server-a。
	Name string `json:"name"`
	// Addr 是内网地址。
	Addr string `json:"addr"`
	// Role 是 primary、standby、unknown。
	Role string `json:"role"`
	// Status 是 running、locked、syncing、offline。
	Status string `json:"status"`
	// ContainersUp 是正在运行且健康的服务容器数；备节点平时为 0。
	ContainersUp int `json:"containers_up"`
	// ContainersTotal 是应运行的服务容器数（7）。
	ContainersTotal int `json:"containers_total"`
	// FencingReady 为 true 表示本节点的 IPMI 断电隔离可用。
	FencingReady bool `json:"fencing_ready"`
	// BootedAt 是本节点最近一次启动的时间，未知为 null。
	BootedAt *time.Time `json:"booted_at"`
	// Version 是本节点安装的服务端版本，可空。
	Version string `json:"version,omitempty"`
}

// MonitorDRBD 是 DRBD 的复制状态，取值照抄 drbdadm status 的输出。
type MonitorDRBD struct {
	// Connection 是连接状态，例如 Connected、Connecting、StandAlone。
	Connection string `json:"connection"`
	// LocalDisk 是本地盘状态，例如 UpToDate、Inconsistent。
	LocalDisk string `json:"local_disk"`
	// PeerDisk 是对端盘状态，例如 UpToDate、Outdated、DUnknown。
	PeerDisk string `json:"peer_disk"`
	// SyncPercent 是重新同步的进度 0–100，只在同步中出现。
	SyncPercent *float64 `json:"sync_percent,omitempty"`
	// OutOfSyncBytes 是尚未同步的字节数。
	OutOfSyncBytes int64 `json:"out_of_sync_bytes"`
}

// MonitorQuorum 是仲裁机的状态。
type MonitorQuorum struct {
	// Name 是仲裁机名称。
	Name string `json:"name"`
	// Addr 是内网地址。
	Addr string `json:"addr"`
	// Reachable 为 true 表示两台服务器都能连上仲裁机。
	Reachable bool `json:"reachable"`
}

// MonitorClusterReport 是 imctl 回写的集群状态（PUT /api/v1/ops/cluster 的请求）。
type MonitorClusterReport struct {
	// Reporter 是上报的主机名。
	Reporter string `json:"reporter"`
	// VIP 是对外服务地址。
	VIP string `json:"vip"`
	// Nodes 是两个节点。
	Nodes []MonitorClusterNode `json:"nodes"`
	// DRBD 是复制状态。
	DRBD MonitorDRBD `json:"drbd"`
	// Quorum 是仲裁机状态。
	Quorum MonitorQuorum `json:"quorum"`
	// Backup 是 imctl 配置里的备份策略。
	Backup MonitorBackupPolicy `json:"backup"`
	// CollectedAt 是 imctl 采集的时间。
	CollectedAt time.Time `json:"collected_at"`
}

// MonitorCluster 是后台看到的集群状态。
type MonitorCluster struct {
	// Reported 为 false 表示从没收到过 imctl 的上报，其余字段为空。
	Reported bool `json:"reported"`
	// VIP 是对外服务地址。
	VIP string `json:"vip,omitempty"`
	// Nodes 是两个节点。
	Nodes []MonitorClusterNode `json:"nodes"`
	// DRBD 是复制状态，没上报过为 null。
	DRBD *MonitorDRBD `json:"drbd"`
	// Quorum 是仲裁机状态，没上报过为 null。
	Quorum *MonitorQuorum `json:"quorum"`
	// Redundant 为 true 表示有冗余：两节点都是 running、DRBD 已连接且两边 UpToDate、仲裁可达。
	Redundant bool `json:"redundant"`
	// Issues 是失去冗余的原因，中文，例如“备机 server-b 等待解锁”。
	Issues []string `json:"issues"`
	// SwitchoverReady 为 true 表示可以做计划内的主备切换：备机已解锁（running）且同步完成（DRBD 两边 UpToDate），
	// 条件与 Redundant 相同（原型“只有备机已解锁且同步完成时才能切换”）；切换本身在服务器上执行。
	SwitchoverReady bool `json:"switchover_ready"`
	// CollectedAt 是最近一次上报的采集时间。
	CollectedAt *time.Time `json:"collected_at"`
	// Stale 为 true 表示超过 3 分钟没有收到上报，显示的是旧数据。
	Stale bool `json:"stale"`
	// Commands 是运维操作的命令提示（主备切换、解锁等），只读展示，不能在网页上执行。
	Commands []MonitorCommandHint `json:"commands"`
}

// MonitorCommandHint 是一条在服务器上执行的 imctl 命令的提示；后台页面只显示，不执行。
type MonitorCommandHint struct {
	// Label 是用途，例如“计划内主备切换”。
	Label string `json:"label"`
	// Command 是命令，例如 imctl switchover。
	Command string `json:"command"`
	// Note 是注意事项，可空。
	Note string `json:"note,omitempty"`
}

// ---------------------------------------------------------------------------
// 备份
// ---------------------------------------------------------------------------

// 备份类型（MonitorBackup.Kind）。
const (
	MonitorBackupScheduled  = "scheduled"   // 每日自动备份
	MonitorBackupManual     = "manual"      // 在服务器上手动执行 imctl backup
	MonitorBackupPreUpgrade = "pre_upgrade" // 升级前自动备份
	MonitorBackupPreRestore = "pre_restore" // 恢复前对当前数据的备份
)

// 备份状态（MonitorBackup.Status）。
const (
	MonitorBackupRunning   = "running"   // 进行中
	MonitorBackupSucceeded = "succeeded" // 成功
	MonitorBackupFailed    = "failed"    // 失败
)

// MonitorBackup 是一次备份；由服务器上的 imctl 登记和回写，后台只读。
type MonitorBackup struct {
	// ID 是备份记录 ID。
	ID int64 `json:"id"`
	// Kind 是 scheduled、manual、pre_upgrade、pre_restore。
	Kind string `json:"kind"`
	// Status 是 running、succeeded、failed。
	Status string `json:"status"`
	// Host 是执行备份的主机。
	Host string `json:"host"`
	// CreatedAt 是记录登记的时间。
	CreatedAt time.Time `json:"created_at"`
	// StartedAt 是开始时间。
	StartedAt time.Time `json:"started_at"`
	// FinishedAt 是结束时间，未结束为 null。
	FinishedAt *time.Time `json:"finished_at"`
	// Progress 是进度 0–100，只在 running 时有意义。
	Progress int `json:"progress"`
	// Phase 是当前阶段的中文说明，例如“导出数据库”“上传文件”“校验”。
	Phase string `json:"phase,omitempty"`
	// SnapshotID 是 restic 快照 ID，成功后出现。
	SnapshotID string `json:"snapshot_id,omitempty"`
	// AddedBytes 是本次新增的数据量（去重后）。
	AddedBytes int64 `json:"added_bytes"`
	// TotalBytes 是本次快照的数据总量。
	TotalBytes int64 `json:"total_bytes"`
	// Verified 为 true 表示备份后已校验通过。
	Verified bool `json:"verified"`
	// Error 是失败原因，例如“备份目标空间不足”。
	Error string `json:"error,omitempty"`
	// LogTail 是 imctl 日志的最后 100 行，只在详情接口里出现。
	LogTail string `json:"log_tail,omitempty"`
}

// MonitorBackupPolicy 是备份策略，由服务器上的 imctl 配置决定，后台只读。
type MonitorBackupPolicy struct {
	// Times 是每天的自动备份时间，例如 ["02:00"]。
	Times []string `json:"times"`
	// Keep 是保留的快照份数，例如 7。
	Keep int `json:"keep"`
	// Target 是备份目标的说明，例如“备份主机 10.0.0.30:/backup/im”。
	Target string `json:"target"`
	// TargetFreeBytes 是备份目标的剩余空间，未知为 null。
	TargetFreeBytes *int64 `json:"target_free_bytes"`
}

// MonitorBackupListRequest 是 GET /api/v1/admin/backups 的查询参数。
type MonitorBackupListRequest struct {
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 20，最大 100。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// MonitorBackupListResponse 是备份记录，按创建时间从新到旧。
type MonitorBackupListResponse struct {
	// Items 是本页记录（不含 log_tail）。
	Items []MonitorBackup `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
	// Policy 是当前备份策略；imctl 还没上报过为 null。
	Policy *MonitorBackupPolicy `json:"policy"`
	// NextRunAt 是下一次自动备份的时间，未知为 null。
	NextRunAt *time.Time `json:"next_run_at"`
	// RestoreGuide 是恢复步骤的说明（Markdown），恢复只能在服务器上用 imctl restore 执行。
	RestoreGuide string `json:"restore_guide"`
	// Commands 是备份、恢复、升级、回滚的 imctl 命令提示，只读展示，不能在网页上执行。
	Commands []MonitorCommandHint `json:"commands"`
}

// MonitorBackupStartRequest 是 POST /api/v1/ops/backups 的请求：imctl 开始一次备份时登记。
type MonitorBackupStartRequest struct {
	// Kind 是 scheduled、manual、pre_upgrade、pre_restore。
	Kind string `json:"kind"`
	// Host 是执行备份的主机名。
	Host string `json:"host"`
	// StartedAt 是实际开始的时间，不带时是收到登记的时间；补发时要带。
	StartedAt *time.Time `json:"started_at,omitempty"`
}

// MonitorBackupReport 是 PATCH /api/v1/ops/backups/{backup_id} 的请求：imctl 回写进度和结果，只改出现的字段。
type MonitorBackupReport struct {
	// Status 是 running、succeeded、failed；succeeded 和 failed 之后不能再改。
	Status *string `json:"status,omitempty"`
	// Progress 是进度 0–100。
	Progress *int `json:"progress,omitempty"`
	// Phase 是当前阶段的中文说明。
	Phase *string `json:"phase,omitempty"`
	// SnapshotID 是 restic 快照 ID。
	SnapshotID *string `json:"snapshot_id,omitempty"`
	// AddedBytes 是新增的数据量。
	AddedBytes *int64 `json:"added_bytes,omitempty"`
	// TotalBytes 是快照的数据总量。
	TotalBytes *int64 `json:"total_bytes,omitempty"`
	// FinishedAt 是实际结束的时间，和结束的 status 一起发；不带时是收到的时间。
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// Verified 是校验结果。
	Verified *bool `json:"verified,omitempty"`
	// Error 是失败原因。
	Error *string `json:"error,omitempty"`
	// LogTail 是日志的最后 100 行，覆盖旧值。
	LogTail *string `json:"log_tail,omitempty"`
}

// ---------------------------------------------------------------------------
// 运维事件（imctl 回写）
// ---------------------------------------------------------------------------

// 运维事件类型（MonitorOpsEvent.Kind），每种写一条操作日志 ops.<kind>。
const (
	MonitorOpsUnlock     = "unlock"      // 解锁加密盘
	MonitorOpsJoin       = "join"        // 节点加入集群
	MonitorOpsLeave      = "leave"       // 节点退出集群（维护）
	MonitorOpsSwitchover = "switchover"  // 手动主备切换
	MonitorOpsFailover   = "failover"    // 自动故障切换（由新主节点在启动后补报）
	MonitorOpsFencing    = "fencing"     // 隔离了故障节点
	MonitorOpsUpgrade    = "upgrade"     // 升级
	MonitorOpsRollback   = "rollback"    // 回滚
	MonitorOpsRestore    = "restore"     // 从备份恢复
	MonitorOpsAuditPrune = "audit_prune" // 清理超过保留期的操作日志
)

// MonitorOpsEvent 是 POST /api/v1/ops/events 的请求：imctl 执行的一次运维操作。
type MonitorOpsEvent struct {
	// Kind 是事件类型。
	Kind string `json:"kind"`
	// Host 是执行的主机名。
	Host string `json:"host"`
	// OSUser 是在服务器上执行命令的系统账号，自动事件为空。
	OSUser string `json:"os_user,omitempty"`
	// At 是发生时间；服务恢复后补报的事件用实际发生时间。
	At time.Time `json:"at"`
	// OK 为 false 表示操作失败。
	OK bool `json:"ok"`
	// Summary 是一句话说明，例如“升级 1.0.3 → 1.0.4”。
	Summary string `json:"summary"`
	// Detail 是补充信息，例如版本号、快照 ID、切换原因。
	Detail map[string]any `json:"detail,omitempty" tstype:"{ [key: string]: unknown }"`
}
