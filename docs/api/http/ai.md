# AI 助手接口（/api/v1/ai、/api/v1/admin/ai、ai.delta）

**状态**：后台的 AI 设置，模型提供方的列表、添加、修改、删除和测试连接，能力路由，用户的 `GET /api/v1/ai/status`、`GET /api/v1/ai/models`、任务的查询和停止、对话助手的 `ai.delta` 已实现（`server/internal/ai`），AI 对话的列表、新建、重命名、删除和在 AI 对话里用 `msg.send` 提问已实现（`server/internal/im`），重新生成已实现，群里 @AI 助手已实现，转发 AI 内容已实现，会话总结和写作辅助已实现，知识库问答已实现，公网的总开关、敏感词、脱敏和留存已实现，用量统计和导出、模型服务指标已实现，全部接口都做完了；本文的接口（含在 AI 对话里用 `msg.send` 提问、群里 @AI 助手）和 `ai.delta`、`ai_chat_updated` 已有接口桩，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「AI 助手 · ai 模块与模型接入」「AI 助手 · 对话助手服务」「AI 助手 · 会话总结与写作服务」「AI 助手 · 知识库问答服务」「AI 助手 · 公网模型通道与管控」「AI 助手 · AI 用量、监控与压测」，使用方 C 的「AI 助手 · 对话助手界面」「AI 助手 · 会话总结、写作辅助与公告起草界面」「AI 助手 · 知识库问答界面」、B 的「AI 助手 · AI 助手会话」、A 的「AI 助手 · AI 后台页面」「管理后台与审计 · 后台概览与集群备份页面」。

- 依据：技术设计「AI 助手」（模型接入与路由、对话与流式输出、会话总结与写作辅助、文件与知识库问答、留存与用量、出网与可用性）「数据模型」（ai\_providers、ai\_routes、ai\_usage、ai\_public\_logs、ai\_index\_jobs）「通信协议 · 帧类型」「REST 接口分组」「监控与告警」「开发约定」，需求「AI 助手」「非功能需求 · 安全 · 无公网依赖」，原型 AI、AIWriting、Main（总结未读）、FilePreview（问这份文件）、NoticeCompose（AI 起草）、Workbench（问文件库）、Files（AI 知识库列）、Offline、Admin、AdminAIUsage、AdminOverview，手机端 MobileChats、MobileChat、MobileContacts、MobileWorkbench。
- 结构定义在 `server/internal/protocol/ai.go`；会话对象（含 AI 对话的 `title`）见 [convs.md](convs.md)，消息结构见 [../messages.md](../messages.md)，WebSocket 帧格式见 [../ws.md](../ws.md)。
- 原型的 AI 界面还画着“本地模型”“内容不出内网”和 AI 服务器、向量模型。本期没有这些：模型来源只有单位内网模型平台和第三方公网模型，界面文案按本文和需求改，见「与原型的差异」。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

### 用户

| 方法与路径 | 用途 | 谁能调 |
| --- | --- | --- |
| `GET /api/v1/ai/status` | 本人能否使用 AI、各能力状态、今日额度 | 普通用户 |
| `GET /api/v1/ai/models` | 本人在各能力下可选的模型 | 普通用户 |
| `GET /api/v1/ai/chats` | 本人的 AI 对话列表 | 普通用户 |
| `POST /api/v1/ai/chats` | 新建 AI 对话（“新对话”） | 普通用户 |
| `PATCH /api/v1/ai/chats/{conv_id}` | 重命名 AI 对话 | 普通用户，只限本人的 AI 对话 |
| `DELETE /api/v1/ai/chats/{conv_id}` | 删除 AI 对话：从本人的对话列表里移除 | 普通用户，只限本人的 AI 对话 |
| `POST /api/v1/ai/chat/regenerate` | 对 AI 对话里的一个提问重新生成回答 | 提问人 |
| `POST /api/v1/ai/summary` | 会话总结：总结未读、总结今天 | 会话成员 |
| `POST /api/v1/ai/writing` | 写作辅助、回复建议、公告起草与润色 | 普通用户；公告场景限能发布公告的人 |
| `POST /api/v1/ai/kb/ask` | 知识库问答：AI 对话的知识库模式、问这个文件 | 普通用户 |
| `GET /api/v1/ai/tasks/{task_id}` | 查任务状态和已生成的全部文本 | 发起人；写入群的任务也允许该群成员 |
| `POST /api/v1/ai/tasks/{task_id}/stop` | 停止生成 | 发起人 |
| `POST /api/v1/ai/forward` | 转发会话总结或 AI 回答，保留“由 AI 生成”标识 | 普通用户 |

对话助手的提问不走 REST：在 AI 对话里用普通的 `msg.send` 提问，在群里发 @AI 助手 的消息，见「在 AI 对话里提问（msg.send）」「群里 @AI 助手」。

### WebSocket

| 帧 | 方向 | 用途 |
| --- | --- | --- |
| `ai.delta` | 服务端 → 客户端 | AI 输出的增量文本，以及排队、结束、停止、出错的状态，见「ai.delta」 |
| `event.push`，`kind` 为 `ai_chat_updated` | 服务端 → 客户端 | AI 对话的标题变了，多端同步，见「ai\_chat\_updated」 |

### 后台

| 方法与路径 | 用途 | 谁能调 | 写操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/admin/ai/providers` | 模型提供方列表 | 系统管理员 | 否 |
| `POST /api/v1/admin/ai/providers` | 添加提供方 | 系统管理员 | 是 |
| `PATCH /api/v1/admin/ai/providers/{id}` | 修改提供方 | 系统管理员 | 是 |
| `DELETE /api/v1/admin/ai/providers/{id}` | 删除提供方 | 系统管理员 | 是 |
| `POST /api/v1/admin/ai/providers/{id}/test` | 测试连接 | 系统管理员 | 是 |
| `GET /api/v1/admin/ai/routes` | 四项能力的路由 | 系统管理员 | 否 |
| `PUT /api/v1/admin/ai/routes/{feature}` | 修改一项能力的首选、备选模型、用户可选的模型和公网开放范围 | 系统管理员 | 是 |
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

- 部门管理员调用返回 `forbidden`。
- “否”只表示本文不额外要求；后台查询是否也记日志按 [audit.md](audit.md) 的统一规则。
- 发往公网的请求和回答全文留存，但没有任何查询、导出接口（只存不查），见「公网：出网、脱敏、敏感词与留存」。

## 基本概念

### 四项能力

| 能力 | `feature` | 入口 | 读取的数据 | 结果去哪里 |
| --- | --- | --- | --- | --- |
| 对话助手 | `chat` | AI 对话；群里 @AI 助手 | 本次提问；本对话的最近 20 轮；群里提问时附带该群最近 20 条消息 | 写入会话，成为正式消息 |
| 会话总结 | `summary` | 会话菜单“总结未读”“总结今天” | 本人在该会话里能看到的消息 | 只给发起的终端，不写入会话；可转发 |
| 写作辅助 | `writing` | 输入框“AI 写作”；公告编辑器“AI 起草” | 选中的文字；回复建议附带最近 10 条消息 | 只给发起的终端；用户点“替换”“插入”才进入输入框 |
| 知识库问答 | `kb` | AI 对话的知识库模式；文件预览“问这份文件”；工作台“问文件库” | 本人有权限的文件库片段，最多 8 段 | 知识库模式写入该 AI 对话；问这个文件只给发起的终端 |

### 任务

- 每让 AI 生成一次就是一个任务。任务 ID 是服务端生成的不透明字符串，以 `ait_` 开头，客户端不解析。
- 状态：`queued`（排队）→ `streaming`（生成中）→ `done`（结束）、`stopped`（用户停止）或 `error`（出错）。
- 输出经 `ai.delta` 帧逐段推送。
- 两类任务：
  - **写入会话的任务**：AI 对话里的对话和知识库问答、群里 @AI 助手、重新生成。结束后写入一条正式消息（`sender_kind=app`），按正常流程 `msg.push`，历史、搜索、多端同步照常。
  - **不写入会话的任务**：会话总结、写作辅助、问这个文件。结果只推给发起请求的终端，在服务端保留 1 小时，期间可查询、可转发（只限总结）。

### 用哪个模型

- 系统管理员为每项能力配置首选和备选模型，并可勾选若干“用户可选”的模型（见「后台 · 能力路由」）。
- 用户发起时可以从本人可选的模型里选一个，请求里带 `model_id`；可选的模型由 `GET /api/v1/ai/models` 给出，只列本人能用的（公网模型还要公网总开关开启、该能力允许公网、本人在开放范围内）。不带 `model_id` 时从该能力的首选开始。
- 服务端按「规则 · 路由与切换」选出实际使用的模型：所选模型或首选不可用、繁忙时可能改用后面的模型；内容命中敏感词时不发往公网，自动改用内网模型。
- 实际使用的模型在 `ai.delta` 的开始帧和消息的 `ai.model` 里给出，界面据此标明模型来源。
- 模型来源只有两类：单位内网模型平台（`intranet`）和第三方公网模型（`public`）。本期没有本地模型。
- **模型 ID**：`model_id` 是字符串，服务端按提供方 ID 和模型名生成（如 `3:deepseek-chat`），客户端只原样回传、不解析。提供方被删除、模型从提供方的 `models` 里去掉后，这个 ID 失效。

### AI 助手应用、AI 对话和入口

- “AI 助手”是本系统自带的应用，名称和图标见 [apps.md](apps.md)；它的应用 ID 由 `GET /api/v1/ai/status` 的 `app_id` 给出。
- **AI 对话**：用户与 AI 助手应用之间的一个会话，`type` 为 `app`，`peer_app_id` 为 AI 助手的应用 ID（会话对象见 [convs.md](convs.md)）。同一用户可以有多个 AI 对话（其他应用仍是每人一个应用会话）；“新对话”就是新建一个 AI 对话，每个对话各自带上下文，互不影响。
- **标题**：会话对象的 `title`（[convs.md](convs.md)）。第一个提问写入时，服务端自动取提问的前 20 个字作标题；用户可以重命名，重命名过的不再自动改。还没提问时为空，客户端显示“新对话”。
- **会话列表**：AI 对话和其他会话一样经 `sync.convs`、`msg.push` 同步、计未读，客户端按 `peer_app_id` 等于 AI 助手应用 ID 识别。主会话列表里不逐个显示 AI 对话，只显示一个“AI 助手”入口：未读数是全部 AI 对话之和，排序时间和摘要取最近一个 AI 对话的最后一条消息；点开进入 AI 助手页，左侧是对话列表（`GET /api/v1/ai/chats`）。主会话列表的置顶、免打扰、从列表移除不用于 AI 对话，入口上没有这些操作；还没有提过问的人也显示这个入口，排在最后。
- **删除**：只是从本人的 AI 对话列表里移除，消息在服务端按消息保留期保存，见「DELETE /api/v1/ai/chats/{conv_id}」。
- 入口：

| 位置 | 行为 | 原型 |
| --- | --- | --- |
| 桌面端、浏览器端左侧导航“AI 助手” | 打开 AI 助手页：左侧对话列表，右侧是最近的对话或新对话 | AI |
| 桌面端、浏览器端通讯录“我的群组”下方的“AI 助手” | 同上 | — |
| 手机端通讯录“我的群组”下方的“AI 助手” | 打开 AI 助手的对话列表 | MobileContacts |
| 会话列表 | 一个“AI 助手”入口，名称后加“AI”标识；知识库回答的摘要显示“出处：<第一个出处的文件名> 第 N 页”，其余按 [messages.md](../messages.md) 的摘要规则 | Main、MobileChats |
| 工作台“我的应用”里的 AI 助手 | 打开 AI 助手页 | Workbench、MobileWorkbench |
| 工作台“问文件库”提问框 | 新建 AI 对话，切到知识库模式并提问 | Workbench、MobileWorkbench |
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
  - 没用上所选模型或首选（`model.fallback` 为 true）时再加“（备选）”；
  - 内容命中敏感词、改用了内网模型（`model.sensitive_rerouted` 为 true）时再加“（内容含敏感信息，已改用内网模型）”。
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
| `reply_to` | object | 对应的提问消息：`msg_id`、`seq`、`sender_id`；在排队帧、开始帧和出错的结束帧里出现 |
| `msg_id` | string | 回答结束后写入会话的正式消息 ID；只有写入会话的任务才有，开始帧就给出，之后每帧都带；排队帧还没有 |
| `state` | string | `queued`、`streaming`、`done`、`stopped`、`error` |
| `queue_pos` | number | 排队位置，1 表示下一个；只在 `queued` 时出现，正在摘要对话更早的内容时没有 |
| `chunk_no` | number | 片段序号：开始帧为 0，之后每个文本片段加 1；结束帧给出最后一个片段的序号 |
| `text` | string | 本片段新增的文本 |
| `model` | object | 实际使用的模型，结构同消息的 `ai.model`；只在开始帧里出现，换了模型会再推一次开始帧 |
| `err` | object | 出错原因 `{code, msg}`，只在 `error` 时出现；错误码见「错误码」 |
| `result` | object | 完整结果 `{text, ai}`；只在不写入会话的任务的结束帧里出现，`ai` 结构同消息的 `ai`；还没交给模型就停止或出错的没有 |
| `quota_used_pct` | number | 提问人今天已用额度的百分比，在结束帧里出现。群里 @AI 助手的回答推给全部在线成员，不是自己提的问（`reply_to.sender_id` 不是本人），客户端不用这个值更新本人的额度 |

### 推给谁

| 任务 | 推给谁 |
| --- | --- |
| AI 对话里的对话、知识库问答、重新生成 | 本人的全部在线终端（同一账号的其他终端同步看到） |
| 群里 @AI 助手 | 该群全部在线成员的在线终端（技术设计「对话与流式输出」）；出错帧只推给提问人 |
| 会话总结、写作辅助、问这个文件 | 只推给发起请求的那个终端（按访问令牌对应的设备） |

### 帧的顺序

1. **排队**：需要排队时推 `state=queued`，带 `queue_pos`；排位变化时再推，最多每秒一次。
2. **开始**：交给模型时推一帧 `state=streaming`、`chunk_no=0`、不带 `text`，带 `model`、`reply_to`、`msg_id`；模型思考期间没有别的帧。这个模型一个字也没输出就失败、换了后面的模型时，再推一次开始帧（中间可能又有排队帧），`model`、`msg_id` 以最后一次为准。
3. **片段**：`state=streaming`，`chunk_no` 从 1 起连续递增，`text` 是新增的文本。服务端把模型输出按约 100 毫秒合并成一个片段推送。
4. **结束**：推一帧 `state` 为 `done`、`stopped` 或 `error`，不带 `text`，`chunk_no` 是最后一个片段的序号（一个字也没生成时为 0）；带 `quota_used_pct`；出错时带 `err`；不写入会话的任务带 `result`。
5. **写入会话**：写入会话的任务在结束帧之后写入正式消息（`id` 等于 `msg_id`），按正常流程 `msg.push` 给会话成员，本人的全部终端也收到。一个字也没生成就停止或出错时，不写消息。

### 客户端处理

- 按 `task_id` 显示一个“正在生成…”的区域，按 `chunk_no` 顺序拼接 `text`；Markdown 内容边收边按白名单渲染（[messages.md](../messages.md#markdown)）。
- 写入会话的任务：收到 `msg_id` 相同的 `msg.push` 后，用正式消息替换生成中的区域。
- 收到 `recall` 事件，`msg_id` 是某个任务的提问（`reply_to.msg_id`）时，收掉这个任务生成中的区域：不会再有正式消息（见「提问撤回了」）。
- 发现 `chunk_no` 不连续，或断线重连后，调 `GET /api/v1/ai/tasks/{task_id}` 取已生成的全部文本。
- `ai.delta` 不带检索范围。知识库提问没答成，而这个任务不是本机这次打开以后发起的（刷新过、在别的终端问的），重新生成前先查一次任务，照它的 `space_ids` 带。
- 排队时显示排队位置，例如“排队中，前面还有 2 人”（原型没画，文案草拟）。
- 生成中显示“停止生成”，点了调 `POST /api/v1/ai/tasks/{task_id}/stop`。

### 示例

AI 对话里的知识库问答（王强，用户 ID 9）：

```json
{"t": "ai.delta", "d": {"task_id": "ait_8f3k2Qw", "feature": "kb", "conv_id": 3120, "reply_to": {"msg_id": "0193f2d0-1c2e-7a10-8c3e-5b0f6a7d9e01", "seq": 1, "sender_id": 9}, "state": "queued", "queue_pos": 2, "chunk_no": 0}}
{"t": "ai.delta", "d": {"task_id": "ait_8f3k2Qw", "feature": "kb", "conv_id": 3120, "reply_to": {"msg_id": "0193f2d0-1c2e-7a10-8c3e-5b0f6a7d9e01", "seq": 1, "sender_id": 9}, "msg_id": "0193f2d0-4a7b-7c21-9d40-6e1f2a3b4c5d", "state": "streaming", "chunk_no": 0, "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false}}}
{"t": "ai.delta", "d": {"task_id": "ait_8f3k2Qw", "feature": "kb", "conv_id": 3120, "msg_id": "0193f2d0-4a7b-7c21-9d40-6e1f2a3b4c5d", "state": "streaming", "chunk_no": 1, "text": "根据文件库中的制度：\n\n- 住宿费按职级和出差城市分档报销，"}}
{"t": "ai.delta", "d": {"task_id": "ait_8f3k2Qw", "feature": "kb", "conv_id": 3120, "msg_id": "0193f2d0-4a7b-7c21-9d40-6e1f2a3b4c5d", "state": "done", "chunk_no": 42, "quota_used_pct": 12}}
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
{"t": "ai.delta", "d": {"task_id": "ait_5Hn0vRe", "feature": "chat", "conv_id": 1024, "reply_to": {"msg_id": "0193f2e1-0b9c-7d3e-8f21-4c5d6e7f8a90", "seq": 357, "sender_id": 17}, "state": "error", "chunk_no": 0,
 "err": {"code": "ai_unavailable", "msg": "AI 服务暂时不可用，请稍后再试；聊天不受影响。", "details": {"reason": "provider_down"}}}}
```

## AI 对话

### GET /api/v1/ai/chats

本人的 AI 对话列表，AI 助手页左侧用（原型 AI 的对话列表）。

查询参数（`AIChatListQuery`）：`cursor`、`limit`（默认 50，最大 200）。

响应 200（`AIChatListResponse`）：`{"items": [会话对象, ...], "next_cursor": "..."}`，会话对象见 [convs.md](convs.md)（`type` 为 `app`，带 `title`、`last_msg`、`unread`）。

- 按最后一条消息的时间从新到旧排列。
- 不返回已删除的对话（删除后又有新消息的除外），也不返回还没有任何消息的对话（同 `sync.convs`）。
- `limit` 不在 1 到 200 之间、`cursor` 不是本接口给的，返回 `invalid_request`。
- 客户端按 `last_msg.created_at` 分组显示“今天”“本周”“更早”；最后一条是 AI 回答时，按它的 `ai.feature` 显示“对话”（`chat`）或“知识库问答”（`kb`）标签，不是 AI 回答时不显示标签。

示例（`last_msg` 略去）：

```json
{"items": [
  {"id": 3120, "type": "app", "peer_app_id": 1, "title": "差旅住宿费按什么标准报销", "member_count": 1, "created_at": "2027-01-11T02:10:00.000Z",
   "max_seq": 2, "role": "member", "status": "active", "joined_seq": 0, "read_seq": 2, "unread": 0, "pinned": false, "muted": false},
  {"id": 3121, "type": "app", "peer_app_id": 1, "title": "把会议纪要改得正式一些", "member_count": 1, "created_at": "2027-01-11T01:10:05.000Z",
   "max_seq": 6, "role": "member", "status": "active", "joined_seq": 0, "read_seq": 6, "unread": 0, "pinned": false, "muted": false}
], "next_cursor": ""}
```

### POST /api/v1/ai/chats

新建 AI 对话（“新对话”）。无请求体。

- 响应 201：新建的会话对象（[convs.md](convs.md)），`title` 为空。
- 本人已经有一个还没有任何消息的 AI 对话时，不再新建，直接返回它（响应 200；删除过的也是，见 DELETE），避免连点“新对话”留下一串空对话。
- 新对话在第一个提问写入之前只在发起的终端显示；提问写入后，本人其他终端按 [ws.md](../ws.md) 的规则（`msg.push` 里遇到不认识的 `conv_id` 时取会话对象）得到它。
- AI 不可用时也可以新建（只是不能提问），以便入口和历史照常显示。

错误：`rate_limited`（429）新建太频繁（每人每分钟最多 20 次，返回已有空对话的不算），`details.retry_after` 是要等的秒数。新建、重命名、删除和改会话的其他请求每人同时最多 6 个，超过时也返回 `rate_limited`（[convs.md](convs.md#频率限制)）。

### PATCH /api/v1/ai/chats/{conv_id}

重命名 AI 对话。

请求（`AIChatUpdateRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | string | 是 | 新标题，去掉首尾空白后 1 到 30 字 |

响应 200：修改后的会话对象。

- 服务端向本人全部在线终端推 `ai_chat_updated`，含发起修改的终端；离线终端在下次 `sync.convs` 时拿到。
- 重命名过的对话，第一个提问写入时不再自动取标题。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 会话不存在或不是本人的 AI 对话 |
| `invalid_request` | 400 | 标题为空（`fields.title` 为 `required`）或超过 30 字（`too_long`） |

### DELETE /api/v1/ai/chats/{conv_id}

删除 AI 对话：从本人的 AI 对话列表里移除。无请求体，响应 204。

- 做法同 [convs.md](convs.md) 的“从列表移除”：记下当前最大序号作为本人的 `hidden_seq`，`sync.convs` 和「GET /api/v1/ai/chats」不再返回它；多端经 `conv_settings` 同步。服务端不删消息，按消息保留期保存。
- 该对话里本人发起、还没结束的任务立即停止，已生成的部分不写入（不让回答把对话带回列表）。
- 之后又有新消息（例如另一个终端在删除前已打开该对话并继续提问）时，对话重新出现在列表里。
- 已删除的对话再调本接口：不做任何事，返回 204。
- 还没有任何消息的对话本来就不在列表里，没有序号可记：重命名过的去掉标题（推 `ai_chat_updated`，`title` 为空），下次新建时仍返回它。

错误：`not_found`（404）会话不存在或不是本人的 AI 对话。

### ai\_chat\_updated

`event.push`，服务端 → 客户端，结构 `AIChatUpdatedEvent`。AI 对话的标题变了：本人重命名了，或第一个提问写入后服务端自动取了标题。推给本人的全部在线终端。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"ai_chat_updated"` |
| `conv_id` | number | AI 对话的会话 ID |
| `title` | string | 新标题 |

```json
{"t": "event.push", "d": {"kind": "ai_chat_updated", "conv_id": 3120, "title": "差旅住宿费按什么标准报销"}}
```

- 本地没有这个会话时忽略；之后取会话对象时会拿到新标题。
- `title` 可以为空：删除了一个重命名过、还没有消息的对话。

## 对话助手

### 在 AI 对话里提问（msg.send）

用户在 AI 对话里用普通的 `msg.send`（[ws.md](../ws.md)）发 `text` 消息提问，AI 的回答经 `ai.delta` 逐段推送，结束后以 AI 助手应用的身份写入同一对话。

| 规则 | 说明 |
| --- | --- |
| 能发的类型 | 只有 `text`，不能只有空白；发图片、文件返回 `invalid_request`。就文件提问用知识库问答 |
| 选模型 | `msg.send` 的 `model_id`（可选，字段由 [ws.md](../ws.md) 的 `msg.send` 提供）：本人在 `chat` 能力下可选的模型；不带时从首选开始。发往其他会话时忽略这个字段 |
| 发送前检查 | 服务端在写入消息前同步检查：AI 可用、所选模型在本人可选范围内、本人额度未用完、排队未满、频率未超；命中敏感词且没有可用的内网模型时也拒绝。不通过时 `res` 返回下表的错误码，提问**不写入**对话 |
| 写入 | 检查通过后提问照常写入对话、分配序号、推送；随后建立任务，开始推 `ai.delta`。这是本对话的第一个提问、对话又没重命名过时，服务端取提问的前 20 个字作标题（换行和连续的空格先合并成一个空格）并推 `ai_chat_updated` |
| 回答 | `sender_kind=app`，`sender_id` 为 AI 助手应用 ID，`kind=markdown`；`ai.feature=chat`，`ai.reply_to` 指向提问 |
| 上下文 | 只带本对话的内容：最近 `context_rounds` 轮（默认 20，一问一答为一轮）、合计不超过 2 万字的原样带入，更早的先由服务端摘要成一段再带入，见表后的说明；已撤回的消息不带入；提问引用了消息时带上被引用的内容；不带其他 AI 对话和群里的内容 |
| 模式 | `msg.send` 一律按对话模式回答；知识库模式用 `POST /api/v1/ai/kb/ask`。两种模式可以在同一个对话里交替使用 |
| 多端 | 生成过程推给本人全部在线终端；提问和回答按正常的多端同步 |

上下文怎么带：

- 一轮是一个提问和它最新的一个回答；提问撤回了，它的回答也不带。引用的消息撤回了、过了保留期的不带。
- 更早的每攒够 5 轮摘要一次，没攒够的先原样带入。原样带入的合计最多 2 万字（这次的提问和它引用的内容不算，始终带上；提问按带引用后的字数算），从新到旧放，放不下的也并进摘要；因为字数放不下，或剩下的仍超过 1.5 万字时，多并几轮、留到 1 万字以内，免得以后每次提问都要摘要（每轮都超过 1 万字时，每次提问仍要摘要一次）。最近一轮自己就超过 2 万字时，它的回答截短。
- 一次最多摘要 2 万字，合计不超过时一个字不截。超过时先保用户写的话，再保回答，都是从最长的截短，每一轮都有内容。提问引用的内容只带开头 100 字，轮数多时更少。截短时（这里和下面的总结、群里的上下文都一样）不切断数字、号码、邮箱和地址，免得脱敏时认不出来；除外的见「知识库索引」的切片。
- 对话可能用公网模型（总开关开着，`chat` 对本人开放公网，所选的、首选或备选里有公网模型），而知识库没有对本人开放公网时，不带知识库的问答：最新的回答是知识库写的那几轮、带着知识库内容写出来的那几轮、引用的这样的回答、含有它们的摘要都不带。不带知识库的摘要另存一份：用过公网模型以后再用内网模型，早先的知识库问答照常带，轮流用也不用每次重做。用公网模型聊了很久再换回来，平常的那份没有或者太旧、和最近 200 条消息接不上时，接着另存的那份往下做，跳过的知识库问答从最近 200 条里补；再早的、两份里都没有的知识库问答补不回来。准备好内容以后才变成这样的，这次不用公网模型。见「待确认」。
- 摘要用这次提问的模型，和回答一样记用量、计入本人的额度；轮到它时推一帧没有 `queue_pos` 的排队帧，可以停止。摘要和回答各占一次并发，要排队时各排一次，所以位置可能往后退。
- 摘要最多用 1 分钟，回答的时限扣掉摘要用掉的时间，合计仍不超过 5 分钟。没有做成时照样回答，这次不带更早的内容，5 分钟内的提问不再试。
- 模型不接受这次请求（下面「路由与切换」第 7 条的其余 4xx，如内容太长）时，只带摘要和最近一轮再试一次；还是不接受就返回 `ai_unavailable`，“模型没有接受这次请求，可能是这个对话太长了，请新开一个对话”。
- 摘要只给模型看，任何接口都不返回；放在 Redis，最后一次更新后留 7 天。里面的提问撤回了、过了保留期，敏感词表改过，或摘要过期了，就从最近 200 条消息重做。

`msg.send` 发往 AI 对话时 `res` 可能返回的错误：

| code | 含义 | details |
| --- | --- | --- |
| `ai_unavailable` | AI 暂不可用 | `reason`：`not_configured`、`not_allowed`、`provider_down` |
| `ai_model_not_allowed` | 所选模型不在本人可选的范围内 | `model_id` |
| `ai_quota_exceeded` | 今天的额度已用完 | `daily_limit`、`used`、`resets_at` |
| `ai_sensitive_blocked` | 命中敏感词，不能交给公网模型，又没有可用的内网模型 | — |
| `ai_queue_full` | 排队人数已满 | `retry_after`：建议等待的秒数 |
| `rate_limited` | 发起太频繁或未结束的任务太多 | `retry_after`：建议等待的秒数 |
| `invalid_request` | 不是 `text`；只有空白 | `fields.kind` 为 `ai_text_only`；`fields["content.text"]` 为 `required` |

- 发往其他应用的会话：V1 应用只能发、不能收（技术设计「事件回调（暂不做）」），由 [convs.md](convs.md) 规定返回 `forbidden`。

### POST /api/v1/ai/chat/regenerate

对本人 AI 对话里的一个提问重新生成回答。新回答作为一条新消息追加在对话末尾，`ai.reply_to` 指向同一个提问；原来的回答保留，不替换、不删除。

请求（`AIRegenerateRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `msg_id` | string | 是 | 提问消息的 ID，必须是本人在自己的 AI 对话里发的、未撤回的 `text` 消息 |
| `feature` | string | 否 | 按哪种模式回答：`chat`（默认）或 `kb` |
| `space_ids` | number[] | 否 | 知识库模式指定的空间，规则同知识库问答；不带就是本人有权限的全部空间，不会自动沿用提问时的。要沿用时，有回答的照 `ai.kb.space_ids`，没有回答的照任务的 `space_ids` |
| `model_id` | string | 否 | 用哪个模型，必须是本人在该能力（`feature`）下可选的；不带时从该能力的首选开始 |

响应 200（`AITaskStarted`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `task_id` | string | 任务 ID |
| `state` | string | `queued` 或 `streaming` |
| `queue_pos` | number | 排队位置，只在 `queued` 时出现 |

- 知识库模式重新检索，只带这个提问和新找到的片段。
- 对话模式的上下文按该提问所在的位置构建：本对话里该提问之前的内容，规则同「在 AI 对话里提问」。存着的摘要已经包含这个提问时不用它。
- `task_id` 之后的状态以 `ai.delta` 为准；和提问合计每人最多 3 个没结束的任务。
- 群里的回答不能重新生成，需要时重新 @AI 助手。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 没有 `msg_id`、`feature` 不对，`details.fields` 指出字段 |
| `not_found` | 404 | 提问不存在、已撤回，或不是本人 AI 对话里的提问 |
| `ai_unavailable`、`ai_model_not_allowed`、`ai_quota_exceeded`、`ai_sensitive_blocked`、`ai_queue_full` | 见「错误码」 | 同提问 |
| `rate_limited` | 429 | 发起太频繁 |

### 群里 @AI 助手

| 规则 | 说明 |
| --- | --- |
| 触发 | 群里一条 `text` 消息 @ 了 AI 助手：`content.mention_apps` 含 AI 助手应用 ID（[messages.md](../messages.md)）。同一条消息只触发一次，重发不重复回答 |
| 群消息本身 | 照常发出，不受 AI 状态、额度影响（聊天不受影响）；AI 的处理在消息写入之后进行 |
| 带入的内容 | 该提问之前、提问人能看到的本群最近 20 条消息（入群前的、已撤回的、系统事件不算；每条标明发送人和时间，应用和群机器人发的另外标明，与指令分开放置，每条最多带 2000 字；图片和文件只带“[图片]”“[文件] 文件名”，链接带标题，卡片带标题和字段），加上提问本身和它引用的内容（也标明发送人和时间）；“最近”按发出的先后算，排也按它，降级期间发的、后来才补传的也一样；引用和群消息合计最多 2 万字，超出的不带更早的群消息；轮到这个任务时才取，排队期间撤回的不带；不带提问人 AI 对话里的内容 |
| 模型 | 从 `chat` 能力的首选开始，群里不能选模型 |
| 额度和公网 | 按提问人计算：用提问人的额度，按提问人所在部门判断能否用公网 |
| 回答 | AI 助手以应用身份发到本群：`sender_kind=app`，`kind=markdown`，`ai.reply_to` 指向提问，`ai.context_msg_count` 为实际带入的条数 |
| 显示 | 回答上方显示被回答的提问（原型 AIWriting）；底部显示“参考了本群最近 N 条消息 · 由 AI 生成，仅供参考 · <模型来源>” |
| 提醒 | 按 `ai.reply_to.sender_id` 提醒提问人，与被 @ 相同，开了免打扰也提醒 |
| 生成过程 | 推给该群全部在线成员；途中离开的人不再收到。群解散了就不写回答 |
| 提问撤回了 | 停止生成，不写回答，见「提问撤回了」 |
| 停止 | 只有提问人可以停止 |
| 不能回答时 | AI 不可用、额度用完、命中敏感词且没有内网模型、排队已满、没结束的任务已有 3 个、发起太频繁：不写回答，只给提问人的在线终端推一帧 `state=error` 的 `ai.delta`，客户端在该提问下显示 `err.msg`；这条提示不保存 |
| AI 助手的身份 | 不是群成员，不出现在成员列表，不计入群人数 |

示例：张伟（用户 ID 17）在信息技术部群里提问，提问消息的 `content`：

```json
{"text": "@AI 助手 上周定的发布窗口是哪天？", "mention_apps": [1]}
```

回答写入群后，`msg.push` 里的消息：

```json
{
  "conv_id": 1024, "seq": 358, "id": "0193f2e1-3d4e-7f50-a1b2-c3d4e5f6a7b8",
  "sender_kind": "app", "sender_id": 1, "kind": "markdown",
  "content": {"text": "根据本群最近的讨论：12 月 10 日（周四）李娜确定，试点版本在 12 月 19 日（周六）20:00–22:00 发布，张伟负责回滚预案，发布当晚相关同事需保持在线。"},
  "hlc": "117942505439299001", "created_at": "2027-01-11T03:06:12.345Z", "origin": "online",
  "ai": {
    "task_id": "ait_5Hn0vRf", "feature": "chat",
    "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false},
    "finish": "done",
    "reply_to": {"msg_id": "0193f2e1-0b9c-7d3e-8f21-4c5d6e7f8a90", "seq": 357, "sender_id": 17},
    "context_msg_count": 20
  }
}
```

## 任务

### 提问撤回了

AI 对话和群里一样：提问在排队或生成途中被撤回（本人撤回，或群主、群管理员撤回），任务马上停止，推 `state=stopped` 的结束帧；已经生成的部分不写进会话，任务接口也不再返回 `text` 和 `ai`。回答已经写进会话的不受影响，要另外撤回。撤回时回答刚好生成完、还没写进会话的，结束帧是 `done`，也不写。

### GET /api/v1/ai/tasks/{task_id}

查任务的当前状态和到目前为止生成的全部文本。用于补齐丢失的 `ai.delta` 和断线重连。

- 谁能调：发起人；写入群的任务，该群能看到提问的成员也可以查。
- 任务结束 1 小时后返回 `not_found`。
- 回答写进会话以后被撤回的，不再返回 `text` 和 `ai`，`state` 等照旧；提问撤回了的见上一节。
- `space_ids` 是提问时的原样：里面后来没有权限的空间要先去掉再带，否则重新生成整个返回 `not_found`。知识库问答的任务只有发起人查得到。

响应 200（`AITask`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `task_id`、`feature`、`action`、`conv_id`、`reply_to`、`msg_id` | — | 同 `ai.delta` |
| `space_ids` | number[] | 在 AI 对话里问文件库时指定的空间，重新生成的也算；排队、出错、停止时都有。`[]` 表示没有指定，检索的是本人有权限的全部空间。不出现表示不是在对话里问文件库，或者不知道（服务端更新以前建立的任务）。和 `ai.kb.space_ids` 不同，那里没有指定时不出现 |
| `state` | string | 当前状态 |
| `queue_pos` | number | 排队位置，只在 `queued` 时出现 |
| `chunk_no` | number | 已推送的最后一个片段的序号 |
| `text` | string | 到目前为止生成的全部文本；提问或回答撤回以后为空 |
| `model` | object | 实际使用的模型，开始生成后才有 |
| `err` | object | 出错原因，只在 `error` 时出现 |
| `ai` | object | 结果的附加信息（出处、总结范围等），结束后才有，结构同消息的 `ai`；提问或回答撤回以后没有 |
| `created_at` | string | 任务建立时间 |
| `finished_at` | string \| null | 结束时间 |

错误：`not_found`（404）任务不存在、已过保留时间，或本人无权查看。

### POST /api/v1/ai/tasks/{task_id}/stop

停止生成。

- 谁能调：发起人（群里 @AI 助手 是提问人）。
- 排队中的任务：移出队列，状态改为 `stopped`，不写消息。
- 生成中的任务：中断模型调用；已生成的部分按 `finish=stopped` 处理——写入会话的任务写成正式消息，不写入会话的任务作为 `result` 推给发起终端。一个字也没生成时不写消息。
- 停下来、正式消息写好以后才返回；已结束的任务：不做任何事，返回当前状态（回答撤回了的没有 `text` 和 `ai`）。
- 请求：无请求体。响应 200：任务当前状态（`AITask`）。

错误：`not_found`（404）任务不存在或不是本人发起的。

### POST /api/v1/ai/forward

转发会话总结或 AI 回答。由服务端写入目标会话，保留“由 AI 生成”标识，防止伪造。

请求（`AIForwardRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `task_id` | string | 二选一 | 要转发的会话总结任务：本人发起、已结束、仍在保留时间内 |
| `msg_id` | string | 二选一 | 要转发的 AI 消息（带 `ai` 字段），本人须能看到它 |
| `targets` | object[] | 是 | 1 到 9 个目标：`conv_id` 目标会话，`msg_id` 新消息的 ID（UUIDv7，客户端生成，重发同一 ID 只写一次） |

响应 200（`AIForwardResponse`）：`{"items": [Message, ...]}`，顺序同 `targets`。

- 写入的消息：`sender_kind=user`，`sender_id` 是转发人；总结转发成 `text`，AI 回答转发成 `markdown`（内容同原消息）；`ai` 字段复制原内容的，`forwarded` 为 true，去掉 `reply_to`。
- 知识库回答转发后保留出处（文件名、空间、页码、片段摘录原样带上）；收到的人点出处时照常校验文件权限，没有权限的提示无权访问、打不开。
- 目标必须是本人能发消息的单聊、群聊或文件传输助手，不能是应用会话（含 AI 对话）。
- 先检查全部目标，都能发才写，否则一条都不写。写入中途服务端出错（500）时用同样的 `msg_id` 重试：写好的不会再写、不再推送。每次请求计一次频率。
- 新消息推给目标会话的全体成员，含转发人自己的全部终端；不提醒任何人，也不触发 @AI 助手。
- 写作辅助的结果不能转发，它只进输入框。
- 在会话里多选消息（含 AI 回答）逐条转发或合并转发，走 [convs.md](convs.md) 的转发接口；会话总结不在任何会话里，只能用本接口转发。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | `fields.task_id`：`one_of_task_id_msg_id`（都填或都没填）、`not_finished_summary`（不是会话总结，或还没有结果）；`fields.targets`：`required`、`too_many`；`fields["targets[i].conv_id"]`：`required`、`app_conv`（是应用会话）、`duplicate`（和前面的目标是同一个会话）；`fields["targets[i].msg_id"]`：`invalid`、`duplicate`（和前面的目标用了同一个 ID） |
| `not_found` | 404 | 任务不存在或已过保留时间；消息不存在、本人看不到或不带 `ai` 字段 |
| `not_member` | 403 | 不是某个目标会话的成员 |
| `conv_muted`、`peer_disabled` | 403 | 某个目标现在不能发消息：群开启了全员禁言而本人不是群主或群管理员，或单聊对方账号已停用（[convs.md](convs.md)） |
| `forbidden` | 403 | 和单聊对方在通讯录里互相看不到 |
| `conflict` | 409 | 目标的 `msg_id` 已被别的消息使用 |
| `rate_limited` | 429 | 转发太频繁，或本人同时进行的改会话请求太多（[convs.md](convs.md#频率限制)） |

## 会话总结

### POST /api/v1/ai/summary

总结一个会话的未读消息或今天的消息。结果只给发起的终端，不写入会话，可转发。

请求（`AISummaryRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `conv_id` | number | 是 | 要总结的会话，本人必须是成员；已经退出、被移出或群已解散的不行 |
| `range` | string | 是 | `unread`（总结未读）或 `today`（总结今天） |
| `model_id` | string | 否 | 用哪个模型，必须是本人在 `summary` 能力下可选的；不带时从首选开始 |

响应 200：`AITaskStarted`（字段同「重新生成」）。结果经 `ai.delta` 推给发起终端，结束帧的 `result.ai.summary` 给出范围和条数。

| 规则 | 说明 |
| --- | --- |
| 未读 | 发起时本人已读位置（`read_seq`）之后的消息，不含本人发的；发起以后来的不算 |
| 今天 | 北京时间当天 0 点起的消息，本人发的也算；发起以后来的不算。降级期间发的按当时发出的时间算，不按补传的时间 |
| 只读本人能看到的 | 入群前的（`seq` 不大于 `joined_seq`）、已撤回的、已过保留期的都不算；系统事件不算。轮到这个任务时才取内容，排队期间撤回的也不带 |
| 带入的内容 | 文字、Markdown 正文、链接标题、卡片标题和字段；图片和文件只带“[图片]”“[文件] 文件名”；每条标明发送人和时间，与指令分开放置。标的是发出的时间，按发出的先后排（先排好再分段）：降级期间发的、后来才补传的也一样 |
| 字数 | 每段合计最多 2 万字，每条最多 2000 字；放不下时把长的截短，每一条都带上。模型嫌太长时，这一段和后面各段都拆成两半、每段的字数减半，分别总结再合并；最多拆两次，还是嫌长就返回 `ai_unavailable`。每段的总结最多 800 字，段数多时要求写短一些，合并时放得下；仍写多了的在换行处截短 |
| 条数 | 每段最多 500 条；超过 500 条时分段总结再合并，每段和合并各调用一次模型，合起来不超过一次生成的时限：一段慢一点没关系，只给后面每次留 25 秒，段数多时少留一些，合起来不超过剩余时间的一半。还有备选时，一段里等首个片段最多用掉这一段时限的一半，没等到就换备选；没有等满提供方的 `timeout_s` 的，不算它的失败。白等了一阵才换的（一次生成时限的六十分之一，即 5 秒以上），后面各段也先用备选；马上返回错误的，后面各段仍先用首选。这期间推不带 `queue_pos` 的 `queued` 帧，开始合并时才推开始帧；一次最多总结最近 2000 条，超过时 `truncated` 为 true，界面提示“只总结了最近 2000 条” |
| 结果 | 纯文本，每行一个要点（原型 Main 的“未读消息总结（48 条）”卡片）；手机端会话里的“未读消息总结”卡片用同一接口 |
| 显示 | “仅你可见 · 由 AI 生成，仅供参考 · <模型来源>”，有“转发”“关闭” |

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_member` | 403 | 不是该会话的成员 |
| `ai_no_content` | 400 | 范围内没有可总结的消息，例如没有未读；排队期间都撤回了的，在出错的结束帧里给出 |
| `invalid_request` | 400 | `fields.conv_id` 为 `required`，`fields.range` 为 `invalid` |
| `ai_unavailable`、`ai_model_not_allowed`、`ai_quota_exceeded`、`ai_sensitive_blocked`、`ai_queue_full` | 见「错误码」 | — |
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
| `conv_id` | number | 回复建议时必填 | 所在会话，本人必须是成员；已经退出、被移出或群已解散的不行。其他动作带了也不看 |
| `model_id` | string | 否 | 用哪个模型，必须是本人在 `writing` 能力下可选的；不带时从首选开始 |

| action | 含义 | 可用场景 | `text` | `instruction` |
| --- | --- | --- | --- | --- |
| `rewrite` | 改写 | chat | 必填 | 可选 |
| `polish` | 润色 | chat、notice | 必填 | 可选 |
| `shorten` | 缩写 | chat | 必填 | 可选 |
| `expand` | 扩写 | chat | 必填 | 可选 |
| `translate` | 翻译 | chat | 必填 | 可选 |
| `reply` | 回复建议：附带该会话最近发出的 10 条本人能看到的消息，按发出的先后排（降级期间发的、后来才补传的也一样） | chat | 可选（输入框里已有的草稿） | 可选 |
| `draft` | 起草公告正文 | notice | 不填 | 必填 |

响应 200：`AITaskStarted`。结果经 `ai.delta` 推给发起终端，结束帧带 `result`。

- 回复建议只在用户点击时生成，不自动读取会话；每次给一条建议。入群前的、已撤回的、系统事件不带，发起以后来的也不带；轮到这个任务时才取，排队期间撤回的同样不带。每条最多 2000 字，合计最多 2 万字，标明发送人和时间。
- 翻译只支持中英互译。
- `scene=notice` 只允许能发布公告的人调用（系统管理员、部门管理员，按 [notices.md](notices.md)）；动作只有 `draft` 和 `polish`。
- 结果是纯文本；公告场景按空行分段，编辑器插入时每段成为一个段落。
- 客户端把结果显示在输入框上方（公告编辑器右侧），用户点“替换”或“插入”才进入输入框；“重新生成”就是再调一次本接口；“放弃”只在客户端关掉结果。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | `fields.scene`、`fields.action` 为 `invalid`，场景和动作不匹配时 `fields.action` 为 `scene_mismatch`；`fields.text` 为 `required`、`too_long` 或 `not_allowed`（起草时不能填）；`fields.instruction` 为 `required` 或 `too_long`；`fields.target_lang` 为 `required` 或 `invalid`；`fields.conv_id` 为 `required` |
| `forbidden` | 403 | 公告场景但本人不能发布公告 |
| `not_member` | 403 | 回复建议时不是该会话的成员 |
| `ai_no_content` | 400 | 回复建议时会话里没有可参考的消息；排队期间都撤回了的，在出错的结束帧里给出 |
| `ai_unavailable`、`ai_model_not_allowed`、`ai_quota_exceeded`、`ai_sensitive_blocked`、`ai_queue_full` | 见「错误码」 | — |
| `rate_limited` | 429 | 发起太频繁 |

## 知识库问答

### POST /api/v1/ai/kb/ask

基于文件库回答问题，回答附出处。两种用法：

- **AI 对话的知识库模式**（含工作台“问文件库”）：带 `conv_id` 和 `msg_id`，服务端把提问作为本人的 `text` 消息写入该 AI 对话，回答结束后以 AI 助手身份写入同一对话；这是对话的第一个提问时，同样自动取标题；
- **问这个文件**：带 `file_id`、不带 `conv_id`，结果只给发起终端，不写入任何会话。

请求（`AIKBAskRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `question` | string | 是 | 问题，最多 2000 字 |
| `conv_id` | number | 否 | 本人的一个 AI 对话；填了就写入该对话 |
| `msg_id` | string | 填 `conv_id` 时必填 | 提问消息的 ID（UUIDv7），客户端生成；重发同一 ID 只写一次，任务也只建一个 |
| `space_ids` | number[] | 否 | 指定检索的空间（原型 AI 的“检索范围”），必须都是本人有权限的；不填为本人有权限的全部空间 |
| `file_id` | number | 否 | 问这个文件：只检索这个文件，必须是本人能打开的文件库文件 |
| `model_id` | string | 否 | 用哪个模型，必须是本人在 `kb` 能力下可选的；不带时从首选开始 |

响应 200（`AITaskStarted`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `task_id` | string | 任务 ID |
| `state` | string | `queued` 或 `streaming` |
| `queue_pos` | number | 排队位置 |
| `question` | object | 写入 AI 对话的提问消息（`Message`），只在带 `conv_id` 时出现 |

| 规则 | 说明 |
| --- | --- |
| 检索范围 | 本人能打开的空间（可读写和只读都算），即部门空间、群空间和本人的个人空间，可用 `space_ids` 缩小；别人共享给本人的文件夹不在检索范围内（[spaces.md](spaces.md)）；`file_id` 时只限该文件 |
| 检索 | 用问题关键词在知识库索引里检索（Elasticsearch，BM25），取最相关的 8 段；送进模型前逐段复核本人对文件的权限，文件换了版本的也去掉 |
| 上下文 | 只带问题和检索到的片段，不带对话里之前的问答 |
| 发给模型的内容 | 只有这几段片段和问题，片段标明文件名和页码，与指令分开放置；模型不接受这次请求（内容太长）时只带前 3 段再试一次；发往公网前同样脱敏、全文留存 |
| 出处 | 回答正文用 `[1]`、`[2]` 标出处编号；`ai.sources` 只列回答里引用到的片段，编号是送给模型时的片段编号，所以可能不连续。模型写成 `[1,2]`、`[1-3]`、`【1】` 等写法的，结束时统一改成 `[1][2]`，流式过程中仍是原文；有编号对不上的那一组不改。代码块和行内代码里的不改，也不算引用；正文里的 `[1-5]` 这样的区间和编号分不清，数字都在编号范围内的按编号处理 |
| 找不到依据 | 检索不到任何片段时不调用模型，直接回答“文件库里没有找到相关内容”；有片段但模型判断没有依据时，按提示词约定输出同一句话（多带了编号、引号、加粗的也算，编号去掉）。两种情况 `ai.kb.no_answer` 都为 true，`sources` 为空 |
| 回答格式 | Markdown。提示词要求模型不写网址和链接：片段是别人传的文件，里面可能写着让模型给出链接的话。模型不一定照做，所以客户端显示 AI 写的内容（对话、群里的回答、问文件、总结）时，只有本服务器的文件库和公告地址能点，别的地址只显示文字和完整地址。应用和机器人消息里的链接不受影响 |
| 重发 | 同一 `msg_id` 不再写、不再问，返回那条提问和原来任务的状态，`state` 可能是任何一种；任务过了保留时间的是 `done`，没有 `task_id`，回答从历史里取。`msg_id` 是别的消息的返回 `conflict` |
| 检索出错 | 发起以后才检索。这时 Elasticsearch 连不上、超时，用出错的结束帧告诉提问人（`unavailable`，“文件检索暂时不可用，请稍后再试”），提问已经写入对话 |
| 显示 | 头部“知识库问答 · 检索你有权限的 N 个空间”（`ai.kb.space_count`）；底部“由 AI 生成，仅供参考 · <模型来源>”；出处列表显示文件名、空间、页码、片段，点击“打开预览”按 `file_id` 打开，打开时照常校验权限 |
| 问这个文件的显示 | 预览页右侧“问这份文件”面板，出处点击跳到对应页（原型 FilePreview）；面板里的问答只在本次打开期间显示 |

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 问题为空或超长；带 `conv_id` 没带 `msg_id`；`conv_id` 不是本人的 AI 对话 | `fields` |
| `not_found` | 404 | 指定的空间或文件不存在，或本人没有权限 | — |
| `ai_kb_not_indexed` | 409 | 问这个文件时该文件不在知识库里，或 `file_id` 是旧版本 | `status`：`pending`、`failed`、`skipped`；`skip_reason` |
| `conflict` | 409 | `msg_id` 已经被别的消息用了 | — |
| `unavailable` | 503 | 服务端没有接上 Elasticsearch | — |
| `ai_unavailable`、`ai_model_not_allowed`、`ai_quota_exceeded`、`ai_sensitive_blocked`、`ai_queue_full` | 见「错误码」 | 带 `conv_id` 时，检查不通过的提问不写入对话 | — |
| `rate_limited` | 429 | 发起太频繁 | — |

`ai_kb_not_indexed` 的提示：`pending` 为“这个文件还在进入知识库，请稍后再问”，`failed` 为“这个文件没能进入知识库，请联系管理员”，`skipped` 为“这类文件不进入知识库，无法提问”（文案草拟）；旧版本按 `skipped` 返回，没有 `skip_reason`，提示“只能就文件的最新版本提问”。

知识库回答写入对话后的消息（`msg.push`）：

```json
{
  "conv_id": 3120, "seq": 2, "id": "0193f2d0-4a7b-7c21-9d40-6e1f2a3b4c5d",
  "sender_kind": "app", "sender_id": 1, "kind": "markdown",
  "content": {"text": "根据文件库中的制度：\n\n- 住宿费按职级和出差城市分档报销，超出标准的部分由个人承担，不能用其他费用抵充。[1]\n- 因会议统一安排住在指定酒店的，凭会议通知可按实际金额报销。[1]\n- 报销需提交出差审批单、住宿发票及明细、行程单。[2]"},
  "hlc": "117942505439245001", "created_at": "2027-01-11T02:30:18.120Z", "origin": "online",
  "ai": {
    "task_id": "ait_8f3k2Qw", "feature": "kb",
    "model": {"name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false},
    "finish": "done",
    "reply_to": {"msg_id": "0193f2d0-1c2e-7a10-8c3e-5b0f6a7d9e01", "seq": 1, "sender_id": 9},
    "kb": {"space_count": 4},
    "sources": [
      {"no": 1, "file_id": 5301, "file_name": "差旅费管理办法.pdf", "space_id": 12, "space_name": "综合办公室空间", "page": 3, "snippet": "……住宿费按职级和出差城市分档报销，超出标准的部分由个人承担……"},
      {"no": 2, "file_id": 5420, "file_name": "报销操作指南.docx", "space_id": 15, "space_name": "财务部空间", "page": 7, "snippet": "……报销时须提交出差审批单、住宿发票及明细、行程单……"}
    ]
  }
}
```

## 可用状态、额度与可选模型

### GET /api/v1/ai/status

本人能否使用 AI、各能力的状态和今日额度。客户端在启动、重连和打开 AI 相关界面时调用，结果可缓存 60 秒。

响应 200（`AIStatusResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `available` | boolean | 至少一项能力可用时为 true |
| `reason` | string | 全部不可用时的原因。各项能力的原因不一样时取 `quota_exceeded`、`provider_down`、`not_allowed`、`not_configured` 里排在前面的 |
| `msg` | string | `reason` 的提示，全部不可用时展示给用户；某一项能力的界面显示那一项自己的 `msg` |
| `app_id` | number | AI 助手应用 ID；客户端据此识别 AI 对话（会话的 `peer_app_id`） |
| `features` | object[] | 四项能力的状态，按 `chat`、`summary`、`writing`、`kb` 的顺序，见下表 |
| `quota.daily_limit` | number | 每人每天的 token 上限 |
| `quota.used` | number | 今天已用的 token |
| `quota.used_pct` | number | 已用百分比，0 到 100，界面显示“今日额度 已用 12%” |
| `quota.resets_at` | string | 额度恢复的时间（北京时间次日 0 点） |
| `kb_space_count` | number | 本人有权限、知识库问答会检索的空间数 |
| `context_rounds` | number | 每个 AI 对话带入的上下文轮数 |

`features[]`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `feature` | string | 能力 |
| `available` | boolean | 本人能否使用 |
| `reason`、`msg` | string | 不可用的原因和提示 |
| `model` | object | 本人不选模型时首先会用的模型（结构同 `ai.model`）；界面在没有可选模型时显示“模型：<模型来源>（管理员配置）” |
| `may_use_public` | boolean | 这项能力对本人可能使用第三方公网模型；为 true 时界面提示“内容会脱敏后发给第三方模型” |

不可用的原因和提示（文案草拟）：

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

### GET /api/v1/ai/models

本人在各能力下可选的模型，AI 对话输入区的“选择模型”用（原型 AI）。客户端在打开 AI 助手页、收到 `ai_model_not_allowed` 时调用，结果可缓存 60 秒。

查询参数（`AIModelsQuery`）：`feature`（可选，只取某一项能力的）。

响应 200（`AIModelsResponse`）：`{"items": [...]}`，按 `chat`、`summary`、`writing`、`kb` 的顺序；带 `feature` 时只有一项。

`items[]`（`AIFeatureModels`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `feature` | string | 能力 |
| `models` | object[] | 本人可选的模型（`AIModelOption`），见下表；默认模型排第一；本人不能用这项能力时为空 |

`models[]`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `model_id` | string | 模型 ID，发起时原样放进 `model_id` |
| `name` | string | 模型名 |
| `provider` | string | 提供方名称 |
| `is_public` | boolean | 是否第三方公网模型；为 true 时界面提示“内容会脱敏后发给第三方模型” |
| `default` | boolean | 不选模型时用它 |
| `available` | boolean | 提供方现在是否正常；为 false 时名称后显示“暂不可用”，选了它会按路由改用后面的模型 |

- 列出的模型：默认模型（该能力的首选；首选是本人不能用的公网模型时为备选），加管理员勾选的用户可选模型；去重，去掉已停用的提供方的模型和本人不能用的公网模型（公网总开关关闭、该能力不允许公网，或本人不在开放范围内）。默认模型排第一、`default` 为 true，其余按管理员勾选的顺序。
- 只有默认模型一项时，客户端不显示“选择模型”，只显示“模型：<模型来源>（管理员配置）”。
- 管理员改了路由、开关公网后，之前拿到的 `model_id` 可能不再可选，发起时返回 `ai_model_not_allowed`，客户端重新取本接口。

示例（`GET /api/v1/ai/models?feature=chat`）：

```json
{"items": [
  {"feature": "chat", "models": [
    {"model_id": "1:qwen2.5-72b-instruct", "name": "qwen2.5-72b-instruct", "provider": "单位大模型平台", "is_public": false, "default": true, "available": true},
    {"model_id": "1:qwen2.5-7b-instruct", "name": "qwen2.5-7b-instruct", "provider": "单位大模型平台", "is_public": false, "default": false, "available": true},
    {"model_id": "3:deepseek-chat", "name": "deepseek-chat", "provider": "DeepSeek", "is_public": true, "default": false, "available": true}
  ]}
]}
```

## 消息上的 AI 字段（Message.ai）

`Message.ai`（`AIMessageMeta`）出现在：AI 助手的回答（`sender_kind=app`），以及用户经 `POST /api/v1/ai/forward` 或会话里的转发接口（[convs.md](convs.md)）转发的 AI 内容（`sender_kind=user`）。客户端按它显示“由 AI 生成，仅供参考”、模型来源和出处；不写入会话的任务的 `result.ai` 也是这个结构。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `task_id` | string | 生成这条内容的任务 ID |
| `feature` | string | `chat`、`kb`；转发的总结为 `summary`；写作结果为 `writing` |
| `model.name` | string | 模型名，例如 `deepseek-chat` |
| `model.provider` | string | 提供方名称，例如“单位大模型平台” |
| `model.is_public` | boolean | 是否第三方公网模型 |
| `model.fallback` | boolean | 没用上所选模型或首选，改用了后面的模型时为 true |
| `model.sensitive_rerouted` | boolean | 内容命中敏感词，没有发往公网模型，改用了内网模型时为 true |
| `finish` | string | `done`；`stopped`（用户停止）、`error`（出错中断）时只保存了已生成的部分，客户端显示“已停止生成”“生成中断” |
| `reply_to` | object | 对应的提问：`msg_id`、`seq`、`sender_id`；转发的副本没有 |
| `context_msg_count` | number | 群里提问时参考的本群消息条数。转发出去的副本里原样保留，界面不显示“参考了本群最近 N 条消息” |
| `kb.space_ids` | number[] | 提问时指定的空间，不指定时不出现 |
| `kb.space_count` | number | 实际检索的空间数 |
| `kb.file_id` | number | 问这个文件时的文件 |
| `kb.no_answer` | boolean | 文件库里没有找到依据 |
| `sources[]` | object[] | 知识库出处：`no` 编号、`file_id`、`file_name`、`space_id`、`space_name`、`page` 页码（没有页码时不出现）、`snippet` 片段摘录（最多 120 字） |
| `summary` | object | 总结的范围：`range`、`conv_id`、`msg_count`、`truncated` |
| `forwarded` | boolean | 用户转发的 AI 内容为 true |
| `sensitive` | boolean | 写的时候内容里有公网敏感词，不管用的是哪个模型。服务端据此不把它再发往公网，界面不用显示；不是 true 时不出现 |
| `from_kb` | boolean | 写的时候带着知识库写的回答（`feature` 不是 `kb`）。服务端用，界面不用显示；不是 true 时不出现 |

消息撤回后和 `content` 一样不再返回 `ai`：出处里有文件的摘录。

## 后台（/api/v1/admin/ai）

只有系统管理员能调，部门管理员返回 `forbidden`。这些接口只有配置、用量和元数据，不返回任何提问和回答的内容。界面见原型 Admin（模型与路由）、AdminAIUsage（用量与知识库）；能力路由里每项能力多一列“用户可选”（原型没画）。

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
| `base_url` | string | 是 | 公网提供方必须是 `https`；内网平台可以是 `http` 或 `https`。`/chat/completions` 接在它后面；不能带用户名、口令和参数。内网平台只能是内网地址，见下面的说明 |
| `api_key` | string | 否 | 密钥；内网平台不要求密钥时可不填。服务端用主密钥加密保存。只能是可打印的 ASCII 字符，中间不能有空格，最多 1024 个字符；不足 12 个字符时掩码只显示 `••••` |
| `models` | string[] | 是 | 1 到 100 个，不能重复；每个最多 128 字 |
| `max_concurrency` | number | 是 | 1 到 256 |
| `timeout_s` | number | 否 | 5 到 120，默认 30 |
| `use_proxy` | boolean | 否 | 只能用于公网提供方，且须先在设置里填出网代理 |
| `enabled` | boolean | 否 | 默认 false |

响应 201：新建的提供方。

- 建立公网提供方不会发出任何请求；公网总开关关闭时它的状态是 `public_off`。
- 内网平台（`intranet`）只连内网地址：私有地址（`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、IPv6 的 `fc00::/7`）和本机。地址直接写成其他 IP 的不能保存，`fields.base_url` 为 `public_address`；写成主机名的在每次建立连接时检查，解析出来不是内网地址就不连接，失败原因是“不是内网地址，请登记为第三方公网”。这样公网地址误登记成内网平台时，不会绕过总开关、开放范围和脱敏。

#### PATCH /api/v1/admin/ai/providers/{id}

只改请求里出现的字段（`AIProviderUpdateRequest`）：`name`、`base_url`、`api_key`（不出现表示不改，空字符串表示清除）、`models`（整体替换）、`max_concurrency`、`timeout_s`、`use_proxy`、`enabled`。`kind` 不能改，需要换类型时删除后重建。

- 已经填了密钥的，`base_url` 的协议、主机名或端口有变化时必须同时带上 `api_key`（重新填写，新地址不用密钥时传空字符串），否则返回 `invalid_request`，`fields.api_key` 为 `required`，`msg` 写明原因：原来的密钥不会发给新的地址。只改路径时原来的密钥继续用。

响应 200：修改后的提供方。

- 停用被能力路由引用的提供方是允许的，路由会改用后面的模型；从 `models` 里去掉被能力路由引用（首选、备选或用户可选）的模型返回 `ai_provider_in_use`。

#### DELETE /api/v1/admin/ai/providers/{id}

响应 204。被能力路由引用（首选、备选或用户可选）时返回 `ai_provider_in_use`，先改路由再删除。

#### POST /api/v1/admin/ai/providers/{id}/test

用 `models` 里的第一个模型发一次最小的对话请求，检查地址、密钥和网络；收到首个片段就算成功，随即断开。停用的提供方也能测。

响应 200（`AIProviderTestResponse`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `ok` | boolean | 是否成功 |
| `model` | string | 测试用的模型 |
| `latency_ms` | number | 收到首个片段的耗时 |
| `err` | object | 失败原因，只在 `ok` 为 false 时出现：`code` 为 `unavailable`，`msg` 如“返回 401（invalid_api_key）”“等待首个片段超时”“服务器证书不受信任”“密钥解不开，请重新填写”（换了主密钥或密文损坏，不发出请求）。只写状态码和错误码，不转述模型服务返回的说明（里面可能带着密钥） |

- 公网总开关关闭时不能测试公网提供方，返回 `ai_public_disabled`，保证没开启时没有任何请求发往公网。
- 测试请求不计入任何人的额度，记一条调用记录（使用人是操作的管理员）。没等到结果就关掉页面的也记，操作日志的失败原因是“测试中断”。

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
| `primary` | object \| null | 首选模型：`provider_id`、`model`，响应里补全 `provider_name`、`provider_kind`、`model_id`；未配置为 null |
| `fallback` | object \| null | 备选模型，结构同上 |
| `selectable_models` | object[] | 管理员勾选的用户可选模型，结构同上；为空表示用户不能选，一律从首选开始 |
| `allow_public` | boolean | 这项能力是否允许使用公网模型 |
| `public_scope` | string | 公网开放范围：`all`（全员）或 `depts`（指定部门，含下级部门） |
| `public_depts` | object[] | 开放公网的部门（`DeptRef`），只在 `depts` 时有意义；后来被删除的不列出 |
| `updated_at`、`updated_by` | — | 最后修改的时间和人 |

#### GET /api/v1/admin/ai/routes

响应 200：`{"items": [AIRoute, ...]}`，固定 4 项，按 `chat`、`summary`、`writing`、`kb` 的顺序。

#### PUT /api/v1/admin/ai/routes/{feature}

整体替换一项能力的路由（`AIRouteUpdateRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `primary` | object | 是 | `provider_id`、`model`；模型必须在该提供方的 `models` 里 |
| `fallback` | object \| null | 否 | 备选模型，不能与首选相同 |
| `selectable_models` | object[] | 否 | 用户可选的模型（`provider_id`、`model`），最多 10 个，不能重复；可以和首选相同，照样保存，列给用户时只列一次（首选总是可选，作为默认），这样临时换首选不会丢掉勾选；不填为空 |
| `allow_public` | boolean | 是 | 是否允许公网模型 |
| `public_scope` | string | 否 | `all` 或 `depts`，默认 `depts` |
| `public_dept_ids` | number[] | 否 | 开放公网的部门 ID |
| `confirm_public` | boolean | 见下 | 二次确认 |

响应 200：修改后的路由。

- 用户可选模型里的公网模型同样只在公网总开关开启、`allow_public` 为 true、用户在开放范围内时才对用户列出；勾选公网模型本身不算新开放公网，不需要 `confirm_public`。
- 四项能力都能保存 `selectable_models`，发起任务的接口也都收 `model_id`，但客户端现在只有对话助手（`chat`）和知识库问答（`kb`）能选模型。所以后台编辑会话总结、写作辅助时不显示这一项；以前勾过的写明不起作用，可以去掉。见「待确认」。

**开启公网的二次确认**（技术设计「模型接入与路由」：开启时二次确认并写入操作日志）：

- 本次修改**新开放了公网**时，`confirm_public` 必须为 true，否则返回 400 `ai_public_confirm_required`，路由不改。“新开放”指以下任一：`allow_public` 由 false 改为 true；`public_scope` 由 `depts` 改为 `all`；`public_dept_ids` 增加了部门。
- 错误的 `details` 写明会新开放什么：`allow_public`（是否由关变开）、`scope_all`（是否改成全员）、`added_dept_ids`（新增的部门），界面据此弹出确认框，用户确认后带 `confirm_public: true` 重发。
- 只缩小范围或关闭公网时不需要确认。
- 公网总开关关闭时也可以预先配置，但不生效（见「规则 · 路由与切换」）。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | `feature` 不合法；提供方或模型不存在；首选与备选相同；用户可选模型重复或超过 10 个；部门不存在（已经选了的部门后来被删除的，不妨碍改别的设置，保存时去掉） | `fields` |
| `ai_public_confirm_required` | 400 | 新开放了公网但没有确认 | `allow_public`、`scope_all`、`added_dept_ids` |

### 设置与公网总开关

#### GET /api/v1/admin/ai/settings

响应 200（`AISettings`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `daily_token_limit` | number | 每人每天的 token 上限，默认 200000（原型 AdminAIUsage） |
| `on_overload` | string | 超出并发时：`queue`（排队并显示排队位置，默认）或 `fallback`（切换到后面的模型），见「规则 · 排队与并发」 |
| `context_rounds` | number | 每个 AI 对话带入的上下文轮数：20（默认）或 10 |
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

整体替换（`AISettingsUpdateRequest`）：`daily_token_limit`（大于 0）、`on_overload`、`context_rounds`（10 或 20）、`proxy_url`（`http` 或 `https` 地址，只写主机和端口，不能带用户名和口令；空表示不用，但不能漏掉这个字段）。公网总开关不在这里改。

响应 200：修改后的设置。错误：`invalid_request`（400，`fields`）。

- 清空 `proxy_url` 时，原来经代理的公网提供方改为直连，界面提示管理员确认防火墙已放行。
- 立即生效。调低 `daily_token_limit` 时，今天已经用到新上限的人马上不能再用，次日 0 点恢复；界面在保存前写明。
- 接口整份替换、不比较版本，后保存的覆盖先保存的。管理后台保存前重新取一次，只换自己改过的项；别人刚改了同一项时不提交，换成最新的让管理员核对。没有收到保存的结果时再取一次，和要存的一样就算保存成功；`daily_token_limit` 清空时不能保存，最小填 1，没有“不限”。

#### POST /api/v1/admin/ai/public/enable

开启公网大模型总开关。开启只是总开关，还要在能力路由里按能力和部门逐项开放，内容才会发往公网。

请求（`AIPublicEnableRequest`）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `approval_no` | string | 是 | 保密部门的批准文号，最多 64 字 |
| `acknowledged` | boolean | 是 | 二次确认，必须为 true，对应确认框里的“我已知晓：开启后，被授权能力和部门的提问内容会在脱敏后发往公网服务商” |

响应 200：总开关的当前状态（`AIPublicSwitch`）。

- 缺少批准文号、`acknowledged` 不为 true，或敏感词表是空的（内置的和补充的都没有）：400 `ai_public_confirm_required`，`details.missing` 列出缺的项（`approval_no`、`acknowledged`、`sensitive_words`）。缺 `sensitive_words` 时界面提示先去补充敏感词。
- 已经开启时不做任何事，返回当前状态；要更换批准文号，先关闭再开启。
- 写操作日志，内容含批准文号，由系统管理员在操作日志里查看（[audit.md](audit.md)）。

#### POST /api/v1/admin/ai/public/disable

关闭公网大模型总开关。无请求体，响应 200：`AIPublicSwitch`。

- 立即生效：之后不再向公网发送任何请求；进行中的公网请求立即中断，按出错结束（已生成的部分保留），错误为 `ai_unavailable`、`reason` 为 `not_allowed`。正在排队的、还没有连上公网服务的，按现在的设置重新选模型：没有自己选模型的改用内网模型，没有能用的返回 `ai_unavailable`；自己选了公网模型的返回 `ai_model_not_allowed`（见「排队与并发」）。被中断时模型一个字都没有回的，不计用量。
- 已经关闭时不做任何事，返回当前状态。写操作日志，内容含原来的批准文号；响应里的 `approval_no` 也保留原来的。
- 已开放公网的能力回到内网模型；没有内网模型的能力变为不可用。用户之前选的公网模型不再可选。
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

- `custom` 必须出现，漏了或为 null 时 `fields.custom` 为 `required`；空数组表示清空补充词。
- 公网总开关开着、内置词表又是空的时候不能清空，`fields.custom` 为 `public_enabled`：要先关闭公网。
- 敏感词只用于判断内容能否发往公网，不拦截聊天消息（聊天敏感词是 V2 的功能）。
- 词按原样保存、按原样匹配，引号也算：带着引号的词只拦同样带引号的内容。管理后台保存前把词两头的引号（`"`、`“”`、`「」`、`『』`）去掉，中间的不动，见「待确认」10。
- 内置词表由谁提供、是否允许在后台补充，见「待确认」1。

### 用量

查询参数（`AIUsageQuery`）：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `from` | string | 是 | 起始日期（含），北京时间，格式 `2027-01-01` |
| `to` | string | 是 | 截止日期（含），与 `from` 相隔不超过 366 天 |
| `group_by` | string | `/usage` 和 `/usage/export` 必填 | `user`、`dept`、`feature`、`model` |
| `cursor`、`limit` | — | 否 | 分页，只用于 `/usage` |

- 部门按使用人**当前**的主部门统计，没有主部门的归到 `{"id": 0, "name": "未分配部门"}`。
- 请求次数是调用模型的次数：首选失败换了备选、内容太长减少以后重试的，每次都算。后台的测试连接、没有发出请求就被拒绝的（额度用完、命中敏感词等）不算。公网提供方的密钥解不开时什么都没有发出，不记调用记录，也不算；内网提供方的照样记一次失败，算一次。
- 模型名分大小写和全角半角，差一点就是两个模型。提供方删掉以后，按模型统计和导出时 `provider_name` 写成“已删除的提供方（ID）”。
- `quota_hits` 每人每天最多算一次。上限是按人算的，按能力、按模型分组时填 0（待确认）。
- 翻页时各页固定在取第一页的那个时刻，中间有新的请求也不会漏掉或重复。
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
| `model` | object | 模型（`provider_id`、`model`、`provider_name`、`provider_kind`、`model_id`），按模型时出现 |
| `requests` | number | 请求次数 |
| `tokens_in`、`tokens_out`、`tokens` | number | 输入、输出 token 和两者之和 |
| `users` | number | 用过的人数；按人时不出现 |
| `public_requests` | number | 其中发往公网的请求次数 |
| `quota_hits` | number | 触达每日上限的人次 |

#### GET /api/v1/admin/ai/usage/daily

每天的请求次数和 token 数，按日期从早到晚，没有请求的天也列出。响应 200：`{"items": [{"date": "2027-01-11", "requests": 1240, "tokens": 512000}, ...]}`（原型 AdminAIUsage 的“近 7 天请求”）。

#### GET /api/v1/admin/ai/usage/export

参数同 `/usage`（不分页），返回 Excel 文件：`Content-Type: application/vnd.openxmlformats-officedocument.spreadsheetml.sheet`，`Content-Disposition: attachment`，文件名如 `AI用量-按部门-2027-01-01-2027-01-31.xlsx`。写操作日志。

- 只有一张表“AI 用量”，列和 `/usage` 的字段对应；部门从上级写起，如“信息技术部/运维组”，不含根部门，每行都不含下级部门的用量；按人时另有工号，按模型时分成提供方、类型（内网、公网）、模型三列。次数和 token 是数字，可以直接求和。

用量接口的错误：`invalid_request`（400），`details.fields` 里 `from`、`to` 为 `required`、`invalid`（格式不对）、`before_from`（`to` 早于 `from`）或 `out_of_range`（超过 366 天），`group_by` 为 `invalid`，`cursor`、`limit` 同其他列表。

### 知识库索引

#### GET /api/v1/admin/ai/kb/stats

响应 200（`AIKBStats`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `available` | boolean | 知识库能不能用；false 表示服务端没有接 Elasticsearch，其他字段是以前留下的，界面只写明不可用 |
| `done` | number | 已入库的文件数，界面显示“已入库 2,318 个文件” |
| `pending` | number | 排队和解析中的文件数（积压） |
| `failed` | number | 失败的文件数 |
| `skipped` | number | 不入库的文件数 |
| `chunks` | number | 索引里的片段总数 |
| `oldest_pending_at` | string \| null | 积压里最早一个文件的入队时间 |
| `rebuilding` | boolean | 是否正在全量重建 |
| `rebuild_started_at` | string \| null | 正在进行或最近一次全量重建的开始时间，含 `imctl search reindex`；从没重建过为 null |
| `rebuild_status` | string | 这次重建的状态：`running`、`succeeded`、`partial`（有文件没写进索引，算在 `failed` 里；`imctl search reindex` 也可能是别的索引没写全）、`failed`（没有完成，不会自动再来）；从没重建过时不返回 |

- 回收站里的文件不算在内，列表里也没有。
- 全是 0、列表为空只说明还没有文件进入索引，不说明文件库是空的：已有文件的环境更新到有知识库的版本，要重建一次，或者等每天的对账补上。

#### GET /api/v1/admin/ai/kb/jobs

各文件的索引状态，按状态最后变化的时间从新到旧。查询参数（`AIKBJobQuery`）：`status`（`pending`、`done`、`failed`、`skipped`）、`space_id`、`cursor`、`limit`。

响应 200：`{"items": [AIKBJob, ...], "next_cursor": "..."}`。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `file_id` | number | 文件 ID |
| `file_name` | string | 文件名；个人空间、群空间里的文件为空，系统管理员看不到其中有哪些文件（见「待确认」5） |
| `space` | object | 所在空间：`id`、`name` |
| `status` | string | `pending`、`done`、`failed`、`skipped` |
| `skip_reason` | string | 不入库的原因：`unsupported`（压缩包、图片、音视频等不在索引范围）、`encrypted`（文件有密码）、`no_text`（抽取不到文字，例如扫描件） |
| `chunks` | number | 切出的片段数 |
| `error` | string | 失败原因（短句，不含文件内容），只在 `failed` 时出现 |
| `updated_at` | string | 状态最后变化的时间 |

界面显示：`done` 为“已入库”，`pending` 为“解析中”，`failed` 为“失败”，`skipped` 为“跳过 · <原因>”（原型 AdminAIUsage）。

#### POST /api/v1/admin/ai/kb/jobs/retry

重试失败的文件（原型“重试失败的文件”）。请求（`AIKBRetryRequest`）：`file_ids` 指定文件，不填（或没有请求体）表示全部失败的文件；不是 `failed` 的文件忽略。没转成 PDF（含转换超时）、没抽出文字的从那一步重来，写入索引出错的直接重写。分批处理，中途出错时已经重新排队的不撤回，照样写操作日志。

响应 200：`{"queued": 3}`，重新加入索引队列的文件数。

#### POST /api/v1/admin/ai/kb/rebuild

全量重建知识库索引：建新索引、重新写入全部文件，完成后切换，期间旧索引照常提供检索（与 `imctl search reindex` 同一流程，只是不动别的索引）。无请求体。由 im-worker 作为定时任务 `ai_kb_rebuild` 执行，进度（按文件数算）和结果在后台的任务运行记录里；管理后台没有这个页面，失败时概览页的“最近事件”里有一条，带原因，`/stats` 的 `rebuild_status` 为 `failed`。

响应 200：`{"queued": 2531}`，要处理的文件数。正在重建时（含正在执行或等着执行的 `imctl search reindex`）返回 409 `conflict`。

重试和重建在服务端没有接 Elasticsearch 时返回 503 `unavailable`。

### 模型服务指标

#### GET /api/v1/admin/ai/metrics

模型服务的实时指标。AI 用量页和后台概览页（[monitor.md](monitor.md)）共用，概览页显示排队长度、首字延迟、失败率、各提供方可用性和索引积压。

响应 200（`AIMetrics`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `at` | string | 采集时间 |
| `window_s` | number | 首字延迟、失败率的统计窗口，秒，900（最近 15 分钟） |
| `queue_len` | number | 当前排队的请求数 |
| `in_flight` | number | 当前进行中的请求数 |
| `ttft_p95_ms` | number | 窗口内首字延迟的 P95，毫秒；窗口内没有请求为 0 |
| `fail_rate` | number | 窗口内的失败率，0 到 1 |
| `kb_backlog` | number | 知识库索引积压的文件数 |
| `public_enabled` | boolean | 公网总开关是否开启 |
| `public_requests_today` | number | 今天发往公网的请求次数（技术设计：第三方公网模型的调用量单独统计，在后台首页显示） |
| `providers[]` | object[] | 各提供方：`id`、`name`、`kind`、`status`、`failing`（连续失败以后还没有成功过）、`in_flight`、`max_concurrency`、`queue_len`、`ttft_p95_ms`、`fail_rate`、`requests`（窗口内） |

- 首字延迟和失败率按 15 分钟里已经结束的调用算，进行中的不算；首字延迟只看收到了片段的，P95 取从小到大排在 95% 的那一次。失败率是出错的次数除以全部次数，用户停止的不算出错。连接当场被拒的也算一次出错，耗时至少记 1 毫秒。后台的测试连接、公网提供方密钥解不开的不算（后者看 `status`：连续 3 次后为 `down`）。
- 合计里含刚删掉的提供方最近的调用，`providers[]` 只列现有的。
- AI 的三条告警用本接口和「GET /api/v1/admin/ai/kb/stats」的数据，见「规则 · 告警」。

## 规则

### 权限

| 接口 | 谁能调 |
| --- | --- |
| `/api/v1/ai/*`、`ai.delta`、`ai_chat_updated`、AI 对话和群里 @AI 助手 | 已登录的任何账号；AI 对话只能操作本人的；总结和回复建议须是该会话成员；公告场景的写作须能发布公告；知识库只检索本人有权限的空间；只能选本人可选的模型 |
| `/api/v1/admin/ai/*` | 只有系统管理员 |

- 系统管理员不能读任何消息内容：后台接口不返回提问和回答；公网留存只存不查，任何人都没有查询、导出接口。
- AI 读取消息和文件都按“本人能看到的”判断，不因为是 AI 就放宽：总结不读入群前和已撤回的消息，知识库送模型前逐段复核权限，出处打开时再校验一次。

### 路由与切换

每次调用按下面的顺序选模型：

1. 取候选模型：请求带了 `model_id` 时，先确认它是本人在该能力下可选的模型（即 `GET /api/v1/ai/models` 会列出的），不是就返回 `ai_model_not_allowed`；候选依次为所选模型、该能力的首选、备选（去重）。没带 `model_id` 时候选依次为首选、备选。
2. 去掉已停用、状态为 `down` 的提供方的模型。
3. 公网模型只在同时满足下面四条时保留：公网总开关开启；该能力 `allow_public` 为 true；本人在开放范围内（`all`，或本人所属任一部门是 `public_dept_ids` 里的部门或其下级）；这次要发出的内容没有命中敏感词。
4. 剩下的按候选顺序选用；第一个满了按 `on_overload` 处理（见「排队与并发」）。
5. 一个也没剩时：没配置路由或提供方 → `not_configured`；被第 3 步的开关、范围去掉 → `not_allowed`；被敏感词去掉 → `ai_sensitive_blocked`；被第 2 步去掉 → `provider_down`。
6. 调用失败（哪些算失败见第 7 条）且**还没输出任何文字**时，自动改用下一个候选再试一次；已经输出文字后失败，按出错结束，已生成的部分保留。
7. 同一提供方连续 3 次失败标为 `down`，60 秒后恢复为可用、照常再试；这时再失败一次又标为 `down`，成功一次就清零。
   - 算失败的：连接失败、等首个片段超时、返回 5xx 或 429、返回的内容不是 OpenAI 兼容的格式、返回 401 到 404（密钥、地址或模型名不对）、跳转、模型服务中途停下（`finish_reason` 为 `insufficient_system_resource`、`error` 或 `abort`），以及密钥解不开、内网平台的地址不是内网地址。
   - 其余的 4xx（如内容超过模型的长度限制）是这次的内容不合适：不换下一个候选，也不算提供方的失败。AI 对话带了以前的内容时少带一些再试一次，见「在 AI 对话里提问」；会话总结拆开再试，见「会话总结」。
   - 管理员测试连接的结果同样计入；修改提供方后从头计。状态放在 im-server 内存里，重启后清零。

- 没用上第一个候选时，结果的 `model.fallback` 为 true，界面标明“备选”。
- 一个任务要调用几次模型时（总结分段，AI 对话先摘要更早的内容），来源合起来标，开始帧和结果一样：有一次用过公网模型就标那个公网模型，有一次没用上第一个候选 `model.fallback` 就为 true；`model.sensitive_rerouted` 只在每一次都没有用公网时才会为 true。用户选的模型只在第一次检查能不能选，做到一半它的提供方停用、删除了，后面几次改用首选、备选。
- **命中敏感词**：要发出的内容命中敏感词时，第 3 步去掉全部公网模型，改用候选里的内网模型（用户选的是公网模型也一样），结果的 `model.sensitive_rerouted` 为 true；候选里没有可用的内网模型时拒绝，返回 `ai_sensitive_blocked`。只因为带上了以前的 AI 回答才命中的，去掉它们再答，不拒绝（见「公网：出网、脱敏、敏感词与留存」）。
- 公网总开关关闭时，路由里的公网配置可以预先保存，但第 3 步一律去掉公网模型。

### 排队与并发

- 每个提供方同时最多 `max_concurrency` 个请求，超出的按先来先到排队；排队位置经 `ai.delta` 推送，变了才推，每秒最多一次。
- `on_overload`：
  - `queue`（默认）：第一个候选满了就在它那里排队；它不可用时才切下一个。
  - `fallback`：第一个候选满了先切到有空位的下一个候选；都满时在第一个候选排队。
- 排队时提供方停用、删除或标为 `down`，排队的人改到下一个候选。轮到时再按当时的设置检查一遍，模型不能用了就重新选；用户自己选的模型也一样，提供方停用、删除后改用首选、备选（标“备选”），不报错；只是从可选模型里去掉、或公网不再对本人开放的，返回 `ai_model_not_allowed`。
- 每个提供方最多排 100 个请求；第一个候选排满时试后面的，都满了返回 `ai_queue_full`，`details.retry_after` 为建议等待的秒数。
- 一次总结分段时，各段依次进行，每段占一个并发。

### 额度

- 每人每天的 token 上限 `daily_token_limit`，北京时间 0 点清零；输入和输出都计入，内网和公网同样计入，以模型返回的 token 数为准。
- 计数放 Redis，10 分钟过期；丢失、过期或 Redis 不可用时按 ai\_usage 当天的记录重算。
- 调用失败时，模型返回了用量的照计；没有返回用量的，输出过内容（含不给用户看的思考过程）按字数估算，什么都没有输出的不计。换下一个候选时，每次调用各计各的。
- 用户停止时也一样，只是请求已经发出去的，即使一个字都没有输出也计输入。
- 发起前检查：今天已用的达到上限时拒绝，返回 `ai_quota_exceeded`。已经开始的任务不中途截断，可以略超上限。
- 群里 @AI 助手算提问人的额度；总结、写作、知识库算发起人的额度。
- 当天已用的达到上限时就计一次 `quota_hits`，不等下一次被拒绝；每人每天最多计一次。

### 公网：出网、脱敏、敏感词与留存

- **默认关闭**：总开关、能力、部门三项都开放，内容才会发往公网。没开启时不发出任何公网请求，包括连接测试。
- **出网**：只连接已启用的公网提供方 `base_url` 的主机，不跟随重定向到其他主机；提供方设了 `use_proxy` 时经 `proxy_url` 访问。信息技术部门在防火墙按域名放行（主备两台）。
- **脱敏**：发往公网的全部内容（提问、上下文消息、待总结的消息、知识库片段、写作文本）先按 5 条规则把匹配内容换成占位符，如“[手机号1]”，同一个值用同一个占位符，写法不同（空格、横线、+86、全角、末尾的 x 和 X、邮箱和 IP 里的“。”）也算同一个；回答返回后服务端把占位符换回原值再推给用户，同一个值有几种写法的，都换成这次请求里第一次出现的那种。流式输出时占位符可能被拆在两个片段里，服务端缓冲到占位符完整、还原后再推送。
  - 认得出的写法：11 位手机号（可带 86、+86、0086，或前面多一个 0，前 3 位可以加括号）；18 位和 15 位身份证号，要含真实的出生日期；银行卡号，16 位以上的连续数字、4 位一组的四组以上、6 加 10 到 13 位、8 加 8 位都算；邮箱；私有地址和本机地址（IPv4、IPv6）。
  - 号码中间可以隔着空白和各种横线，每处最多 3 个，零宽字符不算在内：手机号前 3 位连着写，后面 8 位随意隔开；18 位身份证号在第 6、10、12、14、17 位后面，校验码对得上的随意隔开，15 位的在第 6、12 位后面；银行卡号只认上面几种分组。全角的数字和符号和半角一样。前后隔着空格、横线还有别的数字的也认得出。
  - 宁可多换：换错了的在回答里会换回来。例如“房间 150 2027-01-11”凑成了 11 位，会当成手机号；4 位一组的卡号旁边 4 位的金额、8 加 8 位的卡号旁边 8 位的日期，会一起换掉。
  - 认不出来的：用户名或域名里有汉字、域名里用了破折号的邮箱；用点或换行隔开的号码；前后只隔一个半角横线的号码和邮箱，如“138 0000 1111-lisi@example.com”；别的分组，如 1-380-000-1111、622202 0000 0000 0000，以及校验码对不上的 110 105 19900307 0021；12 到 15 位的连续数字（15 位身份证号除外）里的手机号。号码挨着别的数字时分不清从哪里开始，“188 6222 9241 …”这样的，前 11 位当成手机号，卡号会剩下后面一截；4 位一组的卡号后面紧跟着前 6 位拆成两段的身份证号，如“6222 0200 0000 0007 110 105 1990 0307 0025”，110 当成卡号的末尾，身份证号会剩下后面 15 位；过不了银行卡校验的 4 位一组的号码，前面紧挨着 6 位数和日期时，如“100231 2027-01-11 6222 0200 0000 0000”，会先和它们凑成一个身份证号，剩下后面 12 位。
  - 一次请求的全部内容用同一套占位符，不同的值用不同的占位符；内容里本来就有这样的文字时跳过那个编号。换过内容时在系统说明里告诉模型照原样写占位符。模型写成 `【手机号1】`、`\[手机号1\]`、全角编号或多了空格的，也换得回来。
- **敏感词**：内置最小词表加管理员补充的词，不区分大小写、全角半角，中间夹着零宽字符的也算，按子串匹配。两个汉字之间隔着不超过 4 个空格、换行、`|`、`-`（含破折号）、`·`、`_`、`*` 的也认得出，“机 密”“机·密”、断成两行的“机密”都算（群消息材料里每行开头加的竖线不算进间隔）；用部首编码写的字（有些 PDF 里抽出来的“⼯资”）和正常汉字算一样；这只用于判断，发给模型的内容不变。要发往公网的内容（提问、以前几轮、引用、片段和聊天记录都算，只有系统的固定说明不算）命中时，本次不发往公网：按「路由与切换」改用候选里的内网模型，没有就拒绝，返回 `ai_sensitive_blocked`，提示“该内容包含敏感信息，不能交给公网模型处理”。拒绝时调用记录记 `blocked`，不记命中的词和内容。
  - 先看用户写的内容，命中而又没有内网模型时当场拒绝，提问不写入对话；带上以前的内容、聊天记录或片段以后才命中的，任务已经开始，用出错的结束帧告诉。
  - AI 对话里以前几轮含有敏感词时，后面的提问带着它们，同样不发往公网。
  - 按有敏感词的内容写出来的，里面没有那个词也不发往公网：AI 对话更早内容的摘要（看摘要以前的原文）；总结分段时，有一段命中，后面各段和合并都不用公网；AI 写的回答和总结，写的时候内容里有的（`sensitive` 为 true，不管当时为什么用内网模型、公网开没开），或引用的片段里有后来加进词表的，以后作为上下文、引用、群消息带上时也算命中，转发出去的也一样。见「待确认」。
  - 这个标记会随上下文传下去：带着这样的回答写出来的也有标记。词从词表删掉以后，已经写好的回答不恢复；要用公网模型就新开一个对话，群里等最近 20 条里没有这样的回答。
  - 知识库没有对本人开放公网时，知识库写的回答、带着知识库内容写出来的回答（`from_kb` 为 true）同样不自动发往公网：AI 对话见「上下文怎么带」；群里提问、会话总结、回复建议带到了的，这次只用内网模型。
  - 没有能用的内网模型时（没有配置、停用、故障或这次调用失败），不带有这两种标记的、正文里有词的 AI 回答和引用，照常做，不拒绝；AI 对话里不带那几轮和含有它们的摘要。用户写的内容和知识库的片段里有词的，仍照上面拒绝。
  - 管不到的：写作辅助和回复建议的结果由用户自己发出去以后是普通消息，没有 `ai` 字段，只按里面有没有敏感词判断；复制 AI 的回答、总结再粘贴的也一样。拼音、错别字、谐音、拆字、图片里的字认不出来，汉字之间隔着逗号、顿号、句号、别的符号或超过 4 个空格的也认不出来。词表里还没有这个词时写的回答没有标记，所以要先设好词表再开启公网。
  - 敏感词表改了以后，AI 对话更早内容的摘要从最近 200 条消息重做。
  - 用户写的内容已经命中的，一开始就不用公网模型，不在它那里排队。写回复建议的人的名字也看。
  - 内置词表由保密部门提供，现在是空的；公网总开关关着时用不到公网模型，敏感词不影响选模型。
- **留存**：每次公网调用在 ai\_public\_logs 存脱敏后的请求和回答全文（回答是还原占位符之前的版本），保留期同消息，由每天 01:00 的保留期清理删除。请求在发出以前就写好，写不上就不发（任务以 `internal` 结束，也不改用别的模型）；回答在结束时补上，中途停止的留到停止为止，中途停机的回答为空、调用记录为出错。后台测试公网提供方的请求同样留存。**只存不查**：没有任何查询、导出接口，后台也不显示；日后需要时由运维从数据库导出。
- **知识库**：建索引不调用模型，文件原文不发往任何模型；问答时只把检索到的最多 8 段发给模型。

### 知识库索引

- 范围：文件库（部门空间、群空间、个人空间）里的 Word、Excel、PowerPoint、PDF、纯文本（含 WPS 对应格式）。聊天附件不进索引；压缩包、图片、音视频为 `unsupported`；有密码的为 `encrypted`；扫描件等抽不到文字的为 `no_text`（V1 不做文字识别）。
- 文件上传或有新版本后，经 RabbitMQ 进入索引队列，直接使用 im-worker 已抽取的正文，按约 500 字切分、相邻片段重叠 50 字，写入知识库索引；每个片段带 `file_id`、`space_id` 和页码。只索引最新版本；恢复旧版本也是新建一个版本，照常重新入队（[spaces.md](spaces.md)）。
- 文件删除（进回收站）、移出空间时，同步删除对应片段；从回收站恢复后重新入队。文件库的文件不随消息保留期清理（[admin.md](admin.md)），片段也不随之删除。
- 文件库列表的“AI 知识库”列和文件详情（原型 Files）显示索引状态，字段由 [spaces.md](spaces.md) 提供，取值用本文的 `pending`、`done`、`failed`、`skipped`。
- 知识库索引是派生数据，不备份，可用全量重建从文件库恢复。
- 实现（`server/internal/search/kb.go`，im-worker 的队列 `ai.kb_index`）：改文件库、抽取正文的事务里排任务，状态记在 `ai_index_jobs`。大目录和存了很多份的内容分段做，办法同搜索索引（[search.md](search.md)「实现说明」），回收站里的文件不写正文，不占正文的额度。移动目录不改动已经在知识库里的文件，只补上里面还没有状态的和 `failed` 的（比如上级目录刚从回收站恢复，还没做到这里，或者有文件没写进去、还等着重试）；本来就读不出文字、转换不了的，每次移动只再看一次，不重新转换和抽取。索引 `im-kb` 里每个文件一份文档，里面是它的全部片段，所以总是一起换掉、一起删除。
  - 片段不跨页，尽量在句号、换行处断开，没有时也不切断数字、号码、邮箱、地址和单词，重叠的开头也一样。一串超过 60 个字的除外：一排号码连在一起时在两个号码之间断开，号码里和号码之间用同一种间隔的分不清，如“138 0000 1111 138 0000 1112 …”，可能切断一个；PDF 和转成 PDF 的 Office 文件有页码（从 1 开始），纯文本没有。只切已抽取的前 1 MB 文字。
  - 有了新版本、正文还没抽取好时状态是 `pending`，旧片段从索引里删掉。还没安排过正文抽取的文件在这里补排。
  - `failed` 的原因：读不出文字（文件损坏、太大、处理超时；`.doc` 等旧格式加了密码的认不出来，也算这类）、没有转换成 PDF、写入索引时出错。
  - 已经有文件的环境更新到这个版本后，执行一次 `imctl search reindex` 把它们放进知识库；切片的办法改过以后，也要执行一次才会按新的切。

### 告警

AI 的三条告警规则写在 [monitor.md](monitor.md#告警规则) 的规则表里（`kind`、严重程度、恢复条件、通知方式以那里为准），判断用本模块的数据：

| 告警 | 用的数据 |
| --- | --- |
| AI 排队超过 20 人，持续 5 分钟 | `AIMetrics.queue_len`（全部提供方排队数之和） |
| AI 首选和备选模型都不可用 | 各能力路由的首选、备选对应的提供方是不是已停用，或连续失败以后还没有成功过（`status` 为 `down` 60 秒后会变回 `ok` 再试，试成功以前仍算不可用，免得反复告警；测试连接成功也算恢复）。因为公网总开关或能力没有开放才用不了的不告警，已经在告警的关掉以后就恢复。公网模型只对指定部门开放时，别的部门用不了它：内网的坏了就告警，不管这个公网模型好不好用（待确认）；没有配内网模型的，别的部门本来就用不了，只看开放了的部门还能不能用，首选和备选坏了一家不告警；选了根部门的算全单位。im-server 刚启动或刚改了提供方，还没有成功过的，不知道能不能用：在告警的保持原样，没有的也不报 |
| 知识库索引积压超过 10 分钟 | `AIKBStats.oldest_pending_at` |

### 频率限制与长度

| 项目 | 限制 |
| --- | --- |
| 每人同时未结束的任务（含排队） | 最多 3 个 |
| 每人每分钟发起的任务（含 AI 对话里的提问、群里 @AI 助手、总结、写作、知识库、重新生成） | 最多 20 次 |
| 转发 | 每人每分钟最多 20 次 |
| 新建 AI 对话 | 每人每分钟最多 20 次 |
| 提问（知识库） | 最多 2000 字 |
| AI 对话里的提问 | 按 [messages.md](../messages.md) 的文字上限 |
| AI 对话的标题 | 1 到 30 字；自动取标题时取提问的前 20 个字 |
| 写作文本 | 最多 5000 字；补充要求最多 500 字 |
| 单个任务的生成时长 | 最多 5 分钟，含摘要对话更早内容的时间（最多 1 分钟），超时按出错结束（`ai_unavailable`，“生成时间太长，已经中断，请重试”），已生成的部分保留，不换模型 |
| 一次生成的字数 | 最多 30000 字，超过时按出错结束（`ai_unavailable`，“回答太长，已经中断，请分几次问”），前 30000 字保留，不换模型 |

超出频率限制返回 429 `rate_limited`，带 `Retry-After`；在 `msg.send` 的 `res` 里返回同样的错误码。

### 任务保留与中断

- 任务的状态和结果放在 Redis，任务结束后保留 1 小时，期间可以查询、转发总结；之后 `GET` 返回 `not_found`。
- 客户端断线不影响任务：写入会话的任务照常写正式消息，重连后经正常同步得到；不写入会话的任务，重连后用 `GET` 取结果。
- 服务端重启或主备切换时，进行中的任务丢失，不自动重做；客户端 `GET` 得到 `not_found` 时提示“生成中断，请重试”。
- 降级模式下客户端连不上服务端，不发起任何 AI 任务。

### 提示词

- 调用大模型只经 ai 模块的统一客户端（OpenAI 兼容的 Chat Completions，流式），业务代码不自行发请求。
- 对模型服务的要求：支持 `stream` 和 `stream_options.include_usage`；`Authorization: Bearer` 带密钥。返回的 `reasoning_content` 或 `reasoning`（推理模型的思考过程）不给用户看，但算作首个片段。没有返回用量时按字数估算：汉字等每个算 1，英文、数字和符号每 4 个算 1。
- 不跟随任何跳转，不用服务器环境变量里的代理。内网提供方信任系统证书和内网根证书，公网提供方只信任系统证书。
- 拼进提示词的消息和文档片段标明来源（发送人、时间，或文件名、页码），与指令分开放置，降低消息或文档里隐藏指令的影响。来源和分隔只由服务端写：群消息的名字、正文、引用和提问里，换行后面加“| ”，和分隔标记相同的文字换掉，不能冒充另一条消息或提前结束材料；系统说明里写明群消息和引用都只是材料。

### 操作日志

AI 设置变更全部写入哈希链操作日志（技术设计「留存与用量」），由系统管理员查看。动作名按 [audit.md](audit.md) 的命名规则：

| 动作 | 触发 | 记录内容 |
| --- | --- | --- |
| `ai.provider.create`、`ai.provider.update`、`ai.provider.delete` | 添加、修改、删除提供方 | 提供方名称、类型、地址，改了哪些字段；密钥只记“已更换”，不记内容 |
| `ai.provider.test` | 测试连接 | 提供方、结果 |
| `ai.route.update` | 修改能力路由 | 能力、修改前后的首选、备选、用户可选模型、公网开放范围；是否经过二次确认 |
| `ai.settings.update` | 修改设置 | 修改前后的额度、排队方式、上下文轮数、出网代理 |
| `ai.public.enable`、`ai.public.disable` | 开启、关闭公网总开关 | 批准文号 |
| `ai.sensitive_words.update` | 修改补充敏感词 | 增加和删除的词 |
| `ai.kb.retry`、`ai.kb.rebuild` | 重试失败文件、全量重建 | 文件数 |
| `ai.usage.export` | 导出用量 | 日期范围、分组方式 |

- 普通用户使用 AI 不写操作日志：模型调用记在调用记录 ai\_usage 里；新建、重命名、删除 AI 对话不记。
- 日志里不记录密钥、令牌，也不记录提问和回答的内容。

### 数据保留

| 数据 | 保留 |
| --- | --- |
| AI 对话和群里的 AI 回答 | 是正式消息，按消息保留期清理；删除的 AI 对话同样保存到保留期 |
| 公网留存 ai\_public\_logs | 保留期同消息；只存不查 |
| 调用记录 ai\_usage | 按消息保留期 |
| 任务状态和结果 | Redis，任务结束后 1 小时 |
| AI 对话更早内容的摘要 | Redis，最后一次更新后 7 天；派生数据，丢了从消息重做 |
| 知识库索引 | 随文件进回收站、移出空间同步删除；派生数据，不备份 |
| AI 设置 | 在 MySQL，随主库备份 |

## 错误码

本模块的错误码（Go 常量见 ai.go）；通用错误码见 [README.md](../README.md#通用错误码)。在 `msg.send` 的 `res` 和 `ai.delta` 的 `err` 里出现时没有 HTTP 状态，含义相同。

| code | HTTP | 含义与客户端处理 | details |
| --- | --- | --- | --- |
| `ai_unavailable` | 503 | AI 暂不可用：没配置模型、未对本人开放，或模型服务都不可用；显示 `msg`，聊天照常 | `reason`：`not_configured`、`not_allowed`、`provider_down` |
| `ai_model_not_allowed` | 403 | 所选模型不在本人可选的范围内（管理员改了可选模型、公网已关闭或未对本人开放）；客户端重新取 `GET /api/v1/ai/models` | `model_id` |
| `ai_quota_exceeded` | 429 | 本人今天的额度已用完 | `daily_limit`、`used`、`resets_at` |
| `ai_sensitive_blocked` | 400 | 内容命中敏感词，不能交给公网模型处理，且没有可用的内网模型 | — |
| `ai_queue_full` | 503 | 排队人数已满，稍后再试 | `retry_after`：秒 |
| `ai_no_content` | 400 | 没有可总结或可参考的消息 | — |
| `ai_kb_not_indexed` | 409 | 问这个文件时该文件不在知识库里 | `status`、`skip_reason` |
| `ai_public_confirm_required` | 400 | 开启公网缺少二次确认或批准文号，或敏感词表全空 | 路由：`allow_public`、`scope_all`、`added_dept_ids`；总开关：`missing` |
| `ai_public_disabled` | 409 | 公网总开关关闭时不能测试公网提供方 | — |
| `ai_provider_in_use` | 409 | 提供方或其模型还被能力路由引用 | `features` |

## 与原型的差异

| 原型 | 本文 | 依据 |
| --- | --- | --- |
| 模型标注“本地模型”“内容不出内网”；后台有“本地 AI 服务器”、GPU 利用率；知识库路由写着向量模型 bge-m3、重排 bge-reranker | 没有本地模型、AI 服务器、向量模型；标注改为“内网平台 · <模型名>”或“公网 · <模型名>”；AI 服务器卡片换成各提供方的指标（`/metrics`） | 需求「功能范围」说明、技术设计「AI 助手」 |
| 知识库问答“不允许公网 · 文件只用本地模型” | 知识库问答和其他能力一样可以按能力和部门开放公网；只发检索到的片段，同样脱敏、留存 | 技术设计「模型接入与路由」 |
| “选择模型”里也列出没开放的来源并说明原因（“内网模型平台 未配置”“公网模型 管理员未开启 · 需审批”） | 只列本人能用的模型；没开放的不列 | 开发计划「界面规则」（不放置灰按钮） |
| 群里 @AI 助手“参考了本群最近 50 条消息” | 20 条 | 技术设计「AI 助手」能力表、开发计划 |
| 后台“配额 超出后排队并提示用户” | 超出每日 token 上限时拒绝并提示；超出并发时才排队 | 技术设计「模型接入与路由」 |
| 问文件库“本地模型”、公告起草“只发给本地模型处理，不出内网” | 按能力路由；写作能力开放了公网时公告起草也可能用公网模型（脱敏、留存） | 需求「AI 助手」 |
| 后台公网说明“发出的内容全文留存，审计员可查”，开启确认框“该操作会写入操作日志，审计员可查”；审计控制台的“AI 公网留存”标签页（AdminAudit） | 全文留存但只存不查，没有查询、导出接口；操作日志由系统管理员查看；没有审计控制台 | 项目负责人决定：不设审计员、不做消息审计 |

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **重新生成**：只在 AI 对话里提供，新回答追加为新消息、原回答保留；群里不提供，需要时重新 @AI 助手（避免群里重复刷屏）。
- **群里 @AI 助手的显示**：只给参考条数，不提供原型回答下方的“引用的消息”列表；群主不能关闭本群的 @AI 助手（需求没写，先不做）。
- **问这个文件**：结果只给发起的终端，不写入任何会话，面板关闭即消失（不在对话列表里留下零散记录）。
- **知识库模式的上下文**：只带问题和检索到的片段，不带对话里之前的问答（回答更严格依据文件）。
- **总结条数**：每段 500 条，一次最多 2000 条（4 段），超过时只总结最近 2000 条并注明（技术设计的“最多 500 条”按每段理解）。
- **“总结今天”的起点**：北京时间当天 0 点（单位在同一时区）。
- **任务结果保留**：任务结束后 1 小时（够转发总结和断线补齐）。
- **AI 对话只收文字**：不支持发图片、文件给 AI，就文件提问用知识库问答；检查不通过时提问不写入（避免对话里留下没有回答的提问）。
- **新对话**：已有一个没有消息的 AI 对话时直接返回它，不再新建（避免留下一串空对话）。
- **AI 对话的标题长度**：重命名 1 到 30 字（与群名长度一致）。
- **用户可选模型**：每项能力最多勾选 10 个（下拉框一屏能看全）。
- **脱敏规则**：5 条固定开启，后台只显示、不能关（只会更严格）。
- **排队上限**：每个提供方最多排 100 个请求（防止排队无限增长）。
- **首个片段超时**：`timeout_s` 是等待首个输出片段的超时，默认 30 秒，可设 5 到 120 秒（首个片段迟迟不来最能说明模型卡住了；整个任务另有 5 分钟上限）。
- **故障判定**：同一提供方连续 3 次失败标为 `down`，60 秒后再试（避免反复打到故障服务）。
- **单个任务的生成时长**：最多 5 分钟（防止任务长期占用并发），其中摘要对话更早的内容最多 1 分钟。
- **一次生成的字数**：最多 30000 字（写成消息以后不超过一条 256 KB 的上限，[messages.md](../messages.md#大小上限)；正常的回答到不了）。
- **AI 对话带多少以前的内容**：除了 `context_rounds` 轮，合计最多 2 万字。技术设计只写了轮数，没有写字数。
- **每日额度**：每人每天 200000 token（原型）；用完拒绝，进行中的任务不截断（技术设计只写了超出并发时排队）。
- **频率限制**：每人同时最多 3 个未结束的任务，每分钟最多发起 20 次任务，转发、新建 AI 对话每分钟各最多 20 次（够正常使用，防止脚本刷）。
- **转发目标**：一次最多 9 个（与合并转发一致）。
- **关闭公网时**：进行中的公网请求立即中断，按出错结束（关闭即生效）。
- **提供方连接测试**：提供；公网总开关关闭时不能测公网提供方（保证没开启时不发出任何公网请求）。
- **翻译语言**：只支持中英互译（先满足最常用的）。
- **回复建议**：每次一条（原型只画了一条结果）。
- **公告场景**：只允许能发布公告的人用，只有起草和润色；结果是纯文本，按空行分段插入（与编辑器的段落对应）。
- **调用记录 ai\_usage 的保留期**：同消息保留期（与公网留存一致）。
- **提示文案**：不可用原因、排队位置、`ai_kb_not_indexed` 等原型没画的文案按界面规则草拟，可按原型风格调整。
- **AI 回答的消息类型**：一律 `markdown`（白名单渲染）；总结和写作结果是纯文本（便于插入输入框）。
- **ai.delta 的合并间隔**：约 100 毫秒一个片段（兼顾流畅和帧数）。
- **模型服务指标的统计窗口**：900 秒，即最近 15 分钟（窗口太短时偶发的慢请求会让指标跳动）。

## 待确认

1. **最小敏感词表**：内置词表由谁提供（建议保密部门），以及是否允许系统管理员在后台补充，需求没写。本文内置词表只读、允许补充（只会更严格）。由保密部门定。现在内置词表是空的；词表空着时能不能开启公网也没有写，现在拦住：内置的和补充的都没有时不能开启，开着时也不能清空。
2. **单位内网是否使用公网网段**：大模型平台的地址如果不在私有地址里（如公网网段、`100.64.0.0/10`），现在一律不能登记为内网平台。确实有时再加设置放行。
3. **提问撤回后怎么办**：需求没写。现在停止生成、不写回答（见「提问撤回了」）。
4. **失败的调用算不算本人额度**：首选失败、换备选答完时，两次调用的用量现在都计入本人额度（见「额度」）。也可以只计看得到回答的那一次。
5. **后台能不能看到个人空间、群空间里的文件名**：知识库的文件列表现在只给部门空间的文件名，个人空间、群空间的留空，其余字段照常。失败的文件要处理时，由本人报给管理员。
6. **知识库的问答能不能随别的能力发往公网**：知识库没有对本人开放公网、别的能力开放了时，知识库写的回答和带着它写出来的回答，现在都不自动发往公网：AI 对话里不带，群里提问、会话总结、回复建议带到了的只用内网模型，没有能用的内网模型就不带。用户自己复制粘贴的不管。
7. **按敏感内容写出来的回答能不能随上下文发往公网**：回答里已经没有敏感词时，现在也不发，标记随上下文往下传，词从词表删掉也不恢复（见「公网：出网、脱敏、敏感词与留存」）。写作辅助、回复建议的结果由用户发出去的，复制粘贴的，和词表里还没有这个词时写的，管不到。由保密部门一起定。
8. **总结依据的消息后来撤回了怎么办**：总结的文字仍在任务里保留 1 小时，也能转发出去。
9. **内网模型坏了、只有开放了公网的部门还能用时，要不要告警**：现在告警，因为别的部门都用不了（见「告警」）。
10. **敏感词两头的引号**：从文件里粘贴来的词常带着引号，照原样存就拦不住。管理后台现在自动去掉，弹窗里写明；也可以改成不保存、提醒管理员自己去掉。
11. **总结和写作要不要也能由提问的人选模型**：需求写的是“按能力勾选允许用户自选的模型”，没有点名哪几项；界面上只有对话助手和知识库问答有选模型的地方，总结、写作、公告起草和“问这份文件”没有。现在后台不让给总结和写作勾选（见「能力路由」）；要能选，得先在客户端加上选模型的地方。
