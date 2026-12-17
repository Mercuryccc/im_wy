# 审计接口（/api/v1/audit）

**状态**：草案。提供方 A 的「管理后台与审计 · 审计与操作日志」，使用方 A 的「管理后台与审计 · 审计控制台」；本文的「哪些操作写日志」「action 命名」各模块写操作日志时都要遵守。

- 依据：技术设计「安全设计 · 权限」「安全设计 · 操作日志防篡改」「全文搜索 · 审计检索」「数据模型」（audit\_log）「消息同步 · 保留期清理」，需求「角色与权限」「管理后台规则 · 消息审计」「数据保留」，原型 AdminAudit。
- Go 协议结构见 `server/internal/protocol/audit.go`；开工时按本文做接口桩，再把状态改为「接口桩」。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。
- 相关接口：
  - AI 公网留存和 AI 调用记录的审计接口（`/api/v1/audit/ai-logs`、`/api/v1/audit/ai-calls`）见 [ai.md](ai.md)，页面归「AI 助手 · AI 后台页面」；
  - 消息对象见 [../messages.md](../messages.md)；审计控制台里选人用 [admin.md](admin.md#get-apiv1adminuser-search) 的人员检索；
  - 操作日志里各模块的动作见各自文档，命名以本文为准。

## 接口一览

| 方法与路径 | 用途 | 操作日志 |
| --- | --- | --- |
| `GET /api/v1/audit/messages` | 按人员、会话、时间、关键词组合检索聊天记录 | 写（每次检索一条），`audit.message.query` |
| `GET /api/v1/audit/files` | 按同样的条件检索聊天文件 | 写，`audit.file.query` |
| `GET /api/v1/audit/files/{file_id}/download` | 下载聊天文件原件 | 写，`audit.file.download` |
| `POST /api/v1/audit/files/{file_id}/download-ticket` | 申请一次性下载票据（浏览器原生下载用） | 不写（下载时写） |
| `GET /api/v1/audit/convs` | 检索会话（含已解散的群和已退出的成员） | 写，`audit.conv.query` |
| `GET /api/v1/audit/convs/{conv_id}` | 会话详情和全部成员（含已离开的） | 写，`audit.conv.view` |
| `GET /api/v1/audit/convs/{conv_id}/messages` | 会话上下文：按序号取一段连续的消息 | 写，`audit.conv.context` |
| `POST /api/v1/audit/exports` | 创建导出（聊天记录或聊天文件，异步） | 写，`audit.export.create` |
| `GET /api/v1/audit/exports` | 本人的导出记录 | 不写 |
| `GET /api/v1/audit/exports/{export_id}` | 导出进度 | 不写 |
| `GET /api/v1/audit/exports/{export_id}/download` | 下载导出文件 | 写，`audit.export.download` |
| `POST /api/v1/audit/exports/{export_id}/download-ticket` | 申请一次性下载票据 | 不写（下载时写） |
| `GET /api/v1/audit/logs` | 查询操作日志 | 写（第一页），`audit.log.query` |
| `GET /api/v1/audit/actions` | 全部动作名和中文名（筛选下拉框用） | 不写 |
| `GET /api/v1/audit/chain` | 哈希链状态和最近的校验结果 | 不写 |
| `POST /api/v1/audit/chain/verify` | 立即校验一次哈希链 | 写，`audit.chain.verify` |

本文共 16 个接口。全部只有审计员能调。

## 通用规则

### 谁能调

- 只有审计员（`auditor`）。系统管理员、部门管理员和普通用户一律返回 403 `forbidden`，并写一条 `audit.denied`（见「哪些操作写日志」）。
- 系统管理员和审计员互斥（[admin.md](admin.md#管理角色)），所以系统管理员拿不到本文的任何数据（需求「角色与权限」：系统管理员不能查看聊天内容和审计记录）。
- 审计员不能修改任何配置和数据（技术设计「权限」）。本文的 POST 只创建导出、票据和一次校验，不改业务数据；审计员调用 `/api/v1/admin/*` 的写接口一律返回 `forbidden`（只读的部门树和人员检索除外，见 [admin.md](admin.md#角色与管理范围)）。

### 检索范围

技术设计「全文搜索 · 审计检索」：审计检索同样查 Elasticsearch，但不加会话成员过滤。

- 不按会话成员、入群时间、通讯录可见性过滤：任何单聊、群聊、应用会话（含 AI 助手会话）的消息都能查到。
- 包含已撤回的消息（带原内容）和降级期间直连发送、恢复后补传的消息，结果上用 `flags` 标出（原型“标记”列：已撤回、降级期间 · 已补传）。
- 已按保留期清理的数据查不到：消息和索引文档已删除（需求「数据保留」）。Elasticsearch 返回一页结果后，回 MySQL 复核消息仍存在，并取最新的撤回状态。
- 检索超时 10 秒（普通搜索为 2 秒，审计要求查全，待确认），超时返回 422 `search_too_broad`（同 [search.md](search.md)）。Elasticsearch 不可用时返回 503 `unavailable`；会话上下文从 MySQL 取，不受影响。

### 对象

**会话引用** `conv`：`{id, type, name}`。`type` 为 `direct`、`group`、`app`；`name` 对群聊是群名，对单聊是“张伟 与 王强”，对应用会话是“李娜 · AI 助手”（原型“张伟 与 王强（单聊）”）。

**参与方** `sender`、`parties[]`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | `user`、`app`、`robot`、`system`，同消息的 `sender_kind` |
| `id` | number | 用户、应用或机器人的 ID；`system` 为 0 |
| `name` | string | 姓名或应用名 |
| `username` | string | 工号，只对 `user` 出现 |
| `disabled` | boolean | 账号已停用（离职）时为 true |

**标记** `flags`：`recalled`（已撤回）、`backfilled`（降级期间补传，即消息的 `origin` 为 `p2p`）；没有时为 `[]`。

**命中片段** `highlight`：标记方式同 [search.md](search.md#命中片段与高亮)，客户端按纯文本显示。

### 分页

游标分页（[README.md](../README.md)）：`cursor`、`limit`，响应 `{items, next_cursor}`。

## GET /api/v1/audit/messages

检索聊天记录（原型 AdminAudit“聊天记录”）。

查询参数（数组参数在查询串里重复出现，如 `sender_ids=12&sender_ids=15`）：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `q` | string | 关键词，在消息的检索文本里查找（文字正文、文件名等，同 [search.md](search.md)）；可空 |
| `sender_ids` | number[] | 发送人（用户），最多 20 个（原型“人员”） |
| `member_id` | number | 会话成员：只查此人参与过的会话（含已退出的群）里的全部消息，不论谁发的 |
| `conv_id` | number | 只查这个会话（原型“会话”） |
| `conv_type` | string | `direct`、`group`、`app` |
| `kinds` | string[] | 消息类型：`text`、`image`、`file`、`markdown`、`link`、`card`、`system`；默认除 `system` 外的全部 |
| `from`、`to` | string | 消息时间范围，含起点不含终点（原型“时间 至”） |
| `exclude_recalled` | boolean | 为 true 时不含已撤回的消息；默认包含（原型“包含已撤回的消息”默认勾选） |
| `origin` | string | `online` 或 `p2p`（只看降级补传的） |
| `cursor`、`limit` | — | 默认 50，最大 200 |

- 所有条件可以组合，都不给时按时间倒序列出全部消息。
- `member_id` 取会话成员表里此人的全部会话（含已离开的），不按他的入群、离开时间截断（待确认）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 命中的消息，按时间从新到旧 |
| `items[].message` | object | 完整的消息对象（[../messages.md](../messages.md)）；已撤回的消息也带原内容 `content`，`recalled` 说明撤回人和时间 |
| `items[].conv` | object | 会话引用 |
| `items[].sender` | object | 发送方（参与方对象） |
| `items[].flags` | string[] | 标记 |
| `items[].highlight` | string | 命中片段；没有关键词时缺省 |
| `next_cursor` | string | 下一页 |
| `total` | number | 命中总数 |
| `total_capped` | boolean | 命中超过 10000 条，`total` 只是下限 |

- 每次检索写一条操作日志 `audit.message.query`，`detail` 记全部条件和 `total`；用 `cursor` 翻页不再写（原型“本次查询已记入操作日志”）。

错误：`invalid_request`（400，参数不合法、`cursor` 与条件不符）、`forbidden`（403）、`search_too_broad`（422）、`unavailable`（503）、`rate_limited`（429）。

```json
{
  "items": [
    {
      "message": {"conv_id": 2048, "seq": 5530, "id": "01JH9C6Z…", "sender_kind": "user", "sender_id": 2, "kind": "text",
                  "content": {"text": "明天下午三点评审，地点待定。"}, "hlc": "…", "created_at": "2026-12-15T02:39:00.000Z", "origin": "online",
                  "recalled": {"by": 2, "at": "2026-12-15T02:39:40.000Z"}},
      "conv": {"id": 2048, "type": "group", "name": "信息技术部"},
      "sender": {"kind": "user", "id": 2, "name": "李娜", "username": "IT0002"},
      "flags": ["recalled"],
      "highlight": "明天下午三点评审，地点待定。"
    }
  ],
  "next_cursor": "", "total": 6, "total_capped": false
}
```

## GET /api/v1/audit/files

检索聊天文件（文件消息、图片消息里的文件；原型“文件 · 按上方相同条件查询”）。

查询参数：`q`（在文件名和抽取的正文里查找）、`sender_ids`、`member_id`、`conv_id`、`conv_type`、`exts`（扩展名，小写不带点）、`from`、`to`、`exclude_recalled`、`cursor`、`limit`，含义同聊天记录检索。

响应 200：`{items, next_cursor, total, total_capped}`，按发送时间从新到旧：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `file` | object | `{id, name, size, mime}` |
| `msg_id`、`seq` | string、number | 所在消息，供打开会话上下文 |
| `msg_kind` | string | `file` 或 `image` |
| `conv` | object | 会话引用 |
| `sender` | object | 发送方 |
| `sent_at` | string | 发送时间 |
| `flags` | string[] | 标记 |
| `highlight` | string | 文件名或正文里的命中片段 |

- 只含聊天文件。原型的文件列表里还有“信息技术部空间”的文件，技术设计和开发计划只写“聊天文件”，文件库的文件不在 V1 审计范围（待确认）。
- 已撤回消息里的文件同样能查到和下载（撤回不删除文件记录，[files.md](files.md)）。

错误同聊天记录检索。

## GET /api/v1/audit/files/{file_id}/download

下载聊天文件原件（原型“下载原文件同样写入操作日志”）。

- 认证：`Authorization` 请求头；或查询参数 `ticket`（浏览器原生下载），规则同 [files.md](files.md) 的下载票据。
- 支持 `Range`；响应头带 `Content-Disposition: attachment` 和 `X-Content-Type-Options: nosniff`。
- 只能下载聊天文件；已撤回的也能下载；已过保留期的返回 404 `not_found`。
- 写操作日志 `audit.file.download`，`target` 为 `file:<id>`，`detail` 带文件名、所在会话、是否用票据；同一终端对同一文件 10 分钟内的 Range 续传只记一条（同 [files.md](files.md)）。

错误：`not_found`（404）、`download_ticket_invalid`（403，同 [files.md](files.md)）、`range_not_satisfiable`（416）。

## POST /api/v1/audit/files/{file_id}/download-ticket

申请一次性下载票据。请求体为空。响应 200 同 [files.md](files.md) 的 `POST /api/v1/files/{file_id}/download-ticket`（Go 结构 `FileDownloadTicketResponse`），`url` 指向本文的下载地址。

## GET /api/v1/audit/convs

检索会话，供“会话”筛选框和从人员找会话。

| 参数 | 说明 |
| --- | --- |
| `q` | 群名里的片段，或单聊、应用会话参与人的姓名、工号 |
| `member_id` | 只列此人参与过的会话（含已退出的群） |
| `type` | `direct`、`group`、`app` |
| `cursor`、`limit` | 默认 50，最大 200 |

响应 200：`{items, next_cursor}`，按最后一条消息的时间从新到旧：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id`、`type`、`name` | — | 同会话引用 |
| `dissolved` | boolean | 群已解散 |
| `owner` | object | 群主 `{id, display_name}`，只对群聊出现 |
| `parties` | object[] | 单聊的双方、应用会话的用户和应用；群聊不出现 |
| `member_count` | number | 当前在会话里的人数 |
| `created_at` | string | 创建时间 |
| `last_msg_at` | string \| null | 最后一条消息的时间 |
| `max_seq` | number | 当前最大序号 |
| `purged_until_seq` | number | 保留期清理已删到的序号（不大于它的消息已删除）；没清理过为 0 |

## GET /api/v1/audit/convs/{conv_id}

会话详情。响应 200：`{conv, members}`：

| 字段 | 说明 |
| --- | --- |
| `conv` | 同上一个接口的一项 |
| `members[].user` | 参与方对象 |
| `members[].role` | 当前或离开时的角色：`owner`、`admin`、`member` |
| `members[].joined_at`、`joined_seq` | 最近一次入群的时间和序号 |
| `members[].left_at` | 离开时间，仍在会话里为 null |
| `members[].left_reason` | `left`（自己退群）或 `removed`（被移出）；仍在会话里时缺省 |

- 成员按在会话里的在前、已离开的在后，各自按入群先后排列。
- 一人多次进出同一个群时只给最近一次；完整经过见会话里的 system 消息（[convs.md](convs.md)）。

错误：`not_found`（404）。

## GET /api/v1/audit/convs/{conv_id}/messages

会话上下文：按序号取一段连续的消息（原型里点一条结果查看前后的聊天）。从 MySQL 读取，不经 Elasticsearch。

| 参数 | 说明 |
| --- | --- |
| `around_seq` | 以这条消息为中心，前后各取 `limit/2` 条 |
| `before_seq` | 取序号小于它的 `limit` 条（往前翻） |
| `after_seq` | 取序号大于它的 `limit` 条（往后翻） |
| `limit` | 默认 50，最大 200 |

三种定位选一种，都不给时取最新的 `limit` 条。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 消息对象，按序号从小到大；含 system 消息（入群、退群、撤回等）；已撤回的带原内容 |
| `parties` | object[] | 这些消息里出现的发送方和 system 消息里提到的人，供显示姓名 |
| `has_before`、`has_after` | boolean | 前后是否还有消息（到第一条或保留期截止处为 false） |
| `purged_until_seq` | number | 同会话列表 |

- 每次调用写一条 `audit.conv.context`，`detail` 带会话 ID 和返回的序号范围。

错误：`not_found`（404）、`invalid_request`（400，同时给了两种定位）。

## 导出

导出聊天记录和聊天文件，异步生成后下载（技术设计「审计检索」：导出本身写日志）。

### 规则

| 项目 | 规则 |
| --- | --- |
| 内容和格式 | 聊天记录：`xlsx`（一条消息一行）或 `html`（按会话分页的网页，图片一并打包，压缩为 zip；原型“HTML（含图片和文件链接）”）；聊天文件：`zip`（原文件按会话分目录，附清单 `清单.xlsx`） |
| 上限 | 聊天记录每次最多 10 万条；聊天文件每次最多 2000 个、合计 20 GB（待确认） |
| 并发 | 每个审计员同时只能有一个排队或进行中的导出 |
| 保存 | 导出文件放在 `/data` 的加密卷上，完成后 24 小时删除，状态变为 `expired` |
| 可见范围 | 只有创建者本人能看到和下载自己的导出 |
| 数据 | 与检索相同：含已撤回和降级补传的（带标记），不含已过保留期的；生成期间被清理的数据不导出 |

- `xlsx` 的列：时间、会话、会话类型、发送人、工号、消息类型、内容（文字原文；文件写“[文件] 名称（大小）”；图片写“[图片] 名称”）、标记、撤回时间、会话 ID、序号、消息 ID。
- `html` 里文件只显示名称、大小和文件 ID，不含原件；要原件用聊天文件导出（待确认）。
- 由 im-worker 生成，生成时用的是创建时的条件，不随之后的数据变化重算 `count` 的上限检查。

### POST /api/v1/audit/exports

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | string | 是 | `messages`（聊天记录）或 `files`（聊天文件） |
| `format` | string | 是 | `messages` 用 `xlsx` 或 `html`；`files` 用 `zip` |
| `messages` | object | `kind` 为 `messages` 时必填 | 条件，字段同 `GET /api/v1/audit/messages` 的查询参数（不用 `cursor`、`limit`） |
| `files` | object | `kind` 为 `files` 时必填 | 条件，字段同 `GET /api/v1/audit/files` |

响应 202：导出对象，`status` 为 `queued`。创建时先按条件计数，超过上限直接拒绝。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `export_busy` | 409 | 你已有一个导出在排队或进行中 | `export_id` |
| `export_too_large` | 400 | 超过单次导出上限，请缩小范围 | `count`、`max_count`；文件另有 `bytes`、`max_bytes` |
| `invalid_request` | 400 | `kind`、`format` 不对或缺条件 | `fields` |
| `search_too_broad`、`unavailable` | 422、503 | 同检索 | — |

```json
{"kind": "messages", "format": "xlsx", "messages": {"q": "评审", "from": "2026-11-30T16:00:00.000Z", "to": "2026-12-15T16:00:00.000Z"}}
```

### 导出对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 导出 ID |
| `kind`、`format` | string | 同请求 |
| `status` | string | `queued`、`running`、`done`、`failed`、`expired` |
| `progress` | number | 0–100 |
| `conditions` | string | 条件的中文说明，如“关键词“评审”，12-01 至 12-15” |
| `count` | number | 导出的消息条数或文件个数，完成后出现 |
| `file_name` | string | 如 `聊天记录-20261215-1056.xlsx`，完成后出现 |
| `size` | number | 字节数，完成后出现 |
| `sha256` | string | 导出文件的 SHA-256，完成后出现，供核对 |
| `created_at` | string | 创建时间 |
| `finished_at` | string \| null | 完成或失败的时间 |
| `expires_at` | string \| null | 删除时间（完成后 24 小时） |
| `error` | string | 失败原因 |

### GET /api/v1/audit/exports

本人的导出记录，参数 `cursor`、`limit`（默认 20，最大 100）。响应 200：`{items: 导出对象[], next_cursor}`，按创建时间从新到旧。

### GET /api/v1/audit/exports/{export_id}

导出进度。页面每 2 秒查一次，直到 `done` 或 `failed`。响应 200：导出对象。错误：`not_found`（404，不存在或不是本人的）。

### GET /api/v1/audit/exports/{export_id}/download

下载导出文件。认证同聊天文件下载（请求头或 `ticket`）。每次下载写 `audit.export.download`。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `export_not_ready` | 409 | 还没完成 |
| `export_expired` | 410 | 已过期删除，请重新导出 |
| `not_found` | 404 | 不存在或不是本人的 |
| `download_ticket_invalid` | 403 | 票据无效 |

### POST /api/v1/audit/exports/{export_id}/download-ticket

同聊天文件的下载票据，`url` 指向导出文件的下载地址。错误同上。

## 操作日志

### 日志对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 日志 ID，连续递增 |
| `at` | string | 发生时间 |
| `actor_role` | string | 操作人身份，见下表 |
| `actor_id` | number | 用户或应用的 ID；`system`、`ops` 为 0 |
| `actor_name` | string | 姓名或应用名；`system` 为“系统”，`ops` 为“运维（imctl）” |
| `action` | string | 动作名 |
| `action_label` | string | 动作的中文名，如“导出聊天记录” |
| `target` | string | 操作对象 `<类型>:<ID>`，如 `user:12`；没有时缺省 |
| `target_label` | string | 对象的中文说明，如“张伟（IT0012）” |
| `summary` | string | 一句话摘要，如“关键词“评审”，12-01 至 12-15，Excel”（原型“对象”列） |
| `detail` | object | 详细信息，键随动作不同，见各模块文档 |
| `ip` | string | 来源 IP；`system`、`ops` 缺省 |

`actor_role`（对应 audit\_log.actor\_role）：

| 值 | 含义 | 原型“角色”列 |
| --- | --- | --- |
| `sysadmin` | 系统管理员在后台操作 | 系统管理员 |
| `auditor` | 审计员在审计控制台操作 | 审计员 |
| `dept_admin` | 部门管理员在后台操作 | 部门管理员 |
| `user` | 用户在客户端操作（有管理角色的人以普通用户身份操作也是 `user`） | 用户 |
| `app` | 应用或群机器人经开放接口调用，`actor_id` 为应用或机器人 ID | 应用 |
| `system` | 服务端自动任务 | 自动任务 |
| `ops` | 服务器上的 imctl，`detail.os_user` 为系统账号 | 运维 |

`target` 的类型：`user`、`dept`、`device`、`conv`、`msg`（`<conv_id>:<seq>`）、`file`、`space`、`notice`、`app`、`robot`、`registration`、`import`、`visibility_rule`、`backup`、`export`、`settings`（如 `settings:login`）、`ai_provider` 等，新类型由各模块在自己的文档里注明。

### GET /api/v1/audit/logs

查询操作日志（原型“操作日志”标签页）。

| 参数 | 说明 |
| --- | --- |
| `actor_id` | 操作人 ID；同时给 `actor_role` 才能区分用户和应用，不给时按用户查 |
| `actor_role` | 操作人身份 |
| `action` | 完整的动作名 |
| `action_prefix` | 动作名前缀，如 `admin.`、`audit.export.` |
| `target` | 操作对象，如 `user:12` |
| `q` | 在摘要和对象说明里查找的片段 |
| `ip` | 来源 IP |
| `from`、`to` | 时间范围，含起点不含终点 |
| `cursor`、`limit` | 默认 50，最大 200 |

响应 200：`{items: 日志对象[], next_cursor}`，按时间从新到旧。

- 从 MySQL 查询（audit\_log 按 `at`、`actor_id`、`action` 建索引，待确认）；`q` 是在已筛选的范围里逐行匹配，没有其他条件时只查最近 30 天（待确认）。
- 第一页写一条 `audit.log.query`。
- 已按保留期清理的日志查不到。

```json
{
  "items": [
    {"id": 120388, "at": "2026-12-15T02:56:00.000Z", "actor_role": "auditor", "actor_id": 47, "actor_name": "钱芳",
     "action": "audit.export.create", "action_label": "导出聊天记录",
     "target": "export:31", "summary": "关键词“评审”，12-01 至 12-15，Excel",
     "detail": {"kind": "messages", "format": "xlsx", "conditions": {"q": "评审", "from": "2026-11-30T16:00:00.000Z", "to": "2026-12-15T16:00:00.000Z"}, "count": 6},
     "ip": "10.10.30.8"},
    {"id": 120301, "at": "2026-12-14T18:05:00.000Z", "actor_role": "system", "actor_id": 0, "actor_name": "系统",
     "action": "sso.session.cleanup", "action_label": "清理登录会话", "summary": "结束已过期的单点登录会话 37 个",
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
- 本条内容是 JSON 数组 `[id, at, actor_role, actor_id, action, target, detail, ip]` 的紧凑序列化：`at` 用 RFC 3339、UTC、精确到微秒；`detail` 的对象键按字典序排列；空值写 `""` 或 `{}`，不省略。
- `id` 取上一条的 `id + 1`（不用自增），中间缺号即说明有记录被删。
- 写入要串行：应用账号没有 `UPDATE` 权限，不能用 `SELECT … FOR UPDATE`，改用 MySQL 命名锁（`GET_LOCK('audit_log', 5)`）包住“读最后一条 → 计算 → 插入”（待确认，「管理后台与审计 · 审计与操作日志」实现时定）。

### 每日锚定与校验

- 每天 04:30 校验一次全链（运行记录 `audit_verify`，见 [monitor.md](monitor.md#定时任务)），并把当时最新一条的 `id` 和 `hash` 写入服务日志（JSON，`event` 为 `audit_anchor`）和 `/data/audit/anchors.log`（随每日备份带走）。
- 校验从保留期清理后的第一条开始，逐条检查：
  - 内容与 `hash` 相符，否则 `hash_mismatch`（内容被改）；
  - `prev_hash` 等于上一条的 `hash`，否则 `prev_mismatch`（中间被删或被插入）；
  - `id` 连续，否则 `id_gap`；
  - 与 `anchors.log` 里每个锚点的 `id`、`hash` 一致，否则 `anchor_mismatch`（整段被重算、重写）。
- 发现断裂：结果为 `broken`，记下第一处断裂的 `id`，触发 `audit_chain_broken` 告警（[monitor.md](monitor.md#告警)）。
- `imctl audit verify` 在服务器上做同样的校验，结果也记一条（`trigger` 为 `imctl`）。
- 清理过期日志：只能由 `imctl` 用单独的数据库账号执行，删除前把被删的最后一条的 `id` 和 `hash` 记进 `anchors.log`，之后的校验从这里接上；清理本身回写运维事件 `audit_prune`（[monitor.md](monitor.md#post-apiv1opsevents)）。保留期不少于 6 个月（[admin.md](admin.md#消息与文件设置) 的 `audit_log_keep_months`）。

### GET /api/v1/audit/chain

响应 200（原型“哈希链校验结果显示”）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `state` | string | 最近一次完成的校验结果：`ok`、`broken`、`unknown`（还没校验过） |
| `latest_id`、`latest_hash` | number、string | 当前最新一条 |
| `pruned_before_id` | number | ID 小于它的日志已按保留期清理；没清理过为 0 |
| `latest_anchor` | object \| null | 最近一次锚定 `{at, log_id, hash}` |
| `running` | object \| null | 正在进行的校验 |
| `history` | object[] | 最近 30 次已结束的校验，从新到旧 |

校验记录：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 校验记录 ID |
| `trigger` | string | `schedule`、`manual`（审计员发起）、`imctl` |
| `operator` | object \| null | 发起校验的审计员 |
| `status` | string | `running`、`ok`、`broken`、`failed`（没能完成，如数据库不可用） |
| `started_at`、`finished_at` | string | 开始和结束时间 |
| `from_id`、`to_id` | number | 校验的范围 |
| `checked` | number | 已校验条数 |
| `broken_at_id` | number \| null | 第一处断裂 |
| `broken_reason` | string | `hash_mismatch`、`prev_mismatch`、`id_gap`、`anchor_mismatch` |
| `msg` | string | 中文说明，如“第 120388 条的内容与哈希不符，可能被修改” |

### POST /api/v1/audit/chain/verify

立即校验一次全链。请求体为空。响应 202：校验记录（`running`）。约每 10 万条 1 秒（待确认）。

错误：`verify_running`（409，已有一次校验在进行，`details.verify_id`）。

## 哪些操作写日志

技术设计「权限」：系统管理员和审计员的每个操作都写入操作日志；「操作日志防篡改」「统一认证」「开放平台」另外要求下载、预览、单点登录、开放接口调用写日志。各模块按下表统一：

| 类别 | 写不写 | 说明 |
| --- | --- | --- |
| 系统管理员、部门管理员的写操作 | 写 | 成功后写一条；参数错误、冲突等失败不写 |
| 审计员的检索、查看、下载、导出 | 写 | 每次检索一条，用游标或页码翻页不重复写；查看上下文、下载每次都写 |
| 系统管理员、部门管理员查看个人信息 | 写 | 返回人员资料、登录记录、终端、注册申请等个人信息的列表（只在第一页）、详情和导出 |
| 系统管理员查看运行数据和配置 | 不写 | 概览、告警、任务、集群、备份、各类设置的读取；这些页面会自动刷新，全写只会淹没有用的记录（待确认） |
| 后台和审计接口上被拒绝的请求 | 写 | 403 `forbidden` 写一条 `admin.denied` 或 `audit.denied`，`detail` 带方法和路径；同一人同一路径 1 分钟内只写一条 |
| 用户在客户端的操作 | 按各模块文档 | 登录与账号（[auth.md](auth.md)）、文件下载与预览（[files.md](files.md)）、文件库（[spaces.md](spaces.md)）、公告（[notices.md](notices.md)）、工作台（[workbench.md](workbench.md)）；聊天操作不写（[convs.md](convs.md)） |
| 单点登录、开放接口调用、机器人推送 | 写 | [../sso.md](../sso.md)、[../open.md](../open.md)、[../hooks.md](../hooks.md) |
| 自动任务 | 删除数据或影响账号的写 | 保留期清理、blob 回收、单点登录会话清理、索引修复等；`actor_role` 为 `system` |
| imctl 的运维操作 | 写 | 经 [monitor.md](monitor.md#运维接口) 回写，`actor_role` 为 `ops` |

- 不记：密码、令牌、票据、密钥、Webhook 地址；消息正文和文件内容（审计员检索的关键词要记，它是审计员的操作）。
- 「管理后台与审计 · 审计与操作日志」提供写入方法（`audit` 包的写入函数），各模块调用；合并前先写服务日志。

## action 命名

### 规则

1. 形如 `<模块>.<动作>` 或 `<模块>.<对象>.<动作>`，两段或三段；全部小写，只用 `a-z`、`0-9` 和下划线，段内单词用下划线连接。
2. **模块**：服务端模块名，即技术设计「服务端模块」的 Go 包名：`auth`、`org`、`im`、`file`、`notice`、`space`、`search`、`ca`、`admin`、`audit`、`open`、`sso`、`ai`、`task`，以及代码里另建的包（如 `workbench`、`client`）；服务器上 imctl 的操作用 `ops`。应用和群机器人属于 `open` 包。
3. **对象**：单数名词，如 `user`、`dept`、`device`、`message`、`provider`；对象就是模块本身时省略（`auth.login`、`notice.publish`）。
4. **动作**：动词或动宾短语，常用词统一为：`create`、`update`、`delete`、`enable`、`disable`、`query`（列表、检索）、`view`（详情）、`export`、`download`、`preview`、`run`（任务执行一次）、`denied`（被拒绝）。
5. 同一件事只用一个名字。新动作在服务端注册表里登记中文名和所属模块，`GET /api/v1/audit/actions` 据此返回。

### 已登记的动作

本表是初始清单，各文档已按“动作”列统一；新增动作按上面的规则命名并登记在这里。

| 动作 | 中文名 | 来源 |
| --- | --- | --- |
| `auth.login`、`auth.login_failed`、`auth.locked`、`auth.logout` | 登录、登录失败、账号锁定、退出登录 | [auth.md](auth.md) |
| `auth.password_changed`、`auth.kicked`、`auth.device_logout`、`auth.refresh_reused` | 修改密码、被挤下线、让其他终端下线、刷新令牌被重复使用 | [auth.md](auth.md) |
| `auth.register_submitted`、`auth.register_updated` | 提交注册申请、修改注册申请 | [auth.md](auth.md) |
| `admin.user.query`、`view`、`create`、`update`、`disable`、`enable`、`reset_password`、`unlock`、`export` | 查询人员、查看人员、新建人员、修改人员、禁用账号、恢复账号、重置密码、解除锁定、导出人员 | [admin.md](admin.md) |
| `admin.locked_user.query` | 查看锁定账号 | [admin.md](admin.md) |
| `admin.role.update` | 设置管理角色 | [admin.md](admin.md) |
| `admin.dept.create`、`update`、`sort`、`delete`、`set_admins` | 新建部门、修改部门、部门排序、删除部门、设置部门管理员 | [admin.md](admin.md) |
| `admin.import.upload`、`confirm`、`passwords_download` | 上传导入文件、确认导入、下载初始密码 | [admin.md](admin.md) |
| `admin.registration.query`、`approve`、`reject` | 查看注册申请、通过注册申请、退回注册申请 | [admin.md](admin.md) |
| `admin.visibility_rule.create`、`update`、`delete` | 新建、修改、删除可见性规则 | [admin.md](admin.md) |
| `admin.field_visibility.update` | 设置资料字段可见范围 | [admin.md](admin.md) |
| `admin.device.query`、`kick`、`wipe` | 查看终端、强制下线、远程擦除 | [admin.md](admin.md) |
| `admin.settings.update` | 修改系统设置 | [admin.md](admin.md) |
| `admin.backup.request` | 请求立即备份 | [monitor.md](monitor.md) |
| `admin.dead_task.requeue`、`discard` | 重新投递死信、放弃死信 | [monitor.md](monitor.md) |
| `admin.retention.run`、`admin.blob_gc.run` | 保留期清理、回收无引用文件 | [monitor.md](monitor.md) |
| `admin.denied`、`audit.denied` | 后台、审计接口拒绝访问 | 本文 |
| `audit.message.query`、`audit.file.query`、`audit.file.download` | 查询聊天记录、查询聊天文件、下载聊天文件 | 本文 |
| `audit.conv.query`、`audit.conv.view`、`audit.conv.context` | 查询会话、查看会话、查看会话上下文 | 本文 |
| `audit.export.create`、`audit.export.download` | 导出（聊天记录或聊天文件）、下载导出文件 | 本文 |
| `audit.log.query` | 查询操作日志 | 本文 |
| `audit.chain.verify` | 校验哈希链（审计员发起为 `auditor`，每日任务为 `system`，`detail` 带结果和当天的锚点） | 本文 |
| `audit.ai_log.query`、`audit.ai_log.view`、`audit.ai_log.export`、`audit.ai_call.query` | 查询、查看、导出公网 AI 留存，查询 AI 调用记录 | [ai.md](ai.md) |
| `search.reconcile.run`、`search.reindex.run` | 搜索索引对账修复、重建搜索索引 | [monitor.md](monitor.md) |
| `ops.backup`、`ops.unlock`、`ops.join`、`ops.leave`、`ops.switchover`、`ops.failover`、`ops.fencing`、`ops.upgrade`、`ops.rollback`、`ops.restore`、`ops.audit_prune` | 备份、解锁、加入集群、退出集群、主备切换、故障切换、隔离故障节点、升级、回滚、恢复、清理操作日志 | [monitor.md](monitor.md) |
| `file.download`、`file.preview` | 下载文件、预览文件 | [files.md](files.md) |
| `space.open`、`mkdir`、`add_file`、`rename`、`move`、`delete`、`restore`、`set_perm`、`set_quota` | 文件库操作 | [spaces.md](spaces.md) |
| `notice.publish`、`notice.remind`、`notice.recall` | 发布、提醒、撤回公告 | [notices.md](notices.md) |
| `workbench.login_code` | 工作台免密登录码 | [workbench.md](workbench.md) |
| `sso.login`、`sso.logout`、`sso.code_exchange`、`sso.logout_notify` | 单点登录、单点退出、换取登录码、退出通知 | [../sso.md](../sso.md) |
| `sso.session.cleanup` | 清理过期的单点登录会话（自动任务，原型 AdminAudit） | [../sso.md](../sso.md) |
| `sso.settings.update`、`sso.key.rotate` | 修改统一认证设置、轮换签名密钥 | [apps.md](apps.md) |
| `open.app.create`、`update`、`enable`、`disable`、`icon_update`、`secret_rotate`、`call_retry` | 应用管理 | [apps.md](apps.md) |
| `open.robot.create`、`update`、`delete`、`enable`、`disable`、`key_reset`、`sign_secret_reset`、`settings_update` | 群机器人管理 | [apps.md](apps.md) |
| `open.robot.push` | 机器人推送 | [../hooks.md](../hooks.md) |
| `open.token.issue` | 换取开放接口令牌 | [../open.md](../open.md) |
| `open.message.send`、`open.message.recall`、`open.card.update`、`open.file.upload`、`open.contact.read`、`open.contact.resolve` | 开放接口调用 | [../open.md](../open.md) |
| `ai.provider.create`、`update`、`delete`、`test`，`ai.route.update`，`ai.settings.update`，`ai.public.enable`、`disable`，`ai.sensitive_words.update`，`ai.usage.export`，`ai.kb.rebuild`、`retry` | AI 设置与知识库 | [ai.md](ai.md) |

- 表中“、”后省略了前缀，如 `admin.user.view` 写作 `view`。
- 两段式里“动宾”写法（`space.add_file`、`open.robot.key_reset`）符合规则，不必改。

## 错误码

本文新增的错误码（Go 常量在 `audit.go`），通用错误码见 [README.md](../README.md)：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `export_busy` | 409 | 你已有一个导出在排队或进行中 | `export_id` |
| `export_too_large` | 400 | 超过单次导出的上限 | `count`、`max_count`、`bytes`、`max_bytes` |
| `export_not_ready` | 409 | 导出还没完成 | — |
| `export_expired` | 410 | 导出文件已过期删除 | — |
| `verify_running` | 409 | 已有一次哈希链校验在进行 | `verify_id` |

另用到 [search.md](search.md) 的 `search_too_broad`（422）、[files.md](files.md) 的 `download_ticket_invalid`（403）。

## 频率限制

审计员的检索（聊天记录、文件、会话、操作日志合计）每人每分钟 60 次；创建导出每人每分钟 5 次（草案值，待确认）。超过返回 429 `rate_limited`。

## 待确认

1. **检索超时**：普通搜索 2 秒超时（[search.md](search.md)），审计检索放宽到 10 秒，避免审计员查不全；代价是大范围查询会占用 Elasticsearch 较久。
2. **按会话成员查（`member_id`）**：本文返回此人参与过的会话里的全部消息，不按他的入群、离开时间截断。如审计只关心他能看到的部分，改为按每次入群、离开的序号截断。
3. **文件库的文件是否在审计范围**：原型 AdminAudit 的文件列表里有“信息技术部空间”的文件；技术设计、开发计划只写“聊天文件”。本文只做聊天文件（最保守）。
4. **公告是否在审计范围**：[notices.md](notices.md) 写“审计员通过 audit.md 查询公告和已读记录”。需求、技术设计和原型都没有公告审计；本文不做，公告的发布、撤回已在操作日志里（`notice.*`），审计员本人也能在客户端看到发给他的公告。如需要，另加 `/api/v1/audit/notices`。
5. **导出上限**：聊天记录 10 万条、聊天文件 2000 个且 20 GB，是草拟值。
6. **HTML 导出不含文件原件**：原型写“含图片和文件链接”。本文打包图片，文件只列名称和 ID（链接需登录审计控制台才能下载）；要原件用聊天文件导出。
7. **导出只给创建者本人**：其他审计员看不到、不能下载。如果审计员之间需要交接，改为全部审计员可见。
8. **查看运行数据和配置不写日志**：技术设计写“系统管理员的每个操作都写入操作日志”。本文写全部写操作和查看个人信息的读操作，不写概览、告警、任务、集群、备份、设置这类读取（页面每 30 秒自动刷新）。如要求字面上的“每个操作”，全部读接口都写，每个系统管理员每天会多出约 3000 条。
9. **被拒绝的请求写日志**：技术设计没写；本文写 `admin.denied`、`audit.denied`，便于发现越权尝试。
10. **写入的串行方式**：应用账号对 audit\_log 只有插入和查询权限，本文用 MySQL 命名锁串行写入、`id` 取上一条加 1。也可以改为经 outbox 由单个消费者顺序写入（写入有几秒延迟）。
11. **锚点存放**：本文写服务日志和 `/data/audit/anchors.log`（随备份）。如要求离开本机保存（防止有人同时改库和文件），可让 imctl 在每日备份时把锚点另抄一份到备份目标。
12. **操作日志的查询方式**：本文从 MySQL 查，`q` 只在已筛选的范围里匹配，没有其他条件时只查最近 30 天；日志多到影响查询时再建 Elasticsearch 索引。
13. **其他文档的动作名**：开放平台、统一认证、AI 等文档原来的写法已按「已登记的动作」统一；以后各模块新增动作时按规则命名并登记。
14. **频率限制的数值**：草案值。
