# 消息结构

**状态**：草案。结构定义在 `server/internal/protocol/message.go`。

- 本文定义一条消息的结构和各消息类型的内容，所有用到消息的地方都按本文：
  - WebSocket 的 `msg.send`、`msg.push`、`sync.msgs`、`sync.offline`（[ws.md](ws.md)、[offline.md](offline.md)）；
  - 搜索结果（[http/search.md](http/search.md)）、审计结果（[http/audit.md](http/audit.md)）；
  - 开放接口和群机器人发的消息（[open.md](open.md)、[hooks.md](hooks.md)）；
  - AI 助手的消息（[http/ai.md](http/ai.md)）。
- 提供方：A 的「即时通讯 · 网关、会话与消息写入」「同步、已读、撤回与群管理」；卡片由「开放平台与统一认证 · 应用、凭证与开放接口」使用，AI 字段由「AI 助手 · 对话助手服务」填写。
- 使用方：C、B 的全部聊天界面，A 的搜索、审计、开放接口、AI。
- 依据：技术设计「数据模型」（messages）「数据模型 · 关键设计」「消息同步」「开放接口」；需求「即时通讯」「开放平台与第三方对接」「AI 助手」；原型 ChatActions、AppMessages、AI。

## 消息对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `conv_id` | number | 会话 ID |
| `seq` | number | 会话内序号，从 1 开始连续递增，只用于同步和已读 |
| `id` | string | 消息 ID（UUIDv7，小写带连字符），由发送端生成，全局唯一；重复发送同一 ID 只入库一次 |
| `sender_kind` | string | 发送者类型：`user`、`app`、`robot`、`system` |
| `sender_id` | number | 发送者 ID：用户 ID、应用 ID 或机器人 ID；`system` 时为 0 |
| `kind` | string | 消息类型，见下表 |
| `content` | object | 内容，结构随 `kind`；已撤回的消息不返回 |
| `hlc` | string | 混合逻辑时钟，十进制字符串（见 [README.md](README.md#数据类型)） |
| `created_at` | string | 服务端写库时间；降级消息是补传入库的时间 |
| `origin` | string | `online`（在线发送）或 `p2p`（降级直连、恢复后补传） |
| `recalled` | object | 已撤回时出现：`by_kind` 撤回人类型（`user` 或 `app`，缺省为 `user`），`by` 撤回人 ID（用户 ID；应用经开放接口撤回时为应用 ID），`at` 撤回时间 |
| `ai` | object | AI 助手的回答（`sender_kind` 为 `app`），以及用户经 AI 转发接口转发的 AI 内容（`sender_kind` 为 `user`）上出现；客户端据此显示“由 AI 生成，仅供参考”和出处，见 [http/ai.md](http/ai.md) |

- **显示顺序**：客户端按 (`hlc`, `id`) 排序显示；`seq` 只用于发现缺口、补齐和已读。
- **在线消息**：服务端写库时用服务端 HLC 覆盖客户端给的 HLC，所以显示顺序与序号顺序一致。
- **降级消息**：保留发送端的 HLC，只纠正晚于服务端当前时间的值，按当时的发生顺序插入。
- **发送者显示**：
  - `user`：按 `sender_id` 取通讯录里的姓名；
  - `app`：显示应用名称、图标和“应用”标识，应用信息按 ID 批量查，见 [http/apps.md](http/apps.md)；
  - `robot`：显示机器人名称和“机器人”标识，机器人信息同上；
  - `system`：居中的灰色提示行，见「system」。
- **未知类型**：客户端遇到不认识的 `kind`，显示“[暂不支持的消息，请升级客户端]”，不报错。
- **会话状态**：`system` 消息也是会话状态变化的通知：成员、群名、群公告、群主、群管理员、本人退出或被移出、群解散，都以 `system` 消息经 `msg.push` 推送和同步，不另发 `event.push`（[ws.md](ws.md)）。客户端收到后更新本地的会话信息，再按需调 [http/convs.md](http/convs.md) 取最新资料。

## 消息类型

| kind | 内容 | 谁能发 | 会话列表摘要 |
| --- | --- | --- | --- |
| `text` | 文字（含表情、@、引用回复） | 用户、应用、AI 助手 | 正文前 50 字 |
| `image` | 图片；截图也按图片发送 | 用户、应用 | `[图片]` |
| `file` | 文件 | 用户、应用 | `[文件] 文件名` |
| `markdown` | Markdown | 应用、群机器人、AI 助手；用户只能经 AI 转发接口转发 AI 回答（服务端写入，不走 `msg.send`） | `title`，没有时取正文前 50 字 |
| `link` | 链接 | 应用、群机器人（本系统格式） | `[链接] 标题` |
| `card` | 卡片 | 应用、群机器人（本系统格式） | `[卡片] 标题` |
| `system` | 系统事件 | 只由服务端生成 | 见「system」 |

用户通过 `msg.send` 只能发 `text`、`image`、`file`；发其他类型返回 `invalid_request`。

### text

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `text` | string | 是 | 正文，按纯文本显示，最多 5000 字（待确认）；表情是 Unicode 字符 |
| `mentions` | number[] | 否 | 被 @ 的用户 ID；只能 @ 本会话成员 |
| `mention_all` | boolean | 否 | @所有人；只有群主和群管理员能用，否则返回 `forbidden` |
| `mention_apps` | number[] | 否 | 被 @ 的应用 ID；V1 只能 @ AI 助手，群里 @AI 助手靠这个字段触发，见 [http/ai.md](http/ai.md) |
| `quote` | object | 否 | 引用回复，见「引用」 |

```json
{"text": "@王强 降级模式那部分你帮忙看一下，重点是群聊补传。", "mentions": [9]}
```

- `text` 里的“@姓名”只是显示文字；被 @ 的人以 `mentions` 为准，客户端据此显示“[有人@我]”并提醒。
- 开启免打扰的会话，@我的消息和 @所有人仍然提醒（原型 GroupSettings）。

### image

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `file` | object | 是 | 图片文件，见「文件引用」 |
| `width`、`height` | number | 是 | 原图像素尺寸，由发送端填写，用于加载前占位 |
| `quote` | object | 否 | 引用回复 |

- 缩略图（最长边 400 像素）和原图都按文件 ID 获取，见 [http/files.md](http/files.md)。
- 支持的图片格式：JPG、PNG、GIF、WebP、BMP；其他格式按 `file` 发送。

### file

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `file` | object | 是 | 文件，见「文件引用」 |
| `quote` | object | 否 | 引用回复 |

### markdown

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | string | 否 | 会话列表和通知里显示的摘要标题 |
| `text` | string | 是 | Markdown 正文 |

- 客户端按标签白名单渲染：标题、粗体、斜体、引用、列表、行内代码、代码块、链接、分隔线；不渲染 HTML 和图片，链接只允许 `http`、`https`，用系统浏览器（手机端用系统浏览器或 App 内浏览页）打开。
- 白名单的最终范围由 C 的「开放平台与统一认证 · 应用消息与卡片显示」确定，B 的手机端照同一范围实现。

### link

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | string | 是 | 标题 |
| `desc` | string | 否 | 描述 |
| `url` | string | 是 | 点击后打开的地址，只允许 `http`、`https` |
| `image` | object | 否 | 配图，见「文件引用」 |

### card

卡片由标题、状态标签、若干字段和最多 3 个按钮组成（技术设计「开放接口」；原型 AppMessages）。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | string | 是 | 标题 |
| `status` | object | 否 | 标题旁的状态标签：`text` 文字，`tone` 状态色（`ok`、`warn`、`bad`、`info`、`neutral`） |
| `fields` | object[] | 否 | 字段：`label` 字段名、`value` 字段值（纯文本），按顺序显示 |
| `buttons` | object[] | 否 | 按钮，最多 3 个：`text` 文字、`url` 链接（只允许 `http`、`https`） |

```json
{
  "title": "数据库主机磁盘使用率超过 90%",
  "status": {"text": "严重", "tone": "bad"},
  "fields": [
    {"label": "主机", "value": "db-01（10.10.2.21）"},
    {"label": "指标", "value": "/data 磁盘使用率 92%"}
  ],
  "buttons": [{"text": "查看详情", "url": "https://monitor.example.local/alert/123"}]
}
```

- V1 的按钮只能打开链接；回调应用的按钮、卡片内的表单输入不做（技术设计「开放接口」）。
- 卡片底部的“来自 某应用”由客户端按发送应用显示，不在内容里；群机器人发的卡片显示“来自 机器人说明”（说明为空时用名称），取自 [http/apps.md](http/apps.md) 的应用和机器人信息接口。
- 按钮地址是本服务器的公告详情 `https://<服务器>/notices/{id}` 时，客户端在应用内打开公告详情，不交给系统浏览器（[http/notices.md](http/notices.md)，待确认）。
- 发出卡片的应用可以更新卡片内容（例如把“审批中”改成“已通过”），更新方式和推送见 [open.md](open.md)；同步时返回最新内容。

### system

系统事件由服务端在会话里生成，和普通消息一样占用序号，离线终端通过正常同步得知。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `event` | string | 事件类型，见下表 |
| `actor_kind` | string | 操作人类型：`user` 或 `app`，缺省为 `user`；只有应用撤回自己的消息时为 `app` |
| `actor_id` | number | 操作人 ID：用户 ID，`actor_kind` 为 `app` 时为应用 ID；为 0 表示系统自动操作 |
| `user_ids` | number[] | 被操作的成员；`group_created` 时为初始成员，不含建群人 |
| `msg_id`、`msg_sender_id` | string、number | 被撤回的消息及其发送者 |
| `name` | string | 新群名 |
| `text` | string | 新群公告 |

| event | 触发 | 用到的字段 | 显示示例 |
| --- | --- | --- | --- |
| `recall` | 撤回消息 | `actor_kind`、`actor_id`、`msg_id`、`msg_sender_id` | 李娜撤回了一条消息；李娜（群管理员）撤回了刘洋的一条消息；你撤回了一条消息；运维监控撤回了一条消息 |
| `group_created` | 建群 | `actor_id`、`user_ids` | 王强创建了群聊 |
| `members_added` | 加人 | `actor_id`、`user_ids` | 王强邀请张伟、陈晨加入了群聊 |
| `member_removed` | 移出成员 | `actor_id`、`user_ids` | 王强将刘洋移出了群聊 |
| `member_left` | 退群 | `actor_id` | 刘洋退出了群聊 |
| `group_renamed` | 改群名 | `actor_id`、`name` | 王强将群名改为“信息技术部” |
| `group_notice` | 改群公告 | `actor_id`、`text` | 王强修改了群公告 |
| `owner_transferred` | 转让群主；原群主账号停用后系统自动转让时 `actor_id` 为 0 | `actor_id`、`user_ids`（新群主） | 王强将群主转让给李娜；原群主账号已停用，群主已转给李娜 |
| `admins_added` | 设群管理员 | `actor_id`、`user_ids` | 王强将张伟设为群管理员 |
| `admins_removed` | 取消群管理员 | `actor_id`、`user_ids` | 王强取消了张伟的群管理员 |
| `group_dissolved` | 解散群 | `actor_id` | 群主已解散该群 |
| `ai_context_cleared` | AI 助手会话里点“新对话” | `actor_id` | 以下是新对话，之前的内容不再作为上下文 |

- `recall` 不单独显示成一行：客户端收到后把 `msg_id` 对应的原消息换成撤回提示，并删除本地缓存的原内容；本人撤回的文字消息可“重新编辑”（原型 ChatActions），原文只在本机内存里保留，不从服务端取。
- 其他事件显示为居中的提示行；姓名按 ID 从通讯录取，取不到时显示“某同事”。
- 成员变化、群资料变化的提示行是否全部显示，原型没有画（待确认）；先全部显示。

## 文件引用

`image`、`file`、`link` 里的文件引用：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 文件 ID，取自上传完成的结果，见 [http/files.md](http/files.md) |
| `name` | string | 文件名 |
| `size` | number | 字节数 |
| `mime` | string | MIME 类型 |

- 发送时只需填 `id`；服务端按文件记录补全 `name`、`size`、`mime`，客户端填的值被忽略。
- 发送者必须能访问该文件：自己上传的、或自己有权下载的（例如转发别人发的文件）；否则返回 `not_found`。
- 服务端可能为这条消息新建文件记录（例如转发、从文件库发到会话，同一份文件内容不重复存储），所以入库后的 `id` 可能和发送时填的不同；客户端以 `msg.send` 的响应和 `msg.push` 里的 `id` 为准，见 [http/files.md](http/files.md)「在消息里使用文件」。
- `id` 为 0 表示降级期间发送的文件还没补传，客户端显示“文件未上传”，见 [offline.md](offline.md)。

## 引用

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `msg_id` | string | 被引用消息的 ID，必须在同一会话里，且发送者能看到 |
| `seq` | number | 被引用消息的序号，客户端据此跳转 |
| `sender_kind`、`sender_id` | string、number | 被引用消息的发送者 |
| `kind` | string | 被引用消息的类型 |
| `summary` | string | 摘要：文字取前 50 字；图片为“[图片]”；文件为“[文件] 文件名” |

- 发送时只需填 `msg_id`；其余字段由服务端从原消息补全，防止伪造引用内容。
- 被引用的消息已撤回时，服务端返回的 `summary` 为空，客户端显示“该消息已撤回”。

## 撤回后的消息

```json
{"conv_id": 1024, "seq": 351, "id": "0193f2c4-…", "sender_kind": "user", "sender_id": 21, "kind": "text",
 "hlc": "117942505439232001", "created_at": "2027-01-11T02:40:12.345Z", "origin": "online",
 "recalled": {"by": 21, "at": "2027-01-11T02:41:03.120Z"}}
```

- 已撤回的消息不再返回 `content`；审计员通过审计接口仍能看到原文。
- 已撤回的文件、图片不能再下载。

## 完整示例

```json
{
  "conv_id": 1024,
  "seq": 356,
  "id": "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60",
  "sender_kind": "user",
  "sender_id": 9,
  "kind": "text",
  "content": {"text": "收到，我带上网络拓扑图。", "quote": {"msg_id": "0193f2c3-…", "seq": 355, "sender_kind": "user", "sender_id": 21, "kind": "text", "summary": "明天上午十点评审，地点三楼 301，记得带电脑。"}},
  "hlc": "117942505439232002",
  "created_at": "2027-01-11T02:43:12.345Z",
  "origin": "online"
}
```

## 待确认

1. **文字长度上限**：技术设计没有规定，本文按 5000 字；单帧大小上限一并在「网关、会话与消息写入」确定。
2. **表情**：本文按 Unicode 表情处理，不做自定义表情包图片。
3. **系统提示行**：原型只画了撤回提示；成员和群资料变化的提示行先全部显示。
4. **转发与多选**：原型有“转发”“多选”。本文按逐条转发处理：客户端把原消息的内容作为新消息发出（文件填原文件 ID，服务端为目标会话建新的文件记录），不做“合并转发成聊天记录”。
5. **`system` 发送者类型**：技术设计的 messages.sender\_kind 只列了 user、app、robot；本文为系统事件加了 `system`。
6. **卡片按钮在应用内打开**：公告的会话通知卡片的“查看全文”按钮指向本服务器的 `/notices/{id}`，本文让客户端识别这个地址并在应用内打开；其余按钮仍用系统浏览器打开。
7. **应用撤回的撤回人**：技术设计的撤回只考虑用户；应用经开放接口撤回自己发的消息时，本文用 `recalled.by_kind` 和 system 消息的 `actor_kind` 标出撤回人是应用（[open.md](open.md)）。
