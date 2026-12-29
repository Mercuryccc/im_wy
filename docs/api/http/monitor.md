# 运行监控、后台任务与备份接口

**状态**：已实现：健康与就绪在 `server/internal/httpapi`、`server/internal/health`，保留期清理在 `server/internal/retention`，blob 回收在 `server/internal/file`，其余在 `server/internal/monitor`；给 `/api/v1/ops/*` 上报的 imctl 命令由运维做，还没有。接口桩仍保留，不含 `/api/v1/ops/*`（只经宿主机 Unix 套接字访问），桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「管理后台与审计 · 保留期清理、后台任务与监控告警」（健康与就绪、运行指标、告警、死信、定时任务、保留期清理）和「管理后台与审计 · 后台概览与集群备份页面」（集群、备份和运维回写接口）；使用方 A 的「管理后台与审计 · 后台概览与集群备份页面」，运维的「部署、运维与高可用 · imctl、离线包、备份恢复与升级」「部署、运维与高可用 · 双机高可用」。

- 依据：技术设计「关键取舍」（后台任务走消息队列、死信）「消息同步 · 保留期清理」「回收与容量」「全文搜索」（对账与重建）「部署与运维」（备份与恢复、监控与告警、升级与回滚）「高可用」「安全设计 · 操作日志防篡改」，需求「数据保留」「可靠性」「管理后台规则 · 运行监控与备份」，原型 AdminOverview、AdminBackup。
- Go 协议结构见 `server/internal/protocol/monitor.go`；开工时按本文做接口桩，再把状态改为「接口桩」。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。
- 相关接口：模型服务指标（概览页的 AI 部分）见 [ai.md](ai.md) 的 `GET /api/v1/admin/ai/metrics`；保留期限的设置见 [admin.md](admin.md#消息与文件设置)；哈希链校验见 [audit.md](audit.md#哈希链校验)；客户端版本见 [client.md](client.md)。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /healthz` | 存活检查（已有） | 任何人 | 不写 |
| `GET /readyz` | 就绪检查：MySQL、Redis、RabbitMQ 都可用 | 任何人 | 不写 |
| `GET /api/v1/admin/monitor/overview` | 概览页的全部指标 | 系统管理员 | 不写 |
| `GET /api/v1/admin/monitor/online-history` | 在线人数和消息量的逐小时曲线 | 系统管理员 | 不写 |
| `GET /api/v1/admin/monitor/events` | 最近事件 | 系统管理员 | 不写 |
| `GET /api/v1/admin/alerts` | 告警列表 | 系统管理员 | 不写 |
| `GET /api/v1/admin/alert-rules` | 告警规则和接收人 | 系统管理员 | 不写 |
| `GET /api/v1/admin/dead-tasks` | 死信列表 | 系统管理员 | 不写 |
| `POST /api/v1/admin/dead-tasks/requeue` | 重新投递死信 | 系统管理员 | 写，`admin.dead_task.requeue` |
| `POST /api/v1/admin/dead-tasks/discard` | 放弃死信 | 系统管理员 | 写，`admin.dead_task.discard` |
| `GET /api/v1/admin/jobs` | 定时任务的运行记录 | 系统管理员 | 不写 |
| `GET /api/v1/admin/jobs/schedules` | 定时任务的计划和最近一次结果 | 系统管理员 | 不写 |
| `GET /api/v1/admin/search/status` | 搜索索引、对账和重建状态 | 系统管理员 | 不写 |
| `GET /api/v1/admin/cluster` | 集群状态和运维命令提示 | 系统管理员 | 不写 |
| `GET /api/v1/admin/backups` | 备份记录、备份策略、恢复说明和运维命令提示 | 系统管理员 | 不写 |
| `GET /api/v1/admin/backups/{backup_id}` | 备份详情（含日志） | 系统管理员 | 不写 |
| `GET /api/v1/ops/health` | 逐项健康检查 | 运维（imctl） | 不写 |
| `GET /api/v1/ops/metrics` | 运行指标，同概览 | 运维（imctl） | 不写 |
| `PUT /api/v1/ops/cluster` | 回写集群状态 | 运维（imctl） | 不写 |
| `POST /api/v1/ops/backups` | 登记一次开始的备份 | 运维（imctl） | 不写（结束时写） |
| `PATCH /api/v1/ops/backups/{backup_id}` | 回写备份进度和结果 | 运维（imctl） | 结束时写，`ops.backup` |
| `POST /api/v1/ops/events` | 回写一次运维操作（解锁、切换、升级、恢复等） | 运维（imctl） | 写，`ops.<kind>` |

本文共 22 个接口（含已有的 `/healthz`）；另定义 1 个 event.push 类型 `retention`（见「保留期清理」）。

- `/api/v1/admin/*` 只有系统管理员能调；部门管理员返回 `forbidden`。本文的接口都不返回消息正文和文件名。
- `/api/v1/ops/*` 只在运维通道上提供，见「运维接口」；在 443 上访问返回 404。
- 后台的读接口不写操作日志：返回的都是运行数据，不含个人信息，且概览页每 30 秒自动刷新（规则见 [audit.md](audit.md#哪些操作写日志)）。
- **后台只看状态，不做运维操作**：集群与备份页只显示主备状态、同步、备份记录和备份策略；备份、解锁、主备切换、恢复、升级都在服务器上用 imctl 执行，网页在每个操作旁只显示对应的 imctl 命令（`commands`），没有任何触发运维操作的接口。理由：解锁口令不经网页传输；备份、切换、恢复、升级会占用资源或中断服务，应由能登录服务器的人执行。

## 健康与就绪

### GET /healthz

已有（`server/internal/httpapi/router.go`）：进程存活即返回 200 `{"status": "ok", "version": "…"}`，不检查依赖。

### GET /readyz

就绪检查，供 Docker 健康检查、Pacemaker 资源监控和 `imctl upgrade` 的升级后检查（「部署、运维与高可用 · 双机高可用」：im-server 等 MySQL、Redis、RabbitMQ 就绪后才通过健康检查）。

- 检查 MySQL（`SELECT 1`）、Redis（`PING`）、RabbitMQ（连接和通道可用），每项超时 2 秒；结果缓存 5 秒。
- **不检查 Elasticsearch**：搜索不可用时聊天照常，不应触发主备切换（「即时通讯 · Redis 与异步任务框架」）。Elasticsearch 的状态见概览和告警。
- 不需要登录；响应不带任何内部细节。

| 情况 | 响应 |
| --- | --- |
| 三项都可用 | 200 `{"status": "ready"}` |
| 任一项不可用 | 503 `{"status": "not_ready"}` |

- 逐项结果用运维接口 `GET /api/v1/ops/health` 查。
- 实现（`server/internal/health`）：MySQL、Redis、RabbitMQ 暂时不可用时 im-server 照常启动，`/readyz` 返回 503；恢复后自动重连，最多 5 秒（缓存）后返回 200。查 MySQL 用单独的一条连接，业务的连接都在忙时不会被当成数据库坏了。接口桩模式下 `/readyz` 仍由接口桩提供，总是 200。

## 运行概览

### GET /api/v1/admin/monitor/overview

概览页的全部数据（原型 AdminOverview）。服务端每 30 秒在后台刷新一次缓存，接口直接返回缓存；页面每 30 秒调用一次（原型“数据每 30 秒刷新”）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `generated_at` | string | 数据生成时间（原型“10:42 更新”） |
| `version` | string | 服务端版本 |
| `accounts` | object | `total`（未禁用的账号数）、`by_source`（按来源 `[{key, count}]`，`key` 为 `builtin`、`manual`、`import`、`register`）、`not_activated`、`disabled` |
| `online` | object | `users`（在线人数）、`devices`（在线终端数）、`by_platform`（`[{key, count}]`）、`peak_users_today` |
| `messages` | object | `today`（今天 0 点以来的消息数，不含 system 消息）、`per_minute`（最近 5 分钟平均每分钟） |
| `host` | object | 主节点：`name`、`cpu_percent`、`cpu_cores`、`mem_used_bytes`、`mem_total_bytes`、`disks`（`[{mount, used_bytes, total_bytes, used_percent}]`，至少有 `/data`） |
| `mysql` | object | `status`（`ok`、`degraded`、`down`）、`used_bytes`（数据和索引总大小） |
| `redis` | object | `status`、`used_bytes`（used\_memory）、`max_bytes`（maxmemory，2 GB） |
| `search` | object | `health`（`green`、`yellow`、`red`、`unavailable`）、`index_bytes`、`doc_count`、`lag_seconds`（索引延迟：最早一条还没写进索引的变更距今秒数，搜索索引、文件正文索引两个队列里较久的，没投递的、排队的和正在写的都算，做了一段又重新排队的从最早那次算起，不算写失败等着重试的） |
| `outbox` | object | `pending`（未投递到 RabbitMQ 的事件数）、`oldest_seconds` |
| `queues` | object[] | 各任务队列：`name`、`label`、`ready`、`unacked`、`retrying`、`consumers`、`oldest_seconds`、`dead`（本队列待处理的死信数） |
| `last_backup` | object \| null | 最近一次已结束的备份（备份对象，见「备份」） |
| `certs` | object[] | `name`（`https`、`root_ca`、`device_ca`）、`label`、`subject`、`not_after`、`days_left` |
| `cluster` | object | 集群状态，见「集群」 |
| `alerts` | object[] | 正在告警的项目（告警对象），没有为 `[]` |
| `todos` | object | 待处理：`pending_registrations`、`locked_users`、`outdated_devices`、`dead_tasks`（原型“待处理 3 项”） |

- CPU、内存、磁盘由服务端读取容器内的 `/proc` 和 `/data` 的文件系统统计；容器内读到的 CPU 和内存是宿主机的数值（待确认 2）。
- 实现说明（`server/internal/monitor` 的 `overview.go`、`host.go`）：im-server 每 30 秒采集一次。每一项最多用 3 秒，哪一项采集失败或不回应，那一项留空或为 0，其余照常；判断告警另外计时，不受影响。服务日志里开始失败和恢复时各记一条。
  - `cpu_percent` 是最近一分钟的，启动后头 30 秒为 0；磁盘的 `used_percent` 算法同 `df`（不算留给 root 的部分）。
  - `host.name` 用最近一次集群状态上报里的 `reporter`，数据库不可用、读不出上报时沿用上一次的；没收到过上报时取环境变量 `IM_HOST_NAME`（imctl install 写入），没有设置时为空。
  - `not_activated` 不含正锁定的账号，和后台人员列表的“待激活”一致，概览页写在账号数后面（原型没有画）；账号激活率按 1 − `not_activated` ÷ `total` 算；`by_source` 只列有账号的来源。
  - `mysql.used_bytes` 取 MySQL 自己的统计，默认每天更新一次。
  - `cluster` 同 `GET /api/v1/admin/cluster`，每 30 秒从表里读一次；`last_backup` 不含 `log_tail`，没有备份过时是 null。
- `queues` 的 `ready`、`consumers`、`retrying`、`dead` 由 `server/internal/task` 的 `QueueStats` 统计；`unacked`、`oldest_seconds` 用 AMQP 拿不到，由 `task.Meter` 推算：im-worker 每 5 秒在 Redis 里记下手上的任务数、最近取走的任务是什么时候产生的、手上还没开始的里最早的是什么时候产生的（成批处理的队列会先取一些在手上，`unacked` 也算上它们），看队列时再记下它空着的时间；队列先进先出，还在等的任务一定比这两个时间都晚，误差不超过两次查看的间隔（30 秒）。建索引时一批做不完、剩下的重新排成新任务的，内容里带着最早那次的时间，到了 im-worker 手上就按它算；还没到手上的（文件正文索引一次取 50 个）看不到内容，会偏小。死信重新投递的从重新投递时算起。Redis 里的记录丢了就从那时重新算起。一个任务做了 30 分钟以上时 RabbitMQ 会断开通道、把它退回队列，这时退回的就是 im-worker 手上的，不算在 `ready` 和等待时间里。RabbitMQ 连着但不回应时，几秒后按统计不了处理。看队列用单独一条只查看、不发布的连接：RabbitMQ 的内存或磁盘不足时只停读发布消息的连接。已经不用、但还有待处理死信的队列也列出来，`label` 是队列名，其余为 0。不用 RabbitMQ 管理接口。
- 模型服务指标不在本接口，页面另调 [ai.md](ai.md) 的 `GET /api/v1/admin/ai/metrics`；原型里的“AI 服务器”一行已作废（不做本地大模型）。
- `todos.outdated_devices` 只给数量：原型待处理里的“通知升级”不提供接口，客户端升级按 [client.md](client.md) 的更新流程。
- `GET /api/v1/ops/metrics` 返回同样的结构，供 `imctl status` 和运维脚本使用。

```json
{
  "generated_at": "2027-01-11T02:42:00.000Z", "version": "1.0.3",
  "accounts": {"total": 186, "by_source": [{"key": "import", "count": 172}, {"key": "manual", "count": 9}, {"key": "register", "count": 5}], "not_activated": 3, "disabled": 4},
  "online": {"users": 142, "devices": 156, "by_platform": [{"key": "windows", "count": 120}, {"key": "web", "count": 14}, {"key": "android", "count": 22}], "peak_users_today": 151},
  "messages": {"today": 3846, "per_minute": 12.4},
  "host": {"name": "server-a", "cpu_percent": 23, "cpu_cores": 16, "mem_used_bytes": 19756849561, "mem_total_bytes": 68719476736,
           "disks": [{"mount": "/data", "used_bytes": 2309084401664, "total_bytes": 8796093022208, "used_percent": 26.3}]},
  "mysql": {"status": "ok", "used_bytes": 6442450944},
  "redis": {"status": "ok", "used_bytes": 52428800, "max_bytes": 2147483648},
  "search": {"health": "green", "index_bytes": 4294967296, "doc_count": 2861034, "lag_seconds": 0},
  "outbox": {"pending": 0, "oldest_seconds": 0},
  "queues": [{"name": "im.search.index", "label": "搜索索引", "ready": 0, "unacked": 1, "retrying": 0, "consumers": 2, "oldest_seconds": 0, "dead": 0}],
  "last_backup": {"id": 88, "kind": "scheduled", "status": "succeeded", "host": "server-a",
                  "created_at": "2027-01-10T18:00:02.000Z", "started_at": "2027-01-10T18:00:02.000Z", "finished_at": "2027-01-10T18:21:40.000Z",
                  "progress": 100, "snapshot_id": "4f1c2a9e", "added_bytes": 3650722201, "total_bytes": 2309084401664, "verified": true},
  "certs": [{"name": "https", "label": "服务器 HTTPS 证书", "subject": "CN=im.corp.local", "not_after": "2027-12-20T00:00:00.000Z", "days_left": 343}],
  "cluster": {"reported": true, "vip": "10.10.1.100",
              "nodes": [{"name": "server-a", "addr": "10.10.1.11", "role": "primary", "status": "running", "containers_up": 7, "containers_total": 7,
                         "fencing_ready": true, "booted_at": "2027-01-02T03:00:00.000Z", "version": "1.0.3"},
                        {"name": "server-b", "addr": "10.10.1.12", "role": "standby", "status": "running", "containers_up": 0, "containers_total": 7,
                         "fencing_ready": true, "booted_at": "2027-01-10T22:12:00.000Z", "version": "1.0.3"}],
              "drbd": {"connection": "Connected", "local_disk": "UpToDate", "peer_disk": "UpToDate", "out_of_sync_bytes": 0},
              "quorum": {"name": "qdevice", "addr": "10.10.1.13", "reachable": true},
              "redundant": true, "issues": [], "switchover_ready": true, "collected_at": "2027-01-11T02:41:30.000Z", "stale": false,
              "commands": [{"label": "查看集群状态", "command": "imctl status"},
                           {"label": "计划内主备切换", "command": "imctl switchover", "note": "服务中断约 1–2 分钟，客户端自动重连"},
                           {"label": "解锁重启后的服务器", "command": "imctl unlock"}]},
  "alerts": [],
  "todos": {"pending_registrations": 3, "locked_users": 2, "outdated_devices": 14, "dead_tasks": 0}
}
```

### GET /api/v1/admin/monitor/online-history

在线人数和消息量的逐小时曲线（原型“在线人数 最近 24 小时 · 按整点统计”）。

参数 `hours`：默认 24，最大 168。响应 200：`{items: [{at, peak_users, peak_devices, messages}]}`，按时间从早到晚，每小时一项，没有数据的小时数值为 0。

- 服务端每 5 分钟采样一次在线人数，按小时取峰值；放 Redis，保留 8 天（临时数据，丢了只影响曲线）。实现：Redis 里按天存每小时的峰值；`messages` 直接数消息表，不含 system 消息；最后一项是现在这一小时；小时按整点（UTC）分。Redis 停着时人数和终端数为 0，消息数照常。

### GET /api/v1/admin/monitor/events

最近事件（原型“最近事件 近 7 天”）：告警开始和恢复、备份结束、集群事件、定时任务结束、运维操作。开放平台限流等其他模块的事件不进入这里。

| 参数 | 说明 |
| --- | --- |
| `days` | 默认 7，最大 30 |
| `limit` | 默认 50，最大 200 |

响应 200：`{items: [{at, source, tone, title, detail}]}`，按时间从新到旧。

| 字段 | 说明 |
| --- | --- |
| `source` | `alert`、`backup`、`cluster`、`job`、`ops` |
| `tone` | `ok`（原型“正常”）、`info`（“提示”）、`warn`（“注意”）、`bad`（“异常”） |
| `title`、`detail` | 中文，如“每日自动备份完成，3.4 GB，已复制到备份主机” |

- 实现：定时任务的事件直接取自运行记录（`job_runs`），成功是 `ok`，部分成功 `warn`，失败 `bad`；告警的开始和恢复取自告警记录（`alerts`），恢复是 `ok`。这两种不写 `monitor_events`；那张表存集群变化、备份结束和运维操作，由 im-worker 每天删掉 30 天以前的。

## 告警

### 告警规则

服务端每 30 秒检查一次（Redis 加锁，只有一个进程执行）。V1 的规则固定，不能在后台修改（技术设计「监控与告警」）。条件里的“持续 N 分钟”指 N 分钟内的每一次检查都成立。

| kind | 条件 | subject | 严重程度 | 恢复条件 |
| --- | --- | --- | --- | --- |
| `disk_usage` | 任一挂载点使用超过 80% | 挂载点，如 `/data` | 超过 80% 为 `warn`，超过 90% 为 `bad` | 降到 80% 以下 |
| `backup_failed` | 最近一次备份失败；或计划时间过了 2 小时还没有成功的自动备份 | — | `bad` | 下一次备份成功 |
| `cert_expiring` | 证书 30 天内到期 | `https`、`root_ca`、`device_ca` | 30 天内 `warn`，7 天内 `bad` | 证书更新 |
| `health_check_failed` | MySQL、Redis、RabbitMQ 任一连续 3 次检查失败；或超过 3 分钟没有收到集群状态 | `mysql`、`redis`、`rabbitmq`、`cluster_report` | `bad` | 连续 2 次检查正常 |
| `audit_chain_broken` | 哈希链校验发现断裂 | — | `bad` | 下一次校验通过（[audit.md](audit.md#哈希链校验)） |
| `dead_letters` | 有后台任务重试用完仍然失败，还没有处理 | 队列名 | `warn` | 该队列失败的任务都已处理 |
| `queue_backlog` | 任一队列里最早的任务等了超过 10 分钟，或有后台任务超过 10 分钟没有投递出去 | 队列名或 `outbox` | `warn` | 降到 10 分钟以下 |
| `search_lag` | 搜索索引延迟超过 5 分钟 | — | `warn` | 降到 5 分钟以下 |
| `search_not_green` | Elasticsearch 连续 2 次检查不健康：有分片没有分配，搜索仍能用 | — | yellow 为 `warn`；有主分片不可用（red）或连不上为 `bad` | 恢复 green |
| `redundancy_lost` | 备机没有运行、两台服务器的数据没有连上或没有同步完，或者仲裁机连不上 | — | `bad` | 恢复冗余 |
| `cpu_high` | 主机 CPU 使用率超过 85%，持续 5 分钟 | 主机名，如 `server-a` | `warn` | 连续 2 次检查不超过 85% |
| `ai_queue_backlog` | AI 排队超过 20 人，持续 5 分钟 | — | `warn` | 连续 2 次检查不超过 20 |
| `ai_providers_down` | 已配置模型的某项 AI 能力，首选和备选模型都不可用，或者内网模型不可用、只有开放了公网的部门还能用 | 能力：`chat`、`summary`、`writing`、`kb` | `bad` | 该能力有任一全单位能用的模型恢复可用（没有配内网模型、公网只开放给部分部门的，这些部门能用的恢复一个就算），或者不再开放公网、没有要用的模型了 |
| `ai_kb_backlog` | 知识库索引积压超过 10 分钟，按等得最久的文件算 | — | `warn` | 降到 10 分钟以下 |

- “条件”一列就是 `alert-rules` 接口的 `condition`，给管理员看，不写字段名和英文状态。各条实际判断的是：
  - `dead_letters`：死信表里有待处理的（见「死信」；界面上都叫“失败的后台任务”）。
  - `queue_backlog`：队列的 `oldest_seconds`；没有投递出去的看 `outbox` 里最早的一条。
  - `search_not_green`：Elasticsearch 的健康状态不是 green。
  - `redundancy_lost`：imctl 上报的集群状态里 `issues` 不为空（见「集群」的 `redundant`）。
  - `cpu_high`：`host.cpu_percent`。
  - `ai_queue_backlog`：`queue_len`，数的是排队的请求。
  - `ai_providers_down`：没有开放公网的人这时提问会返回 `ai_unavailable`，`reason` 为 `provider_down`。
  - `ai_kb_backlog`：`oldest_pending_at`。
- 前九项来自技术设计「监控与告警」；`redundancy_lost` 来自「部署、运维与高可用 · 双机高可用」（“备机离线时后台立即告警”）；`cpu_high` 和三项 AI 告警是产品负责人确定新增的（原型 AdminOverview、[ai.md](ai.md)）。
- AI 三项判定所需的数值由 ai 模块提供，同 [ai.md](ai.md#get-apiv1adminaimetrics) 的 `GET /api/v1/admin/ai/metrics` 和 [ai.md](ai.md#get-apiv1adminaikbstats) 的 `GET /api/v1/admin/ai/kb/stats`；没有配置任何模型时不判断这三项，未配置的能力也不判断 `ai_providers_down`。
- MySQL 不可用时服务端无法记录告警和发通知；恢复后补记一条，实时发现依靠 Pacemaker 的切换和 imctl。
- 实现说明（`server/internal/monitor` 的 `rules.go`、`alerts.go`）：im-server 每 30 秒采集完概览就判断一次，所以 im-worker 停着也能发现积压。
  - Redis 里的锁有效期 90 秒；Redis 停着时不加锁，照常检查。
  - “连续几次”记在内存里，im-server 重启后从头数；已经在告警的从表里读出来，接着算同一次。
  - 某一项没采集到时不判断相关的规则，已经在告警的保持原样。outbox 的积压和死信只查 MySQL，RabbitMQ、Redis 停着时照常判断；这时 `search_lag` 只算还没投递的，超过 5 分钟照常告警。
  - 同一个 `kind` + `subject` 在表里同时只有一行没恢复的（唯一键）；写表没等到结果的，下一轮先从表里重新读。
  - 服务器证书剩 30 天时自动续期（每小时检查一次），所以 `https` 再晚 2 小时还没续上才告警。
  - 没有配置 Elasticsearch 时不判断 `search_lag`、`search_not_green`。
  - `audit_chain_broken` 看最近一次有结论的校验（通过，或查出了断裂）；没做成的不算，也不会让已有的告警恢复。
  - 从没收到过集群状态的（没有装 imctl 的单机环境）不判断 `cluster_report` 和 `redundancy_lost`（待确认）。`cluster_report` 从最近一次收到上报算起；im-server 启动后头 3 分钟还没收到上报的不判断，已经在告警的保持原样，收到新的上报才算恢复。收不到上报时不知道现在有没有冗余，`redundancy_lost` 保持原样。
  - `backup_failed` 先看最近一次已结束的备份，不分类型；没有失败的，再看最近一次过了 2 小时的计划时间（取自上报的备份策略；每个钟点从它第一次出现在上报里算起，改计划以前的不算漏做；im-server 启动后头 5 分钟不判断，等 imctl 补发恢复以前的记录），那之后有任何一次开始并成功的备份就不告警，手动执行的也算（待确认）。
  - AI 三项（`airules.go`）取自 ai 模块：`ai_providers_down` 在提供方连续失败以后、成功一次以前一直算不可用；成功没成功过记在内存里，im-server 重启、主备切换或改了提供方以后，到成功一次以前不判断，已经在告警的保持原样，见 [ai.md](ai.md#告警)。没有配置 Elasticsearch 时不判断 `ai_kb_backlog`。

### 通知

- 告警开始和恢复时各通知一次，收件人是全部账号正常的系统管理员。
- 由内置应用“系统通知”发送卡片消息（`kind` 为 `card`，见 [../messages.md](../messages.md)）到各系统管理员与“系统通知”的应用会话：标题如“磁盘 /data 已用 83%”，`status` 为告警的严重程度，按钮“查看”链接到后台概览页。
- 同一告警（`kind` + `subject`）在恢复前不重复通知；严重程度从 `warn` 升到 `bad` 时再通知一次。
- 每条告警同时出现在概览页的 `alerts` 和最近事件里。
- 实现（`server/internal/monitor` 的 `notify.go`）：卡片的状态标签是“警告”“严重”“已恢复”；恢复时标题前加“已恢复：”，字段是开始时间和恢复时间。发送中途失败的，下一次检查接着发，已经收到的人不会重复收到。还没来得及通知就恢复了的，只发恢复这一次。
- 按钮的地址是 `https://<主机名>/admin/#/overview`，主机名取服务器证书里的第一个，HTTPS 端口不是 443 时带上端口；没有启用 HTTPS 时（本机开发）不带按钮。
- “系统通知”是本系统自带的应用，需在 [apps.md](apps.md) 里预留（不能删除、不能停用、不对外开放凭证）。

### 告警对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 告警 ID |
| `kind` | string | 告警类型 |
| `subject` | string | 同类告警里的具体对象，没有时缺省 |
| `tone` | string | `warn` 或 `bad` |
| `title` | string | 一句话，如“磁盘 /data 已用 83%” |
| `detail` | string | 说明和处理建议，如“清理到期数据或扩容；可在消息与文件设置里开启保留期清理” |
| `status` | string | `firing` 或 `resolved` |
| `fired_at` | string | 开始时间 |
| `last_seen_at` | string | 最近一次检查仍然成立的时间 |
| `resolved_at` | string \| null | 恢复时间 |

### GET /api/v1/admin/alerts

| 参数 | 说明 |
| --- | --- |
| `status` | `firing` 或 `resolved`；不传表示全部 |
| `kind` | 按告警类型筛选 |
| `cursor`、`limit` | 游标分页，默认 50，最大 200 |

响应 200：`{items: 告警对象[], next_cursor}`，正在告警的在前，然后按开始时间从新到旧。告警记录保留 180 天。

### GET /api/v1/admin/alert-rules

响应 200：`{items: [{kind, label, condition, tone, bad_condition}], recipients: [{id, display_name}]}`。`condition` 就是上表的“条件”列；`tone` 是触发时的严重程度；分两级的规则（`disk_usage`、`cert_expiring`、`search_not_green`）另带 `bad_condition`，是升为 `bad` 的条件，如“超过 90%”，其他规则缺省；`recipients` 是当前的全部系统管理员（原型“告警规则”链接）。

## 死信

技术设计「关键取舍」：异步任务失败后按 10 秒、1 分钟、5 分钟、30 分钟重试，仍失败进入死信队列并告警。

- 死信消费者（「即时通讯 · Redis 与异步任务框架」）把死信队列里的任务转存到 MySQL 的死信表 `dead_tasks`（见「数据存放」），后台从表里读，避免反复从 RabbitMQ 取。
- 重新投递：把原任务（同一个任务 ID）发回原队列，重试次数清零；消费者按任务 ID 幂等，重复投递不会重复生效。定时任务（`task.job`）的运行记录改回 `running` 时，一定会再运行一次。
- 放弃：只标记，不再处理。已处理的死信记录保留 30 天。
- 实现说明（「即时通讯 · Redis 与异步任务框架」）：死信消费者、重新投递和放弃的服务端函数在 `server/internal/task`（`dead.go`），下面三个接口在 `server/internal/monitor`。进死信时 `attempts` 为 5（1 次加 4 次重试）；任务内容不合法等不可重试的错误第一次就进死信（`attempts` 为 1）；同一条消息被取走 20 次都没处理完（消费者反复中途退出）时由 RabbitMQ 转进死信，`last_error` 说明这个原因，`queue` 是工作队列，不是中间经过的延迟重试队列。`task.job` 进死信时，对应的运行记录改为 `failed`；重新投递时改回 `running`。
- 某个队列建不了时（已有同名队列、参数不同），只有它的任务留在 outbox，每分钟再试一次，别的照常投递。

### 死信对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 死信记录 ID |
| `queue` | string | 原队列名 |
| `task_kind` | string | 任务类型，如 `search.index_message`、`file.preview`、`ai.kb_index` |
| `summary` | string | 任务对象，只含 ID，如“消息 2048:5531”“文件 88213”；不含消息正文和文件名 |
| `attempts` | number | 已尝试次数 |
| `last_error` | string | 最后一次失败的原因（截断到 500 字；由任务自己保证不含正文） |
| `first_failed_at`、`dead_at` | string | 第一次失败、进入死信的时间 |
| `status` | string | `pending`、`requeued`、`discarded` |
| `handled_by`、`handled_at` | object \| null、string \| null | 处理人和时间 |

### GET /api/v1/admin/dead-tasks

| 参数 | 说明 |
| --- | --- |
| `status` | 默认 `pending` |
| `queue` | 按队列筛选 |
| `cursor`、`limit` | 游标分页，默认 50，最大 200 |

响应 200：`{items, next_cursor, pending_by_queue: [{key, count}]}`，按进入死信的时间从新到旧。

### POST /api/v1/admin/dead-tasks/requeue

请求：`{"ids": [301, 302]}` 或 `{"queue": "im.search.index"}`（该队列全部待处理的），二选一；`ids` 最多 500 个。

响应 200：`{"done": 2, "skipped": 0}`；不是 `pending` 的、不存在的、原队列已经不用了的跳过。按队列处理时每 500 条一个事务，中途出错的已处理的部分有效，再点一次接着处理。错误：`invalid_request`（两项都给或都没给）。

### POST /api/v1/admin/dead-tasks/discard

请求和响应同上。放弃前页面要二次确认，并提示后果（例如放弃建索引任务后，这些消息要等每日对账补上）。

## 定时任务

服务端的定时任务由 task 模块统一调度（Redis 加锁，主备切换后在新主机上继续），时间按容器的时区算：im-server、im-worker 都要设 `TZ=Asia/Shanghai`，和宿主机一致，启动时把时区写进日志，是 UTC 时警告。每次运行写一条运行记录（`job_runs`，见「数据存放」）。各模块的任务各自登记 `kind`，本文负责的如下：

| kind | 名称 | 计划 | `stats` 的键 |
| --- | --- | --- | --- |
| `retention` | 保留期清理 | 每天 01:00（服务器本地时间，下同） | `messages_before`、`files_before`（没开启的一类不出现）、`messages_deleted`、`files_deleted`（两类合计）、`search_docs_deleted`、`indices_dropped`、`ai_logs_deleted`、`ai_usage_deleted`（删掉的 AI 公网留存、调用记录条数）、`messages_cleared_before`、`files_cleared_before`（历次清理里最晚的截止时间）；没做完时另有 `unfinished` |
| `blob_gc` | 回收没有引用的 blob | 每天 03:30 | `blobs_deleted`、`bytes_freed` |
| `search_reconcile` | 搜索索引对账 | 每天 04:00 | `indices_checked`、`missing`、`extra`、`repaired`、`reindex_needed`（需要重建的索引个数），另有 `items`，即 `GET /api/v1/admin/search/status` 的 `reconcile_items` |
| `search_reindex` | 搜索索引重建 | 不定时，由 `imctl search reindex` 触发 | `new_index`、`docs_indexed`（`new_index` 是各类新索引的名字，月份写成 `*`，如 `im-msg-*-r1,im-file-all-r1`） |
| `audit_verify` | 操作日志哈希链校验与每日锚定 | 每天 04:30 | `from_id`、`to_id`、`checked`，断裂时另有 `broken_at_id`、`broken_reason`（运行状态仍是 `succeeded`，断没断看这两项），见 [audit.md](audit.md#哈希链校验) |
| `ai_kb_rebuild` | AI 知识库重建 | 不定时，由后台发起 | `new_index`、`docs_indexed`，见 [ai.md](ai.md#知识库索引) |

- 其他模块的定时任务（文件库回收站到期删除、过期上传的清理、单点登录会话清理、知识库对账等）用各自文档里的 `kind`，也出现在本节两个接口里。
- 时间都避开 01:00 的保留期清理和 02:00 的备份（技术设计「备份与恢复」）。
- 实现说明（「即时通讯 · Redis 与异步任务框架」，`server/internal/task` 的 `job.go`、`scheduler.go`）：im-worker 里的调度器每 30 秒检查一次，抢到 Redis 锁的才投递；到点时写一条 `running` 的运行记录，同一事务里投递一个 `task.job` 任务（队列 `im.job`，一次只跑一个），im-worker 执行后写回结果。后台手动和 imctl 触发也是写运行记录再投递。运行记录多一列 `scheduled_for`（定时触发对应的日期），按 (kind, scheduled_for) 唯一，Redis 锁丢了也不会同一天投递两次。im-worker 停着（主备切换等）错过的定时，6 小时内恢复的补跑，超过的等下一天（待确认）。一次最长运行 6 小时；失败不重试，记为 `failed`，等下一次。停 im-worker 时，正在做的要等它做完；只是在等的（对账等建索引的队列做完，重建等 Elasticsearch 恢复）马上停下、不算失败，运行记录还是 `running`，下次启动后从头再执行，和 im-worker 被杀时一样。

### 运行记录对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 运行记录 ID |
| `kind`、`label` | string | 任务类型和中文名 |
| `trigger` | string | `schedule`（定时）、`manual`（后台手动，如系统管理员立即校验哈希链）、`imctl` |
| `status` | string | `running`、`succeeded`、`partial`（有对象处理失败，下次继续）、`failed` |
| `started_at`、`finished_at` | string、string \| null | 开始和结束时间 |
| `progress` | number | 进度 0–100，只在能估算的任务运行中出现 |
| `summary` | string | 一句话结果，如“删除消息 12,031 条、文件 418 个” |
| `stats` | object | 各项数字，键见上表 |
| `error` | string | 失败原因 |

### GET /api/v1/admin/jobs

参数 `kind`、`status`、`cursor`、`limit`（默认 50，最大 200）。响应 200：`{items: 运行记录[], next_cursor}`，按开始时间从新到旧；记录保留 180 天。

### GET /api/v1/admin/jobs/schedules

响应 200：`{items: [{kind, label, schedule, enabled, next_run_at, last_run}]}`。`schedule` 是中文说明（如“每天 01:00”）；`enabled` 为 false 表示当前不运行（如保留期没开启）；`last_run` 是最近一次运行记录，含正在运行的。没有配置 Elasticsearch 时不列对账和重建。

## 保留期清理

需求「数据保留」、技术设计「消息同步 · 保留期清理」。期限在 [admin.md](admin.md#消息与文件设置) 设置，默认不清理。**文件的保留期只清理聊天文件**：文件库（部门空间、群空间、个人空间）的文件和公告附件不随保留期删除。

1. 每天 01:00，task 模块投递一个 `retention` 任务，由 im-worker 执行；消息和文件都没开启清理时不运行。
2. 计算截止时间：运行时刻减去保留年数，取那一天的 0 点。例如 2027-01-11 运行、消息保留 3 年，`messages_before` 为 2024-01-11 00:00。
3. 删除 `created_at` 早于 `messages_before` 的消息，每批 5000 行、每批一个事务；聊天文件记录随所在消息一起删除（[files.md](files.md)），补传降级消息时另存的原始字节（`message_p2p`，里面有正文）也在同一事务里删。
4. 删除上传时间早于 `files_before` 的聊天文件记录（消息里的文件：`purpose` 为 `chat`，以及开放接口上传后发进会话的 `open`，见 [files.md](files.md)），所在消息保留，访问文件返回 `file_gone`（`expired`）；其他用途的文件记录（文件库、公告附件、头像、表情）不动。
5. 同步删除搜索索引里的文档；整月都已过期的月索引直接删除（技术设计「全文搜索」）。放在两类都删完以后，最多用 30 分钟，Elasticsearch 不回应时不影响前两步，也不让后面的定时任务一直等。
6. AI 公网留存记录（`ai_public_logs`）按消息的保留期删除（技术设计「AI 助手」：公网请求和回答的留存“保留期同消息”），接在消息后面，每批 500 行；再删 AI 的调用记录（`ai_usage`），期限一样，每批 5000 行。没删完时算消息这一类没有做完，本来就没有要删的不影响。
7. 没有引用的 blob 由次日的 `blob_gc` 在宽限 24 小时后删除；同一份内容还被文件库等引用时 blob 不删。
8. 写操作日志 `admin.retention.run`（`actor_role` 为 `system`），`detail` 同运行记录的 `stats`。
9. 推送 `retention`（见下一节）给全部在线终端。

- 中途失败：已删的不回滚，状态为 `partial` 或 `failed`，次日继续；任务按截止时间幂等，重复执行无害。没做完的几类记在 `stats` 的 `unfinished`（`messages`、`files`、`search`）里，这时也写操作日志；每批存进运行记录的 `stats` 也带着它，中途进了死信的，只有已经删完的一类算“清到了截止时间”。im-worker 中途停了、任务重新执行时接着数（数量每批都存进运行记录），运行记录和操作日志里是总数；`blob_gc` 也一样。
- 01:00 以后保存过消息与文件设置的，当天那一次不清理（im-worker 停着时错过的会补跑，前面的任务也可能让它排队）：设置页上写的是“下一次清理”在第二天 01:00。正在清理时保存设置，剩下的不再删，第二天按新的设置来。
- 文件记录按 `files_before` 删掉以后，在 `expired_files` 表里留下文件编号和所在的消息（不留文件名），打开时才能返回 `file_gone`；所在消息删除时一起删。
- 搜索索引：消息和随消息删除的文件按时间范围删，上一次没删掉的这次一起删；清理中途停下或聊天文件没删完时，已经删掉的消息照样从索引里删；Elasticsearch 停着没删成、之后又关掉清理的，由每天 04:00 的对账删掉；按 `files_before` 删的文件在同一事务里安排任务（`search.forget_files`），Elasticsearch 停着时等它恢复。
- 转发请求的结果（[convs.md](convs.md)，里面有转发的消息）过了 24 小时由每天 05:00 的清理删除，不等这个人下一次转发。
- 只删数据库、索引和磁盘上的，备份里的随备份的保留份数过期。
- 删除后任何接口都查不到；`sync.msgs` 翻到保留期截止处即停止（[convs.md](convs.md)）。
- 降级补传的消息若时间点早于 `messages_before`，服务端不再写入，`sync.offline` 对这条返回 `rejected`、原因 `retention_expired`（[../offline.md](../offline.md#补传-syncoffline)）。

### retention

`event.push` 的一种，服务端 → 客户端，通知终端删除早于截止时间的本地缓存。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"retention"` |
| `messages_before` | string \| null | `created_at` 早于它的消息已在服务端删除；没开启消息清理时为 null |
| `files_before` | string \| null | 上传时间早于它的聊天文件已在服务端删除；没开启文件清理时为 null |

```json
{"t": "event.push", "d": {"kind": "retention", "messages_before": "2024-01-10T16:00:00.000Z", "files_before": null}}
```

- 推送时机：每次清理完成后推给全部在线终端；另外每次 WebSocket `auth` 成功后，若有任一类开启了清理，向这条连接推一次（离线的终端上线后也能删）。
- 实现：清理在 im-worker 里做，im-server 每分钟看一次最近做完的那次，所以最多晚 1 分钟。截止时间是历次做完的清理里最晚的（保留期调长以后，新的截止时间会更早，而之前没上线的终端仍要删到原来那里），不按现在的设置另算；现在已经关掉清理的一类为 null，两类都是 null 时不推。
- 终端收到后删除本地库里 `created_at` 早于 `messages_before` 的消息，以及本地缓存的、上传时间早于 `files_before` 的聊天文件和图片（文件库文件和公告附件的缓存不动）；为 null 的一类不动。重复收到无害。
- Go 结构：`MonitorRetentionEvent`，kind 常量 `EventRetention`。

## 全文搜索状态

### GET /api/v1/admin/search/status

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `search` | object | 同概览的 `search` |
| `indices` | object[] | 全部索引：`name`（如 `im-msg-2027.01`；重建过的带后缀，如 `im-msg-2027.01-r1`；文件是 `im-file-all`，公告是 `im-notice-all`，AI 知识库是 `im-kb-all`）、`alias`、`health`、`doc_count`、`bytes` |
| `last_reconcile` | object \| null | 最近一次对账的运行记录 |
| `reconcile_items` | object[] | 最近一次对账的逐索引结果：`index`、`mysql_count`、`es_count`、`missing`、`extra`、`action` |
| `last_reindex` | object \| null | 最近一次重建（含正在进行的）的运行记录 |

- 没有配置 Elasticsearch 时 `search.health` 是 `unavailable`，`indices` 为 `[]`。索引还没有统计数字时 `doc_count`、`bytes` 为 0。AI 知识库的 `doc_count` 是文件数，不是片段数；一时数不出来（如这个索引的主分片不可用）时也是 0，其他索引照常。
- 对账（「即时通讯 · 服务端搜索」）：每天按索引比较 MySQL 应有的记录数和索引里的文档数，缺的补写、多的删除，`action` 为 `repaired`；比库里最早一条消息还早的不管多少都先删掉（保留期清理留下的），计入 `extra` 和 `repaired`；撤回标记或文件正文没跟上的也按现在的内容补写，计入 `repaired`；AI 知识库先核对一遍各文件的状态再比较，没有状态、状态是旧版本的、排队的任务丢了的不管多少都按现在的情况补上，改好的计入 `repaired`，补完还差的才算进下面的 100 条和 1%；只比 10 分钟以前的内容，并且先等搜索索引、文件正文索引、AI 知识库索引三个队列里的任务做完（im-worker 正在处理的、大目录分段做还剩下的也算没做完），还没轮到的不算缺失；等 20 分钟还没做完时这次不对账，记为 `partial`；搜索服务连得上但不回应时，开始前等 1 分钟、删旧文档等 30 分钟、之后每一步等 5 分钟就算没做成，不让后面的定时任务一直等。差异不超过 100 条的总是照常补；超过 100 条并且超过 1% 时不自动重建，也不补写，只标 `reindex`，并在 `detail` 里提示在服务器上执行 `imctl search reindex`。
- 重建只能在服务器上执行（`imctl search reindex`：建新索引、全量重建后切换别名），后台只显示进度；重建期间搜索仍用旧索引。写不进新索引的超过 1% 时不切换，记为 `failed`；不超过时照常切换，记为 `partial`。

## 集群

数据来自主节点上的 imctl 每分钟回写（`PUT /api/v1/ops/cluster`），超过 3 分钟没收到视为过期。

### GET /api/v1/admin/cluster

响应 200（原型 AdminBackup“集群状态”）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `reported` | boolean | 为 false 表示从没收到过 imctl 的上报（例如单机测试环境），其余字段为空 |
| `vip` | string | 虚拟 IP |
| `nodes` | object[] | 两个节点，见下表 |
| `drbd` | object \| null | `connection`（如 `Connected`）、`local_disk`、`peer_disk`（如 `UpToDate`）、`sync_percent`（同步中才有）、`out_of_sync_bytes` |
| `quorum` | object \| null | 仲裁机：`name`、`addr`、`reachable` |
| `redundant` | boolean | 是否有冗余：两节点都是 `running`、DRBD 已连接且两边 `UpToDate`、仲裁可达 |
| `issues` | string[] | 失去冗余的原因，如“备机 server-b 等待解锁” |
| `switchover_ready` | boolean | 是否可以做计划内切换（原型“只有备机已解锁且同步完成时才能切换”）：备机已解锁（`running`）且同步完成（DRBD 两边 `UpToDate`），条件与 `redundant` 相同；切换本身在服务器上执行 |
| `collected_at` | string \| null | 最近一次上报的采集时间 |
| `stale` | boolean | 超过 3 分钟没收到上报，显示的是旧数据 |
| `commands` | object[] | 运维命令提示 `{label, command, note}`，只读展示 |

`nodes[]`：

| 字段 | 说明 |
| --- | --- |
| `name`、`addr` | 主机名和地址 |
| `role` | `primary`、`standby`、`unknown` |
| `status` | `running`（运行中）、`locked`（等待解锁）、`syncing`（同步中）、`offline` |
| `containers_up`、`containers_total` | 健康的服务容器数 / 应有数（原型“7 个服务容器正常”） |
| `fencing_ready` | IPMI 断电隔离是否可用（原型“IPMI 就绪”） |
| `booted_at` | 最近一次启动时间（原型“今天 06:12 因系统更新重启”） |
| `version` | 安装的服务端版本 |

- 原型的“解锁口令”输入框和“切换到 server-b”按钮不做：解锁和切换只在服务器上执行（`imctl unlock`、`imctl switchover`，技术设计「部署与运维」），网页只显示 `commands` 里的命令提示。
- 实现（`server/internal/monitor` 的 `cluster.go`）：每次读的时候按最近一次上报计算；`stale` 按收到上报的时间算，不看 `collected_at`，两台服务器的时钟不一致也不受影响。过期时 `redundant`、`issues` 仍是最近一次上报的结果，页面要先看 `stale`。只上报一个节点时没有冗余，原因是“集群里只有一台服务器”。
- `commands` 的内容由服务端固定生成，例如 `{"label": "查看集群状态", "command": "imctl status"}`、`{"label": "计划内主备切换", "command": "imctl switchover", "note": "服务中断约 1–2 分钟，客户端自动重连"}`、`{"label": "解锁重启后的服务器", "command": "imctl unlock"}`。

## 备份

技术设计「备份与恢复」：两台机器每天 02:00 由 cron 触发 `imctl backup`，只有主节点执行；mysqlsh 导出数据库、restic 增量写入备份目标，保留最近 7 份；结果写回服务端。

### 备份对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 备份记录 ID |
| `kind` | string | `scheduled`（自动）、`manual`（在服务器上手动执行 `imctl backup`）、`pre_upgrade`（升级前）、`pre_restore`（恢复前） |
| `status` | string | `running`、`succeeded`、`failed` |
| `host` | string | 执行备份的主机 |
| `created_at`、`started_at`、`finished_at` | string、string、string \| null | 登记、开始、结束时间；还在进行时 `finished_at` 为 null |
| `progress` | number | 0–100（原型“进行中 32%”） |
| `phase` | string | 当前阶段，如“导出数据库”“写入文件”“校验” |
| `snapshot_id` | string | restic 快照 ID，成功后出现；恢复时用 |
| `added_bytes` | number | 本次新增的数据量（原型“新增数据”） |
| `total_bytes` | number | 快照的数据总量 |
| `verified` | boolean | 备份后已校验（原型“成功 · 已校验”） |
| `error` | string | 失败原因（原型“失败 · 空间不足”） |
| `log_tail` | string | imctl 日志的最后 100 行，只在详情接口里出现（原型“查看日志”） |

### GET /api/v1/admin/backups

参数 `cursor`、`limit`（默认 20，最大 100）。响应 200：

| 字段 | 说明 |
| --- | --- |
| `items` | 备份对象（不含 `log_tail`），按开始时间从新到旧 |
| `next_cursor` | 下一页 |
| `policy` | 备份策略：`times`（如 `["02:00"]`）、`keep`（保留份数）、`target`（备份目标的说明）、`target_free_bytes`；取自最近一次集群状态，imctl 还没上报过为 null |
| `next_run_at` | 下一次自动备份时间（按服务器本地时间算），imctl 还没上报过为 null |
| `restore_guide` | 从备份恢复的步骤（Markdown），由服务端固定生成 |
| `commands` | 运维命令提示 `{label, command, note}`，只读展示，格式同「集群」 |

- 备份策略由服务器上的 imctl 配置决定，后台只读：页面显示 imctl 上报的值（技术设计：02:00、保留 7 份）。原型的“每天 03:00 / 03:00 和 13:00”“保留 7 / 14 / 30 份”“备份主机 / USB 硬盘”设置项不做，改策略在服务器上改 imctl 配置。
- 原型的“立即备份”按钮不做，改为显示命令 `imctl backup`；在服务器上执行后，这次备份照常登记（`kind` 为 `manual`），页面能看到进度和结果。
- 恢复不在网页上执行：原型的“恢复”按钮改为打开 `restore_guide`，内容包括复制并执行弹窗上方的恢复命令（页面用这次备份的 `snapshot_id` 拼好 `imctl restore …`）、恢复前会自动做一次 `pre_restore` 备份、恢复后要执行 `imctl search reindex`、恢复会丢失快照之后的数据、需要恢复密钥。
- 原型的“版本升级 · 上传升级包”也不做，升级在服务器上执行 `imctl upgrade <离线包>`（技术设计「升级与回滚」）。
- `commands` 的内容由服务端固定生成，例如 `{"label": "立即备份", "command": "imctl backup"}`、`{"label": "从备份恢复", "command": "imctl restore <快照 ID>", "note": "会丢失快照之后的数据，先看恢复说明"}`、`{"label": "升级", "command": "imctl upgrade <离线包>", "note": "升级前自动完整备份"}`、`{"label": "回滚到上一版本", "command": "imctl rollback"}`。

### GET /api/v1/admin/backups/{backup_id}

响应 200：备份对象，含 `log_tail`。错误：`not_found`（404）。

## 运维接口

供服务器上的 `imctl`（运维的「部署、运维与高可用 · imctl、离线包、备份恢复与升级」「双机高可用」）回写备份结果、集群状态和运维事件。服务端不调用 imctl，也不在容器里执行宿主机命令。下面的通道和认证方式需运维确认（待确认 1）。

### 通道与认证

- **只走本机的 Unix 套接字**：im-server 额外监听 `/run/im/ops.sock`，该目录从宿主机挂载进容器；不开任何 TCP 端口，局域网里的机器无法访问。443 上访问 `/api/v1/ops/*` 返回 404。
- **令牌**：`imctl install` 生成随机令牌，写入 `/data/keys/ops-token`（权限 0600，随 DRBD 跟着主节点走），以只读方式挂载给 im-server。请求带 `Authorization: Bearer <令牌>`；不对返回 401 `unauthorized`。
- 令牌不写日志；换令牌用 `imctl` 重写文件后重启 im-server。
- 实现（`server/internal/monitor` 的 `ops.go`）：环境变量 `IM_OPS_SOCKET` 设为套接字的路径，由 imctl install 写入；不设置时不监听（本机开发、Windows）。套接字文件的权限是 0600，上次留下的先删掉。令牌至少 32 个字符，首尾的空白不算。令牌文件没有或太短、监听不了时，im-server 照常启动，只写一条 ERROR 日志，运维接口不可用。
- 本组接口不受频率限制，不写访问日志以外的日志（除下表注明的操作日志）。

### imctl 与服务端的配合

1. **集群状态**：主节点上的 systemd 定时器每分钟执行一次 `imctl agent`：采集 Pacemaker、DRBD、仲裁和容器状态，`PUT /api/v1/ops/cluster`。备节点不运行 im-server，不回写。
2. **备份**：`imctl backup`（cron 每日自动、在服务器上手动执行、升级前、恢复前）开始时 `POST /api/v1/ops/backups` 登记，之后按阶段 `PATCH` 进度和结果。
3. **运维事件**：`imctl unlock`、加入或退出集群、`switchover`、自动切换后的新主节点、`upgrade`、`rollback`、`restore`、清理操作日志之后，`POST /api/v1/ops/events`。
4. 服务端不可用时（升级、恢复期间），imctl 把要回写的内容先记在本机（如 `/var/lib/imctl/pending/`），服务恢复后补发。恢复会把数据库回到快照时的状态，快照之后的备份记录也随之丢失，imctl 在恢复后按顺序补发：
   1. 用来恢复的那次备份。它先登记、再导出数据库，所以快照里它自己还是 `running`、没有快照 ID：用原来的 `kind`、`host`、`started_at` 再登记一次（返回原来那条），然后 `PATCH` 回写 `succeeded`、`snapshot_id` 和 `finished_at`。为此 imctl 要把这三项存进快照的标签，换了服务器恢复时也取得到。
   2. 恢复前（回滚时是升级前以后又做的）备份，再是本次恢复的运维事件。

   顺序不能反：登记新的备份时，更早的还是 `running` 的会改成失败，之后改不回来。`imctl rollback` 恢复升级前的快照时也一样。im-server 启动 5 分钟内要补发完，否则会误报“备份没有完成”。

### GET /api/v1/ops/health

逐项健康检查。响应 200（不论结果）：

| 字段 | 说明 |
| --- | --- |
| `status` | `ready` 或 `not_ready`，与 `/readyz` 一致 |
| `version` | 服务端版本 |
| `components` | `[{name, status, required, latency_ms, msg}]`；`name` 为 `mysql`、`redis`、`rabbitmq`、`elasticsearch`、`data_disk`；`required` 为 true 的三项计入就绪 |
| `checked_at` | 检查时间 |

- 没有配置 Elasticsearch 时没有 `elasticsearch` 这一项，yellow 时是 `degraded`。`data_disk` 试着往数据目录里写一个文件，写不进去是 `down`，已用超过 90% 是 `degraded`。`msg` 不带连接地址和错误原文，原因到 im-server 的日志里看。

### GET /api/v1/ops/metrics

响应 200：同 `GET /api/v1/admin/monitor/overview`。

### PUT /api/v1/ops/cluster

请求（Go 结构 `MonitorClusterReport`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `reporter` | string | 上报的主机名 |
| `vip` | string | 虚拟 IP |
| `nodes` | object[] | 两个节点，字段同「集群」的 `nodes[]` |
| `drbd` | object | 同「集群」 |
| `quorum` | object | 同「集群」 |
| `backup` | object | imctl 配置里的备份策略：`times`、`keep`、`target`、`target_free_bytes` |
| `collected_at` | string | 采集时间 |

响应 204。服务端保存最新一份（覆盖），计算 `redundant`、`issues`、`switchover_ready`；节点角色或状态变化时记一条最近事件（`source` 为 `cluster`），第一次上报不记。

- 错误：`invalid_request`（400），`fields` 里是第一个不对的字段：`nodes` 要有 1–2 个、主机名不重复，`role`、`status` 只能取上面的值，`backup.times` 是 `HH:MM`，必须有 `reporter` 和 `collected_at`；主机名、地址、版本最多 64 个字，`drbd` 的状态最多 32 个，`backup.target` 最多 200 个。不对的上报不覆盖上一份。

```json
{
  "reporter": "server-a", "vip": "10.10.1.100",
  "nodes": [
    {"name": "server-a", "addr": "10.10.1.11", "role": "primary", "status": "running", "containers_up": 7, "containers_total": 7, "fencing_ready": true, "booted_at": "2026-11-26T00:10:00.000Z", "version": "1.0.3"},
    {"name": "server-b", "addr": "10.10.1.12", "role": "standby", "status": "locked", "containers_up": 0, "containers_total": 7, "fencing_ready": true, "booted_at": "2027-01-10T22:12:00.000Z", "version": "1.0.3"}
  ],
  "drbd": {"connection": "Connecting", "local_disk": "UpToDate", "peer_disk": "DUnknown", "out_of_sync_bytes": 0},
  "quorum": {"name": "qdevice", "addr": "10.10.1.13", "reachable": true},
  "backup": {"times": ["02:00"], "keep": 7, "target": "备份主机 10.10.1.50", "target_free_bytes": 3298534883328},
  "collected_at": "2027-01-11T02:41:30.000Z"
}
```

### POST /api/v1/ops/backups

登记一次开始的备份。请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | string | 是 | `scheduled`、`manual`、`pre_upgrade`、`pre_restore` |
| `host` | string | 是 | 执行备份的主机名，最多 64 个字 |
| `started_at` | string | 否 | 实际开始的时间，不带时是收到登记的时间；补发时要带，不能比现在晚 1 分钟以上 |

响应 201：备份对象，`status` 为 `running`。错误：`invalid_request`（400，`kind` 不对或缺字段）。

- 同一台主机、同一个 `started_at` 只有一条：没等到响应再登记一次，返回原来那条。imctl 登记时应当总是带上 `started_at`。
- 登记新的一次时，更早开始、仍是 `running` 的改为 `failed`，`error` 是“没有收到结果，可能中途被打断”（待确认）。

### PATCH /api/v1/ops/backups/{backup_id}

回写进度和结果，只改出现的字段：`status`（`running`、`succeeded`、`failed`）、`progress`、`phase`、`snapshot_id`、`added_bytes`、`total_bytes`、`verified`、`error`、`log_tail`（最后 100 行，覆盖旧值）、`finished_at`（实际结束的时间，和结束的 `status` 一起发；不带时是收到的时间）。

响应 200：备份对象。

- `status` 变为 `succeeded` 或 `failed` 后不能再改（409 `conflict`）；补发时遇到 409，当作已经回写过。成功时 `progress` 改为 100，`error` 清空。`error` 超过 500 个字的截断，日志超过 100 行或 60 KB 的只留最后一段。
- 错误：`invalid_request`（400）、`not_found`（404）。
- 结束时写操作日志 `ops.backup`，记一条最近事件；失败时触发 `backup_failed` 告警。

### POST /api/v1/ops/events

回写一次运维操作。请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | string | 是 | `unlock`、`join`、`leave`、`switchover`、`failover`、`fencing`、`upgrade`、`rollback`、`restore`、`audit_prune` |
| `host` | string | 是 | 执行的主机名 |
| `os_user` | string | 否 | 在服务器上执行命令的系统账号；自动事件（`failover`、`fencing`）不填 |
| `at` | string | 是 | 发生时间（补发时用实际时间） |
| `ok` | boolean | 是 | 是否成功 |
| `summary` | string | 是 | 一句话，如“升级 1.0.3 → 1.0.4”，最多 180 个字 |
| `detail` | object | 否 | 补充信息：版本号、快照 ID、切换原因、清理到的日志 ID 等，JSON 不超过 4 KB |

响应 204。写操作日志 `ops.<kind>`（`actor_role` 为 `ops`，`detail` 带 `host`、`os_user`、`ok`、`at`、`detail`），记一条最近事件。

- 同一台主机、同一种操作、同一个 `at` 只记一次，补发时可以重复发。
- `audit_prune` 只记最近事件：清理操作日志的那条日志由 imctl 用单独的账号自己写。
- 失败的事件标为 `bad`；`failover`、`fencing` 成功了也标为 `warn`，说明刚出过故障。
- 错误：`invalid_request`（400）。`at` 不能比现在晚 1 分钟以上。

## 频率限制

`/api/v1/admin/*` 的接口和 [admin.md](admin.md#频率限制) 的后台接口共用每人每分钟 120 次的限额，超过返回 429 `rate_limited` 和 `Retry-After`。`/healthz`、`/readyz` 和 `/api/v1/ops/*` 不受限制。

## 数据存放

本文用到的表（技术设计的数据模型里原来没有，按下面补充）：

| 数据 | 存放 | 主要列 | 保留 |
| --- | --- | --- | --- |
| 死信 | MySQL 表 `dead_tasks` | id、queue、task\_kind、task\_id、payload（原任务，由任务保证不含正文）、summary、attempts、last\_error、first\_failed\_at、dead\_at、status、handled\_by、handled\_at | 已处理的 30 天 |
| 定时任务运行记录 | MySQL 表 `job_runs` | id、kind、trigger、operator\_id（手动触发的人，可空）、scheduled\_for（定时触发对应的日期，其他为空）、status、started\_at、finished\_at、progress、summary、stats（JSON）、error | 180 天 |
| 告警 | MySQL 表 `alerts` | id、kind、subject、tone、title、detail、status、fired\_at、last\_seen\_at、resolved\_at、notified\_tone（已通知到的严重程度）、nonce（算通知的消息 ID 用的随机串，不出现在接口里） | 180 天 |
| 备份记录 | MySQL 表 `backups` | id、kind、status、host、created\_at、started\_at、finished\_at、progress、phase、snapshot\_id、added\_bytes、total\_bytes、verified、error、log\_tail | 不清理（每天一条，量很小） |
| 集群状态 | MySQL 表 `cluster_status` | 只有一行：imctl 最近一次上报的内容（JSON）和收到时间 | 覆盖 |
| 最近事件 | MySQL 表 `monitor_events` | id、at、source、tone、title、detail | 30 天 |
| 过期的聊天文件 | MySQL 表 `expired_files` | id（原来的文件编号）、conv\_id、msg\_id、created\_at | 随所在消息删除 |
| 在线人数样本 | Redis | 每 5 分钟采样，存每小时的峰值 | 8 天，丢失只影响曲线 |

- 告警表、死信表、运行记录表的清理由 task 模块每天顺带执行，不写操作日志（只删运行数据）。实现：每天 05:00（服务器本地时间）后执行一次，每批 5000 行；task 模块自己的“已完成任务”表 `task_done`（消费者按任务 ID 去重用）保留 30 天（待确认），一起清理；告警表由「保留期清理、后台任务与监控告警」用 `Scheduler.AddCleanup` 登记。

## 错误码

本文没有新增错误码。通用错误码（`invalid_request`、`unauthorized`、`forbidden`、`not_found`、`conflict`）见 [README.md](../README.md)。

## 操作日志

| 动作 | 操作人 | target | detail |
| --- | --- | --- | --- |
| `admin.dead_task.requeue`、`admin.dead_task.discard` | 系统管理员 | — | `ids` 或 `queue`、`done`、`skipped` |
| `admin.retention.run` | `system` | — | 同运行记录的 `stats` |
| `admin.blob_gc.run` | `system` | — | `blobs_deleted`、`bytes_freed` |
| `search.reconcile.run` | `system` | — | 有修复时才写：`repaired`、`reindex_needed` |
| `search.reindex.run` | `ops` | — | 发起时一条：`run_id`、`os_user`、`host`；结束时一条：`run_id`、`new_index`、`docs_indexed`、`failed`、`result` |
| `ops.backup` | `ops` | `backup:<id>` | `kind`、`status`、`snapshot_id`、`added_bytes`、`error` |
| `ops.<kind>` | `ops` | — | 见 `POST /api/v1/ops/events` |

命名规则见 [audit.md](audit.md#action-命名)。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **集群状态的上报频率和过期**：imctl 每分钟上报一次，超过 3 分钟没收到视为过期并告警（容得下一两次上报失败）。
- **告警的重复通知**：开始和恢复各通知一次，升级为 `bad` 时再通知一次，不定时重复提醒（避免刷屏，正在告警的项目一直显示在概览页）。
- **对账的重建阈值**：差异超过 100 条并且超过 1% 时只提示重建，不自动重建（重建耗时长，由运维挑时间执行；下限 100 条是因为月初或刚部署时一个月只有几十条，差 1 条就超过 1%）。
- **概览页的“通知升级”**：只给版本较旧的终端数量，不提供通知接口（需要时由“系统通知”另发消息）。
- **最近事件的来源**：只收告警、备份、集群、定时任务和运维操作（其他模块的事件量大，进来会淹没运维事件）。
- **最近事件的保留**：30 天（与查询上限 `days` 最大 30 一致）。
- **定时任务的时间**：回收 blob 03:30、对账 04:00、哈希链校验 04:30（避开 01:00 清理和 02:00 备份）。
- **告警和运行记录的保留**：各 180 天（够回看半年的趋势）。

## 待确认

1. **运维接口的通道和认证**：本文用宿主机 Unix 套接字 + 令牌文件，不开 TCP 端口（最保守）。如 imctl 更适合走 HTTPS，可改为只绑定宿主机 `127.0.0.1` 的端口，令牌不变。由运维在「部署、运维与高可用 · imctl、离线包、备份恢复与升级」定。
2. **CPU、内存的取值**：本文由服务端在容器里读 `/proc`；如读不到宿主机的真实值，改为 imctl 在集群状态里一并上报（`cpu_high` 告警也随之改用上报的值）。由运维在「部署、运维与高可用 · imctl、离线包、备份恢复与升级」定。
