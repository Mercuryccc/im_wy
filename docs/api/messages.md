# 消息结构

**状态**：已实现：用户的消息在 `server/internal/im`，应用和群机器人的在 `server/internal/open`，公告助手和 AI 助手的在 `server/internal/notice`、`server/internal/ai`；接口桩（`IM_STUBS=on`）仍保留，桩里的行为和不模拟的部分见 [stub.md](stub.md)。结构定义在 `server/internal/protocol/message.go`。

- 本文定义一条消息的结构和各消息类型的内容，所有用到消息的地方都按本文：
  - WebSocket 的 `msg.send`、`msg.push`、`sync.msgs`、`sync.offline`（[ws.md](ws.md)、[offline.md](offline.md)）；
  - 历史消息、转发（[http/convs.md](http/convs.md)）和搜索结果（[http/search.md](http/search.md)）；
  - 开放接口和群机器人发的消息（[open.md](open.md)、[hooks.md](hooks.md)）；
  - AI 助手的消息（[http/ai.md](http/ai.md)）。
- 提供方：A 的「即时通讯 · 网关、会话与消息写入」「即时通讯 · 同步、已读、撤回与群管理」（含聊天记录）；表情由「文件与截图 · 文件上传、加密存储与下载」提供，卡片由「开放平台与统一认证 · 应用、凭证与开放接口」使用，AI 字段由「AI 助手 · 对话助手服务」填写。
- 使用方：C、B 的全部聊天界面，A 的搜索、开放接口、AI。
- 依据：技术设计「数据模型」（messages）「数据模型 · 关键设计」「消息同步」「开放接口」；需求「即时通讯」「开放平台与第三方对接」「AI 助手」；原型 ChatActions、AppMessages、AI。
- 本文的规则已经确认；可调的默认值见文末。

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
| `ai` | object | AI 助手的回答（`sender_kind` 为 `app`），以及用户转发的 AI 内容（回答、会话总结；`sender_kind` 为 `user`，`ai.forwarded` 为 true）上出现；客户端据此显示“由 AI 生成，仅供参考”和出处，已撤回的消息不返回，见 [http/ai.md](http/ai.md) |

- **显示顺序**：客户端按 (`hlc`, `id`) 排序显示；`seq` 只用于发现缺口、补齐和已读。
- **在线消息**：服务端写库时用服务端 HLC 覆盖客户端给的 HLC，所以显示顺序与序号顺序一致。
- **降级消息**：保留发送端的 HLC，只纠正晚于服务端当前时间的值，按当时的发生顺序插入。
- **发送者显示**：
  - `user`：按 `sender_id` 取通讯录里的姓名；
  - `app`：显示应用名称、图标和“应用”标识，应用信息按 ID 批量查，见 [http/apps.md](http/apps.md)；
  - `robot`：显示机器人名称和“机器人”标识，机器人信息同上；
  - `system`：居中的灰色提示行，见「system」。
- **未知类型**：客户端遇到不认识的 `kind`，显示“[暂不支持的消息，请升级客户端]”，不报错。
- **会话状态**：`system` 消息也是会话状态变化的通知：成员、群名、群公告、全员禁言、群主、群管理员、本人退出或被移出、群解散，都以 `system` 消息经 `msg.push` 推送和同步，不另发 `event.push`（[ws.md](ws.md)）。客户端收到后更新本地的会话信息，再按需调 [http/convs.md](http/convs.md) 取最新资料。

## 消息类型

| kind | 内容 | 谁能发 | 会话列表摘要 |
| --- | --- | --- | --- |
| `text` | 文字（含表情、@、引用回复） | 用户、应用、群机器人、AI 助手 | 正文前 50 字 |
| `image` | 图片；截图也按图片发送 | 用户、应用 | `[图片]` |
| `file` | 文件 | 用户、应用 | `[文件] 文件名` |
| `sticker` | 图片表情 | 用户 | `[表情]` |
| `markdown` | Markdown | 应用、群机器人、AI 助手；用户转发 AI 回答时由服务端写入（不走 `msg.send`） | `title`，没有时取正文前 50 字 |
| `link` | 链接 | 应用、群机器人（本系统格式） | `[链接] 标题` |
| `card` | 卡片 | 应用、群机器人（本系统格式） | `[卡片] 标题` |
| `chat_record` | 聊天记录（合并转发） | 用户经转发接口，由服务端组装写入（不走 `msg.send`） | `[聊天记录] 标题` |
| `system` | 系统事件 | 只由服务端生成 | 见「system」 |

用户通过 `msg.send` 只能发 `text`、`image`、`file`、`sticker`；发其他类型返回 `invalid_request`。多选转发、合并转发和转发 AI 回答用 [http/convs.md](http/convs.md#post-apiv1convsconv_idforward) 的转发接口，由服务端按消息 ID 组装内容，防止伪造他人发言。

### text

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `text` | string | 是 | 正文，按纯文本显示，最多 5000 字；表情是 Unicode 字符 |
| `mentions` | number[] | 否 | 被 @ 的用户 ID；只能 @ 本会话在会话中的成员 |
| `mention_all` | boolean | 否 | @所有人；只有群主和群管理员能用，否则返回 `forbidden` |
| `mention_apps` | number[] | 否 | 被 @ 的应用 ID；V1 只能 @ AI 助手，群里 @AI 助手靠这个字段触发，见 [http/ai.md](http/ai.md)。@ 别的应用返回 `invalid_request`（`fields["content.mention_apps"]` 为 `not_found`），不是群聊为 `not_group`；降级消息里不能带，见 [offline.md](offline.md) |
| `quote` | object | 否 | 引用回复，见「引用」 |

```json
{"text": "@王强 降级模式那部分你帮忙看一下，重点是群聊补传。", "mentions": [9]}
```

- `text` 里的“@姓名”只是显示文字；被 @ 的人以 `mentions` 为准，客户端据此显示“[有人@我]”并提醒。
- 开启免打扰的会话，@我的消息和 @所有人仍然提醒（原型 GroupSettings）。
- **群机器人 @ 人**：群机器人发的文字可以带 `mentions`，由服务端把请求里的手机号、工号换算成用户 ID（[hooks.md](hooks.md)）：只保留当时在群里的人，其他忽略；一条最多 20 人；不支持 @所有人，`mention_all` 不会出现。被 @ 的人和用户发的 @ 一样记 `mention_seq`、照常提醒。应用经开放接口发的文字不能 @ 人（[open.md](open.md)）。
- **网址**：正文里以 `http://`、`https://` 开头的网址，客户端显示为可点击的链接，其余仍按纯文本显示；打开方式见「应用内打开的链接」。

### image

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `file` | object | 是 | 图片文件，见「文件引用」 |
| `width`、`height` | number | 是 | 原图像素尺寸，由发送端填写，用于加载前占位 |
| `quote` | object | 否 | 引用回复 |

- 缩略图（最长边 400 像素）和原图都按文件 ID 获取，见 [http/files.md](http/files.md)。
- 支持的图片格式：JPG、PNG、GIF、WebP、BMP；其他格式按 `file` 发送。不是支持的图片时 `msg.send` 返回 `invalid_request`，`fields` 为 `{"content.file.id": "not_image"}`。

### file

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `file` | object | 是 | 文件，见「文件引用」 |
| `quote` | object | 否 | 引用回复 |

### sticker

图片表情（自定义表情包）。用户从自己的收藏表情里选一个发出。

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `file` | object | 是 | 表情图片，见「文件引用」。发送时填本人收藏表情的 `file.id`（[http/stickers.md](http/stickers.md)），或收到的表情消息里的 `file.id`（转发表情） |
| `width`、`height` | number | 是 | 图片像素尺寸，用于加载前占位。发送时填收藏表情里的；服务端按图片自己的改写，都不超过 2048，超过的发不出去（`content.file.id` 为 `too_large_dimensions`） |

```json
{"file": {"id": 90211, "name": "收到.gif", "size": 48213, "mime": "image/gif"}, "width": 240, "height": 240}
```

- 不能带引用回复。
- 服务端校验发送者能访问这个文件、是 GIF、PNG、JPG 或 WebP 图片、大小不超过收藏表情的上限（[http/stickers.md](http/stickers.md)），然后为本会话新建一条聊天文件记录（`purpose` 为 `chat`；收藏表情本身的图片是 `sticker`，见 [http/files.md](http/files.md)；同一份内容不重复存储），入库后的 `file.id` 以 `msg.send` 的响应为准。不合格时返回 `invalid_request`：不是这几种图片，`fields` 为 `{"content.file.id": "not_image"}`；超过上限为 `{"content.file.id": "too_large"}`。
- 客户端按原图显示（动图照常播放），不显示文件名；点表情可以“添加到表情”，调 [http/stickers.md](http/stickers.md) 的添加接口。
- 用户的 Unicode 表情仍然写在 `text` 里，不是 `sticker`。

### markdown

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | string | 否 | 会话列表和通知里显示的摘要标题 |
| `text` | string | 是 | Markdown 正文 |

- 客户端只按下表的写法显示，各端范围相同；`title` 只用作摘要，不显示在气泡里。不认的写法（表格、图片、HTML 标签、删除线、脚注等）按原文字显示，不报错。
- 客户端逐个建界面元素，不把正文当 HTML 插入页面；脚本、事件属性、`javascript:` 等地址都只是文字。

| 写法 | 说明 |
| --- | --- |
| 标题 | 行首 1 到 6 个 `#`，后面要有空格 |
| 粗体、斜体 | `**粗**`、`__粗__`、`*斜*`、`_斜_`。`**`、`*` 挨着中文和标点也算；`_`、`__` 外侧紧挨着字母、数字或汉字时不算（如 `user_id`、`报表_2026_终稿`），中文里加粗请用 `**`。`*` 后面是 `. / ) , ; : = ? & \| \ -` 时当成文件名、路径里的星号，不算开头（如 `a*.log`、`count(*)`）；`**` 只有前面紧挨着字母、数字、`_` 或 `/` 时才这样（如 `src/**/*.ts`）。放在粗体里的 `*` 也一样（`**清理 a*.log**`）；粗体里的 `**` 只有前后都是 `/` 时才当成路径（`**勿删 src/**/*.ts**`），其他位置的要写成 `\*\*` 或放进行内代码 |
| 引用 | 行首 `>`，可以嵌套；里面能用别的写法。下一行不带 `>` 时引用就结束 |
| 列表 | `-`、`*`、`+` 或 `1.`、`1)` 后面要有空格；缩进 2 格以上是下一级 |
| 代码 | 行内用反引号；代码块用三个以上的反引号或 `~`，没写结束的一直到末尾。代码块不按语言着色。开头那一行 ` ``` ` 后面像语言名的（字母开头，只含字母、数字和 `_ + # . -`，后面可以有 `{…}`、`名=值`；或 `{.sh}`、`{1,3}` 这样的属性）不显示；不像的（如 ` ```ERROR 1045: … `、` ```{"level":"error"} `）是代码的第一行，这时某一行末尾的 ` ``` ` 也算结束 |
| 链接 | `[文字](地址)`、`<地址>` 和直接写的网址；只允许 `http`、`https` 的完整地址，其他的按原文字显示。直接写的网址遇到空白、引号、`*`、`\|`、方括号和中文标点就结束，末尾的标点、多出来的 `)`、用来配对的 `_` 不算在内。鼠标停在链接上显示实际地址。打开方式见「应用内打开的链接」 |
| 分隔线 | 单独一行三个以上的 `-`、`*` 或 `_` |
| 换行 | 正文里的换行就是换行（不需要行末两个空格），空行分段 |
| 转义 | 标点前加 `\` 时按普通文字显示；网址里也一样，不管是能点的链接（`[文档](https://a.example.com/user\_guide)`、`<https://a.example.com/user\_guide>`、直接写的 `https://a.example.com/user\_guide`，显示和打开的都是 `user_guide`），还是不合法、显示成文字的（`https://\*.example.com`）。能点的网址里要有 `*` 时用 `[文字](地址)` 或 `<地址>`：直接写的遇到 `*` 就结束，写成 `\*` 也一样。`[文字](地址)` 的地址里，`\(`、`\)` 是普通的括号，不算地址的结尾 |

- 引用和列表最多一共嵌套 8 层，更深的按文字显示。AI 的回答边收边显示时（`ai.delta`）也用这套规则，没写完的粗体、链接先按原文字显示。

### link

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | string | 是 | 标题 |
| `desc` | string | 否 | 描述 |
| `url` | string | 是 | 点击后打开的地址，只允许 `http`、`https`；打开方式见「应用内打开的链接」 |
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
- 按钮的打开方式见「应用内打开的链接」。公告的会话通知就是内置应用“公告助手”在每个接收人与它的 `app` 会话里发的卡片，“查看全文”按钮指向本服务器的 `/notices/{id}`，撤回公告时卡片一并撤回（[http/notices.md](http/notices.md)）。
- 发出卡片的应用可以更新卡片内容（例如把“审批中”改成“已通过”），更新方式和推送见 [open.md](open.md)；同步时返回最新内容。

### chat\_record

聊天记录：用户多选消息后“合并转发”，由服务端按消息 ID 从原会话组装，写成一条消息（[http/convs.md](http/convs.md#post-apiv1convsconv_idforward)）。客户端不能用 `msg.send` 发。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `title` | string | 标题，由服务端生成：群聊为“<群名>的聊天记录”（转发人已离开的群用离开时的群名），单聊为“<本人>和<对方>的聊天记录”，文件传输助手为“<本人>的聊天记录”，应用会话为“<应用名称>的聊天记录”；最多 64 字，超出截断 |
| `items` | object[] | 被转发的消息，按原来的显示顺序，最多 100 条，整条消息编码后不超过 256 KB（见「大小上限」）；嵌在另一条聊天记录的条目里时不出现 |

`items` 的每一项是转发时的快照：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `sender_kind` | string | 原消息的发送者类型：`user`、`app`、`robot` |
| `sender_name` | string | 转发时原发送者的姓名；应用、机器人为名称 |
| `kind` | string | 原消息的类型：`text`、`image`、`file`、`sticker`、`markdown`、`link`、`card`、`chat_record` |
| `content` | object | 原消息的内容，按下面的规则处理 |
| `sent_at` | string | 原消息的发送时间：HLC 的时间部分，在线消息与 `created_at` 相同 |
| `ai` | object | 原消息是 AI 回答时复制它的 `ai`，保留出处，`forwarded` 为 true、去掉 `reply_to`；没有时不出现 |

内容的处理：

| 原消息 | 条目里的 `content` |
| --- | --- |
| `text` | 只保留 `text`；`mentions`、`mention_all`、`mention_apps`、`quote` 去掉，不再提醒任何人 |
| `image`、`file`、`sticker` | 照原内容，引用回复去掉；文件由服务端为目标会话新建聊天文件记录（`purpose` 为 `chat`），`file.id` 是新记录的 ID，目标会话的成员能下载 |
| `link` | 照原内容；配图同上新建文件记录 |
| `markdown`、`card` | 照原内容；卡片取转发时的最新内容，之后应用再更新卡片，聊天记录里的不变 |
| `chat_record` | 只保留 `title`，不带 `items`；客户端只显示标题，不能再点开 |

- 不能转发 `system` 消息、已撤回的消息和文件还没补传的降级消息（[http/convs.md](http/convs.md#post-apiv1convsconv_idforward)）。
- 客户端在消息气泡里显示标题和前几条的“姓名：摘要”，点开后按顺序显示全部条目；条目的姓名用 `sender_name`，不按通讯录重新取。
- 条目里的 AI 回答照常显示“由 AI 生成，仅供参考”和出处；收到的人点出处时按自己的文件权限判断，没有权限的打不开（[http/ai.md](http/ai.md)）。
- 搜索按标题和各条目的文字建索引（[http/search.md](http/search.md)）。

```json
{
  "title": "信息技术部的聊天记录",
  "items": [
    {"sender_kind": "user", "sender_name": "李娜", "kind": "text", "content": {"text": "明天上午十点评审，地点三楼 301，记得带电脑。"}, "sent_at": "2027-01-11T02:42:12.345Z"},
    {"sender_kind": "user", "sender_name": "张伟", "kind": "file", "content": {"file": {"id": 87301, "name": "V1 技术设计.docx", "size": 2516582, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"}}, "sent_at": "2027-01-11T02:02:40.120Z"}
  ]
}
```

### system

系统事件由服务端在会话里生成，和普通消息一样占用序号，离线终端通过正常同步得知。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `event` | string | 事件类型，见下表 |
| `actor_kind` | string | 操作人类型：`user` 或 `app`，缺省为 `user`；只有应用撤回自己的消息时为 `app` |
| `actor_id` | number | 操作人 ID：用户 ID，`actor_kind` 为 `app` 时为应用 ID；为 0 表示系统自动操作（原群主停用后的自动转让、部门群随组织变化的自动调整） |
| `user_ids` | number[] | 被操作的成员；`group_created` 时为初始成员，不含建群人 |
| `msg_id`、`msg_sender_id` | string、number | 被撤回的消息及其发送者 |
| `msg_sender_kind` | string | 被撤回消息的发送者类型：`user`、`app`、`robot`，同消息的 `sender_kind`，缺省为 `user`；群主、群管理员撤回应用、群机器人或 AI 助手的消息时据此区分 `msg_sender_id` 是哪种 ID |
| `name` | string | 新群名 |
| `text` | string | 新群公告 |
| `mute_all` | boolean | 全员禁言的新状态：开启时为 true，关闭时不出现 |

| event | 触发 | 用到的字段 | 显示示例 |
| --- | --- | --- | --- |
| `recall` | 撤回消息 | `actor_kind`、`actor_id`、`msg_id`、`msg_sender_id`、`msg_sender_kind` | 李娜撤回了一条消息；李娜（群管理员）撤回了刘洋的一条消息；你撤回了一条消息；运维监控撤回了一条消息 |
| `group_created` | 建群；部门群建立时 `actor_id` 为 0 | `actor_id`、`user_ids` | 王强创建了群聊；部门群已建立 |
| `members_added` | 加人；部门群有人调入或启用时 `actor_id` 为 0 | `actor_id`、`user_ids` | 王强邀请张伟、陈晨加入了群聊；张伟加入了部门群 |
| `member_removed` | 移出成员；部门群有人调出或停用时 `actor_id` 为 0 | `actor_id`、`user_ids` | 王强将刘洋移出了群聊；刘洋已不在本部门，已离开部门群 |
| `member_left` | 退群 | `actor_id` | 刘洋退出了群聊 |
| `group_renamed` | 改群名；部门改名时 `actor_id` 为 0 | `actor_id`、`name` | 王强将群名改为“信息技术部”；部门已改名，群名改为“信息技术部” |
| `group_notice` | 改群公告 | `actor_id`、`text` | 王强修改了群公告 |
| `group_mute_all` | 开启或关闭全员禁言 | `actor_id`、`mute_all` | 李娜开启了全员禁言，只有群主和群管理员可以发言；李娜关闭了全员禁言 |
| `owner_transferred` | 转让群主；原群主账号停用后系统自动转让时 `actor_id` 为 0 | `actor_id`、`user_ids`（新群主） | 王强将群主转让给李娜；原群主账号已停用，群主已转给李娜 |
| `admins_added` | 设群管理员；部门群随部门管理员任命变化时 `actor_id` 为 0 | `actor_id`、`user_ids` | 王强将张伟设为群管理员；张伟成为部门管理员，已设为群管理员 |
| `admins_removed` | 取消群管理员；部门群同上 | `actor_id`、`user_ids` | 王强取消了张伟的群管理员；张伟不再是部门管理员，已取消群管理员 |
| `group_dissolved` | 解散群；部门删除后部门群解散时 `actor_id` 为 0 | `actor_id` | 群主已解散该群；部门已删除，部门群已解散 |

- `recall` 不单独显示成一行：客户端收到后把 `msg_id` 对应的原消息换成撤回提示，并删除本地缓存的原内容（`content` 连同 `ai`）；本人撤回的文字消息可“重新编辑”（原型 ChatActions），原文只在本机内存里保留，不从服务端取。
- 其他事件显示为居中的提示行，全部显示；姓名按 ID 从通讯录取，取不到时显示“某同事”。
- `user_ids` 可能有上千个（例如导入人员后的全单位部门群），各端按同样的规则写，会话列表的摘要也一样：
  - 本人在其中时写“你”，放在最前。
  - 不超过 10 人全部列出；超过 10 人只列前 3 个（“你”算一个），写成“张伟、李娜、王强等 1000 人加入了部门群”。
  - 一次有 2 人以上查不到姓名时，只列查得到的，后面写总人数：“张伟等 5 人”；一个都查不到时只写“1000 人”，只查得到本人时写“你和另外 999 人”。不连写“某同事”。
- AI 助手的“新对话”是新建一个 AI 对话（[http/ai.md](http/ai.md)），不在会话里写分隔事件。

## 应用内打开的链接

下面这些本服务器的地址，客户端在应用内打开对应的页面，不交给系统浏览器：

| 地址 | 打开什么 | 权限 |
| --- | --- | --- |
| `https://<服务器>/notices/{id}` | 公告详情 | 按 [http/notices.md](http/notices.md) 的公告详情接口判断 |
| `https://<服务器>/spaces/{space_id}/entries/{entry_id}` | 文件库里的文件或文件夹（文件库的“复制链接”，即目录项详情的 `link` 字段） | 按 [http/spaces.md](http/spaces.md) 的空间权限判断：调 `GET /api/v1/spaces/{space_id}/entries/{entry_id}` |

- 适用于卡片按钮、`link` 消息、Markdown 里的链接和文字消息里的网址。AI 写的内容里只有上表的地址能点，别的只显示文字和完整地址（[http/ai.md](http/ai.md)）。
- 只认本服务器：地址的主机名和端口与客户端连接的服务器相同，路径完全符合上表。其他地址仍用系统浏览器打开（手机端用系统浏览器或 App 内浏览页）。
- 打开时调对应的接口，按本人的权限判断；没有权限或已删除时提示“无权访问或内容已删除”，不显示任何内容。不做匿名链接，也不做给外部人员的链接。

## 文件引用

`image`、`file`、`sticker`、`link` 里的文件引用：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 文件 ID，取自上传完成的结果，见 [http/files.md](http/files.md) |
| `name` | string | 文件名 |
| `size` | number | 字节数 |
| `mime` | string | MIME 类型 |

- 发送时只需填 `id`；服务端按文件记录补全 `name`、`size`、`mime`，客户端填的值被忽略。
- 发送者必须能访问该文件：自己上传的、或自己有权下载的（例如转发别人发的文件）；否则返回 `not_found`。
- 服务端可能为这条消息新建文件记录（例如转发、发表情、从文件库发到会话，同一份文件内容不重复存储），所以入库后的 `id` 可能和发送时填的不同；客户端以 `msg.send` 的响应和 `msg.push` 里的 `id` 为准，见 [http/files.md](http/files.md)「在消息里使用文件」。
- `id` 为 0 表示降级期间发送的文件还没补传，客户端显示“文件未上传”，见 [offline.md](offline.md)。

## 引用

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `msg_id` | string | 被引用消息的 ID，必须在同一会话里，且发送者能看到 |
| `seq` | number | 被引用消息的序号，客户端据此跳转 |
| `sender_kind`、`sender_id` | string、number | 被引用消息的发送者 |
| `kind` | string | 被引用消息的类型 |
| `summary` | string | 摘要：文字取前 50 字；其余类型同「消息类型」表里的会话列表摘要，例如“[图片]”“[文件] 文件名”“[表情]” |
| `expired` | boolean | 被引用的消息过了保留期、已经删掉。只由服务端填，为 `false` 时不出现 |

- 发送时只需填 `msg_id`；其余字段由服务端从原消息补全，防止伪造引用内容。
- 被引用的消息已撤回时，服务端返回的 `summary` 为空，客户端显示“该消息已撤回”。推送、补拉、历史、按 ID 取和搜索结果都一样，其余字段照常返回。
- 被引用的消息过了保留期、已经删掉时，`summary` 也为空，`expired` 为 `true`，客户端显示“原消息已过保留期”。分不出它以前有没有撤回过，撤回过又到期的也可能这样写。
- 已经发到客户端的引用不会再推一次：收到 `recall` 事件时，客户端把本机里引用了 `msg_id` 的 `summary` 也清掉。

## 撤回后的消息

```json
{"conv_id": 1024, "seq": 351, "id": "0193f2c4-…", "sender_kind": "user", "sender_id": 21, "kind": "text",
 "hlc": "117942505439232001", "created_at": "2027-01-11T02:40:12.345Z", "origin": "online",
 "recalled": {"by": 21, "at": "2027-01-11T02:41:03.120Z"}}
```

- 已撤回的消息不再返回 `content` 和 `ai`（出处里有文件的摘录），客户端本地缓存的也一起清掉；原文按保留期存档在服务端，没有人能查询，任何接口都不再返回；唯一的例外是发送者用同一个 `id` 重发 `msg.send`，得到的是第一次的结果，带着原文；它引用的消息后来撤回了，摘要也还是第一次的（[ws.md](ws.md#msgsend)）。
- 已撤回的文件、图片、表情不能再下载。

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

## 大小上限

- 一条消息编码后（`kind`、`content`、`ai` 的 JSON）不超过 256 KB。聊天记录在合并转发时检查，超过的拒绝（[http/convs.md](http/convs.md#post-apiv1convsconv_idforward)）。
- 其他类型按字数、个数限制，到不了这个数：文字、Markdown 5000 字（最多约 30 KB），卡片 20 个字段、3 个按钮（最多约 110 KB），AI 助手的回答 30000 字（最多约 180 KB，[http/ai.md](http/ai.md)）。以后新增消息类型或放宽上限时要一起核对。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **文字长度上限**：`text` 正文最多 5000 字（技术设计没有规定；一条 5000 字的消息远小于 [ws.md](ws.md) 的单帧上限）。
- **系统提示行**：成员、群资料、全员禁言变化的提示行全部显示（原型只画了撤回提示，先全部显示，试点后按反馈收敛）。
- **聊天记录的大小**：一条聊天记录最多 100 条、标题最多 64 字（与多选转发的上限一致），编码后最多 256 KB（一页消息、一次推送都按这个数估算；100 条各 5000 字的消息要分几次转发）。
- **群机器人一条最多 @ 20 人**（防止机器人用 @ 刷屏）。
