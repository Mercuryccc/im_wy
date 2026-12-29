# 搜索接口（/api/v1/search）

**状态**：已实现：`GET /api/v1/search/messages`、`GET /api/v1/search/files` 和 `GET /api/v1/search/notices` 都有了真实实现，见「实现说明」；接口桩的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「即时通讯 · 服务端搜索」（公告和 Office 正文的索引由「公告与文件库 · 公告、文件库与 Office 预览」接入），使用方 C 的「即时通讯 · 搜索界面」「公告与文件库 · 公告、文件库与预览界面」（搜索这个空间），B 的「即时通讯 · 聊天、同步与本地库」。

- 依据：技术设计「全文搜索」（检索分工、索引与一致性、消息检索、性能与限制），需求「即时通讯」（历史与搜索）「性能与容量」，原型 Search、Files。
- 结构定义在 `server/internal/protocol/search.go`。
- 本文的规则已经确认；可调的默认值见文末。

## 搜索分工

| 对象 | 在哪里搜 | 接口 |
| --- | --- | --- |
| 联系人 | 客户端本地：姓名、全拼、拼音首字母、工号 | 不经服务端；通讯录和拼音见 [org.md](org.md) |
| 群 | 客户端本地：自己加入的群的群名 | 不经服务端 |
| 消息 | 服务端 Elasticsearch | `GET /api/v1/search/messages` |
| 文件（文件名和正文） | 服务端 Elasticsearch；聊天文件和文件库文件分开 | `GET /api/v1/search/files` |
| 公告 | 服务端 Elasticsearch | `GET /api/v1/search/notices` |
| 本地历史 | 桌面端本地加密库，降级时也可用 | 不经服务端，见 C 的「即时通讯 · 本地加密库、登录态与本地搜索」 |
| 后台按人筛选的人员检索 | 服务端人员索引 | [admin.md](admin.md) |
| 知识库问答的检索 | 服务端知识库索引 | [ai.md](ai.md) |

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/search/messages` | 搜消息：全局搜索或会话内搜索 | 登录用户 | 不写 |
| `GET /api/v1/search/files` | 搜文件名和文件正文；`scope` 区分聊天文件和文件库文件 | 登录用户 | 不写 |
| `GET /api/v1/search/notices` | 搜公告标题和正文 | 登录用户 | 不写 |

- 全局搜索（原型 Search，Ctrl K）：客户端在本地搜联系人和群，同时并发调用消息、聊天文件（`scope=chat`）、文件库文件（`scope=space`）、公告四个查询，用各自的 `total` 显示分类数量。
- 会话内搜索：消息接口带 `conv_id`。
- 文件库页的“搜索这个空间”：文件接口带 `scope=space&space_id=…`；“搜索全部空间”不带 `space_id`。

## 通用规则

### 关键词

- 参数 `q`：去掉首尾空白后 1–100 个字。
- 关键词一律按普通文字匹配，不当作查询语法：服务端只用 `match` 一类的查询，不用 `query_string`；`AND`、`OR`、`NOT`、`*`、`?`、`"`、`:`、`(`、`)`、`[`、`]`、`{`、`}`、`~`、`^`、`\`、`/` 等都按字面处理，不会报语法错误。
- 用空格分开的多个词要求都出现（`operator: and`）。
- 中文按 IK 分词，另有一元加二元的 ngram 子字段，单字、人名、项目代号等词典里没有的词也能搜到（只用二元时单字大多搜不到，实测 27.3%；一元加二元是 100%）。
- 新消息、新文件约 5 秒内可搜到（异步建索引）；文件正文要等正文抽取完成后才能搜到，在此之前只按文件名匹配。已经能按正文搜到的文件库文件改名、移动后，也要等正文重新写进索引（平时几秒，正文排队时更久），在此之前只按新的文件名匹配。

### 筛选、排序与翻页

- `from`、`to`：时间范围，RFC 3339；`from` 含、`to` 不含。原型里的“最近 30 天”“最近 7 天”“今天”由客户端换算成时间范围。
- `sort`：`time`（默认，按时间从近到远）或 `relevance`（按相关度，同分按时间）。
- `limit`：默认 50，最大 50。
- `cursor`：上一页响应里的 `next_cursor`（内部是 Elasticsearch 的 `search_after`），不透明字符串，客户端原样回传。换了 `q`、筛选条件或排序要从首页重新开始，否则返回 `invalid_request`。
- `next_cursor` 为空或缺省表示没有下一页。
- `total`：命中总数。超过 10000 时 `total` 为 10000、`total_capped` 为 true，客户端显示“10000+”。
- 一页结果返回前，服务端回 MySQL 复核成员身份、撤回状态和保留期，复核不通过的不返回；所以一页可能少于 `limit` 条，`total` 也是近似值。

### 命中片段与高亮

- 片段里命中的文字用 U+E000 开头、U+E001 结尾标出（Go 常量 `SearchHighlightStart`、`SearchHighlightEnd`；JSON 里写作 ``、``）。
- 片段的其余部分是纯文本：客户端按纯文本显示，只把两个标记之间的文字加高亮样式；不要当 HTML 解析。
- 建索引时去掉原文里本来就有的 U+E000、U+E001，避免冲突。
- 消息片段最长约 100 字，围绕第一个命中；文件正文、公告正文最多给 2 个片段。
- 按字数截的片段（退回 MySQL、Elasticsearch 没给高亮时），前面、后面截掉了的加“…”；Elasticsearch 自己给的按句子断开，不加。

### 超时与搜索服务不可用

| 情况 | 返回 | 客户端显示 |
| --- | --- | --- |
| 查询 2 秒内没完成 | 422 `search_too_broad`，`details.suggest` 列出可以加的筛选 | 结果过多，请缩小范围（并提示按会话、发送人或时间筛选） |
| Elasticsearch 不可用，会话内消息搜索（带 `conv_id`） | 200，退回 MySQL 的结果，`degraded` 为 true | 结果照常显示，另提示只搜了这个会话最近 1 万条消息 |
| Elasticsearch 不可用，其他搜索 | 503 `unavailable` | 搜索服务暂不可用 |

- 搜索不可用时收发消息不受影响；桌面端的本地搜索照常可用。

### 权限

| 对象 | 能搜到什么 |
| --- | --- |
| 消息 | 本人当前所在会话里、序号大于本人 `joined_seq` 的消息；不含已撤回、已过保留期和 `system` 消息；退群、被移出、群解散后搜不到该会话；从列表移除的会话照常能搜到 |
| 聊天文件 | 同消息，按文件所在的消息判断 |
| 文件库文件 | 本人有查看权限的空间（部门空间、群空间、本人的个人空间）里的文件，加上别人共享给本人的文件夹里的文件（[spaces.md](spaces.md)）；只搜每个文件的最新版本，不含回收站里的 |
| 公告 | 本人在接收范围内或本人发布的、没有撤回的公告；草稿不进索引 |

- 查询时带上本人所在会话的 `conv_id` 列表，中途入群的会话附加 `seq > joined_seq`；文件按会话成员或空间权限过滤（共享文件夹按共享名单，含其下级目录），公告按接收人过滤（技术设计「性能与限制」）。
- 文件库只索引每个文件的最新版本：上传新版本、恢复旧版本后，索引里换成新的最新版本，旧版本搜不到（历史版本在文件详情里看）。
- 系统管理员、部门管理员在这里没有额外权限，只能搜到自己作为普通用户能看到的内容；没有任何人能检索他人的聊天记录。

### 频率限制

每人每秒最多 5 次，三个接口合计。超过时返回 429 `rate_limited`。

## GET /api/v1/search/messages

搜消息。谁能调：登录用户。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `q` | string | 是 | 关键词 |
| `conv_id` | number | 否 | 只搜这个会话（会话内搜索）；不是该会话成员返回 `not_member` |
| `sender_id` | number | 否 | 发送人的用户 ID |
| `from` | string | 否 | 起始时间（含） |
| `to` | string | 否 | 截止时间（不含） |
| `sort` | string | 否 | `time`（默认）或 `relevance` |
| `limit` | number | 否 | 默认 50，最大 50 |
| `cursor` | string | 否 | 翻页游标 |

- 搜索的是消息的检索文本（`content_text`）：文字正文、文件名、Markdown 正文、链接和卡片的标题、聊天记录的标题和各条目的文字等，由「即时通讯 · 网关、会话与消息写入」按消息类型确定；表情（`sticker`）没有检索文本。
- 时间筛选和排序都按消息的 `created_at`。降级补传的消息 `created_at` 是补传入库的时间，所以会排在比实际发生时间更晚的位置；客户端点开后按 HLC 定位到聊天里的实际位置。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 命中的消息，见下 |
| `next_cursor` | string | 下一页游标 |
| `total` | number | 命中总数 |
| `total_capped` | boolean | `total` 达到上限 10000 |
| `degraded` | boolean | true 表示 Elasticsearch 不可用，本页是退回 MySQL 的结果 |
| `scanned` | number | `degraded` 时扫描的消息条数（最多 10000）；不是 `degraded` 时缺省 |

`items` 的每一项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `message` | object | 消息，结构见 [messages.md](../messages.md)；点击后按 `conv_id` 和 `seq` 定位到聊天。`text` 的 `content` 是完整的，别的类型只带摘要：和会话的 `last_msg` 一样，聊天记录、卡片、链接只有标题，Markdown 只有前 200 字（[convs.md](convs.md#会话对象)）。不能当作消息存下来，也不能显示在会话里 |
| `highlight` | string | 命中片段，带高亮标记 |

- 会话名、发送人姓名由客户端按会话列表和通讯录显示（原型 Search：“信息技术部 李娜 今天 10:42”）。
- 原型里“命中消息前后的聊天”“定位到聊天”按 `conv_id`、`seq` 取前后的消息，接口见 [convs.md](convs.md) 和 [../ws.md](../ws.md) 的 `sync.msgs`。
- 原型里“这个会话里的其他结果”：再带 `conv_id` 查一次。

### 退回 MySQL（会话内搜索）

Elasticsearch 不可用且请求带 `conv_id` 时：

- 取该会话最近 1 万条消息（按序号从大到小，且序号大于本人的 `joined_seq`），在 `content_text` 上逐行做不区分大小写的包含匹配；空格分开的多个词要求都包含。
- 支持 `sender_id`、`from`、`to`；只按时间倒序，`sort=relevance` 被忽略。
- 高亮片段由服务端按字面匹配生成，格式不变。
- `total` 是这 1 万条里的命中数，`degraded` 为 true，`scanned` 为实际扫描的条数。
- 翻页照常用 `cursor`。Elasticsearch 已经恢复时，这样的游标返回 `invalid_request`（`fields.cursor` 为 `invalid`），客户端从首页重新搜。
- 每人同时最多扫描一次，全部人合计最多 4 次；满了先等最多 2 秒，还没轮到返回 `rate_limited`。一次扫描最多 5 秒，没扫完返回 `search_too_broad`。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | `q` 为空或超长、时间格式不对、`cursor` 与条件不符，或 Elasticsearch 恢复后还用退回 MySQL 时的游标 | `fields` |
| `not_member` | 403 | `conv_id` 不是本人所在的会话 | — |
| `search_too_broad` | 422 | 结果过多，请缩小范围 | `suggest`：如 `["conv_id", "sender_id", "time"]` |
| `unavailable` | 503 | 搜索服务暂不可用（全局搜索时） | — |
| `rate_limited` | 429 | 搜索过于频繁，或退回 MySQL 的扫描已满 | `retry_after`：秒（扫描已满时） |

示例：

```http
GET /api/v1/search/messages?q=评审&from=2026-12-12T16:00:00.000Z
Authorization: Bearer at_…
```

```json
{
  "items": [
    {
      "message": {"conv_id": 1024, "seq": 356, "id": "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60", "sender_kind": "user", "sender_id": 21,
                  "kind": "text", "content": {"text": "明天上午十点评审，地点三楼 301，记得带电脑。"},
                  "hlc": "117942505439232002", "created_at": "2027-01-11T02:42:12.345Z", "origin": "online"},
      "highlight": "明天上午十点评审，地点三楼 301，记得带电脑。"
    }
  ],
  "next_cursor": "c2E6MTczNjU2MzMzMjM0NTowMTkzZjJjNA",
  "total": 6
}
```

```json
{"err": {"code": "search_too_broad", "msg": "结果过多，请缩小范围", "details": {"suggest": ["conv_id", "sender_id", "time"]}}}
```

## GET /api/v1/search/files

搜文件名和文件正文（每个文件最多取前 1 MB 文字）。谁能调：登录用户。

聊天文件和文件库文件分开展示（技术设计「检索分工」），用 `scope` 分两次查。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `q` | string | 是 | 关键词 |
| `scope` | string | 是 | `chat` 聊天文件，`space` 文件库文件 |
| `conv_id` | number | 否 | `scope=chat` 时只搜这个会话 |
| `space_id` | number | 否 | `scope=space` 时只搜这个空间；是别人的个人空间时只搜其中共享给本人的文件夹 |
| `sender_id` | number | 否 | `scope=chat` 时的发送人用户 ID |
| `from`、`to` | string | 否 | 时间范围：聊天文件按消息时间，文件库文件按最后修改时间 |
| `sort` | string | 否 | `time`（默认）或 `relevance` |
| `limit` | number | 否 | 默认 50，最大 50 |
| `cursor` | string | 否 | 翻页游标 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 命中的文件，见下 |
| `next_cursor` | string | 下一页游标 |
| `total` | number | 命中总数 |
| `total_capped` | boolean | `total` 达到上限 10000 |

`items` 的每一项：

| 字段 | 类型 | 适用 | 说明 |
| --- | --- | --- | --- |
| `file` | object | 都有 | 文件引用：`id`、`name`、`size`、`mime`（[messages.md](../messages.md)「文件引用」）；“预览”“下载”按 `file.id` 调 [files.md](files.md) |
| `name_highlight` | string | 都有 | 文件名，命中处带标记；没命中文件名时为原文件名 |
| `content_highlights` | string[] | 都有 | 正文里的命中片段，最多 2 个；只命中文件名时为空 |
| `conv_id` | number | chat | 所在会话 |
| `msg_id` | string | chat | 所在消息的 ID |
| `seq` | number | chat | 所在消息的序号，用于定位到聊天 |
| `sender_kind`、`sender_id` | string、number | chat | 发送者 |
| `sent_at` | string | chat | 消息时间 |
| `space_id` | number | space | 所在空间 |
| `entry_id` | number | space | 目录项 ID，见 [spaces.md](spaces.md) |
| `path` | string | space | 所在目录的路径，如 `技术方案/评审`；在根目录时为空 |
| `modified_by` | number | space | 最后修改人的用户 ID |
| `modified_at` | string | space | 最后修改时间 |

- 同一内容出现在多个会话或空间时分别列出（各自是一条文件记录）。
- 公告附件不在文件搜索范围内，通过公告搜索找到公告后查看。
- 聊天记录条目里的文件和表情图片不进文件搜索。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 缺少 `scope`，或参数与 `scope` 不匹配 | `fields` |
| `not_member` | 403 | `conv_id` 不是本人所在的会话 | — |
| `not_found` | 404 | `space_id` 不存在或无权查看 | — |
| `search_too_broad` | 422 | 结果过多，请缩小范围 | `suggest` |
| `unavailable` | 503 | 搜索服务暂不可用；文件搜索没有 MySQL 退路 | — |
| `rate_limited` | 429 | 搜索过于频繁 | — |

示例（原型 Search 的“文件”分类）：

```json
{
  "items": [
    {
      "file": {"id": 87120, "name": "V1 技术设计评审意见.docx", "size": 184320, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
      "name_highlight": "V1 技术设计评审意见.docx",
      "content_highlights": ["降级模式那部分的评审意见：补传要先传文件再传消息。"],
      "conv_id": 1024, "msg_id": "0193e1a0-5b2c-7d3e-8f40-1a2b3c4d5e6f", "seq": 298,
      "sender_kind": "user", "sender_id": 17, "sent_at": "2026-12-12T06:15:40.000Z"
    }
  ],
  "total": 2
}
```

## GET /api/v1/search/notices

搜公告的标题和正文。谁能调：登录用户。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `q` | string | 是 | 关键词 |
| `from`、`to` | string | 否 | 发布时间范围 |
| `sort` | string | 否 | `time`（默认）或 `relevance` |
| `limit` | number | 否 | 默认 50，最大 50 |
| `cursor` | string | 否 | 翻页游标 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 命中的公告，见下 |
| `next_cursor` | string | 下一页游标 |
| `total` | number | 命中总数 |
| `total_capped` | boolean | `total` 达到上限 10000 |

`items` 的每一项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `notice_id` | number | 公告 ID；点开后用 [notices.md](notices.md) 的公告详情接口 |
| `title` | string | 原标题 |
| `title_highlight` | string | 标题，命中处带标记 |
| `body_highlights` | string[] | 正文（去掉格式后的纯文本）里的命中片段，最多 2 个 |
| `publisher_id` | number | 发布人的用户 ID |
| `published_at` | string | 发布时间 |
| `important` | boolean | 是否重要公告 |

错误：`invalid_request`（400）、`search_too_broad`（422）、`unavailable`（503，公告搜索没有 MySQL 退路）、`rate_limited`（429）。

```json
{
  "items": [
    {"notice_id": 312, "title": "元旦假期安排", "title_highlight": "元旦假期安排",
     "body_highlights": ["元旦放假 1 天，1 月 1 日（周五）休息。"],
     "publisher_id": 5, "published_at": "2026-12-28T01:00:00.000Z", "important": true}
  ],
  "total": 1
}
```

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **关键词长度**：去掉首尾空白后 1–100 个字（技术设计和需求没有规定，100 字足够一句话）。
- **命中总数上限**：精确统计到 10000，超过时显示“10000+”（Elasticsearch 默认只精确统计到 10000）。
- **会话内退回 MySQL**：只扫描最近 1 万条消息，只按时间倒序，忽略 `sort=relevance`；提示文案“只搜索了这个会话最近 1 万条消息”是草拟的（原型没有画）。每人同时 1 次、合计 4 次，等 2 秒，一次最多 5 秒。
- **公告附件不进文件搜索**：通过公告搜索找到公告后查看附件（避免文件搜索里出现本人收不到的公告的附件）。
- **自己发布的公告**：发布人也能搜到自己发布的公告（需求写的是“本人收到的公告”，发布人需要找回自己发过的）。
- **频率限制**：每人每秒 5 次，三个接口合计（全局搜索一次并发 4 个查询）。
- **发送人筛选**：`sender_id` 只接受一个人（原型只画了单选）。

## 实现说明

- 代码在 `server/internal/search`（索引、查询、接口）和 `server/internal/es`（Elasticsearch 客户端）。im-server、im-worker 用环境变量 `IM_ES_URL`、`IM_ES_USER`、`IM_ES_PASSWORD` 连接；不设 `IM_ES_URL` 时不建索引，搜索按“搜索服务不可用”处理，其他功能照常。
- 建索引：写消息、撤回的事务里写一条只带 ID 的 outbox，im-worker 每满 200 条或每隔 1 秒从 MySQL 读当前内容批量写入。Elasticsearch 停了时任务留在 `im.search.index` 队列里，恢复后自动补上，不进死信。
- 一批里几个任务指向同一个目录、同一条消息时只写一次。目录很大、同一内容存了很多份时分段做：一批里目录下的文件合计最多 2000 个，几个目录平分；写好一段就把剩下的重新排到队尾，不挡住后面的消息和文件。其中写不进去的文件自己排一个任务重试。
- 文件的正文另有一个队列 `im.search.index_text`（“文件正文索引”）。发送、转发、改名、移动、撤回时，先在 `im.search.index` 里写不带正文的文档（文件名、位置、标记），写好后再在这个队列里补上正文，同一批的合成一个任务；正文抽取好时也排在这里。一批合计最多 2000 个文件、正文 32 MB，几个任务平分，轮不到的排在前面重新排队。文件库的文件排队以后又改过（改名、移动、删除、恢复、新版本）的，这一次跳过，由后来那次的任务补；目录有变化时，里面单独删除、还在回收站里的文件不重写，恢复它们时再写。所以反复移动、删除恢复一个大目录不会越积越多。所以正文再多，也不耽误新消息、新公告和文件名。对账补写和全量重建一次写全，不走这个队列。
- 一批在 10 分钟内没写完、Elasticsearch 又回应正常的，按失败重试，5 次以后进死信；它不回应时照旧留着。
- 一次批量写入按编码后的字节数算，约 20 MB 就发出去；Elasticsearch 仍嫌太大（413）时对半拆开再写，只剩一份还太大的只算这一份失败，日志里有它的 ID。消息和文件正文里除换行、制表以外的控制字符换成空格再写。
- Elasticsearch 返回 401 也算不可用：刚启动时存用户的索引还没恢复，对的口令也不认。口令配错了分不出来，也是这样：搜索返回 `unavailable`，会话内搜索退回 MySQL，建索引的任务一直留着、不进死信，重建索引先重试几分钟才失败，监控页显示不可用；im-server、im-worker 的日志里写着“返回 401……口令不对，或者刚启动”。
- 给 Elasticsearch 留够 CPU：刚启动的几十秒比平时慢，核不够时搜索会超时。压测里 100 万条、每秒约 20 次搜索，4 核刚重启时 P95 76 毫秒；2 核刚重启的头 20 秒超过 1 秒，之后正常；1 核一直超时。正式环境留多少由运维定。
- 聊天文件随所在消息建索引（文件名），PDF、纯文本的正文抽取好以后补上，在那之前只按文件名匹配；Word 等 Office 文件转成 PDF 后再抽取正文，转不成的只能按文件名搜到。
- 权限：查询时带上本人当前所在的会话，结果返回前再按 MySQL 里现在的成员身份、入群序号和撤回状态复核一遍，所以索引晚了或错了也不会越权。
- 超时：Elasticsearch 2 秒内没查完，或 3 秒内没有响应，都返回 `search_too_broad`（会话内消息搜索在没有响应时退回 MySQL）；`details.suggest` 只列还没用上的筛选。部分分片查询失败时按 `unavailable` 处理，不把不完整的结果当完整的返回。新建的索引（第一次部署、每月的第一条）等分片能查了才放进搜索用的别名，搜索不会因为它还没就绪而返回 `unavailable`；一直等不到时（例如磁盘快满，新的分片分配不了）不放进去，已有的月份照常能搜，写入的任务留着重试。
- 高亮：优先取 IK 分词命中的片段；只有 ngram 命中（单字、词典里没有的词）时按关键词的字面标。
- 退回 MySQL 时每批读 200 条，只读比对要用的几列，命中的再取要显示的内容。
- 退回 MySQL 后翻页仍从 MySQL 取，接得上；Elasticsearch 能不能用按最近 5 秒里的一次查询算，没有查过时先查一次，能用就要从首页重来。首页是 Elasticsearch 给的、翻页时它停了：按时间排序的接着往前翻，按相关度排序的返回 `unavailable`，从首页重新搜即可。
- 文件搜索的多个词可以分别出现在文件名和正文里。
- 全量重建（`imctl search reindex`，改了映射或分词后也要执行）：im-worker 从 MySQL 和已抽取的正文建一套新索引，期间新写入同时进新旧两边、查询仍用旧索引；写完后用常用词预热，再一次切换别名、删掉旧索引。中途被打断时重新来过，不影响旧索引。
- 人员索引（`im-user`）：姓名、全拼、首字母、工号、部门名。im-worker 每 30 秒看一次组织数据的变更序号，变了就整份重写，每天另外重写一遍。查询函数已有，`GET /api/v1/admin/user-search` 由「管理后台与审计」接上。
- 扩展词典：im-server 设了 `IM_DICT_ADDR` 时在这个地址提供 `/ik/words.txt`（部门名称和人员姓名，一行一个），IK 插件每分钟看一次，组织数据改了以后一两分钟内生效。里面有全部人员的姓名，只能监听在容器内网。新词只影响之后写入的文档和之后的查询，以前的文档靠 ngram 子字段仍搜得到。
  - 打开：im-server 设 `IM_DICT_ADDR=:8081`（端口不映射到宿主机），构建 Elasticsearch 镜像时带 `--build-arg IK_DICT_URL=http://im-server:8081/ik/words.txt`（主机名用 im-server 的容器名），重建并重启 Elasticsearch 容器一次；以后词典变了不用重启。想让以前的文档也按新词切分，再执行一次 `imctl search reindex`。
  - 不打开：只用 IK 自带的词典。人名、部门名照样搜得到（靠 ngram 子字段），但会被切成单字和两个字的组合去匹配：不相邻的同样几个字也会命中，结果偏多；按相关度排序时，整个名字的命中不一定排在前面。
- 每日对账（`search_reconcile`，04:00）见 [monitor.md](monitor.md)：先按天比较数量，数量不同的那几天才逐条比，开始前等建索引队列做完，缺的、旧的补写，多的删除。消息、文件、公告和 AI 知识库四类索引都比。
- 公告索引（`im-notice`）：发布、撤回的事务里各写一条 outbox。文档里存接收人和发布人的 ID（发布后不变），查询时按本人过滤，结果返回前再按 MySQL 复核接收人、发布人和撤回状态。草稿和没发布完的不进索引；附件的名称和内容不参与搜索。多个词可以分别出现在标题和正文里。
- 文件库文件：和聊天文件在同一个索引 `im-file` 里（`scope` 为 `space`），每个文件一份文档，只有当前版本的内容；上传、新版本、改名、移动、进出回收站和彻底删除都在同一事务里安排更新，目录移动、删除、恢复时更新下面的全部文件。查询带上本人能访问的空间和共享给本人的文件夹，结果返回前按 MySQL 里现在的权限、位置和回收站状态再复核一遍。`path` 从本人看得到的一级开始：通过共享看到的从共享的那个文件夹算起，不露出它的上级目录。
- 开发环境里已经建好的 `im-file` 索引没有文件库用的字段，更新到这个版本后要执行一次 `imctl search reindex`。
- AI 知识库的索引 `im-kb` 也由本模块维护，`imctl search reindex` 一起重建，见 [ai.md](ai.md#知识库索引)。
- 查询的关键词不写进服务日志。
