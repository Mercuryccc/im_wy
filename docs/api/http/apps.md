# 应用、群机器人与统一认证管理（/api/v1/admin/apps、/api/v1/admin/robots、/api/v1/admin/sso、/api/v1/convs/{conv_id}/robots、/api/v1/apps）

**状态**：`GET /api/v1/apps/lookup`、`GET`/`POST /api/v1/admin/apps`、`GET`/`PATCH /api/v1/admin/apps/{id}`、`POST /api/v1/admin/apps/{id}/disable`、`/enable`、`/rotate-secret`、`PUT`/`DELETE /api/v1/admin/apps/{id}/icon`、`GET /api/v1/admin/apps/group-options`、`GET /api/v1/admin/apps/calls` 和 `…/calls/{call_id}/retry`、`/api/v1/admin/robots` 和 `/api/v1/convs/{conv_id}/robots` 下的全部接口、`GET /api/v1/apps/{id}/icon` 已实现（`server/internal/open`），`GET /api/v1/admin/sso`、`PUT …/settings`、`POST …/keys/rotate`、`GET …/logins` 已实现（`server/internal/sso`），其余是接口桩；全部接口已有接口桩，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「开放平台与统一认证 · 应用、凭证与开放接口」「开放平台与统一认证 · 群机器人」「开放平台与统一认证 · CAS、单点退出与签名密钥」；使用方 A 的「开放平台与统一认证 · 后台“应用与机器人”“统一认证”页面」，C 的「开放平台与统一认证 · 统一登录页与群机器人界面」「开放平台与统一认证 · 应用消息与卡片显示」，B 的「开放平台与统一认证 · 应用消息与卡片显示」。

- 依据：技术设计「开放平台与第三方对接」（应用与凭证、群机器人、统一认证、工作台应用入口、安全与审计）「数据模型」（apps、app\_tokens、robots、sso\_sessions）「权限」，需求「开放平台与第三方对接」「安全 · 第三方接入」「管理后台规则」，原型 AdminApps、AdminDirSync、GroupSettings、AppMessages。
- 第三方调用的接口见 [open.md](../open.md)，Webhook 见 [hooks.md](../hooks.md)，OIDC、CAS 和统一登录页见 [sso.md](../sso.md)。
- Go 结构：应用、调用记录、应用信息在 `server/internal/protocol/open.go`；机器人在 `robot.go`；统一认证设置在 `sso.go`。
- 本文的规则已经确认；可调的默认值见文末。

## 接口一览

### 系统管理员：应用

只有系统管理员能调，部门管理员和普通用户返回 `forbidden`。读配置的接口不写操作日志，查看含个人信息的记录（调用记录、最近登录）写，见「操作日志」。

| 方法与路径 | 用途 | 操作日志 |
| --- | --- | --- |
| `GET /api/v1/admin/apps` | 已登记的应用列表 | 不写 |
| `POST /api/v1/admin/apps` | 登记新应用，返回只显示一次的 secret | 写 |
| `GET /api/v1/admin/apps/{id}` | 应用详情 | 不写 |
| `PATCH /api/v1/admin/apps/{id}` | 修改应用 | 写（记录改前改后） |
| `POST /api/v1/admin/apps/{id}/disable` | 停用应用 | 写 |
| `POST /api/v1/admin/apps/{id}/enable` | 重新启用 | 写 |
| `POST /api/v1/admin/apps/{id}/rotate-secret` | 轮换凭证，返回只显示一次的新 secret | 写 |
| `PUT /api/v1/admin/apps/{id}/icon` | 上传或替换图标 | 写 |
| `DELETE /api/v1/admin/apps/{id}/icon` | 删除图标 | 写 |
| `GET /api/v1/admin/apps/group-options` | 选“可发消息的群”时按群名搜索 | 不写 |
| `GET /api/v1/admin/apps/calls` | 调用记录 | 写（[翻页不重复写](audit.md#哪些操作写日志)） |
| `POST /api/v1/admin/apps/calls/{call_id}/retry` | 立即重发失败的单点退出通知 | 写 |

### 系统管理员：群机器人

| 方法与路径 | 用途 | 操作日志 |
| --- | --- | --- |
| `GET /api/v1/admin/robots/settings` | 群机器人全局设置 | 不写 |
| `PUT /api/v1/admin/robots/settings` | 修改全局设置：全局关闭，或只允许指定部门的群 | 写 |
| `GET /api/v1/admin/robots` | 全部群的机器人列表 | 不写 |
| `POST /api/v1/admin/robots/{robot_id}/disable` | 停用某个机器人 | 写 |
| `POST /api/v1/admin/robots/{robot_id}/enable` | 恢复某个机器人 | 写 |

### 系统管理员：统一认证

| 方法与路径 | 用途 | 操作日志 |
| --- | --- | --- |
| `GET /api/v1/admin/sso` | 统一认证页全部数据：协议地址、会话设置、签名密钥、今日统计、接入的系统 | 不写 |
| `PUT /api/v1/admin/sso/settings` | 修改会话有效期、空闲超时、单点退出开关、从工作台免密打开开关 | 写 |
| `POST /api/v1/admin/sso/keys/rotate` | 轮换签名密钥 | 写 |
| `GET /api/v1/admin/sso/logins` | 最近登录记录 | 写（[翻页不重复写](audit.md#哪些操作写日志)） |

### 群主和群管理员：群机器人

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/convs/{conv_id}/robots` | 本群的机器人列表 | 群成员 | 不写 |
| `POST /api/v1/convs/{conv_id}/robots` | 添加机器人，返回只显示一次的 Webhook 地址和签名密钥 | 群主、群管理员 | 写 |
| `PATCH /api/v1/convs/{conv_id}/robots/{robot_id}` | 修改名称、说明、兼容格式、签名开关、IP 白名单 | 群主、群管理员 | 写 |
| `POST /api/v1/convs/{conv_id}/robots/{robot_id}/disable` | 停用 | 群主、群管理员 | 写 |
| `POST /api/v1/convs/{conv_id}/robots/{robot_id}/enable` | 启用 | 群主、群管理员 | 写 |
| `POST /api/v1/convs/{conv_id}/robots/{robot_id}/reset-key` | 重置 Webhook 地址 | 群主、群管理员 | 写 |
| `POST /api/v1/convs/{conv_id}/robots/{robot_id}/reset-sign-secret` | 重置签名密钥 | 群主、群管理员 | 写 |
| `DELETE /api/v1/convs/{conv_id}/robots/{robot_id}` | 删除机器人 | 群主、群管理员 | 写 |

群设置页的其他接口见 [http/convs.md](convs.md)。

### 普通用户：应用和机器人信息

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/apps/lookup` | 按 ID 批量查应用和机器人的显示信息 | 已登录用户 | 不写 |
| `GET /api/v1/apps/{id}/icon` | 取应用图标 | 任何人（不需要登录） | 不写 |

## 应用对象

列表和详情返回同一个对象。本系统自带的应用（如 AI 助手、公告助手）不出现在后台列表里，也不能通过这些接口修改（`not_found`）。

本系统自带的应用有固定的应用 ID，也是这些应用会话的 `peer_app_id` 和消息的 `sender_id`（`sender_kind` 为 `app`），客户端据此显示内置图标；后台登记的应用从别的号开始，不会重复（Go 常量见 `protocol.AppIDAIAssistant` 等）：

| 应用 ID | 应用 | 用途 |
| --- | --- | --- |
| 1 | AI 助手 | AI 对话和群里 @AI 助手的回答，见 [ai.md](ai.md) |
| 2 | 公告助手 | 发布公告时给接收人发卡片，见 [notices.md](notices.md) |
| 3 | 系统通知 | 给系统管理员发告警等卡片，见 [monitor.md](monitor.md) |

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 应用的数字 ID；消息里应用的 `sender_id`、工作台、调用记录都用它 |
| `app_id` | string | 应用 ID（凭证），开放接口换令牌和 OIDC 的 client\_id 用它；创建后不能改 |
| `name` | string | 名称，最多 32 字，不能与其他应用重名 |
| `icon_url` | string | 图标地址（`/api/v1/apps/{id}/icon?v=…`）；没有图标时不出现，客户端显示名称首字 |
| `desc` | string | 说明，显示在应用信息里，最多 64 字，例如“巡检结果和告警通知” |
| `contact` | string | 对接方，例如“信息技术部 张伟”，最多 64 字 |
| `kinds` | string[] | 类型，由权限范围算出：有 `msg:send`、`contact:read`、`file:upload` 任一项含 `server`（服务端应用）；有 `sso:login` 含 `sso`（单点登录应用）；可兼具 |
| `scopes` | string[] | 权限范围：`msg:send`、`contact:read`、`file:upload`、`sso:login` |
| `visible_scope` | object | 可见范围（也是单点登录的可登录范围），见「可见范围」 |
| `group_ids` | number[] | 可发消息的群（会话 ID）；只有 `msg:send` 时可设，见 [open.md](../open.md#可见范围与可发消息的群) |
| `groups` | object[] | 响应里给出 `group_ids` 对应的群：`id`、`name`；解散了的群仍列出，但不能再发 |
| `ip_allowlist` | string[] | IP 白名单：IPv4、IPv6 地址或 CIDR，最多 50 条；有服务端权限时必填；保存时统一写法、去掉重复的，规则同 [admin.md](admin.md#登录限制与密码策略) 的 `ip_allowlist` |
| `redirect_uris` | string[] | 登录回跳地址（OIDC 的 redirect\_uri 或 CAS 的 service），最多 10 个，必须是 `https://`；有 `sso:login` 时必填 |
| `logout_url` | string | 单点退出地址，必须是 `https://`；不填则不发退出通知 |
| `home_url` | string | 工作台首页地址，必须是 `https://`；填了且有 `sso:login`，就出现在可登录范围内员工的工作台 |
| `sso_protocol` | string | `oidc` 或 `cas`；有 `sso:login` 时必填 |
| `oidc_public_client` | boolean | 没有后端的系统（只用 PKCE、不用 secret），仅 `oidc` |
| `status` | string | `active`（启用）或 `disabled`（已停用） |
| `secret_last4` | string | 当前 secret 的末 4 位，用于核对（原型“Secret ••••••••••••1a2b”） |
| `old_secret_expires_at` | string \| null | 轮换后旧 secret 的失效时间；没有旧 secret 时为 null |
| `created_by` | object | 登记人 `UserRef` |
| `created_at` | string | 登记时间 |
| `updated_at` | string | 最近修改时间 |
| `disabled_at` | string \| null | 停用时间 |
| `last_called_at` | string \| null | 最近一次调用开放接口或单点登录的时间（原型“最近调用”），调用频繁时最多晚 10 秒 |

### 可见范围

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `all` | boolean | 全部人员 |
| `dept_ids` | number[] | 部门 ID，含它的全部下级部门 |
| `user_ids` | number[] | 单独加入的人员 |
| `depts` | object[] | 只在响应里出现：`dept_ids` 对应的 `DeptRef`，没有时为空数组；请求里不传 |
| `users` | object[] | 只在响应里出现：`user_ids` 对应的 `UserRef`，没有时为空数组；请求里不传 |

- `all` 为 true 时忽略 `dept_ids`、`user_ids`。
- 有 `msg:send`、`contact:read` 或 `sso:login` 时，可见范围不能为空（`all` 为 false 且两个列表都为空时返回 `invalid_request`）。
- 一人属多个部门时，任一部门在范围内即可。

### 校验

| 规则 | 不满足时 |
| --- | --- |
| `scopes` 只能取四个值，至少一个 | `invalid_request`，`fields.scopes` |
| 有服务端权限时 `ip_allowlist` 必填（[open.md](../open.md#ip-白名单与-https)） | `invalid_request`，`fields.ip_allowlist` |
| 有 `sso:login` 时 `sso_protocol`、`redirect_uris` 必填；没有时不能填 `sso_protocol`（`not_allowed`） | `invalid_request` |
| 可见范围里新选的部门、人员必须存在；已经选了的后来被删除，不妨碍改别的设置，群也一样 | `invalid_request` |
| `group_ids` 只在有 `msg:send` 时允许，群必须存在且未解散 | `invalid_request` |
| 地址类字段必须是 `https://`，不带片段（`#…`），最多 2048 字符；CAS 的回跳地址不带查询参数 | `invalid_request` |
| `oidc_public_client` 只在 `sso_protocol` 为 `oidc` 时允许 | `invalid_request` |
| `name` 与别的应用重名（不分大小写），或与本系统自带的应用同名 | `conflict` |
| 自定义 `app_id` 已被使用 | `app_id_taken`（409） |

## 系统管理员：应用

### GET /api/v1/admin/apps

响应 200：`{"items": [应用对象, ...]}`，按登记时间倒序，不分页（应用数量少）。

- 后台页“已登记应用”的统计（共几个、几个启用）由客户端按列表算。

### POST /api/v1/admin/apps

登记新应用。

请求：应用对象里可写的字段：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `app_id` | 否 | 自定义应用 ID：3–32 个小写字母、数字或连字符，以字母开头，例如 `sso-test`；不填时服务端生成（`app` 加 12 位十六进制） |
| `name` | 是 | — |
| `desc`、`contact` | 否 | — |
| `scopes` | 是 | — |
| `visible_scope` | 视权限 | 见「可见范围」 |
| `group_ids`、`ip_allowlist`、`redirect_uris`、`logout_url`、`home_url`、`sso_protocol`、`oidc_public_client` | 视权限 | 见「校验」 |

响应 201：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `app` | object | 新的应用对象 |
| `app_secret` | string | 应用密钥，以 `sk_` 开头（32 字节随机数编码）；**只在这次响应里出现**，服务端用主密钥加密保存，之后不能再查看 |

- 新应用为启用状态。客户端显示 secret 时提示“只显示这一次，关闭后不能再查看”，关闭弹窗后不保留。

示例：

```json
{
  "name": "巡检脚本",
  "desc": "机房巡检结果和告警通知",
  "contact": "信息技术部 赵磊",
  "scopes": ["msg:send"],
  "visible_scope": {"all": false, "dept_ids": [3], "user_ids": []},
  "group_ids": [1031],
  "ip_allowlist": ["10.10.2.0/24"]
}
```

```json
{
  "app": {
    "id": 7, "app_id": "app7c2e91d4b03a", "name": "巡检脚本", "desc": "机房巡检结果和告警通知", "contact": "信息技术部 赵磊",
    "kinds": ["server"], "scopes": ["msg:send"],
    "visible_scope": {"all": false, "dept_ids": [3], "user_ids": [], "depts": [{"id": 3, "name": "信息技术部"}], "users": []},
    "group_ids": [1031], "groups": [{"id": 1031, "name": "监控告警群"}],
    "ip_allowlist": ["10.10.2.0/24"], "redirect_uris": [], "logout_url": "", "home_url": "", "sso_protocol": "", "oidc_public_client": false,
    "status": "active", "secret_last4": "f356", "old_secret_expires_at": null,
    "created_by": {"id": 9, "display_name": "王强"}, "created_at": "2027-01-11T01:20:00.000Z", "updated_at": "2027-01-11T01:20:00.000Z",
    "disabled_at": null, "last_called_at": null
  },
  "app_secret": "sk_…"
}
```

错误：`invalid_request`（400，`details.fields`）、`conflict`（409，重名）、`app_id_taken`（409）、`forbidden`（403）。

### GET /api/v1/admin/apps/{id}

响应 200：应用对象。不存在或是本系统自带的应用返回 `not_found`。

### PATCH /api/v1/admin/apps/{id}

修改应用，只改请求里出现的字段；可改字段同登记（`app_id` 不能改）。响应 200：修改后的应用对象。

- 改权限范围、可见范围、可发消息的群、IP 白名单立即生效：已签发的令牌不变，但下一次调用按新设置校验。
- 去掉 `sso:login` 或缩小可见范围，不影响员工已在接入系统里的登录，只影响之后的登录。
- 操作日志记录改了哪些字段、改前和改后的值（`detail.changes`，格式同 [admin.md](admin.md) 的系统设置）；和原来一样时什么也不改，也不写日志。

错误：同登记，另有 `not_found`（404）。

### POST /api/v1/admin/apps/{id}/disable

停用应用。请求体无；响应 200：应用对象（`status` 为 `disabled`）。

停用后（原型 AdminApps 的确认框）：

- 已签发的访问令牌立即失效，开放接口调用返回 `app_disabled`；
- 单点登录随即拒绝，统一登录页显示应用已停用；
- 工作台入口对所有人隐藏；
- 配置和凭证保留，可以随时重新启用。

### POST /api/v1/admin/apps/{id}/enable

重新启用。请求体无；响应 200：应用对象。已经是启用（或停用）状态时再调一次，按成功返回，不写操作日志。之前签发的令牌不恢复，需要重新换令牌。

### POST /api/v1/admin/apps/{id}/rotate-secret

轮换凭证。请求体无。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `app_secret` | string | 新 secret，**只在这次响应里出现** |
| `old_secret_expires_at` | string | 旧 secret 失效时间：现在起 24 小时 |

- 新 secret 立即可用；旧 secret 在 24 小时内仍可换令牌、做 OIDC 客户端认证，之后失效（原型：“旧凭证 24 小时后失效，请通知对接方尽快更换”）。
- 24 小时内再次轮换，更早的那个旧 secret 立即失效（只保留一个旧 secret）。
- 已签发的访问令牌不受影响，到期为止。

### PUT /api/v1/admin/apps/{id}/icon

上传或替换图标。

- 请求体是图片本身，`Content-Type: image/png` 或 `image/jpeg`，最大 256 KB。
- 边长最大 2048 像素（很小的文件解开后可以占很多内存）；超过时返回 `invalid_request`（`fields.body` 为 `size_out_of_range`）。
- 服务端从中间裁成正方形、缩放到 128×128 像素、转成 PNG 保存。
- 响应 200：`{"icon_url": "/api/v1/apps/7/icon?v=3"}`。

错误：`invalid_request`（`Content-Type` 不是 `image/png`、`image/jpeg` 时 `fields.content_type` 为 `invalid`；内容不是能识别的 PNG 或 JPEG、无法解码时 `fields.body` 为 `invalid_image`）、`payload_too_large`。

### DELETE /api/v1/admin/apps/{id}/icon

删除图标，响应 204；之后客户端显示名称首字。版本号（`icon_url` 的 `v`）不归零，再上传时接着加 1，客户端不会用到缓存的旧图。

### GET /api/v1/admin/apps/group-options

登记应用时选“可发消息的群”：按群名搜索群聊。只返回群的 ID、名称和人数，不返回成员和消息。

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `q` | string | 是 | 群名关键字，1–32 字 |
| `limit` | number | 否 | 默认 20，最大 50 |

响应 200：`{"items": [{"id": 1031, "name": "监控告警群", "member_count": 9}]}`

- 只返回未解散的群聊，不返回单聊和应用会话；按群名排，关键字不分大小写。

### GET /api/v1/admin/apps/calls

调用记录（原型 AdminApps“调用记录”）：开放接口调用、单点登录、单点退出通知的摘要（时间、应用、事件、结果、IP），最近 90 天，不含消息内容。

- 数据从操作日志里本模块的动作读出（[open.md](../open.md#操作日志)、[sso.md](../sso.md#操作日志)），不另建表。记录 ID 就是对应操作日志的 ID；单点退出通知的每次尝试各写一条操作日志，列表里按同一条通知合并成一条，ID 取第一次尝试的，`result` 显示最近一次尝试的结果。
- 完整的操作日志也由系统管理员在操作日志页查（[audit.md](audit.md)）。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `from`、`to` | string | 否 | 时间范围（RFC 3339）；都不传时为最近 24 小时，只传 `to` 时从它往前 24 小时；最早只能查到 90 天前，更早的 `from` 按 90 天前算 |
| `app_id` | number | 否 | 应用的数字 ID |
| `result` | string | 否 | `success`（成功）或 `failed`（含失败、被拒绝和重试中） |
| `limit`、`cursor` | — | 否 | 游标分页 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 调用记录，按时间倒序 |
| `next_cursor` | string | 下一页游标 |
| `total` | number | 符合条件的总条数（原型“今天 · 6 条”） |
| `failed` | number | 其中未成功的条数（原型“2 条未成功”） |

调用记录：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 记录 ID |
| `at` | string | 时间 |
| `app` | object | `id`、`name`；名称取现在的 |
| `event` | string | 事件，见下表 |
| `summary` | string | 摘要，例如“发消息给群 · 监控告警群”“单点登录 · 李娜（OIDC）”“上传文件 · 夜间备份报告.pdf”“读取通讯录 · 应用已停用” |
| `result` | string | `success`、`failed`、`rejected`（被拒绝，如应用已停用、缺权限、IP 不在白名单）、`retrying`（重试中） |
| `attempts` | number | 尝试次数；单点退出通知的多次重试合并为一条，这里是已尝试的总次数，含立即重发之后的 |
| `can_retry` | boolean | 能否“立即重发”：只有失败的单点退出通知为 true；它的死信已经在后台放弃的为 false |
| `error_code` | string | 失败时的错误码，如 `app_disabled`；单点登录和退出通知为「最近登录」的 `result`，如 `out_of_scope`、`notify_failed`；成功时不出现 |
| `ip` | string | 来源 IP（单点退出通知为空） |
| `request_id` | string | 开放接口的请求编号（`X-Request-Id`），没有时不出现 |
| `http_status` | number | 返回的 HTTP 状态，或退出通知收到的状态；没有时不出现 |
| `latency_ms` | number | 耗时，毫秒 |

| event | 含义 |
| --- | --- |
| `token` | 换访问令牌 |
| `send` | 发消息，还没读到发给谁就被拒绝了（应用停用、来源 IP 不对、缺权限、请求太多或请求体不对） |
| `send_user` | 发消息给个人 |
| `send_group` | 发消息给群 |
| `recall` | 撤回消息 |
| `card_update` | 更新卡片 |
| `contact_read` | 读取通讯录 |
| `contact_resolve` | 按工号等换 user\_id |
| `file_upload` | 上传文件 |
| `sso_login` | 单点登录 |
| `slo_notify` | 单点退出通知 |

- 单点登录的 `result`：密码错误、账号已锁定为 `failed`，其余没成功的为 `rejected`。
- 单点退出通知的 `at` 是第一次尝试的时间，摘要、状态和耗时是最近一次的；重发了还没有结果时 `result` 为 `retrying`。
- 反复失败的调用合并后只有一条（[open.md](../open.md#操作日志)），这里也只列一条。
- 原型的“详情”按钮展示同一条记录的 `error_code`、`ip`、`request_id`、`http_status`、`latency_ms`，不另设接口。

### POST /api/v1/admin/apps/calls/{call_id}/retry

立即重发一条失败的单点退出通知（原型“立即重发”）。请求体无。

- 响应 200：该调用记录，`result` 为 `retrying`；重发的结果写进新的操作日志，列表里仍合并在这条记录下显示。
- 重发就是把这条通知的死信重新投递，和在后台“运行概览”里重新投递死信（[monitor.md](monitor.md)）一样；失败后再按 10 秒、1 分钟、5 分钟、30 分钟自动重试。
- 记录不是单点退出通知、不是失败状态（含正在重试的）或死信已经放弃：返回 `conflict`。没有这条记录：返回 `not_found`。

## 系统管理员：群机器人

### 全局设置对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `enabled` | boolean | 允许群主和群管理员添加群机器人。关闭后所有群机器人停止推送，已有配置保留；重新开启后按各自的状态恢复 |
| `scope` | string | `all`：所有群；`depts`：只允许指定部门的群 |
| `dept_ids` | number[] | `scope` 为 `depts` 时的部门，含下级部门 |
| `depts` | object[] | 响应里给出部门的 `DeptRef` |

- `scope` 为 `all` 时不保存 `dept_ids`，响应里是空数组。已经选了的部门后来被删除，不妨碍改别的设置，但这个部门的群不再允许。
- 群属于哪个部门：部门群取对应部门，普通群取群主的主部门（见 [hooks.md](../hooks.md#全局关闭与部门限制)）。
- 默认值：`enabled` 为 true，`scope` 为 `all`，即上线时群机器人就开启、所有群可加。

### GET /api/v1/admin/robots/settings

响应 200：全局设置对象。

### PUT /api/v1/admin/robots/settings

请求：全局设置对象（`enabled`、`scope`、`dept_ids`）。响应 200：新的全局设置对象。

- 立即生效：关闭或不在允许部门的群里，机器人的推送返回 `feature_disabled` 或 `robot_dept_not_allowed`（[hooks.md](../hooks.md)），群设置里显示原因。

错误：`invalid_request`（`scope` 为 `depts` 但 `dept_ids` 为空，或部门不存在）。

### GET /api/v1/admin/robots

全部群的机器人（原型 AdminApps“群机器人”），新添加的在前；不含已删除的，也不含已解散的群里的。

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `conv_id` | number | 否 | 只看某个群 |
| `status` | string | 否 | `active` 或 `disabled` |
| `limit`、`cursor` | — | 否 | 游标分页 |

响应 200：`{"items": [...], "next_cursor": "..."}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `robot` | object | 机器人对象（含 `ip_allowlist`），见「机器人对象」 |
| `conv` | object | 所在群：`id`、`name` |
| `today_count` | number | 今日推送成功的条数（按服务器所在时区的自然日） |

### POST /api/v1/admin/robots/{robot_id}/disable、POST /api/v1/admin/robots/{robot_id}/enable

系统管理员停用或恢复某个机器人。请求体无；响应 200：机器人对象。

- 系统管理员停用的机器人 `disabled_by_admin` 为 true，群主和群管理员不能自行启用（返回 `robot_disabled_by_admin`），可以删除。群里自己停用的，系统管理员还可以再停用一次，效果相同。
- 已经是要改成的状态时按成功返回，不写操作日志。机器人不存在、已删除或所在群已解散时返回 `not_found`。

## 统一认证设置

### 设置对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `session_ttl` | number | 单点登录会话有效期，秒：14400（4 小时）、28800（8 小时，默认）、43200（12 小时） |
| `idle_timeout` | number | 空闲超时，秒：1800（30 分钟）、3600（1 小时）、7200（2 小时，默认）、14400（4 小时）；不能大于 `session_ttl` |
| `slo_enabled` | boolean | 单点退出：在本系统退出时通知已登录的接入系统一起退出，默认开 |
| `workbench_login_enabled` | boolean | 从工作台免密打开：已登录的客户端用一次性登录码直接打开接入系统，默认开 |

- 只接受上面列出的取值（原型的下拉选项），其他值返回 `invalid_request`。
- 四个字段缺一个或者为 null 就返回 `invalid_request`；`idle_timeout` 大于 `session_ttl` 时 `fields` 里是 `greater_than_session_ttl`。
- 有效期和空闲超时对所有单点登录会话一样生效，包括浏览器端登录聊天时建立的会话。
- 会话的规则见 [sso.md](../sso.md#单点登录会话)；免密打开见 [sso.md](../sso.md#工作台免密打开) 和 [http/workbench.md](workbench.md)。

### GET /api/v1/admin/sso

统一认证页的全部数据（原型 AdminDirSync）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `issuer` | string | 签发方，如 `https://im.local` |
| `discovery_url` | string | OIDC 发现地址 |
| `cas_url` | string | CAS 地址，如 `https://im.local/cas` |
| `settings` | object | 设置对象 |
| `keys.current` | object | 当前签名密钥：`kid`、`alg`（RS256）、`created_at` |
| `keys.previous` | object \| null | 轮换后还在保留期的旧密钥：`kid`、`alg`、`created_at`、`expires_at`（从 JWKS 删除的时间）；没有时为 null |
| `today.logins` | number | 今日单点登录次数（原型“今天 · 15 次”），含没成功的；“今日”按服务器所在时区 |
| `today.rejected` | number | 其中没成功的次数（原型“2 次被拒绝”），含密码错误 |
| `apps` | object[] | 接入的系统，见下表 |

接入的系统（权限范围含 `sso:login` 的应用，含停用的，新登记的在前）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `app` | object | `id`、`name` |
| `icon_url` | string | 图标，没有时不出现 |
| `protocol` | string | `oidc` 或 `cas` |
| `client_id` | string | OIDC 的 client\_id（即 `app_id`），CAS 时不出现 |
| `service_url` | string | CAS 的第一个回跳地址，OIDC 时不出现 |
| `visible_scope` | object | 可登录范围，结构同应用的可见范围 |
| `today_logins` | number | 今日登录次数 |
| `status` | string | `active` 或 `disabled` |

```json
{
  "issuer": "https://im.local",
  "discovery_url": "https://im.local/.well-known/openid-configuration",
  "cas_url": "https://im.local/cas",
  "settings": {"session_ttl": 28800, "idle_timeout": 7200, "slo_enabled": true, "workbench_login_enabled": true},
  "keys": {"current": {"kid": "k-20270111-01", "alg": "RS256", "created_at": "2027-01-11T01:00:00.000Z"},
           "previous": {"kid": "k-20261221-01", "alg": "RS256", "created_at": "2026-12-21T02:00:00.000Z", "expires_at": "2027-01-12T01:00:00.000Z"}},
  "today": {"logins": 15, "rejected": 2},
  "apps": [
    {"app": {"id": 6, "name": "CAS 测试客户端"}, "protocol": "cas", "service_url": "https://cas-test.unit.local/login/cas",
     "visible_scope": {"all": false, "dept_ids": [3], "user_ids": [], "depts": [{"id": 3, "name": "信息技术部"}], "users": []},
     "today_logins": 3, "status": "active"},
    {"app": {"id": 5, "name": "单点登录测试系统"}, "protocol": "oidc", "client_id": "sso-test",
     "visible_scope": {"all": false, "dept_ids": [3], "user_ids": [], "depts": [{"id": 3, "name": "信息技术部"}], "users": []},
     "today_logins": 12, "status": "active"}
  ]
}
```

- 密码规则和错误锁定在“登录与终端”页设置（[http/admin.md](admin.md)），对所有接入系统一同生效，本页只显示说明。

### PUT /api/v1/admin/sso/settings

请求：设置对象（四个字段都要给）。响应 200：新的设置对象。

- `session_ttl` 只影响之后新建的会话；`idle_timeout` 立即按新值判断。
- 关闭 `workbench_login_enabled` 后，工作台不再签发一次性登录码，已签发未使用的登录码也不能再用（[sso.md](../sso.md#工作台免密打开)）。

### POST /api/v1/admin/sso/keys/rotate

轮换 id\_token 的签名密钥。请求体无；响应 200：`{"current": {...}, "previous": {...}}`，结构同 `keys`。

- `kid` 里的序号是当天第几把，按东八区的日期算。
- 新密钥立即用于签名；旧密钥在 JWKS 里保留 24 小时供验签。24 小时内再次轮换，更早的旧密钥立即删除。

### GET /api/v1/admin/sso/logins

最近登录（原型 AdminDirSync“最近登录”）：单点登录、单点退出和退出通知的记录，最近 90 天。

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `from`、`to` | string | 否 | 时间范围，规则同「调用记录」：都不传时为最近 24 小时，只传 `to` 时从它往前 24 小时，最早 90 天前 |
| `app_id` | number | 否 | 应用的数字 ID |
| `result` | string | 否 | `success` 或 `failed`（含被拒绝和通知失败） |
| `limit`、`cursor` | — | 否 | 游标分页 |

响应 200：`{"items": [...], "next_cursor": "...", "total": 15, "rejected": 2}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 记录 ID |
| `at` | string | 时间 |
| `user` | object \| null | 用户 `UserRef`；工号不存在时为 null |
| `username` | string | 输入的工号（`user` 为 null 时用它显示） |
| `app` | object \| null | 接入系统 `id`、`name`；会话结束（`logout`）只在经 `/cas/logout` 退出、带着登记过的 `service` 时有，其余（例如退出聊天）为 null |
| `protocol` | string | `oidc` 或 `cas`；`app` 为 null 时不出现 |
| `event` | string | `login`（登录）、`logout`（单点登录会话结束）、`logout_notify`（退出通知） |
| `method` | string | 登录方式：`password`（输入密码）、`session`（已有会话）、`workbench`（工作台免密打开）；非登录事件不出现 |
| `result` | string | 见下表 |
| `ip` | string | 员工浏览器的 IP；退出通知为空 |

| result | 原型文案 |
| --- | --- |
| `success` | 成功 |
| `wrong_password` | 密码错误 |
| `account_locked` | 账号已锁定 |
| `account_disabled` | 账号已停用 |
| `out_of_scope` | 不在可登录范围 |
| `app_unavailable` | 应用已停用 |
| `wrong_account` | 不是接入系统指定的账号 |
| `notify_retrying` | 通知失败，重试中 |
| `notify_failed` | 通知失败 |
| `ip_not_allowed`、`registration_pending`、`registration_rejected`、`password_change_required` | 统一登录页返回的同名错误码（[sso.md](../sso.md#操作日志)），文案同登录页 |

- 只含时间、人员、应用、事件、结果、IP，不含消息内容，最近 90 天。
- 一条退出通知试了几次也只列一条：`id`、`at` 取第一次的，`result` 是最近一次的。
- `rejected` 是除 `success` 以外的条数，含密码错误和通知失败。
- 页面右上的“操作日志”打开后台的操作日志页（[audit.md](audit.md)），按 `sso.` 开头的动作筛选。

## 群主和群管理员：群机器人

### 机器人对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 机器人 ID；消息里机器人的 `sender_id` |
| `conv_id` | number | 所在群 |
| `name` | string | 名称，1–16 字，例如“告警机器人” |
| `desc` | string | 说明，最多 32 字，例如“巡检脚本”；卡片底部显示“来自 说明” |
| `format` | string | 兼容格式：`native`（本系统格式）、`wecom`（企业微信）、`dingtalk`（钉钉） |
| `sign_enabled` | boolean | 是否启用签名校验 |
| `ip_allowlist` | string[] | 来源 IP 白名单（IP 或 CIDR，最多 20 条），空数组表示不限制；保存时统一写法、去掉重复的，规则同 [admin.md](admin.md#登录限制与密码策略) 的 `ip_allowlist`；**只返回给群主、群管理员和系统管理员**，其他人缺省 |
| `status` | string | `active`（已启用）或 `disabled`（已停用） |
| `disabled_by_admin` | boolean | 由系统管理员停用 |
| `created_by` | object | 添加人 `UserRef` |
| `created_at` | string | 添加时间 |
| `last_pushed_at` | string \| null | 最近一次推送成功的时间（原型“最近推送 09:58”） |

- Webhook 地址和签名密钥不在对象里：只在添加和重置时返回一次，服务端只存地址的哈希，之后不能再查看（[hooks.md](../hooks.md#地址与密钥)）。

### GET /api/v1/convs/{conv_id}/robots

本群的机器人列表，群成员都能看（原型 AppMessages 的群信息里显示机器人）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 机器人对象，不含已删除的；按添加时间排序 |
| `can_manage` | boolean | 当前用户能否管理（群主或群管理员）；为 false 时不显示“添加机器人”等入口 |
| `blocked_reason` | string | 本群机器人不能添加和推送的原因：`feature_disabled`（系统管理员已全局关闭）、`robot_dept_not_allowed`（本群所在部门不允许）；可用时不出现 |
| `max_robots` | number | 每个群最多几个机器人（10） |

错误：`not_member`（不是群成员）、`not_found`（会话不存在、不是群聊或已解散）。

### POST /api/v1/convs/{conv_id}/robots

添加机器人。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 是 | 名称 |
| `desc` | string | 否 | 说明 |
| `format` | string | 是 | `native`、`wecom` 或 `dingtalk`；原型默认选“本系统格式” |
| `sign_enabled` | boolean | 否 | 启用签名校验，默认 false |
| `ip_allowlist` | string[] | 否 | 来源 IP 白名单 |

响应 201：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `robot` | object | 机器人对象 |
| `credentials.webhook_url` | string | Webhook 地址，**只显示这一次** |
| `credentials.sign_secret` | string | 签名密钥（`SEC` 开头），只在启用签名时出现，**只显示这一次** |

```json
{
  "robot": {"id": 12, "conv_id": 1031, "name": "告警机器人", "desc": "巡检脚本", "format": "wecom", "sign_enabled": true,
            "ip_allowlist": ["10.10.2.15"], "status": "active", "disabled_by_admin": false,
            "created_by": {"id": 9, "display_name": "王强"}, "created_at": "2027-01-11T01:30:00.000Z", "last_pushed_at": null},
  "credentials": {"webhook_url": "https://im.local/hooks/robot/Qx3m…", "sign_secret": "SEC…"}
}
```

- Webhook 地址里的服务器地址就是客户端访问本服务器用的地址（用域名访问得到域名，用 IP 访问得到 IP），两种写法都能推送；重置地址时相同。
- 检查顺序：群和身份 → 字段 → 全局设置和部门 → 上限。
- 原型的添加对话框在“添加”前就显示 Webhook 地址；本接口在添加后才返回地址（地址随机器人创建），界面改为添加成功后显示地址和“复制”，提示“只显示这一次”。
- 添加、删除机器人不在群里发系统提示；成员在群信息的机器人列表里能看到。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 字段缺失、超长，`format` 不合法，IP 格式不对 |
| `forbidden` | 403 | 不是群主或群管理员 |
| `not_member` | 403 | 不是群成员 |
| `feature_disabled` | 403 | 系统管理员已全局关闭群机器人 |
| `robot_dept_not_allowed` | 403 | 本群所在部门不允许添加机器人 |
| `not_found` | 404 | 会话不存在、不是群聊或已解散 |
| `robot_limit_reached` | 409 | 本群机器人已达上限 |

### PATCH /api/v1/convs/{conv_id}/robots/{robot_id}

修改 `name`、`desc`、`format`、`sign_enabled`、`ip_allowlist`，只改出现的字段。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `robot` | object | 修改后的机器人对象 |
| `credentials.sign_secret` | string | 只在 `sign_enabled` 从 false 改为 true 时出现：新生成的签名密钥，只显示一次 |

- 关闭签名再打开会生成新的密钥，旧密钥作废。
- 系统管理员全局关闭或本群所在部门不允许时不能修改；停用、启用、重置和删除不受影响。

错误：同添加，另有 `not_found`（机器人不存在或不属于本群）。

### POST /api/v1/convs/{conv_id}/robots/{robot_id}/disable、enable

停用、启用。请求体无；响应 200：机器人对象。

- 停用后推送返回 `robot_disabled`；启用后恢复。
- 已经是要改成的状态时按成功返回，不写操作日志；系统管理员停用的，群里再停用一次仍算系统管理员停用的。
- 系统管理员停用的机器人不能在这里启用：返回 403 `robot_disabled_by_admin`。

### POST /api/v1/convs/{conv_id}/robots/{robot_id}/reset-key

重置 Webhook 地址：旧地址立即失效。请求体无；响应 200：`{"webhook_url": "https://im.local/hooks/robot/…"}`，只显示一次。

### POST /api/v1/convs/{conv_id}/robots/{robot_id}/reset-sign-secret

重置签名密钥：旧密钥立即失效。只能在已启用签名时调用，否则返回 `invalid_request`。请求体无；响应 200：`{"sign_secret": "SEC…"}`，只显示一次。

### DELETE /api/v1/convs/{conv_id}/robots/{robot_id}

删除机器人，响应 204。

- 地址立即失效；机器人从列表消失。系统管理员停用的也可以删除。
- 它已发出的消息保留，名称仍按 `GET /api/v1/apps/lookup` 取得（状态为 `deleted`）。

## 普通用户：应用和机器人信息

### GET /api/v1/apps/lookup

按 ID 批量查应用和机器人的显示信息：会话列表、消息气泡、应用信息面板用（原型 AppMessages）。客户端可按 ID 缓存，打开应用信息面板时再刷新。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `app_ids` | number[] | 否 | 应用的数字 ID（消息的 `sender_id`），重复参数传多个：`?app_ids=5&app_ids=7`；最多 100 个 |
| `robot_ids` | number[] | 否 | 机器人 ID，最多 100 个 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `apps` | object[] | 应用信息，见下表；不存在的 ID 不返回 |
| `robots` | object[] | 机器人信息；只返回当前用户所在（或曾经在）的群里的机器人，其余不返回 |

应用信息：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 应用的数字 ID |
| `name` | string | 名称 |
| `icon_url` | string | 图标地址，没有时不出现，客户端显示名称首字 |
| `desc` | string | 说明（原型“审批进度和结果都在这里通知”） |
| `builtin` | boolean | 本系统自带的应用（如 AI 助手），界面显示“本系统自带” |
| `can_do` | string[] | “能做什么”，服务端按权限范围生成的短句，自带应用由所属模块提供；还没有时是空数组。AI 助手的随各项能力接上逐句增加 |
| `cannot_do` | string[] | “不能做什么”，例如“看不到你和别人的聊天” |
| `status` | string | `active` 或 `disabled` |

第三方应用的 `can_do` 按权限范围生成：

| 权限范围 | 短句 |
| --- | --- |
| `msg:send` | 给你发通知和卡片消息 |
| `contact:read` | 读取通讯录里的姓名、部门和工号 |
| `file:upload` | 在消息里发送文件 |
| `sso:login` | 用你的账号登录该系统 |

第三方应用的 `cannot_do` 固定为“看不到你和别人的聊天”“收不到你的回复”。

机器人信息：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 机器人 ID |
| `conv_id` | number | 所在群 |
| `name` | string | 名称 |
| `desc` | string | 说明，卡片底部“来自 …”用它 |
| `format` | string | 兼容格式 |
| `status` | string | `active`、`disabled` 或 `deleted` |

```json
{
  "apps": [{"id": 7, "name": "巡检脚本", "desc": "机房巡检结果和告警通知", "builtin": false,
            "can_do": ["给你发通知和卡片消息"], "cannot_do": ["看不到你和别人的聊天", "收不到你的回复"], "status": "active"}],
  "robots": [{"id": 12, "conv_id": 1031, "name": "告警机器人", "desc": "巡检脚本", "format": "wecom", "status": "active"}]
}
```

- 两个参数都不传、ID 不是数字、超过 100 个时返回 `invalid_request`。
- 按传入的顺序返回，重复的 ID 只返回一次；停用的应用也返回，旧消息要显示名称。
- 应用的名称、图标不是敏感信息，任何已登录用户都能按 ID 查；不返回权限范围以外的配置（可见范围、IP 白名单、地址等）。
- 原型应用信息面板的“最近推送”（按审批类别统计）属于 V2 的审批助手，V1 不返回。

### GET /api/v1/apps/{id}/icon

取应用图标，响应体是 PNG 图片（`Content-Type: image/png`，`X-Content-Type-Options: nosniff`），带 `Cache-Control: public, max-age=86400`；地址里的 `v` 参数随图标更换变化。

- 不需要登录：统一登录页（登录前）要显示接入系统的图标，工作台、会话列表可以直接放进 `<img>`（[http/workbench.md](workbench.md) 的要求）。图标是系统管理员上传、服务端重新编码过的 PNG，不是敏感信息；知道应用 ID 的人都能看到图标。
- 只返回启用或停用状态应用的图标；本系统自带应用的图标由客户端内置，这里返回 `not_found`。
- 没有图标返回 `not_found`。

## 操作日志

动作命名按 [audit.md](audit.md#action-命名) 的规则。日志里不记 secret、签名密钥、Webhook 地址和令牌。

| 动作 | 谁 | 记什么 |
| --- | --- | --- |
| `open.app.create` | 系统管理员 | 应用、权限范围、可见范围 |
| `open.app.update` | 系统管理员 | 改了哪些字段，改前和改后（技术设计：改权限必须留痕） |
| `open.app.disable`、`open.app.enable` | 系统管理员 | 应用 |
| `open.app.secret_rotate` | 系统管理员 | 应用、旧 secret 失效时间 |
| `open.app.icon_update` | 系统管理员 | 应用 |
| `open.app.call_retry` | 系统管理员 | 调用记录 ID |
| `open.robot.settings_update` | 系统管理员 | 改前和改后 |
| `open.robot.create`、`open.robot.update`、`open.robot.delete` | 群主、群管理员 | 群、机器人、说明、格式、签名开关、IP 白名单（修改时是改前和改后，删除时是删除前的） |
| `open.robot.disable`、`open.robot.enable` | 群主、群管理员、系统管理员 | 群、机器人、操作人角色 |
| `open.robot.key_reset`、`open.robot.sign_secret_reset` | 群主、群管理员 | 群、机器人 |
| `sso.settings.update` | 系统管理员 | 改前和改后 |
| `sso.key.rotate` | 系统管理员 | 新旧 `kid` |
| `open.call.query` | 系统管理员 | 查看调用记录（[翻页不重复写](audit.md#哪些操作写日志)）：筛选条件 |
| `sso.login_record.query` | 系统管理员 | 查看统一认证的最近登录（[翻页不重复写](audit.md#哪些操作写日志)）：筛选条件 |

- 读配置的接口（应用列表和详情、候选群、群机器人设置和列表、统一认证页）不写操作日志；查看调用记录和最近登录含人员和 IP，按“查看个人信息”写（[audit.md](audit.md)）。
- 开放接口调用、机器人推送、单点登录的日志动作见 [open.md](../open.md#操作日志)、[hooks.md](../hooks.md#操作日志)、[sso.md](../sso.md#操作日志)。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **每个群的机器人上限**：10 个（技术设计没写，够一个群接几套告警和构建工具）。
- **群主、群管理员管理机器人的频率**：添加、修改、停用、启用、重置、删除合起来每人每分钟 30 次，超过时返回 429 `rate_limited` 和 `Retry-After`；看列表不限。
- **应用信息谁能查**：任何已登录用户都能按 ID 查应用的名称、图标、说明和能做什么；机器人只返回本人所在或曾在的群里的（显示消息要用，名称和说明不敏感）。
- **应用图标不需要登录就能取**：是（统一登录页在登录前要显示图标，工作台直接用 `<img>`）。
- **群机器人加入、移除时的群内提示**：不发（原型没画，成员在群信息里能看到机器人列表）。
