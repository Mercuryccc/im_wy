# 操作日志（/api/v1/audit）

**状态**：已实现；4 个接口另有接口桩，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「管理后台与审计 · 操作日志」，使用方 A 的「管理后台与审计 · 操作日志页面」；本文的「哪些操作写日志」「action 命名」各模块写操作日志时都要遵守。

- 依据：技术设计「安全设计 · 权限」「安全设计 · 操作日志防篡改」「数据模型」（audit\_log），需求「角色与权限」「管理后台规则」，原型 AdminAudit 的“操作日志”标签页。
- Go 协议结构见 `server/internal/protocol/audit.go`，实现在 `server/internal/audit`。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。
- 相关接口：
  - 应用调用记录和单点登录最近登录的摘要见 [apps.md](apps.md#get-apiv1adminappscalls)；
  - 操作日志页面里按人筛选时，选人用 [admin.md](admin.md#get-apiv1adminuser-search) 的人员检索；
  - 操作日志里各模块的动作见各自文档，命名以本文为准。

## 接口一览

| 方法与路径 | 用途 | 操作日志 |
| --- | --- | --- |
| `GET /api/v1/audit/logs` | 查询操作日志 | 写（翻页不重复写），`audit.log.query` |
| `GET /api/v1/audit/actions` | 全部动作名和中文名（筛选下拉框用） | 不写 |
| `GET /api/v1/audit/chain` | 哈希链状态和最近的校验结果 | 不写 |
| `POST /api/v1/audit/chain/verify` | 立即校验一次哈希链 | 写，`audit.chain.verify` |

本文共 4 个接口。全部只有系统管理员能调。

## 通用规则

### 谁能调

- 只有系统管理员（`sysadmin`）。部门管理员和普通用户一律返回 403 `forbidden`，并写一条 `audit.denied`（见「哪些操作写日志」）。管理角色只有系统管理员和部门管理员（[auth.md](auth.md)），不设审计员。
- 系统管理员只能查、不能改：本文的 POST 只发起一次校验。应用的数据库账号对 audit\_log 只有插入和查询权限，任何人都不能经接口修改或删除操作日志；过期日志只能由服务器上的 imctl 清理（见「每日锚定与校验」）。
- 操作日志不记消息正文和文件内容（见「哪些操作写日志」），所以查日志也读不到任何消息内容（需求「角色与权限」：系统管理员不能读任何消息内容）。

### 不做消息审计

- 本系统不做消息审计：没有任何接口能查询、导出他人的聊天记录、聊天文件和会话。用户只能搜自己能看到的消息（[search.md](search.md)）。
- 公网 AI 的请求和回答仍全文留存，但只存不查：没有查询、导出接口，只在保留期内保存（随消息的保留期删除，见 [monitor.md](monitor.md#保留期清理)），日后确有需要时由运维在服务器上从数据库导出（[ai.md](ai.md)）。
- 系统管理员能看的调用和登录摘要只有两处，都在 [apps.md](apps.md)：应用调用记录（`GET /api/v1/admin/apps/calls`）和单点登录最近登录（`GET /api/v1/admin/sso/logins`），内容是时间、应用、事件、结果、IP，不含消息内容，最近 90 天。完整的操作日志用本文查。

### 分页

游标分页（[README.md](../README.md)）：`cursor`、`limit`，响应 `{items, next_cursor}`。

## 操作日志

### 日志对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 日志 ID，连续递增 |
| `at` | string | 发生时间 |
| `actor_role` | string | 操作人身份，见下表 |
| `actor_id` | number | 用户或应用的 ID；`system`、`ops` 为 0，还没有账号或没登录的人（工号不存在的登录、自助注册）也是 0 |
| `actor_name` | string | 姓名、应用或群机器人的名称，取现在的（机器人删除后仍有名称）；`system` 为“系统”，`ops` 为“运维（imctl）”，`actor_id` 为 0 的人为“未登录” |
| `action` | string | 动作名 |
| `action_label` | string | 动作的中文名，如“强制下线” |
| `target` | string | 操作对象 `<类型>:<ID>`，如 `user:12`；没有时缺省 |
| `target_label` | string | 对象的中文说明，如“孙悦（IT0031）” |
| `summary` | string | 一句话摘要，如“强制下线 孙悦的浏览器终端”（原型“对象”列）。句子里的姓名、部门前后不加空格，如“查看孙悦（IT0031）的资料”；以前写入的不改 |
| `detail` | object | 详细信息，键随动作不同，见各模块文档 |
| `ip` | string | 来源 IP；`system`、`ops` 缺省 |

`actor_role`（对应 audit\_log.actor\_role）：

| 值 | 含义 | 原型“角色”列 |
| --- | --- | --- |
| `sysadmin` | 系统管理员在后台操作 | 系统管理员 |
| `dept_admin` | 部门管理员在后台操作 | 部门管理员 |
| `user` | 用户在客户端操作（有管理角色的人以普通用户身份操作也是 `user`） | 用户 |
| `app` | 应用或群机器人经开放接口调用，`actor_id` 为应用或机器人 ID，两种 ID 各编各的：动作是 `open.robot.push` 的为机器人，其余为应用 | 应用 |
| `system` | 服务端自动任务 | 自动任务 |
| `ops` | 服务器上的 imctl，`detail.os_user` 为系统账号 | 运维 |

`target` 的类型：`user`、`dept`、`device`、`conv`、`msg`（`<conv_id>:<seq>`）、`file`、`space`、`notice`、`app`、`robot`、`registration`、`import`、`visibility_rule`、`backup`、`settings`（如 `settings:login`）、`ai_provider`、`sso_notice`（一条单点退出通知）、`space_entry`（文件库的文件或文件夹）、`notice_draft` 等，新类型由各模块在自己的文档里注明。

### GET /api/v1/audit/logs

查询操作日志（原型 AdminAudit“操作日志”标签页）。

| 参数 | 说明 |
| --- | --- |
| `actor_id` | 操作人 ID；同时给 `actor_role` 才能区分用户和应用，不给时按用户查（含 `sysadmin`、`dept_admin`、`user` 三种身份） |
| `actor_role` | 操作人身份 |
| `action` | 完整的动作名 |
| `action_prefix` | 动作名前缀，如 `admin.`、`open.app.` |
| `target` | 操作对象，如 `user:12` |
| `q` | 在摘要和对象说明里查找的片段，不分大小写，最多 100 字 |
| `ip` | 来源 IP |
| `from`、`to` | 时间范围，含起点不含终点 |
| `cursor`、`limit` | 默认 50，最大 200 |

响应 200：`{items: 日志对象[], next_cursor}`，按时间从新到旧。

- 从 MySQL 查询，audit\_log 按 `at`、`actor_id`、`action`、`target` 建索引；`q` 是在已筛选的范围里逐行匹配，没有其他条件时只查最近 30 天。日志多到影响查询时再建 Elasticsearch 索引。
- 写一条 `audit.log.query`，`detail` 带全部条件；用 `cursor` 接着翻页不重复写（规则见「哪些操作写日志」）。
- 已按保留期清理的日志查不到。
- 同一毫秒的日志按 `id` 从大到小排，翻页不重不漏。

错误：`invalid_request`（400，参数不合法）、`forbidden`（403）、`rate_limited`（429）。

```json
{
  "items": [
    {"id": 120388, "at": "2026-12-15T01:12:00.000Z", "actor_role": "sysadmin", "actor_id": 9, "actor_name": "王强",
     "action": "admin.device.kick", "action_label": "强制下线",
     "target": "device:dv_7PzK…", "target_label": "孙悦（IT0031）", "summary": "强制下线 孙悦的浏览器终端",
     "detail": {"user_id": 31, "platform": "web"},
     "ip": "10.10.20.21"},
    {"id": 120301, "at": "2026-12-14T18:05:00.000Z", "actor_role": "system", "actor_id": 0, "actor_name": "系统",
     "action": "sso.session.cleanup", "action_label": "清理过期的单点登录会话", "summary": "结束已过期的单点登录会话 37 个",
     "detail": {"count": 37}}
  ],
  "next_cursor": "eyJpZCI6MTIwMzAxfQ"
}
```

### GET /api/v1/audit/actions

全部登记过的动作名，供筛选下拉框。响应 200：`{items: [{action, label, module}]}`，按动作名排列；`module` 是模块的中文名，如“管理后台”。内容即本文「已登记的动作」一表，由服务端代码里的一张注册表生成。

## 哈希链校验

技术设计「操作日志防篡改」：每条 `hash = SHA-256(上一条的 hash + 本条内容)`；应用的数据库账号对 audit\_log 只有插入和查询权限；每天把最新的 hash 写入系统日志和备份；`imctl audit verify` 校验。

### 计算方法

- `hash = hex(SHA-256(prev_hash + "\n" + 本条内容))`，小写十六进制 64 位；第一条的 `prev_hash` 为 64 个 `0`。
- 本条内容是 JSON 数组 `[id, at, actor_role, actor_id, action, target, target_label, summary, detail, ip]` 的紧凑序列化（UTF-8，`<`、`>`、`&` 不转义）：`at` 用 RFC 3339、UTC、写 6 位小数（库里精确到毫秒，后三位为 0）；`detail` 每一层的对象键都按字典序排列；空值写 `""` 或 `{}`，不省略。`target_label`、`summary` 是写入当时的说明，也算进哈希，改了同样查得出来。
- `target` 最多 100 字、`target_label` 300 字、`summary` 1000 字，`detail` 里每个字符串最多 1000 字，超出的截掉，末尾换成“…”：路径、工号等内容来自请求，日志又删不掉，不能让人塞进大段内容。
- `detail` 在库里存的就是参与计算的紧凑 JSON 文本，不用 MySQL 的 JSON 类型（它会改写键的顺序和数字）。
- `id` 取上一条的 `id + 1`（不用自增），中间缺号即说明有记录被删。
- 同时到达的日志合成一批，一次取锁、一个事务写完；等不到锁或数据库出错时重试两次，仍写不进去就把整条写进服务日志（`event` 为 `audit_write_failed`），不影响业务结果。
- 写入要串行：应用账号没有 `UPDATE` 权限，不能用 `SELECT … FOR UPDATE`，改用 MySQL 命名锁（`GET_LOCK('audit_log', 5)`）包住“读最后一条 → 计算 → 插入”。

### 每日锚定与校验

- 应用的数据库账号由 `imserver migrate` 限制权限：运行时设环境变量 `IM_MYSQL_ADMIN_DSN`（能建表、能授权、能读 `mysql` 库的账号，平时不给应用），迁移完就让 `IM_MYSQL_DSN` 的账号对 `audit_log` 只能查和写；管理账号、应用账号、清理用的账号（`IM_MYSQL_AUDIT_DSN`）要分开，有相同的就报错，不改权限。im-server、im-worker 启动时发现账号还能改删操作日志，会写一条 `WARN` 服务日志（`event` 为 `audit_log_writable`）。
- 每天 04:30 校验一次全链（运行记录 `audit_verify`，见 [monitor.md](monitor.md#定时任务)），并把当时最新一条的 `id` 和 `hash` 写入服务日志（JSON，`event` 为 `audit_anchor`）和 `/data/audit/anchors.log`（随每日备份带走；是否还要另存到别处见待确认 1）。
- 校验从保留期清理后的第一条开始，逐条检查：
  - 内容与 `hash` 相符，否则 `hash_mismatch`（内容被改）；
  - `prev_hash` 等于上一条的 `hash`，否则 `prev_mismatch`（中间被删或被插入）；
  - `id` 连续，否则 `id_gap`；
  - 与 `anchors.log` 里每个锚点的 `id`、`hash` 一致，否则 `anchor_mismatch`（整段被重算、重写；锚定过的日志已不存在时也算，说明链尾被截掉）。同一条锚定过几次的以最早一次为准：后来的可能是重写以后锚定的；
  - 起点之前不该有记录，否则 `prev_mismatch`（插进来的不接在链上，查询却会列出来）；清理中途断开时没删完的旧日志除外，它们同样要一条接一条、以清理记录收尾。`id` 必须大于 0，由数据库约束保证。
- 校验途中正好在清理时，从新的起点重新校验，不当成断裂。
- `anchors.log` 每行一个 JSON 对象 `{at, log_id, hash}`，只在末尾加行；清理记录另带 `pruned: true`，表示 ID 不大于 `log_id` 的日志已按保留期删除，校验从下一条接上。有一行读不懂时校验失败，不当成没有锚点。
- 每日任务的顺序是：校验、锚定开始校验时的最新一条、写一条 `audit.chain.verify`；发现断裂时锚点照写。锚点写不进文件时，这条日志仍写校验结果并注明，运行记录记为失败；已经查出断裂的，校验记录和告警仍按断裂算。
- 发现断裂：结果为 `broken`，记下第一处断裂的 `id`，触发 `audit_chain_broken` 告警（[monitor.md](monitor.md#告警)）。
- `imctl audit verify` 在服务器上做同样的校验，当场运行、不经任务队列，服务停着也能用；断裂时退出码为 1。结果也记一条运行记录（`trigger` 为 `imctl`）和一条操作日志（`actor_role` 为 `ops`，`detail` 带 `os_user`、`host`）。
- 校验记录存在定时任务运行记录里（[monitor.md](monitor.md#数据存放) 的 `job_runs`，`kind` 为 `audit_verify`；校验范围和结果放在 `stats`，手动发起的人放在 `operator_id`）；`latest_anchor` 取 `anchors.log` 的最后一行。
- 清理过期日志：只能由 `imctl audit prune` 用单独的数据库账号（环境变量 `IM_MYSQL_AUDIT_DSN`，`imserver migrate` 时也设了就给它授权）执行，由运维定期运行。先校验整条链，断了就不清理；删除前把被删的最后一条的 `id` 和 `hash` 记进 `anchors.log`，之后的校验从这里接上；中途断开时再执行一次会接着删；出错、按 Ctrl+C 或 SSH 断开时，已经删掉的也写一条 `ops.audit_prune`（`ok` 为 false）；用 `nohup` 运行的不受 SSH 断开影响，会继续跑完；每一批在一个事务里删，中断的那一批回滚，所以各条的 `deleted` 加起来就是总共删了多少（一条都没删时不写）。从最旧的一条删到第一条还没到期的为止，最新一条总是留着。清理后 imctl 直接写一条 `ops.audit_prune`（`detail` 同 [monitor.md](monitor.md#post-apiv1opsevents) 的运维事件，里面的 `detail` 为 `to_id`、`deleted`、`before`）。保留期不少于 6 个月（[admin.md](admin.md#消息与文件设置) 的 `audit_log_keep_months`）。

### GET /api/v1/audit/chain

响应 200（原型“哈希链校验结果显示”）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `state` | string | 最近一次完成的校验结果：`ok`、`broken`、`unknown`（还没校验过） |
| `latest_id`、`latest_hash` | number、string | 当前最新一条 |
| `pruned_before_id` | number | ID 小于它的日志已按保留期清理；没清理过为 0 |
| `latest_anchor` | object \| null | 最近一次锚定 `{at, log_id, hash}`；还没有锚定过、或者锚点文件读不到时为 null |
| `anchor_unreadable` | boolean | `latest_anchor` 为 null 时：锚点文件读不了、被改坏，或者每日任务做完过、文件却不见了。`latest_anchor` 有值时：最早的日志不是第 1 条、又没有清理记录，可能是锚点文件丢失过（之后每日任务又新建了一个），也可能是日志被人直接删除，直到运维处理。为 true 时 `pruned_before_id` 为 0 但不代表没有清理过，其他字段照常返回；页面提示联系运维 |
| `running` | object \| null | 正在进行的校验 |
| `history` | object[] | 最近 30 次已结束的校验，从新到旧；都没有做成时，末尾另加最近一次有结论的（`state` 就是它的结果） |

校验记录：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 校验记录 ID（即运行记录 ID） |
| `trigger` | string | `schedule`、`manual`（系统管理员发起）、`imctl` |
| `operator` | object \| null | 发起校验的系统管理员 |
| `status` | string | `running`、`ok`、`broken`、`failed`（没能完成，如数据库不可用、锚点写不进文件；查出断裂后锚点才写不进去的是 `broken`，`msg` 里写明） |
| `started_at`、`finished_at` | string | 开始和结束时间 |
| `from_id`、`to_id` | number | 校验的范围；进行中时是现在的第一条到最新一条 |
| `checked` | number | 已校验条数，遇到断裂就停；进行中时按进度估算 |
| `broken_at_id` | number \| null | 第一处断裂 |
| `broken_reason` | string | `hash_mismatch`、`prev_mismatch`、`id_gap`、`anchor_mismatch` |
| `msg` | string | 中文说明，如“第 120388 条的内容与哈希不符，可能被修改” |

### POST /api/v1/audit/chain/verify

立即校验一次全链，由 im-worker 执行。请求体为空。响应 202：校验记录（`running`）；日志很少时返回的可能已经是结果。速度估计约每 10 万条 1 秒，页面每 2 秒查一次 `GET /api/v1/audit/chain` 直到结束。

错误：`verify_running`（409，已有一次校验在进行，`details.verify_id`）。

## 哪些操作写日志

技术设计「权限」要求管理员的操作写入操作日志；「操作日志防篡改」「统一认证」「开放平台」另外要求下载、预览、单点登录、开放接口调用写日志。各模块按下表统一：

| 类别 | 写不写 | 说明 |
| --- | --- | --- |
| 系统管理员、部门管理员的写操作 | 写 | 全部写操作，成功后写一条；参数错误、冲突等失败不写。部门管理员在管辖范围内新建、禁用、启用人员，重置密码，审核注册申请，调整所属部门等，动作名与系统管理员相同，`actor_role` 为 `dept_admin` |
| 系统管理员、部门管理员查看个人信息 | 写 | 返回人员资料、登录记录、终端、注册申请、应用调用记录、单点登录最近登录等个人信息的列表（接着翻页不重复写）、详情和导出 |
| 系统管理员查询操作日志、校验哈希链 | 写 | `audit.log.query`（接着翻页不重复写）、`audit.chain.verify` |
| 系统管理员查看运行数据和配置 | 不写 | 概览、告警、任务、集群、备份、各类设置的读取；这些页面会自动刷新，全写只会淹没有用的记录 |
| 后台和操作日志接口上被拒绝的请求 | 写 | 403 `forbidden` 写一条 `admin.denied` 或 `audit.denied`，`detail` 带方法和路径（最多 200 字）；同一人同一路径 1 分钟内只写一条，便于发现越权尝试。批量操作整个请求是 200、其中有人因越权失败的，也写一条，带上这些人的 ID |
| 用户在客户端的操作 | 按各模块文档 | 登录与账号（[auth.md](auth.md)）、文件下载与预览（[files.md](files.md)）、文件库（[spaces.md](spaces.md)）、公告（[notices.md](notices.md)）、工作台（[workbench.md](workbench.md)）；聊天操作不写（[convs.md](convs.md)） |
| 单点登录、开放接口调用、机器人推送 | 写 | [../sso.md](../sso.md)、[../open.md](../open.md)、[../hooks.md](../hooks.md) |
| 自动任务 | 删除数据或影响账号的写 | 保留期清理、blob 回收、单点登录会话清理、索引修复等；`actor_role` 为 `system` |
| imctl 的运维操作 | 写 | 经 [monitor.md](monitor.md#运维接口) 回写，`actor_role` 为 `ops` |

- 列表翻页不重复写：第一页总是写；后面的页，同一人用同样的条件 10 分钟内已有记录时不写，没有时（直接从第 2 页查起、自己拼 `cursor`、隔了很久再翻）照写。Redis 不可用时每一页都写。
- 不记：密码、令牌、票据、密钥、Webhook 地址；消息正文和文件内容。
- 「管理后台与审计 · 操作日志」提供写入方法（`audit` 包的 `Log`），各模块在业务提交之后调用。登录、文件、文件库、公告、管理后台、搜索索引任务、开放平台、统一认证、工作台和运维接口（备份、恢复、升级等由 imctl 回写的操作）都已接上；AI 助手由它的交付项接上。

## action 命名

### 规则

1. 形如 `<模块>.<动作>` 或 `<模块>.<对象>.<动作>`，两段或三段；全部小写，只用 `a-z`、`0-9` 和下划线，段内单词用下划线连接。
2. **模块**：服务端模块名，即技术设计「服务端模块」的 Go 包名：`auth`、`org`、`im`、`file`、`notice`、`space`、`search`、`ca`、`admin`、`audit`（操作日志）、`open`、`sso`、`ai`、`task`，以及代码里另建的包（如 `workbench`、`client`）；服务器上 imctl 的操作用 `ops`。应用和群机器人属于 `open` 包。
3. **对象**：单数名词，如 `user`、`dept`、`device`、`message`、`provider`；对象就是模块本身时省略（`auth.login`、`notice.publish`）。
4. **动作**：动词或动宾短语，常用词统一为：`create`、`update`、`delete`、`enable`、`disable`、`query`（列表、检索）、`view`（详情）、`export`、`download`、`preview`、`run`（任务执行一次）、`denied`（被拒绝）。
5. 同一件事只用一个名字。新动作在服务端注册表里登记中文名和所属模块，`GET /api/v1/audit/actions` 据此返回。

### 已登记的动作

本表是初始清单，各文档已按“动作”列统一；新增动作按上面的规则命名并登记在这里。

| 动作 | 中文名 | 来源 |
| --- | --- | --- |
| `auth.login`、`auth.login_failed`、`auth.locked`、`auth.logout` | 登录、登录失败、账号锁定、退出登录 | [auth.md](auth.md) |
| `auth.password_changed`、`auth.kicked`、`auth.device_logout`、`auth.refresh_reused`、`auth.device_wiped` | 修改密码、被挤下线、让其他终端下线、刷新令牌被重复使用、收到远程擦除 | [auth.md](auth.md) |
| `auth.register_submitted`、`auth.register_updated` | 提交注册申请、修改注册申请 | [auth.md](auth.md) |
| `admin.user.query`、`view`、`create`、`update`、`disable`、`disable_cleanup`、`enable`、`reset_password`、`unlock`、`export` | 查询人员、查看人员、新建人员、修改人员、禁用账号、禁用账号后的处理（转让群主、删除共享）、恢复账号、重置密码、解除锁定、导出人员 | [admin.md](admin.md) |
| `admin.locked_user.query` | 查看锁定账号 | [admin.md](admin.md) |
| `admin.role.update` | 设置管理角色 | [admin.md](admin.md) |
| `admin.dept.create`、`update`、`sort`、`delete`、`set_admins` | 新建部门、修改部门、部门排序、删除部门、设置部门管理员 | [admin.md](admin.md) |
| `admin.import.upload`、`confirm`、`passwords_download`、`issues_download` | 上传导入文件、确认导入、下载初始密码、下载导入问题清单 | [admin.md](admin.md) |
| `admin.registration.query`、`approve`、`reject` | 查看注册申请、通过注册申请、退回注册申请 | [admin.md](admin.md) |
| `admin.visibility_rule.create`、`update`、`delete` | 新建、修改、删除可见性规则 | [admin.md](admin.md) |
| `admin.field_visibility.update` | 设置资料字段可见范围 | [admin.md](admin.md) |
| `admin.device.query`、`kick`、`wipe` | 查看终端、强制下线、远程擦除 | [admin.md](admin.md) |
| `admin.settings.update` | 修改系统设置 | [admin.md](admin.md) |
| `admin.dead_task.requeue`、`discard` | 重新投递失败的后台任务、放弃失败的后台任务 | [monitor.md](monitor.md) |
| `admin.retention.run`、`admin.blob_gc.run` | 保留期清理、回收无引用文件 | [monitor.md](monitor.md) |
| `admin.denied`、`audit.denied` | 后台接口、操作日志接口拒绝访问 | 本文 |
| `audit.log.query` | 查询操作日志 | 本文 |
| `audit.chain.verify` | 校验哈希链。系统管理员发起时写一条（`sysadmin`，带 IP，`detail` 为 `verify_id`、`trigger`）；每次校验结束再写一条结果（`system`，用 imctl 校验时为 `ops`），`detail` 为 `verify_id`、`trigger`、`status`、`from_id`、`to_id`、`checked`、`broken_at_id`、`broken_reason`，每日任务另带当天的锚点 `anchor` | 本文 |
| `search.reconcile.run`、`search.reindex.run` | 搜索索引对账修复、重建搜索索引（用 imctl 发起时写一条，带系统账号；结束时再写一条结果） | [monitor.md](monitor.md) |
| `ops.backup`、`ops.unlock`、`ops.join`、`ops.leave`、`ops.switchover`、`ops.failover`、`ops.fencing`、`ops.upgrade`、`ops.rollback`、`ops.restore`、`ops.audit_prune` | 备份、解锁、加入集群、退出集群、主备切换、故障切换、隔离故障节点、升级、回滚、恢复、清理操作日志 | [monitor.md](monitor.md) |
| `ops.admin_create`、`ops.admin_reset_password` | 在服务器上创建系统内置管理员、重置它的密码（`target` 为 `user:<内置管理员的用户 ID>`；`detail` 为 `os_user`、`host`，重置时另有 `revoked_devices`，创建时一起建了最上级部门、作废了注册申请的另有 `root_dept_id`、`voided_registrations`） | [auth.md](auth.md#内置管理员) |
| `file.download`、`file.preview`、`file.upload_cleanup` | 下载文件、预览文件、清理没有用掉的文件（自动任务） | [files.md](files.md) |
| `space.open`、`mkdir`、`add_file`、`rename`、`move`、`delete`、`restore`、`set_perm`、`set_quota` | 文件库操作 | [spaces.md](spaces.md) |
| `space.restore_version`、`share`、`purge`、`empty_trash`、`trash_purge`、`delete_space` | 恢复旧版本、设置共享、彻底删除回收站的一项、清空回收站、清理到期的回收站（自动任务）、后台删除空间 | [spaces.md](spaces.md) |
| `notice.publish`、`notice.remind`、`notice.recall` | 发布、提醒、撤回公告 | [notices.md](notices.md) |
| `notice.draft_save`、`notice.draft_delete` | 保存、删除公告草稿 | [notices.md](notices.md) |
| `workbench.login_code` | 工作台免密登录码 | [workbench.md](workbench.md) |
| `sso.login`、`sso.logout`、`sso.code_exchange`、`sso.logout_notify` | 单点登录、单点退出、换取登录码、退出通知 | [../sso.md](../sso.md) |
| `sso.session.cleanup` | 清理过期的单点登录会话（自动任务，原型 AdminAudit） | [../sso.md](../sso.md) |
| `sso.settings.update`、`sso.key.rotate` | 修改统一认证设置、轮换签名密钥 | [apps.md](apps.md) |
| `open.call.query`、`sso.login_record.query` | 查看应用调用记录、查看单点登录最近登录 | [apps.md](apps.md) |
| `open.app.create`、`update`、`enable`、`disable`、`icon_update`、`secret_rotate`、`call_retry` | 应用管理 | [apps.md](apps.md) |
| `open.robot.create`、`update`、`delete`、`enable`、`disable`、`key_reset`、`sign_secret_reset`、`settings_update` | 群机器人管理 | [apps.md](apps.md) |
| `open.robot.push` | 机器人推送 | [../hooks.md](../hooks.md) |
| `open.token.issue` | 换取开放接口令牌 | [../open.md](../open.md) |
| `open.message.send`、`open.message.recall`、`open.card.update`、`open.file.upload`、`open.contact.read`、`open.contact.resolve` | 开放接口调用 | [../open.md](../open.md) |
| `ai.provider.create`、`update`、`delete`、`test`，`ai.route.update`，`ai.settings.update`，`ai.public.enable`、`disable`，`ai.sensitive_words.update`，`ai.usage.export`，`ai.kb.rebuild`、`retry` | AI 设置与知识库 | [ai.md](ai.md) |

- 表中“、”后省略了前缀，如 `admin.user.view` 写作 `view`。
- 两段式里“动宾”写法（`space.add_file`、`open.robot.key_reset`）符合规则，不必改。
- 部门管理员和系统管理员做同一件事用同一个动作名，靠日志对象的 `actor_role` 区分。

## 错误码

本文新增的错误码（Go 常量在 `audit.go`），通用错误码见 [README.md](../README.md)：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `verify_running` | 409 | 已有一次哈希链校验在进行 | `verify_id` |

## 频率限制

查询操作日志每人每分钟 60 次。超过返回 429 `rate_limited`。立即校验同一时间只能有一次（`verify_running`）。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **被拒绝请求的日志去重**：同一人同一路径 1 分钟内只写一条 `admin.denied` 或 `audit.denied`（既能发现越权尝试，又不被重试刷屏）。
- **翻页不重复写的时间**：10 分钟（正常翻页够用；隔得更久再翻，多记一条）。
- **操作日志的默认查询范围**：没有其他条件时只查最近 30 天（`q` 在 MySQL 里逐行匹配，范围太大会慢；日志多到影响查询时再建 Elasticsearch 索引）。
- **查询操作日志的频率限制**：每人每分钟 60 次（正常翻页用不到这么多）。

## 待确认

1. **锚点存放**：本文写服务日志和 `/data/audit/anchors.log`（随备份）。如要求离开本机保存（防止有人同时改库和文件），可让 imctl 在每日备份时把锚点另抄一份到备份目标。由运维在「部署、运维与高可用 · imctl、离线包、备份恢复与升级」定。
2. **回滚或恢复备份后锚点如何接续**：数据库退回到较早的状态后，最新的 `id` 会小于已有的锚点，校验会报 `anchor_mismatch`。怎么确认和接续，留给「部署、运维与高可用 · imctl、离线包、备份恢复与升级」定。
   - **不处理的后果**：每天都报断裂，告警不恢复；`imctl audit prune` 先校验，断了就不清理，过期的日志一直留着。以后写的日志会重新用到那些 `id`，锚点以最早的一次为准，所以不会自己好。
   - **现在能做的**：把同一次备份里的 `anchors.log` 一起退回去，校验就能通过。换下来的那份改名留存，并另外写明是哪一次恢复：截掉日志再换锚点文件，从校验结果上看和恢复是一样的，只能靠留存的文件和服务日志里的 `audit_anchor` 分辨。
   - **备份时的先后**：先抄 `anchors.log`，再备份数据库，期间不运行 `imctl audit prune`。反过来做，中间正好锚定过一次的，恢复以后锚点会比数据库新；抄完锚点、备份数据库以前清理过的，恢复以后缺清理记录，会报 `id_gap`。
   - **要定的**：是否由 `imctl` 在恢复时自动做这两步，并写一条操作日志，带上备份的编号和换下来的最后一个锚点（`id`、`hash`）；由谁确认。
