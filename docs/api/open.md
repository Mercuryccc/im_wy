# 开放接口（/open/v1）

**状态**：全部接口和 `card_updated` 推送已实现（`server/internal/open`）；全部接口和 `card_updated` 推送已有接口桩，桩里的行为和不模拟的部分见 [stub.md](stub.md)。提供方 A 的「开放平台与统一认证 · 应用、凭证与开放接口」（接口与规则）、「开放平台与统一认证验收」（频率限制、OpenAPI 3 描述和 Java、Python、curl 示例）；使用方：登记为应用的第三方系统和脚本；C 的「开放平台与统一认证 · 应用消息与卡片显示」、B 的「开放平台与统一认证 · 应用消息与卡片显示」使用本文的 `card_updated` 推送。

- 依据：技术设计「开放平台与第三方对接」（应用与凭证、开放接口、安全与审计）「网络与端口」「开发约定」，需求「开放平台与第三方对接」「安全 · 第三方接入」，原型 AppMessages、AdminApps。
- 给对接方的 OpenAPI 3 描述是 `open/openapi.yaml`，由测试从 Go 协议结构（`server/internal/protocol/open.go`）和本文的接口一览、错误码表生成，不要手改。改了协议结构或这两张表以后，在 server 目录运行 `go test ./internal/open -run TestOpenAPI -update-openapi` 重新生成；没有重新生成时 CI 不通过。
- 示例在 `open/examples/`：`im_open.py`（Python，全部消息类型、更新卡片、撤回，里面的 `Client` 可以直接搬用）、`send.sh`（curl）、`ImOpen.java`（Java）、`robot.py`（群机器人三种格式和签名）。CI 每次都拿它们调真的接口。
- `/open/v1` 只增不改：v1 内只能新增接口和字段，删除或改变含义要发布 v2，v1 至少再保留一个大版本。
- 应用的登记、凭证轮换、停用和调用记录见 [http/apps.md](http/apps.md)；消息内容的结构见 [messages.md](messages.md)；群机器人另走 [hooks.md](hooks.md)。
- 本文的规则已经确认；可调的默认值见文末。

## 接入前提

| 项目 | 规则 |
| --- | --- |
| 登记 | 系统管理员在后台“应用与机器人”登记应用，勾选权限范围，设定可见范围、可发消息的群和 IP 白名单，见 [http/apps.md](http/apps.md) |
| 凭证 | 每个应用一对 `app_id`、`app_secret`；secret 只在创建和轮换时显示一次 |
| 地址 | `https://<服务器>/open/v1/...`，例如 `https://im.local/open/v1/messages`；与客户端的 `/api/v1` 分开鉴权、分开限流 |
| 证书 | 服务器证书由内网根 CA 签发，调用方必须信任根证书：Java 系统导入 truststore，其他系统导入操作系统证书库；根证书从 `http://<服务器>/ca` 下载。不要关闭证书校验 |
| 明文 HTTP | 不开放。80 端口只提供根证书下载，其余请求跳转到 443（技术设计「网络与端口」）；调用方必须配置 `https://` 地址 |
| 来源 IP | 只接受应用 IP 白名单里的地址；按 TCP 连接的对端地址判断，不看 `X-Forwarded-For` |
| 降级 | 服务端不可用时（含主备切换中、客户端处于降级模式时）开放接口不可达，由调用方自行重试；发消息带同一个 `request_id` 重试不会重复 |

## 接口一览

谁能调：全部接口都用应用访问令牌调用；客户端的用户令牌（`at_…`）不能调 `/open/v1`，应用令牌也不能调 `/api/v1`。

| 方法与路径 | 用途 | 需要的权限范围 | 操作日志 |
| --- | --- | --- | --- |
| `POST /open/v1/auth/token` | 用 app_id、app_secret 换访问令牌 | 至少有一项服务端权限 | 写 |
| `POST /open/v1/messages` | 发消息给人或群 | `msg:send` | 写 |
| `POST /open/v1/messages/{message_id}/recall` | 撤回本应用发出的消息 | `msg:send` | 写 |
| `PUT /open/v1/cards/{message_id}` | 更新本应用发出的卡片 | `msg:send` | 写 |
| `GET /open/v1/contacts/departments` | 查可见范围内的部门 | `contact:read` | 写 |
| `GET /open/v1/contacts/users` | 查可见范围内的人员 | `contact:read` | 写 |
| `GET /open/v1/contacts/users/{user_id}` | 查一个人员 | `contact:read` | 写 |
| `POST /open/v1/contacts/users/resolve` | 按工号、手机号、邮箱换 user_id | `contact:read` | 写 |
| `POST /open/v1/files` | 上传文件，得到可在消息里引用的 file_id | `file:upload` | 写 |

## 通用约定

| 项目 | /open/v1 | /api/v1（对照） |
| --- | --- | --- |
| 认证 | `Authorization: Bearer oat_…`（应用访问令牌） | 用户访问令牌 `at_…` |
| 请求体 | JSON，UTF-8；上传文件用 `multipart/form-data`；JSON 请求体最大 64 KB | JSON |
| 成功 | 2xx，响应体是结果对象 | 同左 |
| 失败 | `{"code": "...", "msg": "...", "request_id": "..."}`，平铺，没有 `err` 外层，也没有 `details` | `{"err": {"code", "msg", "details"}}` |
| 请求编号 | 每个响应都带响应头 `X-Request-Id`；失败响应体里的 `request_id` 与它相同，反馈问题时提供它 | 无 |
| 限流 | 按应用计数，见「频率限制」 | 按用户或 IP |
| 字段、时间、ID | 同 [README.md](README.md#数据类型)：snake_case；时间 RFC 3339 UTC；用户、部门、会话、文件 ID 是数字；消息 ID 是 UUIDv7 字符串 | 同左 |

- 失败响应的 `request_id` 是服务端为本次 HTTP 请求生成的编号；发消息请求体里的 `request_id` 是调用方给的幂等键，两者不是一回事：发消息出错时，响应体里的也是服务端的请求编号，不回显幂等键。
- `msg` 是中文短句，可以直接写进调用方日志；调用方只按 `code` 判断。
- 服务端忽略请求里的未知字段；调用方要忽略响应里的未知字段，以便新增字段时不受影响。

失败示例：

```json
{"code": "scope_required", "msg": "应用缺少权限 msg:send，请联系系统管理员在应用设置里勾选", "request_id": "req_01JH8Q4M2V7XKX0C3Z9T"}
```

### 错误码

本表是开放接口全部错误码；各接口的错误表只列它会返回的。

| code | HTTP | 含义与调用方处理 |
| --- | --- | --- |
| `invalid_request` | 400 | 参数缺失或格式不对；`msg` 写出哪个字段 |
| `file_type_not_allowed` | 400 | 文件类型被管理员禁止 |
| `unauthorized` | 401 | 没带令牌，或令牌无效、过期；重新换令牌后重试一次 |
| `invalid_credentials` | 401 | `app_id` 或 `app_secret` 不对，或轮换前的旧 secret 已超过 24 小时 |
| `app_disabled` | 403 | 应用已被停用；不要重试，联系系统管理员 |
| `ip_not_allowed` | 403 | 来源 IP 不在应用的 IP 白名单里 |
| `scope_required` | 403 | 应用没有这个接口需要的权限范围；`msg` 写出缺的权限，如“缺少权限 msg:send” |
| `receiver_not_allowed` | 403 | 接收人不存在、已停用或不在应用的可见范围内；或群不在应用可发消息的群里、已解散 |
| `recall_expired` | 403 | 超过撤回时限 |
| `not_found` | 404 | 消息、文件、人员不存在，或不属于本应用、不在可见范围内；接口的路径或方法写错了也是它（`msg` 为“接口不存在”） |
| `message_recalled` | 409 | 卡片消息已撤回，不能再更新 |
| `payload_too_large` | 413 | 请求体超过上限 |
| `file_too_large` | 413 | 文件超过上传上限 |
| `rate_limited` | 429 | 应用请求过于频繁；按 `Retry-After` 响应头（秒）等待后重试 |
| `receiver_rate_limited` | 429 | 同一个人（或同一个群）1 分钟内收到本应用的消息已达上限；按 `Retry-After` 等待 |
| `internal` | 500 | 服务端内部错误，可稍后重试 |
| `unavailable` | 503 | 服务暂不可用（例如主备切换中），稍后重试 |

聊天敏感词拦截是 V2 功能，V1 不检查；V2 加入后对应用消息同样生效，被拦截时返回新增的错误码。

## POST /open/v1/auth/token

用 `app_id` 和 `app_secret` 换访问令牌。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `app_id` | string | 是 | 应用 ID，后台登记时得到 |
| `app_secret` | string | 是 | 应用密钥，以 `sk_` 开头 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `access_token` | string | 访问令牌，以 `oat_` 开头的随机串；服务端只存哈希，不是 JWT，调用方不解析 |
| `token_type` | string | 固定为 `Bearer` |
| `expires_in` | number | 有效时间，秒（7200） |

规则：

- 令牌有效 2 小时，主备切换后依然有效。
- 可以提前换新：每次调用都签发新令牌；本应用此前签发、仍有效的令牌在 5 分钟后失效（原到期时间更早的按原时间），所以新旧令牌最多并存 5 分钟。
- 同一应用的多个进程应共用一个令牌，建议在剩余 10 分钟时换新；各进程各自频繁换令牌会让别的进程的令牌提前失效。
- 轮换 secret 后，旧 secret 在 24 小时内仍可换令牌，之后返回 `invalid_credentials`；已签发的令牌不受轮换影响，到期为止。
- 只有服务端权限（`msg:send`、`contact:read`、`file:upload` 至少一项）的应用能换令牌；只开了单点登录的应用返回 `scope_required`。
- 这个接口也按应用限流（按 `app_id` 计数）。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 缺少字段 |
| `invalid_credentials` | 401 | app_id 或 secret 不对，或旧 secret 已过期 |
| `app_disabled` | 403 | 应用已停用 |
| `ip_not_allowed` | 403 | 来源 IP 不在白名单 |
| `scope_required` | 403 | 应用没有任何服务端权限 |
| `payload_too_large` | 413 | 请求体超过 64 KB |
| `rate_limited` | 429 | 请求过于频繁 |

示例：

```http
POST /open/v1/auth/token
Content-Type: application/json

{"app_id": "app7c2e91d4b03a", "app_secret": "sk_…"}
```

```json
{"access_token": "oat_…", "token_type": "Bearer", "expires_in": 7200}
```

## POST /open/v1/messages

发一条消息给一个人或一个群。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `request_id` | string | 是 | 幂等键，调用方生成，同一应用内唯一；1–64 个字符，只能用字母、数字和 `-_.:`。用同一个值重试，返回第一次的结果 |
| `to.type` | string | 是 | `user`（发给个人）或 `group`（发给群） |
| `to.id` | number | 是 | `user` 时是用户 ID（可用「按工号换 user_id」得到）；`group` 时是群的会话 ID（后台应用详情里“可发消息的群”列出） |
| `kind` | string | 是 | 消息类型：`text`、`markdown`、`link`、`image`、`file`、`card` |
| `content` | object | 是 | 内容，结构随 `kind`，见下表和 [messages.md](messages.md) |

`content` 按类型：

| kind | content 字段 | 应用发送时的规则 |
| --- | --- | --- |
| `text` | `text` | 纯文本，最多 5000 字；`mentions`、`mention_all`、`quote` 不支持，出现时返回 `invalid_request`（需要提醒某人时发给个人） |
| `markdown` | `title`、`text` | `title` 可空，最多 64 字，用作会话列表摘要；`text` 最多 5000 字 |
| `link` | `title`、`desc`、`url`、`image` | `title` 最多 64 字；`desc` 最多 200 字；`url` 只允许 `http`、`https`，最多 2048 字符；`image` 可空，只填 `{"id": 文件 ID}` |
| `image` | `file`、`width`、`height` | `file` 只填 `{"id": 文件 ID}`，必须是 JPG、PNG、GIF、WebP、BMP；`width`、`height` 可省略，服务端从图片读出（JPEG 是按 EXIF 方向转正后的） |
| `file` | `file` | 只填 `{"id": 文件 ID}` |
| `card` | `title`、`status`、`fields`、`buttons` | `title` 最多 64 字；`status.text` 最多 8 字，`status.tone` 取 `ok`、`warn`、`bad`、`info`、`neutral`；`fields` 最多 20 个，`label` 最多 16 字，`value` 最多 500 字；`buttons` 最多 3 个，`text` 最多 10 字，`url` 只允许 `http`、`https` |

- 引用的文件必须是本应用通过 `POST /open/v1/files` 上传的，否则返回 `not_found`；`name`、`size`、`mime` 由服务端补全。
- 字数和数量上限见文末「可调的默认值」；超过时返回 `invalid_request`。
- 卡片按钮只能打开链接；回调应用的按钮、卡片内的表单输入不做。

响应：新发出时 201，重复请求时 200。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `message_id` | string | 消息 ID（UUIDv7，由服务端生成） |
| `conv_id` | number | 消息所在会话：发给个人时是用户与本应用之间的会话，发给群时是群的会话 ID |
| `seq` | number | 会话内序号 |
| `created_at` | string | 入库时间 |
| `duplicate` | boolean | 为 true 表示这是重复请求，返回的是第一次的结果 |

规则：

- **接收人**：
  - 发给个人：接收人必须是启用状态，且在应用的可见范围内（见「可见范围与可发消息的群」）。
  - 发给群：群必须在应用登记的“可发消息的群”里，且未解散（部门删除后部门群按已解散处理）。群开启全员禁言（`mute_all`，见 [http/convs.md](http/convs.md)）时应用照常能发。
  - 不满足时一律返回 `receiver_not_allowed`，不区分“不存在”和“没有权限”。
- **会话**：发给个人的消息落在用户与该应用之间的会话（会话类型 `app`，见 [http/convs.md](http/convs.md)），每人与每个应用只有一个，第一次发送时自动创建；用户在这个会话里不能回复（原型 AppMessages：“这是应用通知会话，不能直接回复”）。用户把它从会话列表移除后，应用再发消息时它重新出现。
- **入库**：和人发的消息一样分配序号、进入搜索；`sender_kind` 为 `app`，`sender_id` 为应用 ID（数字，即 [http/apps.md](http/apps.md) 里应用对象的 `id`），`origin` 为 `online`；会话里显示应用名称、图标和“应用”标识。
- **幂等**：同一应用、同一 `request_id` 在 24 小时内视为同一次请求：不再发消息，返回第一次的 `message_id` 等结果和 `duplicate: true`，不比较两次的请求体。第一次请求失败（返回 4xx、5xx）的不算，可以用同一个 `request_id` 重发。`request_id` 与结果的对应存在 Redis，24 小时后自动删除；Redis 数据丢失时（例如主备切换前没来得及同步）可能重复发出一条。
- **推送**：入库后像普通消息一样用 `msg.push` 推给接收人的在线终端（见 [ws.md](ws.md)），通常在 1 秒内。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 字段缺失、超长、类型不支持，`url` 不是 http/https，或图片格式不对 |
| `unauthorized` | 401 | 令牌无效或过期 |
| `app_disabled` | 403 | 应用已停用 |
| `ip_not_allowed` | 403 | 来源 IP 不在白名单 |
| `scope_required` | 403 | 缺少 `msg:send` |
| `receiver_not_allowed` | 403 | 接收人或群不允许 |
| `not_found` | 404 | 引用的文件不存在或不是本应用上传的 |
| `payload_too_large` | 413 | 请求体超过 64 KB |
| `rate_limited` | 429 | 超过应用每秒请求数 |
| `receiver_rate_limited` | 429 | 同一个人或同一个群 1 分钟内已收到本应用 20 条 |

示例：巡检脚本给“监控告警群”发卡片。

```http
POST /open/v1/messages
Authorization: Bearer oat_…
Content-Type: application/json

{
  "request_id": "inspect-20270111-0942-db01-disk",
  "to": {"type": "group", "id": 1031},
  "kind": "card",
  "content": {
    "title": "数据库主机磁盘使用率超过 90%",
    "status": {"text": "严重", "tone": "bad"},
    "fields": [
      {"label": "主机", "value": "db-01（10.10.2.21）"},
      {"label": "指标", "value": "/data 磁盘使用率 92%"},
      {"label": "时间", "value": "09:42:10"}
    ],
    "buttons": [{"text": "查看详情", "url": "https://monitor.example.local/alert/123"}]
  }
}
```

```json
{"message_id": "0193f2d0-1b2c-7a8e-9c4d-5e6f7a8b9c0d", "conv_id": 1031, "seq": 2207, "created_at": "2027-01-11T01:42:10.512Z", "duplicate": false}
```

发给个人的文本：

```json
{"request_id": "backup-20270111", "to": {"type": "user", "id": 9}, "kind": "text", "content": {"text": "夜间全量备份完成：db-01，耗时 42 分钟，共 186 GB。"}}
```

## POST /open/v1/messages/{message_id}/recall

撤回本应用发出的一条消息。

- 路径参数 `message_id`：发消息时返回的消息 ID。
- 请求体：无。
- 只能撤回本应用发出的消息；撤回时限与用户相同，取系统设置里的撤回时限（默认 2 分钟）。
- 撤回和用户撤回一样：消息标记为已撤回，会话里追加一条撤回的系统事件，客户端显示“某应用撤回了一条消息”（[messages.md](messages.md#撤回后的消息)）。
- 撤回人是应用：消息的 `recalled.by_kind` 为 `app`、`recalled.by` 为应用 ID；撤回系统事件的 `actor_kind` 为 `app`、`actor_id` 为应用 ID（[messages.md](messages.md#system)）。
- 已经撤回的消息再撤回，按成功返回同样的结果，过了时限也一样；群主、群管理员撤回的也算。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `message_id` | string | 消息 ID |
| `recalled_at` | string | 撤回时间 |

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `unauthorized`、`app_disabled`、`ip_not_allowed`、`scope_required` | — | 同发消息 |
| `not_found` | 404 | 消息不存在，或不是本应用发出的 |
| `recall_expired` | 403 | 超过撤回时限 |
| `rate_limited` | 429 | 请求过于频繁 |

## PUT /open/v1/cards/{message_id}

用新内容整体替换本应用发出的一张卡片，例如把“审批中”改成“已通过”、把告警改成“已恢复”。

- 路径参数 `message_id`：发卡片时返回的消息 ID，消息类型必须是 `card`。
- 卡片的序号、发送时间、所在会话都不变；同步和搜索返回更新后的内容。
- 只能更新本应用发出、未撤回的卡片；不限时间（审批卡片可能几天后才改状态），只要消息还没被保留期清理。
- 更新不计入「同一人每分钟 20 条」的限制，计入应用每秒请求数。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `card` | object | 是 | 新的卡片内容，结构和字数上限同发消息的 `card` |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `message_id` | string | 消息 ID |
| `updated_at` | string | 更新时间 |

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 卡片内容不合法，或这条消息不是卡片 |
| `unauthorized`、`app_disabled`、`ip_not_allowed`、`scope_required` | — | 同发消息 |
| `not_found` | 404 | 消息不存在，或不是本应用发出的 |
| `message_recalled` | 409 | 卡片已撤回 |
| `payload_too_large` | 413 | 请求体超过 64 KB |
| `rate_limited` | 429 | 请求过于频繁 |

示例：

```json
{"card": {
  "title": "数据库主机磁盘使用率",
  "status": {"text": "已恢复", "tone": "ok"},
  "fields": [{"label": "主机", "value": "db-01（10.10.2.21）"}, {"label": "当前", "value": "/data 磁盘使用率 71%"}],
  "buttons": [{"text": "查看详情", "url": "https://monitor.example.local/alert/123"}]
}}
```

### event.push · card_updated

服务端 → 客户端。卡片更新后，推送给该会话全部成员的在线终端。

`d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"card_updated"` |
| `conv_id` | number | 会话 ID |
| `msg_id` | string | 被更新的卡片消息 ID |
| `seq` | number | 该消息的序号（不变） |
| `content` | object | 更新后的完整卡片内容，结构见 [messages.md](messages.md#card) |
| `updated_at` | string | 更新时间 |

```json
{"t": "event.push", "d": {"kind": "card_updated", "conv_id": 1031, "msg_id": "0193f2d0-1b2c-7a8e-9c4d-5e6f7a8b9c0d", "seq": 2207,
  "content": {"title": "数据库主机磁盘使用率", "status": {"text": "已恢复", "tone": "ok"}, "fields": [{"label": "主机", "value": "db-01（10.10.2.21）"}]},
  "updated_at": "2027-01-11T01:58:03.200Z"}}
```

客户端处理：

- 本地有这条消息时，用 `content` 整体替换原内容，原位置刷新，不改变排序，不增加未读，不提醒。
- 本地没有这条消息（还没拉到），忽略；之后同步时会拿到最新内容。
- 推送可能丢失：桌面端、手机端本地库里已有的卡片不会因为补齐序号而重新拉取。客户端打开会话时，按消息 ID 重新取屏幕上卡片消息的最新内容：`GET /api/v1/convs/{conv_id}/messages?msg_ids=…`（[http/convs.md](http/convs.md)，一次最多 50 个；太大没有给全时 `has_more` 为 true，用剩下的 ID 接着取）。不在屏幕上的旧卡片等下次打开、滚动到它时再纠正；会话列表同步不带卡片的更新时间。

## 通讯录

只返回可见范围内、启用状态的人员，字段只有姓名、部门、工号（原型 AdminApps：“读取通讯录（仅姓名、部门、工号）”），不返回手机号、邮箱、职务、在线状态。

- 被可见性规则「人员隐藏」隐藏的人（[http/org.md](http/org.md#可见性规则)）不出现在通讯录接口里，按工号等换 user_id 也查不到；给他发消息仍只看可见范围。
- 「部门隔离」约束的是两个部门的人之间，不影响应用。
- 系统内置管理员不进通讯录，通讯录接口查不到，也不能给他发消息。

### GET /open/v1/contacts/departments

查可见范围内的部门。部门数量少，不分页。

- 可见范围为“全部”时返回全部部门；按部门授权时返回这些部门及其下级部门；单独授权的人员不带出他所在的部门。

响应 200：`{"items": [...]}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 部门 ID |
| `name` | string | 部门名称 |
| `parent_id` | number \| null | 上级部门 ID；顶级部门为 null。上级不在返回列表里时，调用方按顶级处理 |
| `sort` | number | 同级排序，小的在前 |

```json
{"items": [
  {"id": 3, "name": "信息技术部", "parent_id": 1, "sort": 2},
  {"id": 12, "name": "运维组", "parent_id": 3, "sort": 2}
]}
```

### GET /open/v1/contacts/users

查可见范围内的人员，游标分页。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `dept_id` | number | 否 | 只查这个部门的人员；不传查可见范围内全部人员 |
| `recursive` | boolean | 否 | 为 true 时含下级部门的人员，默认 false |
| `limit` | number | 否 | 默认 50，最大 200 |
| `cursor` | string | 否 | 上一页返回的 `next_cursor` |

响应 200：`{"items": [...], "next_cursor": "..."}`，每项是人员对象：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user_id` | number | 用户 ID，发消息时用 |
| `name` | string | 姓名 |
| `employee_no` | string | 工号 |
| `depts` | object[] | 所属部门：`id`、`name`、`is_primary`（是否主部门）；一人可属多个部门，只列可见范围内的 |

```json
{"items": [
  {"user_id": 21, "name": "李娜", "employee_no": "IT0002", "depts": [{"id": 3, "name": "信息技术部", "is_primary": true}]}
], "next_cursor": ""}
```

- 一个人属于多个部门时，在不带 `dept_id` 的列表里只出现一次。
- 按用户 ID 从小到大排；翻页途中有人加入、停用时，后面的页按当时的情况返回。

错误：`dept_id` 不在可见范围内返回 `not_found`；其余同「错误码」。

### GET /open/v1/contacts/users/{user_id}

查一个人员，响应 200 为人员对象。不存在、已停用或不在可见范围内都返回 `not_found`。

### POST /open/v1/contacts/users/resolve

按工号、手机号或邮箱批量换 user_id。用 POST 是为了不把手机号放进 URL。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id_type` | string | 是 | `employee_no`（工号）、`mobile`（手机号）、`email`（邮箱） |
| `values` | string[] | 是 | 要换的值，1–100 个 |

比较方法：

| id_type | 怎样算对上 |
| --- | --- |
| `employee_no` | 与人员的工号完全相同 |
| `mobile` | 去掉空格、`-` 和开头的 `+86` 后，与人员的手机号完全相同 |
| `email` | 与系统管理员在后台录入的邮箱相同，不区分大小写（[http/admin.md](http/admin.md)）；邮箱选填，没填邮箱的人用邮箱查不到 |

- 工号、手机号、邮箱在本系统里各自唯一（邮箱不区分大小写），一个值最多对上一个人。

响应 200：`{"items": [...]}`，与 `values` 一一对应、顺序相同：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `value` | string | 请求里的值 |
| `user_id` | number \| null | 对应的用户 ID；找不到、已停用、不在可见范围内或被「人员隐藏」隐藏时为 null，不区分原因 |

```json
{"id_type": "employee_no", "values": ["IT0002", "IT0099"]}
```

```json
{"items": [{"value": "IT0002", "user_id": 21}, {"value": "IT0099", "user_id": null}]}
```

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | `id_type` 不合法，或 `values` 为空、超过 100 个 |
| `scope_required` | 403 | 缺少 `contact:read` |
| `payload_too_large` | 413 | 请求体超过 64 KB |

## POST /open/v1/files

上传一个文件，得到可在本应用消息里引用的 `file_id`。

- 请求：`Content-Type: multipart/form-data`，字段 `file` 是文件内容；可选字段 `name` 覆盖文件名（最多 255 字符）。
- 请求体要在 5 分钟内发完，到时间没有发完的，连接直接断开。
- 大小上限：管理员设置的单文件上限与 100 MB 中较小的一个；只支持单次请求上传，更大的文件不能经开放接口发送。文件类型受管理员的文件类型限制。
- 文件由文件模块按 `purpose: open` 保存，加密存储与用户上传的文件相同，见 [http/files.md](http/files.md)；上传后多久未被消息引用会被清理，按该文件中 `purpose: open` 的规则。
- 文件只能在本应用发出的消息里引用；接收人按消息权限下载。同一个 `file_id` 可以在多条消息里引用，每条消息各有一条自己的文件记录（内容不重复存储），所以消息里的 `file.id` 与 `file_id` 不同。
- `file` 只能有一个，`name` 在它前面、后面都可以。
- 认得出应用的请求被拒绝时（没有权限、文件超过上限等），服务端先把请求体收完丢掉再返回错误，所以发完再看响应的客户端也看得到 `code`；HTTP/2 不用收完，直接返回。下面几种情况不收完就断开，发完再看响应的客户端可能只看到连接中断：令牌无效（401）；请求体超过 101 MB（`file_too_large`），所以上传前要自己先检查文件不超过 100 MB；带了 `Expect: 100-continue` 却没有等 100 就发内容。
- 用 HTTP/1.1 传大文件时建议带请求头 `Expect: 100-continue`，先只发请求头，收到 100 再发内容（curl 走 HTTP/1.1 传超过 1 MB 的内容时会自动这样做，程序里的写法见 `im_open.py` 的 `_once`）：令牌失效、没有权限时马上得到答复，不用白传。所用的库不会等 100 的（如 Python 的 urllib、requests）不要带。HTTP/2 不用带，被拒绝时本来就马上得到答复。

响应 201：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `file_id` | number | 文件 ID，发 `image`、`file`、`link` 消息时填进 `content.file.id` 或 `content.image.id` |
| `name` | string | 文件名 |
| `size` | number | 字节数 |
| `mime` | string | MIME 类型 |

```bash
curl --cacert im-root-ca.crt -H "Authorization: Bearer $TOKEN" \
  -F "file=@夜间备份报告.pdf" https://im.local/open/v1/files
```

```json
{"file_id": 88231, "name": "夜间备份报告.pdf", "size": 412337, "mime": "application/pdf"}
```

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 没有 `file` 字段、有多个，文件为空，或文件名不合规则（[http/files.md](http/files.md)） |
| `file_type_not_allowed` | 400 | 文件类型被禁止 |
| `scope_required` | 403 | 缺少 `file:upload` |
| `file_too_large` | 413 | 超过上限 |
| `rate_limited` | 429 | 请求过于频繁 |

## 规则

### 权限范围

| 权限范围 | 允许的接口 | 后台勾选项（原型 AdminApps） |
| --- | --- | --- |
| `msg:send` | 发消息、撤回、更新卡片 | 发消息给个人（通知和卡片消息）；发消息给群（还要选群） |
| `contact:read` | 通讯录四个接口 | 读取通讯录（仅姓名、部门、工号） |
| `file:upload` | 上传文件 | 上传文件 |
| `sso:login` | 统一认证（不走 `/open/v1`，见 [sso.md](sso.md)） | 单点登录（OIDC / CAS） |

- 缺少权限时返回 403 `scope_required`，`msg` 写出缺的权限。
- `org:write`、`event:subscribe` 等有系统要接时再加；V1 不做事件回调和卡片按钮回调。

### 可见范围与可发消息的群

- **可见范围**：系统管理员登记应用时设定，可以是“全部人员”，或若干部门和若干人员；选中的部门含它的全部下级部门，一人属多个部门时，任一部门在范围内即可。发给个人、读通讯录、换 user_id 都只限可见范围内的人。
- **可发消息的群**：技术设计说的应用“所在的群”，就是系统管理员在应用登记里逐个选定的群（[http/apps.md](http/apps.md) 的 `group_ids`）；没选群的应用不能发群消息。群主和群管理员不能自行把应用加进群。
- 群解散后自动失效；群成员不必都在应用的可见范围内。

### 频率限制

计数放在 Redis，超过时返回 429 和 `Retry-After` 响应头（秒）。

| 限制 | 默认值 | 超出时 |
| --- | --- | --- |
| 每个应用的请求数（全部 `/open/v1` 接口，含换令牌） | 每秒 50 次 | `rate_limited` |
| 因为应用停用、来源 IP 不在白名单、缺权限而被拒绝的请求，同一个应用、同一个来源 IP | 每秒 50 次，和上一行分开计 | `rate_limited`，不再返回原来的错误码 |
| 同一个人收到同一应用的消息 | 每分钟 20 条 | `receiver_rate_limited` |
| 同一个群收到同一应用的消息 | 每分钟 20 条（把群当作一个接收方，不按成员逐人计数） | `receiver_rate_limited` |

- 每分钟 20 条按任意一段 60 秒算；被拒绝的不占条数。
- 限额是默认值，后台暂不提供修改界面。
- 撤回、更新卡片不计入每人每分钟的条数。
- 用同一个 `request_id` 的重复请求计入每秒请求数，不计入每人每分钟的条数。

### IP 白名单与 HTTPS

- 应用开了服务端权限（`msg:send`、`contact:read`、`file:upload` 任一项）时，IP 白名单必填；不在白名单的请求返回 `ip_not_allowed`，换令牌也一样。只开单点登录的应用可以不填（浏览器跳转来自员工电脑，无法按 IP 限制）。
- 白名单写 IPv4、IPv6 地址或网段（CIDR），最多 50 条。
- 只走 HTTPS；不要在调用方关闭证书校验。

### 应用停用与凭证轮换

- 应用停用后，已签发的令牌立即失效：带这些令牌的请求返回 403 `app_disabled`（不是 401，避免调用方反复换令牌），换令牌也返回 `app_disabled`；重新启用后需要重新换令牌。
- 轮换 secret 后旧 secret 24 小时内仍可换令牌；24 小时内再次轮换，更早的那个旧 secret 立即失效（只保留一个旧 secret）。

### 操作日志

每次调用（成功、失败、被拒绝）都写操作日志，只记元数据，不记消息内容、令牌和 secret：

| 字段 | 内容 |
| --- | --- |
| 谁 | 应用（数字 ID 和名称） |
| 动作 | 见下表 |
| 对象 | 接收人或群、消息 ID、文件 ID、查询的部门 |
| 结果 | 成功，或失败的 `code` |
| 其他 | 来源 IP、`X-Request-Id` |

| 接口 | 动作（命名按 [http/audit.md](http/audit.md#action-命名) 的规则） |
| --- | --- |
| 换令牌 | `open.token.issue` |
| 发消息 | `open.message.send` |
| 撤回 | `open.message.recall` |
| 更新卡片 | `open.card.update` |
| 查部门、查人员 | `open.contact.read` |
| 换 user_id | `open.contact.resolve` |
| 上传文件 | `open.file.upload` |

- 日志删不掉，而有些失败可以无限地造出来，所以 `invalid_credentials`、`rate_limited`、`receiver_rate_limited`、`app_disabled`、`ip_not_allowed`、`scope_required` 这几种，同一应用、同一接口、同一来源 IP（和同一接收方）1 分钟内只写一条。
- 认不出是哪个应用的请求（令牌无效、过期，`app_id` 不存在）没有“谁”可记，不写操作日志，只在服务器的访问日志里。
- 系统管理员在后台“应用与机器人 · 调用记录”看最近 90 天的调用摘要（[http/apps.md](http/apps.md#get-apiv1adminappscalls)）；完整记录在操作日志页查（[http/audit.md](http/audit.md)），也由系统管理员查看。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **字数和数量上限**：文字和 Markdown 正文 5000 字；标题 64 字；链接描述 200 字、地址 2048 字符；卡片状态标签 8 字、字段 20 个（字段名 16 字、值 500 字）、按钮 3 个（文字 10 字）（与 [messages.md](messages.md) 的文字上限一致）。
- **上传大小**：管理员单文件上限与 100 MB 中较小的一个（单次请求上传，够发报告和截图）。
- **一次请求的接收方**：一个人或一个群（需要发给多人时逐个调用，每秒 50 次足够 500 人规模）。
- **同一个群的消息频率**：每分钟 20 条（把群当作一个接收方，与“同一个人每分钟 20 条”一致）。
- **应用发的文字能否 @ 人**：不能，`mentions`、`mention_all` 和引用回复都不支持（需要提醒某人时发给个人）。
- **卡片更新的时间限制**：不限时间，只要未撤回、未被保留期清理（审批卡片可能几天后才改状态）。
- **IP 白名单**：有服务端权限的应用必填，只开单点登录的可不填（浏览器跳转来自员工电脑，无法按 IP 限制）。
