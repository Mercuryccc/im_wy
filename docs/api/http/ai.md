# AI 助手接口（/api/v1/ai、/api/v1/admin/ai、/api/v1/audit/ai-*、ai.delta）

**状态**：草案。提供方 A 的「AI 助手 · ai 模块与模型接入」「AI 助手 · 对话助手服务」「AI 助手 · 会话总结与写作服务」「AI 助手 · 知识库问答服务」「AI 助手 · 公网模型通道与管控」「AI 助手 · AI 用量、监控与压测」，使用方 C 的「AI 助手 · 对话助手界面」「AI 助手 · 会话总结、写作辅助与公告起草界面」「AI 助手 · 知识库问答界面」、B 的「AI 助手 · AI 助手会话」、A 的「AI 助手 · AI 后台页面」「管理后台与审计 · 后台概览与集群备份页面」。

- 依据：技术设计「AI 助手」（模型接入与路由、对话与流式输出、会话总结与写作辅助、文件与知识库问答、审计与用量、出网与可用性）「数据模型」（ai\_providers、ai\_routes、ai\_usage、ai\_public\_logs、ai\_index\_jobs）「通信协议 · 帧类型」「REST 接口分组」「监控与告警」「开发约定」，需求「AI 助手」「非功能需求 · 安全 · 无公网依赖」，原型 AI、AIWriting、Main（总结未读）、FilePreview（问这份文件）、NoticeCompose（AI 起草）、Workbench（问文件库）、Files（AI 知识库列）、Offline、Admin、AdminAIUsage、AdminAudit、AdminOverview，手机端 MobileChats、MobileChat、MobileContacts、MobileWorkbench。
- 结构定义在 `server/internal/protocol/ai.go`；消息结构见 [../messages.md](../messages.md)，WebSocket 帧格式见 [../ws.md](../ws.md)。
- 原型的 AI 界面还画着“本地模型”“内容不出内网”和 AI 服务器、向量模型。本期没有这些：模型来源只有单位内网模型平台和第三方公网模型，界面文案按本文和需求改，见「与原型的差异」。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

### 用户

| 方法与路径 | 用途 | 谁能调 |
| --- | --- | --- |
| `GET /api/v1/ai/status` | 本人能否使用 AI、各能力状态、今日额度、AI 助手会话 | 普通用户 |
| `POST /api/v1/ai/conv` | 取得本人的 AI 助手会话，没有就建立 | 普通用户 |
| `POST /api/v1/ai/chat/clear-context` | “新对话”：在 AI 助手会话里插入分隔，之前的内容不再作为上下文 | 普通用户 |
| `POST /api/v1/ai/chat/regenerate` | 对 AI 助手会话里的一个提问重新生成回答 | 提问人 |
| `POST /api/v1/ai/summary` | 会话总结：总结未读、总结今天 | 会话成员 |
| `POST /api/v1/ai/writing` | 写作辅助、回复建议、公告起草与润色 | 普通用户；公告场景限能发布公告的人 |
| `POST /api/v1/ai/kb/ask` | 知识库问答：AI 助手会话的知识库模式、问这个文件 | 普通用户 |
| `GET /api/v1/ai/tasks/{task_id}` | 查任务状态和已生成的全部文本 | 发起人；写入群的任务也允许该群成员 |
| `POST /api/v1/ai/tasks/{task_id}/stop` | 停止生成 | 发起人 |
| `POST /api/v1/ai/forward` | 转发会话总结或 AI 回答，保留“由 AI 生成”标识 | 普通用户 |

对话助手不走 REST：在 AI 助手会话里用普通的 `msg.send` 提问，在群里发 @AI 助手 的消息，见「AI 助手会话（对话助手）」「群里 @AI 助手」。

### WebSocket

| 帧 | 方向 | 用途 |
| --- | --- | --- |
| `ai.delta` | 服务端 → 客户端 | AI 输出的增量文本，以及排队、结束、停止、出错的状态，见「ai.delta」 |

本模块不定义 `event.push` 类型。

### 后台

| 方法与路径 | 用途 | 谁能调 | 写操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/admin/ai/providers` | 模型提供方列表 | 系统管理员 | 否 |
| `POST /api/v1/admin/ai/providers` | 添加提供方 | 系统管理员 | 是 |
| `PATCH /api/v1/admin/ai/providers/{id}` | 修改提供方 | 系统管理员 | 是 |
| `DELETE /api/v1/admin/ai/providers/{id}` | 删除提供方 | 系统管理员 | 是 |
| `POST /api/v1/admin/ai/providers/{id}/test` | 测试连接 | 系统管理员 | 是 |
| `GET /api/v1/admin/ai/routes` | 四项能力的路由 | 系统管理员 | 否 |
| `PUT /api/v1/admin/ai/routes/{feature}` | 修改一项能力的首选、备选模型和公网开放范围 | 系统管理员 | 是 |
| `GET /api/v1/admin/ai/settings` | 额度、排队、上下文、出网代理、公网总开关、脱敏规则 | 系统管理员 | 否 |
| `PUT /api/v1/admin/ai/settings` | 修改额度、排队、上下文、出网代理 | 系统管理员 | 是 |
| `POST /api/v1/admin/ai/public/enable` | 开启公网大模型（二次确认） | 系统管理员 | 是 |
| `POST /api/v1/admin/ai/public/disable` | 关闭公网大模型 | 系统管理员 | 是 |
| `GET /api/v1/admin/ai/sensitive-words` | 公网敏感词表 | 系统管理员 | 否 |
| `PUT /api/v1/admin/ai/sensitive-words` | 修改管理员补充的敏感词 | 系统管理员 | 是 |
| `GET /api/v1/admin/ai/usage/overview` | 用量总览 | 系统管理员 | 否 |
| `GET /api/v1/admin/ai/usage` | 按人、部门、能力、模型统计用量 | 系统管理员 | 否 |
| `GET /api/v1/admin/ai/usage/daily` | 每天的请求次数和 token 数 | 系统管理员 | 否 |
| `GET /api/v1/admin/ai/usage/export` | 导出用量（Excel） | 系统管理员 | 是 |
| `GET /api/v1/admin/ai/kb/stats` | 知识库索引的整体状态 | 系统管理员 | 否 |
| `GET /api/v1/admin/ai/kb/jobs` | 各文件的索引状态 | 系统管理员 | 否 |
| `POST /api/v1/admin/ai/kb/jobs/retry` | 重试失败的文件 | 系统管理员 | 是 |
| `POST /api/v1/admin/ai/kb/rebuild` | 全量重建知识库索引 | 系统管理员 | 是 |
| `GET /api/v1/admin/ai/metrics` | 模型服务指标（AI 用量页和后台概览页共用） | 系统管理员 | 否 |

- 部门管理员、审计员调用返回 `forbidden`。
- “否”只表示本文不额外要求；后台查询是否也记日志按 [audit.md](audit.md) 的统一规则。

### 审计

| 方法与路径 | 用途 | 谁能调 | 写操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/audit/ai-logs` | 查询发往公网的请求和回答（脱敏后的版本） | 审计员 | 是 |
| `GET /api/v1/audit/ai-logs/{usage_id}` | 查看一条公网留存的全文 | 审计员 | 是 |
| `GET /api/v1/audit/ai-logs/export` | 导出公网留存（Excel） | 审计员 | 是 |
| `GET /api/v1/audit/ai-calls` | 查询 AI 调用记录（只有元数据） | 审计员 | 是 |

- 系统管理员调用返回 `forbidden`。

## 基本概念

### 四项能力

| 能力 | `feature` | 入口 | 读取的数据 | 结果去哪里 |
| --- | --- | --- | --- | --- |
| 对话助手 | `chat` | AI 助手会话；群里 @AI 助手 | 本次提问；AI 助手会话的最近 20 轮；群里提问时附带该群最近 20 条消息 | 写入会话，成为正式消息 |
| 会话总结 | `summary` | 会话菜单“总结未读”“总结今天” | 本人在该会话里能看到的消息 | 只给发起的终端，不写入会话；可转发 |
| 写作辅助 | `writing` | 输入框“AI 写作”；公告编辑器“AI 起草” | 选中的文字；回复建议附带最近 10 条消息 | 只给发起的终端；用户点“替换”“插入”才进入输入框 |
| 知识库问答 | `kb` | AI 助手会话的知识库模式；文件预览“问这份文件”；工作台“问文件库” | 本人有权限的文件库片段，最多 8 段 | 知识库模式写入会话；问这个文件只给发起的终端 |

### 任务

- 每让 AI 生成一次就是一个任务。任务 ID 是服务端生成的不透明字符串，以 `ait_` 开头，客户端不解析。
- 状态：`queued`（排队）→ `streaming`（生成中）→ `done`（结束）、`stopped`（用户停止）或 `error`（出错）。
- 输出经 `ai.delta` 帧逐段推送。
- 两类任务：
  - **写入会话的任务**：AI 助手会话里的对话和知识库问答、群里 @AI 助手、重新生成。结束后写入一条正式消息（`sender_kind=app`），按正常流程 `msg.push`，历史、搜索、多端同步、审计照常。
  - **不写入会话的任务**：会话总结、写作辅助、问这个文件。结果只推给发起请求的终端，在服务端保留 1 小时（待确认），期间可查询、可转发（只限总结）。

### 用哪个模型

- 用户不能选模型。系统管理员为每项能力配置首选和备选模型（见「后台 · 能力路由」），服务端按「规则 · 路由与切换」选出实际使用的模型。
- 实际使用的模型在 `ai.delta` 的开始帧和消息的 `ai.model` 里给出，界面据此标明模型来源。
- 模型来源只有两类：单位内网模型平台（`intranet`）和第三方公网模型（`public`）。本期没有本地模型。

### AI 助手应用、会话和入口

- “AI 助手”是本系统自带的应用，名称和图标见 [apps.md](apps.md)；它的应用 ID 由 `GET /api/v1/ai/status` 的 `app_id` 给出。
- **AI 助手会话**：用户与 AI 助手应用之间的会话，`type` 为 `app`，`peer_app_id` 为 AI 助手的应用 ID（会话结构见 [convs.md](convs.md)）。每人一个，第一次进入时调 `POST /api/v1/ai/conv` 建立；建立后出现在会话列表，像普通会话一样排序、计未读、置顶、免打扰，并在各终端同步。
- 入口：

| 位置 | 行为 | 原型 |
| --- | --- | --- |
| 桌面端、浏览器端左侧导航“AI 助手” | 打开 AI 助手会话 | AI |
| 手机端通讯录“我的群组”下方的“AI 助手” | 打开 AI 助手会话 | MobileContacts |
| 会话列表 | 会话建立后出现，名称后加“AI”标识；知识库回答的摘要显示“出处：<第一个出处的文件名> 第 N 页”，其余按 [messages.md](../messages.md) 的摘要规则 | Main、MobileChats |
| 工作台“我的应用”里的 AI 助手 | 打开 AI 助手会话 | Workbench、MobileWorkbench |
| 工作台“问文件库”提问框 | 打开 AI 助手会话，切到知识库模式并提问 | Workbench、MobileWorkbench |
| 群聊 | @ 选择列表里有“AI 助手”；群头部提示“群里 @AI 助手 即可提问” | AIWriting |
| 会话菜单 | “总结未读”“总结今天” | Main、MobileChat |
| 输入框 | 选中文字后点“AI 写作”或按 Ctrl J；菜单里有回复建议 | AIWriting |
| 文件预览 | “问这份文件”，只对文件库里的文件显示（聊天附件不进知识库） | FilePreview |
| 公告编辑器 | “AI 起草” | NoticeCompose |

- **不可用时**：入口照常显示；打开后显示 `GET /api/v1/ai/status` 返回的 `msg`，输入区换成状态文字，不放置灰按钮（开发计划「界面规则」）。
- **降级模式**：客户端连不上服务端，全部 AI 入口显示“恢复连接后可用”（原型 Offline），不发任何 AI 请求。

### “由 AI 生成，仅供参考”

- 带 `ai` 字段的消息、`ai.delta` 的生成中内容、总结和写作结果，都显示“由 AI 生成，仅供参考”，后面标模型来源：
  - 内网模型：“内网平台 · <模型名>”；
  - 公网模型：“公网 · <模型名>”；
  - 用了备选模型（`model.fallback` 为 true）时再加“（备选）”。
- V1 的 AI 只回答、不执行操作：不调用接口、不替用户发消息、不操作其他系统。

## ai.delta

服务端 → 客户端，推送帧，没有 `id`。结构 `AIDelta`。

`d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `task_id` | string | 任务 ID |
| `feature` | string | `chat`、`summary`、`writing`、`kb` |
| `action` | string | 写作辅助的动作，只在 `writing` 时出现 |
| `conv_id` | number | 任务所属的会话：对话和知识库问答是回答写入的会话；总结是被总结的会话；回复建议是所在会话；其余不出现 |
| `reply_to` | object | 对应的提问消息：`msg_id`、`seq`、`sender_id`；只在排队帧和开始帧里出现 |
| `msg_id` | string | 回答结束后写入会话的正式消息 ID；只有写入会话的任务才有，开始帧就给出，之后每帧都带 |
| `state` | string | `queued`、`streaming`、`done`、`stopped`、`error` |
| `queue_pos` | number | 排队位置，1 表示下一个；只在 `queued` 时出现 |
| `chunk_no` | number | 片段序号：开始帧为 0，之后每个文本片段加 1；结束帧给出最后一个片段的序号 |
| `text` | string | 本片段新增的文本 |
| `model` | object | 实际使用的模型，结构同消息的 `ai.model`；只在开始帧里出现 |
| `err` | object | 出错原因 `{code, msg}`，只在 `error` 时出现；错误码见「错误码」 |
| `result` | object | 完整结果 `{text, ai}`；只在不写入会话的任务的结束帧里出现，`ai` 结构同消息的 `ai` |
| `quota_used_pct` | number | 本人今天已用额度的百分比，在结束帧里出现 |

### 推给谁

| 任务 | 推给谁 |
| --- | --- |
| AI 助手会话里的对话、知识库问答、重新生成 | 本人的全部在线终端（同一账号的其他终端同步看到） |
| 群里 @AI 助手 | 该群全部在线成员的在线终端（技术设计「对话与流式输出」）；出错帧只推给提问人 |
| 会话总结、写作辅助、问这个文件 | 只推给发起请求的那个终端（按访问令牌对应的设备） |

### 帧的顺序

1. **排队**：需要排队时推 `state=queued`，带 `queue_pos`；排位变化时再推，最多每秒一次。
2. **开始**：开始生成时推一帧 `state=streaming`、`chunk_no=0`、不带 `text`，带 `model`、`reply_to`、`msg_id`。
3. **片段**：`state=streaming`，`chunk_no` 从 1 起连续递增，`text` 是新增的文本。服务端把模型输出按约 100 毫秒合并成一个片段推送（待确认）。
4. **结束**：推一帧 `state` 为 `done`、`stopped` 或 `error`，不带 `text`，`chunk_no` 是最后一个片段的序号（一个字也没生成时为 0）；带 `quota_used_pct`；出错时带 `err`；不写入会话的任务带 `result`。
5. **写入会话**：写入会话的任务在结束帧之后写入正式消息（`id` 等于 `msg_id`），按正常流程 `msg.push` 给会话成员，本人的全部终端也收到。一个字也没生成就停止或出错时，不写消息。

### 客户端处理

- 按 `task_id` 显示一个“正在生成…”的区域，按 `chunk_no` 顺序拼接 `text`；Markdown 内容边收边按白名单渲染（[messages.md](../messages.md#markdown)）。
- 写入会话的任务：收到 `msg_id` 相同的 `msg.push` 后，用正式消息替换生成中的区域。
- 发现 `chunk_no` 不连续，或断线重连后，调 `GET /api/v1/ai/tasks/{task_id}` 取已生成的全部文本。
- 排队时显示排队位置，例如“排队中，前面还有 2 人”（原型没画，文案待确认）。
- 生成中显示“停止生成”，点了调 `POST /api/v1/ai/tasks/{task_id}/stop`。

### 示例

AI 助手会话里的知识库问答（王强，用户 ID 9）：

```json
{"t": "ai.delta", "d": {"task_id": "ait_8f3k2Qw", "feature": "kb", "conv_id": 2048, "reply_to": {"msg_id": "0193f2d0-1c2e-7a10-8c3e-5b0f6a7d9e01", "seq": 88, "sender_id": 9}, "state": "queued", "queue_pos": 2, "chunk_no": 0}}
{"t": "ai.delta", "d": {"task_id": "ait_8f3k2Qw", "feature": "kb", "conv_id": 2048, "reply_to": {"msg_id": "0193f2d0-1c2e-7a10-8c3e-5b0f6a7d9e01", "seq": 88, "sender_id": 9}, "msg_id": "0193f2d0-4a7b-7c21-9d40-6e1f2a3b4c5d", "state": "streaming", "chunk_no": 0, "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false}}}
{"t": "ai.delta", "d": {"task_id": "ait_8f3k2Qw", "feature": "kb", "conv_id": 2048, "msg_id": "0193f2d0-4a7b-7c21-9d40-6e1f2a3b4c5d", "state": "streaming", "chunk_no": 1, "text": "根据文件库中的制度：\n\n- 住宿费按职级和出差城市分档报销，"}}
{"t": "ai.delta", "d": {"task_id": "ait_8f3k2Qw", "feature": "kb", "conv_id": 2048, "msg_id": "0193f2d0-4a7b-7c21-9d40-6e1f2a3b4c5d", "state": "done", "chunk_no": 42, "quota_used_pct": 12}}
```

总结未读的结束帧（不写入会话，带 `result`）：

```json
{"t": "ai.delta", "d": {"task_id": "ait_2mX7pLd", "feature": "summary", "conv_id": 1024, "state": "done", "chunk_no": 9, "quota_used_pct": 13,
 "result": {"text": "技术方案初稿已放到部门空间，明天 10:00 在三楼 301 评审。\n降级模式部分请王强审阅，重点看群聊补传。\n试点期间的问题统一在本群反馈。",
  "ai": {"task_id": "ait_2mX7pLd", "feature": "summary", "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false}, "finish": "done",
   "summary": {"range": "unread", "conv_id": 1024, "msg_count": 48}}}}}
```

群里 @AI 助手 时 AI 不可用（只推给提问人）：

```json
{"t": "ai.delta", "d": {"task_id": "ait_5Hn0vRe", "feature": "chat", "conv_id": 1024, "reply_to": {"msg_id": "0193f2e1-0b9c-7d3e-8f21-4c5d6e7f8a90", "seq": 412, "sender_id": 17}, "state": "error", "chunk_no": 0,
 "err": {"code": "ai_unavailable", "msg": "AI 服务暂时不可用，请稍后再试；聊天不受影响。", "details": {"reason": "provider_down"}}}}
```

## AI 助手会话（对话助手）

### POST /api/v1/ai/conv

取得本人的 AI 助手会话，没有就建立。客户端从任何 AI 入口进入、`status.conv_id` 为 null 时调用。

- 请求：无请求体。
- 响应 200（`AIConvResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `conv_id` | number | AI 助手会话 ID |
| `app_id` | number | AI 助手应用 ID，即会话的 `peer_app_id` |
| `created` | boolean | 本次新建了会话时为 true |

- 新建时，本人其他在线终端按 [convs.md](convs.md) 的会话新增规则收到通知。
- AI 不可用时也可以建立会话（只是不能提问），以便入口和历史照常显示。

### 在 AI 助手会话里提问（msg.send）

用户在 AI 助手会话里用普通的 `msg.send`（[ws.md](../ws.md)）发 `text` 消息提问，AI 的回答经 `ai.delta` 逐段推送，结束后以 AI 助手应用的身份写入同一会话。

| 规则 | 说明 |
| --- | --- |
| 能发的类型 | 只有 `text`；发图片、文件返回 `invalid_request`。就文件提问用知识库问答 |
| 发送前检查 | 服务端在写入消息前同步检查：AI 可用、本人额度未用完、排队未满、频率未超；命中敏感词且只能用公网模型时也拒绝。不通过时 `res` 返回下表的错误码，提问**不写入**会话 |
| 写入 | 检查通过后提问照常写入会话、分配序号、推送；随后建立任务，开始推 `ai.delta` |
| 回答 | `sender_kind=app`，`sender_id` 为 AI 助手应用 ID，`kind=markdown`；`ai.feature=chat`，`ai.reply_to` 指向提问 |
| 上下文 | 带入本会话最近一次“新对话”分隔之后的内容：最近 `context_rounds` 轮（默认 20，一问一答为一轮）原样带入，更早的先由服务端摘要成一段再带入；已撤回的消息不带入 |
| 模式 | `msg.send` 一律按对话模式回答；知识库模式用 `POST /api/v1/ai/kb/ask` |
| 多端 | 生成过程推给本人全部在线终端；提问和回答按正常的多端同步 |

`msg.send` 发往 AI 助手会话时 `res` 可能返回的错误：

| code | 含义 | details |
| --- | --- | --- |
| `ai_unavailable` | AI 暂不可用 | `reason`：`not_configured`、`not_allowed`、`provider_down` |
| `ai_quota_exceeded` | 今天的额度已用完 | `daily_limit`、`used`、`resets_at` |
| `ai_sensitive_blocked` | 命中敏感词，不能交给公网模型，又没有可用的内网模型 | — |
| `ai_queue_full` | 排队人数已满 | `retry_after`：建议等待的秒数 |
| `rate_limited` | 发起太频繁或未结束的任务太多 | — |
| `invalid_request` | 不是 `text` | — |

- 发往其他应用的会话：V1 应用只能发、不能收（技术设计「事件回调（暂不做）」），由 [convs.md](convs.md) 规定返回 `forbidden`。

### POST /api/v1/ai/chat/clear-context

“新对话”：在本人的 AI 助手会话末尾写一条分隔，之后的提问不再带入之前的内容。不新建会话（技术设计是每人一个 AI 助手会话）。

请求（`AIClearContextRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `msg_id` | string | 是 | 分隔消息的 ID（UUIDv7），客户端生成；重发同一 ID 只写一次 |

响应 200：写入的分隔消息（`Message`）。

- 分隔是一条 `system` 消息，`content` 为 `{"event": "ai_context_cleared", "actor_id": <本人>}`，占用序号，各终端经正常同步得到。
- 客户端显示为居中提示“以下是新对话，之前的内容不再作为上下文”（文案草拟）。
- 正在生成的任务不受影响。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 本人还没有 AI 助手会话，先调 `POST /api/v1/ai/conv` |
| `invalid_request` | 400 | `msg_id` 不是合法的 UUIDv7 |

### POST /api/v1/ai/chat/regenerate

对本人 AI 助手会话里的一个提问重新生成回答。新回答作为一条新消息追加在会话末尾，`ai.reply_to` 指向同一个提问；原来的回答保留，不替换、不删除。

请求（`AIRegenerateRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `msg_id` | string | 是 | 提问消息的 ID，必须是本人在自己的 AI 助手会话里发的、未撤回的 `text` 消息 |
| `feature` | string | 否 | 按哪种模式回答：`chat`（默认）或 `kb` |
| `space_ids` | number[] | 否 | 知识库模式指定的空间，规则同知识库问答 |

响应 200（`AITaskStarted`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `task_id` | string | 任务 ID |
| `state` | string | `queued` 或 `streaming` |
| `queue_pos` | number | 排队位置，只在 `queued` 时出现 |

- 上下文按该提问所在的位置构建：提问之前、最近一次分隔之后的内容。
- 群里的回答不能重新生成，需要时重新 @AI 助手。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 提问不存在、已撤回，或不是本人 AI 助手会话里的提问 |
| `ai_unavailable`、`ai_quota_exceeded`、`ai_sensitive_blocked`、`ai_queue_full` | 见「错误码」 | 同提问 |
| `rate_limited` | 429 | 发起太频繁 |

### 群里 @AI 助手

| 规则 | 说明 |
| --- | --- |
| 触发 | 群里一条 `text` 消息 @ 了 AI 助手：`content.mention_apps` 含 AI 助手应用 ID（字段待 message.go 增加，见「待确认」）。同一条消息只触发一次，重发不重复回答 |
| 群消息本身 | 照常发出，不受 AI 状态、额度影响（聊天不受影响）；AI 的处理在消息写入之后进行 |
| 带入的内容 | 该提问之前、提问人能看到的本群最近 20 条消息（入群前的、已撤回的、系统事件不算；图片和文件只带“[图片]”“[文件] 文件名”），加上提问本身；不带提问人 AI 助手会话里的内容 |
| 额度和公网 | 按提问人计算：用提问人的额度，按提问人所在部门判断能否用公网 |
| 回答 | AI 助手以应用身份发到本群：`sender_kind=app`，`kind=markdown`，`ai.reply_to` 指向提问，`ai.context_msg_count` 为实际带入的条数 |
| 显示 | 回答上方显示被回答的提问（原型 AIWriting）；底部显示“参考了本群最近 N 条消息 · 由 AI 生成，仅供参考 · <模型来源>” |
| 提醒 | 按 `ai.reply_to.sender_id` 提醒提问人，与被 @ 相同，开了免打扰也提醒 |
| 生成过程 | 推给该群全部在线成员 |
| 停止 | 只有提问人可以停止 |
| 不能回答时 | AI 不可用、额度用完、命中敏感词且没有内网模型、排队已满：不写回答，只给提问人的在线终端推一帧 `state=error` 的 `ai.delta`，客户端在该提问下显示 `err.msg`；这条提示不保存 |
| AI 助手的身份 | 不是群成员，不出现在成员列表，不计入群人数 |

示例：刘洋（用户 ID 17）在信息技术部群里提问，提问消息的 `content`（`mention_apps` 待 message.go 增加）：

```json
{"text": "@AI 助手 上周定的发布窗口是哪天？", "mention_apps": [1]}
```

回答写入群后，`msg.push` 里的消息：

```json
{
  "conv_id": 1024, "seq": 413, "id": "0193f2e1-3d4e-7f50-a1b2-c3d4e5f6a7b8",
  "sender_kind": "app", "sender_id": 1, "kind": "markdown",
  "content": {"text": "根据本群最近的讨论：12 月 10 日（周四）李娜确定，试点版本在 12 月 19 日（周六）20:00–22:00 发布，张伟负责回滚预案，发布当晚相关同事需保持在线。"},
  "hlc": "117942505439299001", "created_at": "2027-01-11T03:06:12.345Z", "origin": "online",
  "ai": {
    "task_id": "ait_5Hn0vRf", "feature": "chat",
    "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false},
    "finish": "done",
    "reply_to": {"msg_id": "0193f2e1-0b9c-7d3e-8f21-4c5d6e7f8a90", "seq": 412, "sender_id": 17},
    "context_msg_count": 20
  }
}
```

## 任务

### GET /api/v1/ai/tasks/{task_id}

查任务的当前状态和到目前为止生成的全部文本。用于补齐丢失的 `ai.delta` 和断线重连。

- 谁能调：发起人；写入群的任务，该群能看到提问的成员也可以查。
- 任务结束 1 小时后（待确认）返回 `not_found`。

响应 200（`AITask`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `task_id`、`feature`、`action`、`conv_id`、`reply_to`、`msg_id` | — | 同 `ai.delta` |
| `state` | string | 当前状态 |
| `queue_pos` | number | 排队位置，只在 `queued` 时出现 |
| `chunk_no` | number | 已推送的最后一个片段的序号 |
| `text` | string | 到目前为止生成的全部文本 |
| `model` | object | 实际使用的模型，开始生成后才有 |
| `err` | object | 出错原因，只在 `error` 时出现 |
| `ai` | object | 结果的附加信息（出处、总结范围等），结束后才有，结构同消息的 `ai` |
| `created_at` | string | 任务建立时间 |
| `finished_at` | string \| null | 结束时间 |

错误：`not_found`（404）任务不存在、已过保留时间，或本人无权查看。

### POST /api/v1/ai/tasks/{task_id}/stop

停止生成。

- 谁能调：发起人（群里 @AI 助手 是提问人）。
- 排队中的任务：移出队列，状态改为 `stopped`，不写消息。
- 生成中的任务：中断模型调用；已生成的部分按 `finish=stopped` 处理——写入会话的任务写成正式消息，不写入会话的任务作为 `result` 推给发起终端。一个字也没生成时不写消息。
- 已结束的任务：不做任何事，返回当前状态。
- 请求：无请求体。响应 200：任务当前状态（`AITask`）。

错误：`not_found`（404）任务不存在或不是本人发起的。

### POST /api/v1/ai/forward

转发会话总结或 AI 回答。由服务端写入目标会话，保留“由 AI 生成”标识，防止伪造。

请求（`AIForwardRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `task_id` | string | 二选一 | 要转发的会话总结任务：本人发起、已结束、仍在保留时间内 |
| `msg_id` | string | 二选一 | 要转发的 AI 消息（带 `ai` 字段），本人须能看到它 |
| `targets` | object[] | 是 | 1 到 9 个目标（待确认）：`conv_id` 目标会话，`msg_id` 新消息的 ID（UUIDv7，客户端生成，重发同一 ID 只写一次） |

响应 200（`AIForwardResponse`）：`{"items": [Message, ...]}`，顺序同 `targets`。

- 写入的消息：`sender_kind=user`，`sender_id` 是转发人；总结转发成 `text`，AI 回答转发成 `markdown`（内容同原消息）；`ai` 字段复制原内容的，`forwarded` 为 true，去掉 `reply_to`。
- 知识库回答转发后保留出处；收到的人点出处时照常校验文件权限，没有权限的打不开（待确认）。
- 目标必须是本人所在的单聊或群聊，不能是应用会话。
- 写作辅助的结果不能转发，它只进输入框。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | `task_id` 和 `msg_id` 都填或都没填；目标超过 9 个；任务不是会话总结；目标是应用会话 |
| `not_found` | 404 | 任务不存在或已过保留时间；消息不存在、本人看不到或不带 `ai` 字段 |
| `not_member` | 403 | 不是某个目标会话的成员 |
| `rate_limited` | 429 | 转发太频繁 |

## 会话总结

### POST /api/v1/ai/summary

总结一个会话的未读消息或今天的消息。结果只给发起的终端，不写入会话，可转发。

请求（`AISummaryRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `conv_id` | number | 是 | 要总结的会话，本人必须是成员 |
| `range` | string | 是 | `unread`（总结未读）或 `today`（总结今天） |

响应 200：`AITaskStarted`（字段同「重新生成」）。结果经 `ai.delta` 推给发起终端，结束帧的 `result.ai.summary` 给出范围和条数。

| 规则 | 说明 |
| --- | --- |
| 未读 | 发起时本人已读位置（`read_seq`）之后的消息，不含本人发的 |
| 今天 | 北京时间当天 0 点起的消息 |
| 只读本人能看到的 | 入群前的（`seq` 不大于 `joined_seq`）、已撤回的、已过保留期的都不算；系统事件不算 |
| 带入的内容 | 文字、Markdown 正文、链接标题、卡片标题和字段；图片和文件只带“[图片]”“[文件] 文件名”；每条标明发送人和时间，与指令分开放置 |
| 条数 | 每段最多 500 条；超过 500 条时分段总结再合并；一次最多总结最近 2000 条（待确认），超过时 `truncated` 为 true，界面提示“只总结了最近 2000 条” |
| 结果 | 纯文本，每行一个要点（原型 Main 的“未读消息总结（48 条）”卡片）；手机端会话里的“未读消息总结”卡片用同一接口 |
| 显示 | “仅你可见 · 由 AI 生成，仅供参考 · <模型来源>”，有“转发”“关闭” |

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_member` | 403 | 不是该会话的成员 |
| `ai_no_content` | 400 | 范围内没有可总结的消息，例如没有未读 |
| `invalid_request` | 400 | `range` 不合法 |
| `ai_unavailable`、`ai_quota_exceeded`、`ai_sensitive_blocked`、`ai_queue_full` | 见「错误码」 | — |
| `rate_limited` | 429 | 发起太频繁 |

## 写作辅助

### POST /api/v1/ai/writing

改写、润色、缩写、扩写、翻译、回复建议，以及公告的起草和润色。结果只给发起的终端，不自动写入输入框，也不会自动发送或发布。

请求（`AIWritingRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `scene` | string | 是 | `chat`（聊天输入框）或 `notice`（公告编辑器） |
| `action` | string | 是 | 动作，见下表 |
| `text` | string | 见下表 | 选中的文字，最多 5000 字 |
| `instruction` | string | 见下表 | 补充要求，例如“语气正式”；起草时是“告诉 AI 要写什么”；最多 500 字 |
| `target_lang` | string | 翻译时必填 | `zh` 或 `en` |
| `conv_id` | number | 回复建议时必填 | 所在会话，本人必须是成员 |

| action | 含义 | 可用场景 | `text` | `instruction` |
| --- | --- | --- | --- | --- |
| `rewrite` | 改写 | chat | 必填 | 可选 |
| `polish` | 润色 | chat、notice | 必填 | 可选 |
| `shorten` | 缩写 | chat | 必填 | 可选 |
| `expand` | 扩写 | chat | 必填 | 可选 |
| `translate` | 翻译 | chat | 必填 | 可选 |
| `reply` | 回复建议：附带该会话最近 10 条本人能看到的消息 | chat | 可选（输入框里已有的草稿） | 可选 |
| `draft` | 起草公告正文 | notice | 不填 | 必填 |

响应 200：`AITaskStarted`。结果经 `ai.delta` 推给发起终端，结束帧带 `result`。

- 回复建议只在用户点击时生成，不自动读取会话。
- `scene=notice` 只允许能发布公告的人调用（系统管理员、部门管理员，按 [notices.md](notices.md)）；动作只有 `draft` 和 `polish`。
- 结果是纯文本；公告场景按空行分段，编辑器插入时每段成为一个段落。
- 客户端把结果显示在输入框上方（公告编辑器右侧），用户点“替换”或“插入”才进入输入框；“重新生成”就是再调一次本接口；“放弃”只在客户端关掉结果。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 场景和动作不匹配；缺少必填字段；超长；`target_lang` 不合法 |
| `forbidden` | 403 | 公告场景但本人不能发布公告 |
| `not_member` | 403 | 回复建议时不是该会话的成员 |
| `ai_no_content` | 400 | 回复建议时会话里没有可参考的消息 |
| `ai_unavailable`、`ai_quota_exceeded`、`ai_sensitive_blocked`、`ai_queue_full` | 见「错误码」 | — |
| `rate_limited` | 429 | 发起太频繁 |

## 知识库问答

### POST /api/v1/ai/kb/ask

基于文件库回答问题，回答附出处。两种用法：

- **AI 助手会话的知识库模式**（含工作台“问文件库”）：带 `conv_id` 和 `msg_id`，服务端把提问作为本人的 `text` 消息写入 AI 助手会话，回答结束后以 AI 助手身份写入同一会话；
- **问这个文件**：带 `file_id`、不带 `conv_id`，结果只给发起终端，不写入任何会话。

请求（`AIKBAskRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `question` | string | 是 | 问题，最多 2000 字 |
| `conv_id` | number | 否 | 本人的 AI 助手会话；填了就写入会话 |
| `msg_id` | string | 填 `conv_id` 时必填 | 提问消息的 ID（UUIDv7），客户端生成；重发同一 ID 只写一次，任务也只建一个 |
| `space_ids` | number[] | 否 | 指定检索的空间（原型 AI 的“检索范围”），必须都是本人有权限的；不填为本人有权限的全部空间 |
| `file_id` | number | 否 | 问这个文件：只检索这个文件，必须是本人能打开的文件库文件 |

响应 200（`AITaskStarted`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `task_id` | string | 任务 ID |
| `state` | string | `queued` 或 `streaming` |
| `queue_pos` | number | 排队位置 |
| `question` | object | 写入 AI 助手会话的提问消息（`Message`），只在带 `conv_id` 时出现 |

| 规则 | 说明 |
| --- | --- |
| 检索范围 | 本人有权限的空间（可读写和只读都算），可用 `space_ids` 缩小；`file_id` 时只限该文件 |
| 检索 | 用问题关键词在知识库索引里检索（Elasticsearch，BM25），取最相关的 8 段；送进模型前逐段复核本人对文件的权限 |
| 上下文 | 只带问题和检索到的片段，不带 AI 助手会话里之前的对话（待确认） |
| 发给模型的内容 | 只有这几段片段和问题，片段标明文件名和页码，与指令分开放置；发往公网前同样脱敏、全文留存 |
| 出处 | 回答正文用 `[1]`、`[2]` 标出处编号；`ai.sources` 只列回答里引用到的片段，编号是送给模型时的片段编号，所以可能不连续 |
| 找不到依据 | 检索不到任何片段时不调用模型，直接回答“文件库里没有找到相关内容”；有片段但模型判断没有依据时，按提示词约定输出同一句话。两种情况 `ai.kb.no_answer` 都为 true，`sources` 为空 |
| 回答格式 | Markdown |
| 显示 | 头部“知识库问答 · 检索你有权限的 N 个空间”（`ai.kb.space_count`）；底部“由 AI 生成，仅供参考 · <模型来源>”；出处列表显示文件名、空间、页码、片段，点击“打开预览”按 `file_id` 打开，打开时照常校验权限 |
| 问这个文件的显示 | 预览页右侧“问这份文件”面板，出处点击跳到对应页（原型 FilePreview）；面板里的问答只在本次打开期间显示 |

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 问题为空或超长；带 `conv_id` 没带 `msg_id`；`conv_id` 不是本人的 AI 助手会话 | `fields` |
| `not_found` | 404 | 指定的空间或文件不存在，或本人没有权限 | — |
| `ai_kb_not_indexed` | 409 | 问这个文件时该文件不在知识库里 | `status`：`pending`、`failed`、`skipped`；`skip_reason` |
| `ai_unavailable`、`ai_quota_exceeded`、`ai_sensitive_blocked`、`ai_queue_full` | 见「错误码」 | 带 `conv_id` 时，检查不通过的提问不写入会话 | — |
| `rate_limited` | 429 | 发起太频繁 | — |

`ai_kb_not_indexed` 的提示：`pending` 为“这个文件还在进入知识库，请稍后再问”，`failed` 为“这个文件没能进入知识库，请联系管理员”，`skipped` 为“这类文件不进入知识库，无法提问”（文案草拟）。

知识库回答写入会话后的消息（`msg.push`）：

```json
{
  "conv_id": 2048, "seq": 89, "id": "0193f2d0-4a7b-7c21-9d40-6e1f2a3b4c5d",
  "sender_kind": "app", "sender_id": 1, "kind": "markdown",
  "content": {"text": "根据文件库中的制度：\n\n- 住宿费按职级和出差城市分档报销，超出标准的部分由个人承担，不能用其他费用抵充。[1]\n- 因会议统一安排住在指定酒店的，凭会议通知可按实际金额报销。[1]\n- 报销需提交出差审批单、住宿发票及明细、行程单。[2]"},
  "hlc": "117942505439245001", "created_at": "2027-01-11T02:30:18.120Z", "origin": "online",
  "ai": {
    "task_id": "ait_8f3k2Qw", "feature": "kb",
    "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false},
    "finish": "done",
    "reply_to": {"msg_id": "0193f2d0-1c2e-7a10-8c3e-5b0f6a7d9e01", "seq": 88, "sender_id": 9},
    "kb": {"space_count": 4},
    "sources": [
      {"no": 1, "file_id": 5301, "file_name": "差旅费管理办法.pdf", "space_id": 12, "space_name": "综合办公室空间", "page": 3, "snippet": "……住宿费按职级和出差城市分档报销，超出标准的部分由个人承担……"},
      {"no": 2, "file_id": 5420, "file_name": "报销操作指南.docx", "space_id": 15, "space_name": "财务部空间", "page": 7, "snippet": "……报销时须提交出差审批单、住宿发票及明细、行程单……"}
    ]
  }
}
```

## 可用状态与额度

### GET /api/v1/ai/status

本人能否使用 AI、各能力的状态、今日额度和 AI 助手会话。客户端在启动、重连和打开 AI 相关界面时调用，结果可缓存 60 秒。

响应 200（`AIStatusResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `available` | boolean | 至少一项能力可用时为 true |
| `reason` | string | 全部不可用时的原因：`not_configured`、`not_allowed`、`provider_down`、`quota_exceeded` |
| `msg` | string | 全部不可用时展示给用户的提示 |
| `app_id` | number | AI 助手应用 ID |
| `conv_id` | number \| null | 本人的 AI 助手会话，还没建立时为 null |
| `features` | object[] | 四项能力的状态，按 `chat`、`summary`、`writing`、`kb` 的顺序，见下表 |
| `quota.daily_limit` | number | 每人每天的 token 上限 |
| `quota.used` | number | 今天已用的 token |
| `quota.used_pct` | number | 已用百分比，0 到 100，界面显示“今日额度 已用 12%” |
| `quota.resets_at` | string | 额度恢复的时间（北京时间次日 0 点） |
| `kb_space_count` | number | 本人有权限、知识库问答会检索的空间数 |
| `context_rounds` | number | AI 助手会话带入的上下文轮数 |

`features[]`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `feature` | string | 能力 |
| `available` | boolean | 本人能否使用 |
| `reason`、`msg` | string | 不可用的原因和提示 |
| `model` | object | 本人使用时首先会用的模型（结构同 `ai.model`）；界面显示“模型：<模型来源>（管理员配置）” |
| `may_use_public` | boolean | 这项能力对本人可能使用第三方公网模型；为 true 时界面提示“内容会脱敏后发给第三方模型” |

不可用的原因和提示（文案草拟，待确认）：

| reason | 什么时候 | msg |
| --- | --- | --- |
| `not_configured` | 没有配置可用的模型：内网平台未配置，也没有开启公网 | AI 助手暂不可用：单位还没有配置可用的模型，请联系管理员。 |
| `not_allowed` | 只配置了公网模型，但公网总开关关闭，或未对本人所在部门开放 | AI 助手暂不可用：这项功能还没有对你所在的部门开放。 |
| `provider_down` | 首选和备选模型服务都不可用 | AI 服务暂时不可用，请稍后再试；聊天不受影响。 |
| `quota_exceeded` | 今天的额度已用完 | 今天的 AI 额度已用完，明天 0 点恢复。 |

示例：

```json
{
  "available": true,
  "app_id": 1,
  "conv_id": 2048,
  "features": [
    {"feature": "chat", "available": true, "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false}, "may_use_public": false},
    {"feature": "summary", "available": true, "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false}, "may_use_public": false},
    {"feature": "writing", "available": true, "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false}, "may_use_public": false},
    {"feature": "kb", "available": true, "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false}, "may_use_public": false}
  ],
  "quota": {"daily_limit": 200000, "used": 24000, "used_pct": 12, "resets_at": "2027-01-11T16:00:00.000Z"},
  "kb_space_count": 4,
  "context_rounds": 20
}
```

## 消息上的 AI 字段（Message.ai）

`Message.ai`（`AIMessageMeta`）出现在：AI 助手的回答（`sender_kind=app`），以及用户经 `POST /api/v1/ai/forward` 转发的 AI 内容（`sender_kind=user`）。客户端按它显示“由 AI 生成，仅供参考”、模型来源和出处；不写入会话的任务的 `result.ai` 也是这个结构。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `task_id` | string | 生成这条内容的任务 ID |
| `feature` | string | `chat`、`kb`；转发的总结为 `summary`；写作结果为 `writing` |
| `model.name` | string | 模型名，例如 `deepseek-chat` |
| `model.provider` | string | 提供方名称，例如“单位大模型平台” |
| `model.is_public` | boolean | 是否第三方公网模型 |
| `model.fallback` | boolean | 用了备选模型时为 true |
| `finish` | string | `done`；`stopped`（用户停止）、`error`（出错中断）时只保存了已生成的部分，客户端显示“已停止生成”“生成中断” |
| `reply_to` | object | 对应的提问：`msg_id`、`seq`、`sender_id`；转发的副本没有 |
| `context_msg_count` | number | 群里提问时参考的本群消息条数 |
| `kb.space_ids` | number[] | 提问时指定的空间，不指定时不出现 |
| `kb.space_count` | number | 实际检索的空间数 |
| `kb.file_id` | number | 问这个文件时的文件 |
| `kb.no_answer` | boolean | 文件库里没有找到依据 |
| `sources[]` | object[] | 知识库出处：`no` 编号、`file_id`、`file_name`、`space_id`、`space_name`、`page` 页码（没有页码时不出现）、`snippet` 片段摘录（最多 120 字） |
| `summary` | object | 总结的范围：`range`、`conv_id`、`msg_count`、`truncated` |
| `forwarded` | boolean | 用户转发的 AI 内容为 true |

## 后台（/api/v1/admin/ai）

只有系统管理员能调，部门管理员和审计员返回 `forbidden`。这些接口只有配置、用量和元数据，不返回任何提问和回答的内容。界面见原型 Admin（模型与路由）、AdminAIUsage（用量与知识库）。

### 模型提供方

提供方对象（`AIProvider`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 提供方 ID |
| `name` | string | 名称，例如“单位大模型平台”“DeepSeek”；会显示在用户界面的模型来源里 |
| `kind` | string | `intranet`（内网平台）或 `public`（第三方公网） |
| `base_url` | string | OpenAI 兼容接口地址，例如 `https://api.deepseek.com/v1` |
| `api_key_set` | boolean | 是否已填写密钥 |
| `api_key_masked` | string | 只显示末 4 位，例如 `••••3f9a`；密钥只写不读，任何接口都不返回明文 |
| `models` | string[] | 可用的模型名 |
| `max_concurrency` | number | 并发上限，超出时排队 |
| `timeout_s` | number | 等待首个输出片段的超时，秒 |
| `use_proxy` | boolean | 经出网代理访问，只用于公网提供方 |
| `enabled` | boolean | 是否启用 |
| `status` | string | `ok`、`down`（最近连续失败）、`disabled`、`not_configured`（地址或模型没填全）、`public_off`（公网提供方，但公网总开关关闭） |
| `last_error`、`last_error_at` | string | 最近一次失败的原因和时间，不含密钥 |
| `updated_at`、`updated_by` | — | 最后修改的时间和人 |

#### GET /api/v1/admin/ai/providers

响应 200：`{"items": [AIProvider, ...]}`，按建立时间排列。

#### POST /api/v1/admin/ai/providers

请求（`AIProviderCreateRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 是 | 最多 32 字，不能重名 |
| `kind` | string | 是 | `intranet` 或 `public`；建立后不能改 |
| `base_url` | string | 是 | 公网提供方必须是 `https`；内网平台可以是 `http` 或 `https` |
| `api_key` | string | 否 | 密钥；内网平台不要求密钥时可不填。服务端用主密钥加密保存 |
| `models` | string[] | 是 | 至少 1 个 |
| `max_concurrency` | number | 是 | 1 到 256 |
| `timeout_s` | number | 否 | 5 到 120，默认 30 |
| `use_proxy` | boolean | 否 | 只能用于公网提供方，且须先在设置里填出网代理 |
| `enabled` | boolean | 否 | 默认 false |

响应 201：新建的提供方。

- 建立公网提供方不会发出任何请求；公网总开关关闭时它的状态是 `public_off`。

#### PATCH /api/v1/admin/ai/providers/{id}

只改请求里出现的字段（`AIProviderUpdateRequest`）：`name`、`base_url`、`api_key`（不出现表示不改，空字符串表示清除）、`models`（整体替换）、`max_concurrency`、`timeout_s`、`use_proxy`、`enabled`。`kind` 不能改，需要换类型时删除后重建。

响应 200：修改后的提供方。

- 停用被能力路由引用的提供方是允许的，路由会改用备选；从 `models` 里去掉被路由引用的模型返回 `ai_provider_in_use`。

#### DELETE /api/v1/admin/ai/providers/{id}

响应 204。被能力路由引用时返回 `ai_provider_in_use`，先改路由再删除。

#### POST /api/v1/admin/ai/providers/{id}/test

用 `models` 里的第一个模型发一次最小的对话请求，检查地址、密钥和网络。

响应 200（`AIProviderTestResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `ok` | boolean | 是否成功 |
| `model` | string | 测试用的模型 |
| `latency_ms` | number | 收到首个片段的耗时 |
| `err` | object | 失败原因，只在 `ok` 为 false 时出现 |

- 公网总开关关闭时不能测试公网提供方，返回 `ai_public_disabled`，保证没开启时没有任何请求发往公网。
- 测试请求不计入任何人的额度，记一条调用记录（使用人是操作的管理员）。

提供方接口的错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 字段缺失或不合法；公网地址不是 https；内网平台设了 `use_proxy`；没填出网代理却设了 `use_proxy` | `fields` |
| `conflict` | 409 | 名称重复 | — |
| `not_found` | 404 | 提供方不存在 | — |
| `ai_provider_in_use` | 409 | 提供方或其模型还被能力路由引用 | `features`：引用它的能力 |
| `ai_public_disabled` | 409 | 公网总开关关闭时测试公网提供方 | — |

### 能力路由

路由对象（`AIRoute`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `feature` | string | `chat`、`summary`、`writing`、`kb` |
| `primary` | object \| null | 首选模型：`provider_id`、`model`，响应里补全 `provider_name`、`provider_kind`；未配置为 null |
| `fallback` | object \| null | 备选模型，结构同上 |
| `allow_public` | boolean | 这项能力是否允许使用公网模型 |
| `public_scope` | string | 公网开放范围：`all`（全员）或 `depts`（指定部门，含下级部门） |
| `public_depts` | object[] | 开放公网的部门（`DeptRef`），只在 `depts` 时有意义 |
| `updated_at`、`updated_by` | — | 最后修改的时间和人 |

#### GET /api/v1/admin/ai/routes

响应 200：`{"items": [AIRoute, ...]}`，固定 4 项，按 `chat`、`summary`、`writing`、`kb` 的顺序。

#### PUT /api/v1/admin/ai/routes/{feature}

整体替换一项能力的路由（`AIRouteUpdateRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `primary` | object | 是 | `provider_id`、`model`；模型必须在该提供方的 `models` 里 |
| `fallback` | object \| null | 否 | 备选模型，不能与首选相同 |
| `allow_public` | boolean | 是 | 是否允许公网模型 |
| `public_scope` | string | 否 | `all` 或 `depts`，默认 `depts` |
| `public_dept_ids` | number[] | 否 | 开放公网的部门 ID |
| `confirm_public` | boolean | 见下 | 二次确认 |

响应 200：修改后的路由。

**开启公网的二次确认**（技术设计「模型接入与路由」：开启时二次确认并写入操作日志）：

- 本次修改**新开放了公网**时，`confirm_public` 必须为 true，否则返回 400 `ai_public_confirm_required`，路由不改。“新开放”指以下任一：`allow_public` 由 false 改为 true；`public_scope` 由 `depts` 改为 `all`；`public_dept_ids` 增加了部门。
- 错误的 `details` 写明会新开放什么：`allow_public`（是否由关变开）、`scope_all`（是否改成全员）、`added_dept_ids`（新增的部门），界面据此弹出确认框，用户确认后带 `confirm_public: true` 重发。
- 只缩小范围或关闭公网时不需要确认。
- 公网总开关关闭时也可以预先配置，但不生效（见「规则 · 路由与切换」）。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | `feature` 不合法；提供方或模型不存在；首选与备选相同；部门不存在 | `fields` |
| `ai_public_confirm_required` | 400 | 新开放了公网但没有确认 | `allow_public`、`scope_all`、`added_dept_ids` |

### 设置与公网总开关

#### GET /api/v1/admin/ai/settings

响应 200（`AISettings`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `daily_token_limit` | number | 每人每天的 token 上限，默认 200000（原型 AdminAIUsage） |
| `on_overload` | string | 超出并发时：`queue`（排队并显示排队位置，默认）或 `fallback`（切换到备选模型），见「规则 · 排队与并发」 |
| `context_rounds` | number | AI 助手会话带入的上下文轮数：20（默认）或 10 |
| `proxy_url` | string | 出网代理地址，空表示不用（默认） |
| `public.enabled` | boolean | 公网总开关，默认 false |
| `public.approval_no` | string | 保密部门的批准文号 |
| `public.changed_by`、`public.changed_at` | — | 最近一次开启或关闭的人和时间，界面显示“批准文号 保密〔2027〕3 号 · 王强 今天 10:48 开启” |
| `redaction_rules` | object[] | 脱敏规则（只读，V1 全部固定开启）：`kind`、`name`、`placeholder` |
| `updated_at`、`updated_by` | — | 最后修改的时间和人 |

`redaction_rules` 固定为：

| kind | name | placeholder 示例 |
| --- | --- | --- |
| `phone` | 手机号 | `[手机号1]` |
| `id_card` | 身份证号 | `[身份证号1]` |
| `bank_card` | 银行卡号 | `[银行卡号1]` |
| `email` | 邮箱 | `[邮箱1]` |
| `intranet_ip` | 内网 IP | `[内网IP1]` |

#### PUT /api/v1/admin/ai/settings

整体替换（`AISettingsUpdateRequest`）：`daily_token_limit`（大于 0）、`on_overload`、`context_rounds`（10 或 20）、`proxy_url`（`http` 或 `https` 地址，空表示不用）。公网总开关不在这里改。

响应 200：修改后的设置。错误：`invalid_request`（400，`fields`）。

- 清空 `proxy_url` 时，原来经代理的公网提供方改为直连，界面提示管理员确认防火墙已放行。

#### POST /api/v1/admin/ai/public/enable

开启公网大模型总开关。开启只是总开关，还要在能力路由里按能力和部门逐项开放，内容才会发往公网。

请求（`AIPublicEnableRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `approval_no` | string | 是 | 保密部门的批准文号，最多 64 字 |
| `acknowledged` | boolean | 是 | 二次确认，必须为 true，对应确认框里的“我已知晓：开启后，被授权能力和部门的提问内容会在脱敏后发往公网服务商” |

响应 200：总开关的当前状态（`AIPublicSwitch`）。

- 缺少批准文号或 `acknowledged` 不为 true：400 `ai_public_confirm_required`，`details.missing` 列出缺的项（`approval_no`、`acknowledged`）。
- 已经开启时不做任何事，返回当前状态；要更换批准文号，先关闭再开启。
- 写操作日志，内容含批准文号；审计员可查。

#### POST /api/v1/admin/ai/public/disable

关闭公网大模型总开关。无请求体，响应 200：`AIPublicSwitch`。

- 立即生效：之后不再向公网发送任何请求；进行中的公网请求立即中断，按出错结束（已生成的部分保留）。
- 已开放公网的能力回到内网模型；没有内网模型的能力变为不可用。
- 能力路由里的公网配置保留，下次开启后恢复生效。

### 公网敏感词

#### GET /api/v1/admin/ai/sensitive-words

响应 200（`AISensitiveWords`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `builtin` | string[] | 随系统发布的最小敏感词表，后台不能改 |
| `custom` | string[] | 管理员补充的词 |
| `updated_at`、`updated_by` | — | 补充词最后修改的时间和人 |

#### PUT /api/v1/admin/ai/sensitive-words

整体替换补充词：`{"custom": ["…", "…"]}`，最多 1000 个，每个 1 到 32 字，去掉首尾空白后去重。响应 200：`AISensitiveWords`。错误：`invalid_request`（400）。

- 敏感词只用于判断内容能否发往公网，不拦截聊天消息（聊天敏感词是 V2 的功能）。
- 是否允许在后台维护、内置词表由谁提供，见「待确认」。

### 用量

查询参数（`AIUsageQuery`）：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `from` | string | 是 | 起始日期（含），北京时间，格式 `2027-01-01` |
| `to` | string | 是 | 截止日期（含），与 `from` 相隔不超过 366 天 |
| `group_by` | string | `/usage` 和 `/usage/export` 必填 | `user`、`dept`、`feature`、`model` |
| `cursor`、`limit` | — | 否 | 分页，只用于 `/usage` |

- 部门按使用人**当前**的主部门统计（待确认）。
- 用量来自调用记录 ai\_usage；token 以模型返回的数为准，费用以供应商账单为准。

#### GET /api/v1/admin/ai/usage/overview

响应 200（`AIUsageOverview`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `from`、`to` | string | 统计的日期范围 |
| `tokens` | number | token 总数（输入加输出），界面显示“本月用量 1,086 万 token” |
| `requests` | number | 请求次数 |
| `users_used`、`users_total` | number | 用过的人数、启用的账号总数，界面显示“本月用过的人 84 人，共 186 人 · 占 45%” |
| `public_enabled` | boolean | 公网总开关当前是否开启 |
| `public_requests` | number | 发往公网的请求次数，界面显示“公网模型 已关闭 本月 0 次” |
| `quota_hits` | number | 触达每日上限的人次 |
| `daily_token_limit` | number | 当前的每人每天上限 |
| `today_requests` | number | 今天的请求次数，界面显示“今日请求 860 次 截至 10:30” |
| `as_of` | string | 统计截至的时间 |

#### GET /api/v1/admin/ai/usage

按 `group_by` 分组统计，按 `tokens` 从多到少排列。响应 200：`{"items": [AIUsageRow, ...], "next_cursor": "..."}`。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user` | object | 人员（`UserRef`），按人时出现 |
| `dept` | object | 部门（`DeptRef`）：按部门时出现；按人时是此人的主部门 |
| `feature` | string | 能力，按能力时出现 |
| `model` | object | 模型（`provider_id`、`model`、`provider_name`、`provider_kind`），按模型时出现 |
| `requests` | number | 请求次数 |
| `tokens_in`、`tokens_out`、`tokens` | number | 输入、输出 token 和两者之和 |
| `users` | number | 用过的人数；按人时不出现 |
| `public_requests` | number | 其中发往公网的请求次数 |
| `quota_hits` | number | 触达每日上限的人次 |

#### GET /api/v1/admin/ai/usage/daily

每天的请求次数和 token 数，按日期从早到晚，没有请求的天也列出。响应 200：`{"items": [{"date": "2027-01-11", "requests": 1240, "tokens": 512000}, ...]}`（原型 AdminAIUsage 的“近 7 天请求”）。

#### GET /api/v1/admin/ai/usage/export

参数同 `/usage`（不分页），返回 Excel 文件：`Content-Type: application/vnd.openxmlformats-officedocument.spreadsheetml.sheet`，`Content-Disposition: attachment`。写操作日志。

用量接口的错误：`invalid_request`（400）日期格式不对、范围超过 366 天、`group_by` 不合法。

### 知识库索引

#### GET /api/v1/admin/ai/kb/stats

响应 200（`AIKBStats`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `done` | number | 已入库的文件数，界面显示“已入库 2,318 个文件” |
| `pending` | number | 排队和解析中的文件数（积压） |
| `failed` | number | 失败的文件数 |
| `skipped` | number | 不入库的文件数 |
| `chunks` | number | 索引里的片段总数 |
| `oldest_pending_at` | string \| null | 积压里最早一个文件的入队时间 |
| `rebuilding` | boolean | 是否正在全量重建 |
| `rebuild_started_at` | string | 正在进行或最近一次全量重建的开始时间 |

#### GET /api/v1/admin/ai/kb/jobs

各文件的索引状态，按状态最后变化的时间从新到旧。查询参数（`AIKBJobQuery`）：`status`（`pending`、`done`、`failed`、`skipped`）、`space_id`、`cursor`、`limit`。

响应 200：`{"items": [AIKBJob, ...], "next_cursor": "..."}`。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `file_id` | number | 文件 ID |
| `file_name` | string | 文件名 |
| `space` | object | 所在空间：`id`、`name` |
| `status` | string | `pending`、`done`、`failed`、`skipped` |
| `skip_reason` | string | 不入库的原因：`unsupported`（压缩包、图片、音视频等不在索引范围）、`encrypted`（文件有密码）、`no_text`（抽取不到文字，例如扫描件） |
| `chunks` | number | 切出的片段数 |
| `error` | string | 失败原因（短句，不含文件内容），只在 `failed` 时出现 |
| `updated_at` | string | 状态最后变化的时间 |

界面显示：`done` 为“已入库”，`pending` 为“解析中”，`failed` 为“失败”，`skipped` 为“跳过 · <原因>”（原型 AdminAIUsage）。

#### POST /api/v1/admin/ai/kb/jobs/retry

重试失败的文件（原型“重试失败的文件”）。请求（`AIKBRetryRequest`）：`file_ids` 指定文件，不填表示全部失败的文件；不是 `failed` 的文件忽略。

响应 200：`{"queued": 3}`，重新加入索引队列的文件数。

#### POST /api/v1/admin/ai/kb/rebuild

全量重建知识库索引：建新索引、全部文件重新入队，完成后切换，期间旧索引照常提供检索（与 `imctl search reindex` 同一流程）。无请求体。

响应 200：`{"queued": 2531}`。正在重建时返回 409 `conflict`。

### 模型服务指标

#### GET /api/v1/admin/ai/metrics

模型服务的实时指标。AI 用量页和后台概览页（[monitor.md](monitor.md)）共用，概览页显示排队长度、首字延迟、失败率、各提供方可用性和索引积压。

响应 200（`AIMetrics`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `at` | string | 采集时间 |
| `window_s` | number | 首字延迟、失败率的统计窗口，秒，900（最近 15 分钟，待确认） |
| `queue_len` | number | 当前排队的请求数 |
| `in_flight` | number | 当前进行中的请求数 |
| `ttft_p95_ms` | number | 窗口内首字延迟的 P95，毫秒；窗口内没有请求为 0 |
| `fail_rate` | number | 窗口内的失败率，0 到 1 |
| `kb_backlog` | number | 知识库索引积压的文件数 |
| `public_enabled` | boolean | 公网总开关是否开启 |
| `public_requests_today` | number | 今天发往公网的请求次数（技术设计：第三方公网模型的调用量单独统计，在后台首页显示） |
| `providers[]` | object[] | 各提供方：`id`、`name`、`kind`、`status`、`in_flight`、`max_concurrency`、`queue_len`、`ttft_p95_ms`、`fail_rate`、`requests`（窗口内） |

## 审计（/api/v1/audit/ai-*）

只有审计员能调，系统管理员返回 `forbidden`。查询、查看详情和导出都写操作日志。审计控制台的“AI 公网留存”标签页（原型 AdminAudit）用这些接口，页面归「AI 助手 · AI 后台页面」，其余审计接口见 [audit.md](audit.md)。

- 内网模型的调用只记元数据（`/ai-calls`），不留存提问和回答；AI 助手会话和群里的 AI 回答是正式消息，用 [audit.md](audit.md) 的聊天记录查询。
- 已过保留期被清理的记录查不到。

### GET /api/v1/audit/ai-logs

查询发往公网的请求和回答。查询参数（`AIPublicLogQuery`）：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `user_id` | number | 按人员 |
| `dept_id` | number | 按部门（含下级部门，按提问人当前所属部门） |
| `feature` | string | 按能力 |
| `provider_id` | number | 按提供方 |
| `from`、`to` | string | 时间范围（RFC 3339），含起点不含终点 |
| `cursor`、`limit` | — | 分页 |

- 不支持按关键词查（公网留存的内容只存不查，技术设计「MySQL 约定」），待确认。

响应 200：`{"items": [AIPublicLog, ...], "next_cursor": "..."}`，按时间从新到旧；列表里只有预览：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `usage_id` | number | 调用记录 ID |
| `at` | string | 调用时间 |
| `user` | object | 提问人（`UserRef`） |
| `dept` | object \| null | 提问人的主部门 |
| `feature` | string | 能力 |
| `provider_name`、`model` | string | 提供方和模型 |
| `status` | string | `ok`、`error`、`stopped` |
| `tokens_in`、`tokens_out` | number | token 数 |
| `question_preview` | string | 最后一条用户提问的前 100 字（脱敏后） |
| `response_preview` | string | 回答的前 100 字（脱敏后） |

公网未开启过、没有记录时返回空列表，界面显示“公网大模型未开启，暂无留存”（原型 AdminAudit）。

### GET /api/v1/audit/ai-logs/{usage_id}

一条公网留存的全文。响应 200：`AIPublicLog`，不带预览，另带：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `request` | object[] | 发往公网的全部提示词（脱敏后）：`role`（`system`、`user`、`assistant`）、`content` |
| `response` | string | 公网返回的回答（脱敏后、还原占位符之前的版本） |

错误：`not_found`（404）。

### GET /api/v1/audit/ai-logs/export

参数同 `/ai-logs`（不分页），返回 Excel 文件。列：时间、人员、部门、能力、提供方、模型、结果、输入 token、输出 token、提问（脱敏后全文）、回答（脱敏后全文）。

- 一次最多导出 10000 条，超过返回 400 `invalid_request`，`details.max_rows` 为 10000，提示缩小范围（待确认）。

### GET /api/v1/audit/ai-calls

AI 调用记录（ai\_usage），只有元数据，不含提问和回答（技术设计「审计与用量」：系统管理员看用量报表，审计员可查）。

查询参数（`AICallQuery`）：`user_id`、`dept_id`、`feature`、`provider_id`、`is_public`（true 或 false，不填为全部）、`status`、`from`、`to`、`cursor`、`limit`。

响应 200：`{"items": [AICall, ...], "next_cursor": "..."}`，按时间从新到旧。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 调用记录 ID；公网调用可用它查 `/ai-logs/{usage_id}` |
| `at` | string | 调用时间 |
| `user`、`dept` | object | 使用人和主部门 |
| `feature` | string | 能力 |
| `provider_id`、`provider_name`、`model` | — | 提供方和模型；命中敏感词没有发出时为 0 和空 |
| `is_public` | boolean | 是否发往公网 |
| `tokens_in`、`tokens_out` | number | token 数 |
| `latency_ms` | number | 总耗时，毫秒 |
| `status` | string | `ok`、`error`、`stopped`、`blocked`（命中敏感词，没有发出） |

## 规则

### 权限

| 接口 | 谁能调 |
| --- | --- |
| `/api/v1/ai/*`、`ai.delta`、AI 助手会话和群里 @AI 助手 | 已登录的任何账号；总结和回复建议须是该会话成员；公告场景的写作须能发布公告；知识库只检索本人有权限的空间 |
| `/api/v1/admin/ai/*` | 只有系统管理员 |
| `/api/v1/audit/ai-*` | 只有审计员 |

- 系统管理员不能读任何消息内容：后台接口不返回提问和回答；公网留存只有审计员能看。
- 审计员不能改任何 AI 设置。
- AI 读取消息和文件都按“本人能看到的”判断，不因为是 AI 就放宽：总结不读入群前和已撤回的消息，知识库送模型前逐段复核权限，出处打开时再校验一次。

### 路由与切换

每次调用按下面的顺序选模型：

1. 取该能力的首选、备选模型。
2. 去掉已停用、状态为 `down` 的提供方的模型。
3. 公网模型只在同时满足下面四条时保留：公网总开关开启；该能力 `allow_public` 为 true；本人在开放范围内（`all`，或本人所属任一部门是 `public_dept_ids` 里的部门或其下级）；这次要发出的内容没有命中敏感词。
4. 剩下的按首选、备选的顺序选用；首选满了按 `on_overload` 处理（见「排队与并发」）。
5. 一个也没剩时：没配置路由或提供方 → `not_configured`；被第 3 步的开关、范围去掉 → `not_allowed`；被敏感词去掉 → `ai_sensitive_blocked`；被第 2 步去掉 → `provider_down`。
6. 调用首选失败（连接失败、超时、返回 5xx 或 429）且**还没输出任何文字**时，自动改用备选再试一次；已经输出文字后失败，按出错结束，已生成的部分保留。
7. 同一提供方连续 3 次失败标为 `down`，60 秒后再试（待确认）。

- 用了备选时，结果的 `model.fallback` 为 true，界面标明“备选”。
- 公网总开关关闭时，路由里的公网配置可以预先保存，但第 3 步一律去掉公网模型。

### 排队与并发

- 每个提供方同时最多 `max_concurrency` 个请求，超出的按先来先到排队；排队位置经 `ai.delta` 推送。
- `on_overload`：
  - `queue`（默认）：首选满了就在首选排队；首选不可用时才切备选。
  - `fallback`：首选满了先切到有空位的备选；备选也满时在首选排队。
- 每个提供方最多排 100 个请求，满了返回 `ai_queue_full`，`details.retry_after` 为建议等待的秒数（待确认）。
- 一次总结分段时，各段依次进行，每段占一个并发。

### 额度

- 每人每天的 token 上限 `daily_token_limit`，北京时间 0 点清零；输入和输出都计入，内网和公网同样计入，以模型返回的 token 数为准。
- 计数放 Redis；丢失时按 ai\_usage 当天的记录重算。
- 发起前检查：今天已用的达到上限时拒绝，返回 `ai_quota_exceeded`。已经开始的任务不中途截断，可以略超上限。
- 群里 @AI 助手算提问人的额度；总结、写作、知识库算发起人的额度。
- 触达上限计一次 `quota_hits`（每人每天最多计一次）。

### 公网：出网、脱敏、敏感词与留存

- **默认关闭**：总开关、能力、部门三项都开放，内容才会发往公网。没开启时不发出任何公网请求，包括连接测试。
- **出网**：只连接已启用的公网提供方 `base_url` 的主机，不跟随重定向到其他主机；提供方设了 `use_proxy` 时经 `proxy_url` 访问。信息技术部门在防火墙按域名放行（主备两台）。
- **脱敏**：发往公网的全部内容（提问、上下文消息、待总结的消息、知识库片段、写作文本）先按 5 条规则把匹配内容换成占位符，如“[手机号1]”，同一个值用同一个占位符；回答返回后服务端把占位符换回原值再推给用户。流式输出时占位符可能被拆在两个片段里，服务端缓冲到占位符完整、还原后再推送。
- **敏感词**：内置最小词表加管理员补充的词，不区分大小写按子串匹配。要发往公网的内容命中时，本次不发往公网：路由里有可用的内网模型就改用内网模型，没有就拒绝，返回 `ai_sensitive_blocked`，提示“该内容包含敏感信息，不能交给公网模型处理”。调用记录记 `blocked`，不记命中的词和内容。
- **留存**：每次公网调用在 ai\_public\_logs 存脱敏后的请求和回答全文（回答是还原占位符之前的版本），审计员可查询、导出。
- **知识库**：建索引不调用模型，文件原文不发往任何模型；问答时只把检索到的最多 8 段发给模型。

### 知识库索引

- 范围：文件库里的 Word、Excel、PowerPoint、PDF、纯文本（含 WPS 对应格式）。聊天附件不进索引；压缩包、图片、音视频为 `unsupported`；有密码的为 `encrypted`；扫描件等抽不到文字的为 `no_text`（V1 不做文字识别）。
- 文件上传或有新版本后，经 RabbitMQ 进入索引队列，直接使用 im-worker 已抽取的正文，按约 500 字切分、相邻片段重叠 50 字，写入知识库索引；每个片段带 `file_id`、`space_id` 和页码。
- 文件删除（进回收站）、移出空间、过保留期时，同步删除对应片段；从回收站恢复后重新入队。
- 文件库列表的“AI 知识库”列和文件详情（原型 Files）显示索引状态，字段由 [spaces.md](spaces.md) 提供，取值用本文的 `pending`、`done`、`failed`、`skipped`。
- 知识库索引是派生数据，不备份，可用全量重建从文件库恢复。

### 频率限制与长度

| 项目 | 限制 |
| --- | --- |
| 每人同时未结束的任务（含排队） | 最多 3 个（待确认） |
| 每人每分钟发起的任务（含 AI 助手会话里的提问、群里 @AI 助手、总结、写作、知识库、重新生成） | 最多 20 次（待确认） |
| 转发 | 每人每分钟最多 20 次（待确认） |
| 提问（知识库） | 最多 2000 字 |
| AI 助手会话里的提问 | 按 [messages.md](../messages.md) 的文字上限 |
| 写作文本 | 最多 5000 字；补充要求最多 500 字 |
| 单个任务的生成时长 | 最多 5 分钟，超时按出错结束，已生成的部分保留（待确认） |

超出频率限制返回 429 `rate_limited`，带 `Retry-After`；在 `msg.send` 的 `res` 里返回同样的错误码。

### 任务保留与中断

- 任务的状态和结果放在 Redis，任务结束后保留 1 小时（待确认），期间可以查询、转发总结；之后 `GET` 返回 `not_found`。
- 客户端断线不影响任务：写入会话的任务照常写正式消息，重连后经正常同步得到；不写入会话的任务，重连后用 `GET` 取结果。
- 服务端重启或主备切换时，进行中的任务丢失，不自动重做；客户端 `GET` 得到 `not_found` 时提示“生成中断，请重试”。
- 降级模式下客户端连不上服务端，不发起任何 AI 任务。

### 提示词

- 调用大模型只经 ai 模块的统一客户端（OpenAI 兼容的 Chat Completions，流式），业务代码不自行发请求。
- 拼进提示词的消息和文档片段标明来源（发送人、时间，或文件名、页码），与指令分开放置，降低消息或文档里隐藏指令的影响。

### 操作日志

AI 设置变更全部写入哈希链操作日志（技术设计「审计与用量」）。动作名按 [audit.md](audit.md) 的命名规则，下表是建议：

| 动作 | 触发 | 记录内容 |
| --- | --- | --- |
| `ai.provider.create`、`ai.provider.update`、`ai.provider.delete` | 添加、修改、删除提供方 | 提供方名称、类型、地址，改了哪些字段；密钥只记“已更换”，不记内容 |
| `ai.provider.test` | 测试连接 | 提供方、结果 |
| `ai.route.update` | 修改能力路由 | 能力、修改前后的首选、备选、公网开放范围；是否经过二次确认 |
| `ai.settings.update` | 修改设置 | 修改前后的额度、排队方式、上下文轮数、出网代理 |
| `ai.public.enable`、`ai.public.disable` | 开启、关闭公网总开关 | 批准文号 |
| `ai.sensitive_words.update` | 修改补充敏感词 | 增加和删除的词 |
| `ai.kb.retry`、`ai.kb.rebuild` | 重试失败文件、全量重建 | 文件数 |
| `ai.usage.export` | 导出用量 | 日期范围、分组方式 |
| `audit.ai_log.query`、`audit.ai_log.view`、`audit.ai_log.export` | 审计员查询、查看、导出公网留存 | 查询条件、记录 ID、导出条数 |
| `audit.ai_call.query` | 审计员查询调用记录 | 查询条件 |

- 普通用户使用 AI 不写操作日志，记在调用记录 ai\_usage 里。
- 日志里不记录密钥、令牌，也不记录提问和回答的内容。

### 数据保留

| 数据 | 保留 |
| --- | --- |
| AI 助手会话和群里的 AI 回答 | 是正式消息，按消息保留期清理 |
| 公网留存 ai\_public\_logs | 保留期同消息 |
| 调用记录 ai\_usage | 按消息保留期（待确认） |
| 任务状态和结果 | Redis，任务结束后 1 小时 |
| 知识库索引 | 随文件删除、移出空间、过保留期同步删除；派生数据，不备份 |
| AI 设置 | 在 MySQL，随主库备份 |

## 错误码

本模块的错误码（Go 常量见 ai.go）；通用错误码见 [README.md](../README.md#通用错误码)。在 `msg.send` 的 `res` 和 `ai.delta` 的 `err` 里出现时没有 HTTP 状态，含义相同。

| code | HTTP | 含义与客户端处理 | details |
| --- | --- | --- | --- |
| `ai_unavailable` | 503 | AI 暂不可用：没配置模型、未对本人开放，或模型服务都不可用；显示 `msg`，聊天照常 | `reason`：`not_configured`、`not_allowed`、`provider_down` |
| `ai_quota_exceeded` | 429 | 本人今天的额度已用完 | `daily_limit`、`used`、`resets_at` |
| `ai_sensitive_blocked` | 400 | 内容命中敏感词，不能交给公网模型处理，且没有可用的内网模型 | — |
| `ai_queue_full` | 503 | 排队人数已满，稍后再试 | `retry_after`：秒 |
| `ai_no_content` | 400 | 没有可总结或可参考的消息 | — |
| `ai_kb_not_indexed` | 409 | 问这个文件时该文件不在知识库里 | `status`、`skip_reason` |
| `ai_public_confirm_required` | 400 | 开启公网缺少二次确认或批准文号 | 路由：`allow_public`、`scope_all`、`added_dept_ids`；总开关：`missing` |
| `ai_public_disabled` | 409 | 公网总开关关闭时不能测试公网提供方 | — |
| `ai_provider_in_use` | 409 | 提供方或其模型还被能力路由引用 | `features` |

## 与原型的差异

| 原型 | 本文 | 依据 |
| --- | --- | --- |
| 模型标注“本地模型”“内容不出内网”；后台有“本地 AI 服务器”、GPU 利用率；知识库路由写着向量模型 bge-m3、重排 bge-reranker | 没有本地模型、AI 服务器、向量模型；标注改为“内网平台 · <模型名>”或“公网 · <模型名>”；AI 服务器卡片换成各提供方的指标（`/metrics`） | 需求「功能范围」说明、技术设计「AI 助手」 |
| 知识库问答“不允许公网 · 文件只用本地模型” | 知识库问答和其他能力一样可以按能力和部门开放公网；只发检索到的片段，同样脱敏、留存 | 技术设计「模型接入与路由」 |
| AI 助手页有多个对话（左侧对话列表、“新对话”）和“对话 / 知识库问答”两种模式 | 每人一个 AI 助手会话；“新对话”只插入分隔、清空上下文；两种模式在同一个会话里切换 | 技术设计「对话与流式输出」（每个会话保留最近 20 轮），见「待确认」 |
| “选择模型”下拉框 | 用户不能选模型，由管理员按能力配置；界面只显示将使用的模型 | 技术设计「模型接入与路由」，见「待确认」 |
| 群里 @AI 助手“参考了本群最近 50 条消息” | 20 条 | 技术设计「AI 助手」能力表、开发计划 |
| 后台“配额 超出后排队并提示用户” | 超出每日 token 上限时拒绝并提示；超出并发时才排队 | 技术设计「模型接入与路由」 |
| 问文件库“本地模型”、公告起草“只发给本地模型处理，不出内网” | 按能力路由；写作能力开放了公网时公告起草也可能用公网模型（脱敏、留存） | 需求「AI 助手」 |

## 待确认

1. **多个对话**：原型 AI 有对话列表和“新对话”。本文按技术设计每人一个 AI 助手会话，“新对话”只写一条 `ai_context_cleared` 分隔、清空上下文。客户端可以把两条分隔之间的消息当作一个“对话”、用第一个提问作标题列在左侧，点击滚动过去，只是显示方式。是否需要真正的多会话，请项目负责人确认。
2. **用户选择模型**：原型有“选择模型”。本文不让用户选，只显示管理员配置的模型。
3. **重新生成**：本文只在 AI 助手会话里提供，新回答追加为新消息，原回答保留、不替换不删除；群里不提供，需要时重新 @。
4. **群里 @AI 助手 的写法**：[messages.md](../messages.md) 的 `TextContent` 已增加 `mention_apps`（被 @ 的应用 ID），本文按这个字段写。原型群里回答下方的“引用的消息”列表本文不提供，只给参考条数。群主能否关闭本群的 @AI 助手，需求没写，本文不做。
5. **群里生成过程推给谁**：技术设计是推给该群全部在线成员；500 人的群负载较大，可改为只推给打开了该会话（`conv.watch`）的终端，其余成员只收最终的 `msg.push`。本文先按技术设计。
6. **问这个文件不写入会话**：本文按结果只给发起终端，预览页面板里的问答关闭即消失；如需留存，可改为写入 AI 助手会话。
7. **知识库模式不带对话上下文**：本文每次只带问题和片段，追问时模型不知道上一问；这样回答更严格依据文件。
8. **总结的条数**：技术设计写“最多 500 条”又写“超过 500 条时分段总结再合并”。本文按每段 500 条、一次最多 2000 条（4 段）处理，超过时只总结最近 2000 条并注明。
9. **“总结今天”的“今天”**：本文按北京时间当天 0 点起。
10. **转发 AI 内容**：本文由服务端写入目标会话并保留“由 AI 生成”标识（`ai.forwarded`），总结转发成 `text`、AI 回答转发成 `markdown`；需要 messages.md 允许用户经此接口发出带 `ai` 的消息和 `markdown`。一次最多 9 个目标。知识库回答转发后保留出处（文件名可能被没有权限的人看到），是否去掉出处待确认。
11. **任务结果保留时间**：本文 1 小时。
12. **AI 助手会话的建立时机**：本文在用户第一次进入时建立，会话列表在此之后才出现 AI 助手；如需所有人登录后就在会话列表里看到，可改为首次登录时建立。
13. **AI 助手会话只能发文字**：本文不支持发图片、文件给 AI；发送前同步检查可用性和额度，不通过时提问不入库。
14. **命中敏感词时自动改用内网模型**：开发计划写“提示改用内网模型”，但用户不能选模型，本文由服务端自动改用内网模型，没有内网模型才拒绝。
15. **最小敏感词表**：内置词表由谁提供（建议保密部门），以及是否允许系统管理员在后台补充，需求没写。本文内置词表只读、允许补充（只会更严格）。
16. **脱敏规则**：本文 5 条规则固定开启，后台只显示、不能关。
17. **排队**：每个提供方最多排 100 个；`on_overload` 两种方式的含义按本文「排队与并发」；技术设计“排队过长时自动切到备选”由 `fallback` 方式体现。
18. **超时与故障判定**：`timeout_s` 按“等待首个片段的超时”；连续 3 次失败标为不可用 60 秒；单个任务最长 5 分钟。
19. **额度**：默认每人每天 200000 token（原型）；用完后拒绝；进行中的任务不截断。原型“超出后排队”按技术设计改为拒绝。
20. **频率限制**：每人同时 3 个任务、每分钟 20 次、转发每分钟 20 次，都是草拟值。
21. **公网开放范围**：本文含下级部门，一人在多个部门时任一部门在范围内即可；用量和审计按使用人当前的主部门统计。
22. **关闭公网时中断进行中的请求**：本文立即中断，按出错结束。
23. **提供方连接测试**：原型没有，本文提供；公网总开关关闭时不能测公网提供方。
24. **翻译**：本文只支持中英互译。
25. **回复建议**：本文每次只给一条建议（原型只画了一条结果）。
26. **公告场景的权限和动作**：本文只允许能发布公告的人用，只有起草和润色；结果是纯文本，按段插入。
27. **公网留存的查询**：不支持关键词检索（只存不查）；导出一次最多 10000 条。
28. **AI 告警**：技术设计的告警条件里没有 AI；原型 AdminOverview 有“排队超过 20 人，持续 6 分钟”的事件。是否把“排队超过 20 人持续 5 分钟”“首选和备选都不可用”“知识库积压超过 10 分钟”加入告警，请后台负责人在 monitor.md 定。
29. **调用记录 ai\_usage 的保留期**：技术设计没写，本文按消息保留期。
30. **提示文案**：不可用原因、排队位置、分隔提示、`ai_kb_not_indexed` 等原型没画，文中是按界面规则草拟的短句。
31. **AI 回答的消息类型**：本文一律用 `markdown`（白名单渲染）；总结和写作结果是纯文本。
32. **ai.delta 的合并间隔**：本文约 100 毫秒一个片段。
