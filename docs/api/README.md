# 接口文档

本目录是客户端、管理后台、开放接口使用方与服务端对接的依据。

- **结构**以 Go 协议定义为准（`server/internal/protocol`），TypeScript 类型由 `make gen` 生成到 `web/packages/protocol`。
- **本目录**写结构之外的内容：接口做什么、谁能调、参数含义、业务规则、错误码和示例。
- 文档和结构不一致时，以结构为准，并把文档当作缺陷修正。
- 全部接口都已有草案：各交付项开工时照草案写接口桩，发现草案不合适就改草案，按「维护规则」走。

## 维护规则

- 新增或修改接口时，在**同一个合并请求**里更新本目录对应文件，并在本页「变更记录」加一行。
- 每个接口标注状态：
  - **草案**：开工前对齐用；
  - **接口桩**：路由已合并，返回固定示例数据；
  - **已实现**：真实逻辑已合并。
- 接口桩合并后再改字段，合并请求里要写明“协议变更”，并通知使用方。
- 开放接口 `/open/v1` 只增不改，另有 OpenAPI 3 描述（「开放平台与统一认证 · 应用、凭证与开放接口」「开放平台与统一认证 · 开放平台与统一认证验收」产出）。
- 文档里还没定下来的规则，列在各文件末尾的「待确认」里，由负责人确认后改成正式规则；确认前按最保守的方式实现。

## 文件

提供方、使用方都写「模块 · 交付项」；同一模块内省略模块名。

| 文件 | 内容 | 提供方（A） | 使用方 |
| --- | --- | --- | --- |
| README.md（本页） | 通用约定、通用对象、通用错误码、变更记录 | — | 全部 |
| [messages.md](messages.md) | 消息结构与各类消息的内容 | 「即时通讯 · 网关、会话与消息写入」「同步、已读、撤回与群管理」 | 全部聊天界面；搜索、审计、开放接口、AI |
| [ws.md](ws.md) | WebSocket 连接、帧格式、消息与同步帧、event.push 类型总表 | 「账号、组织与登录 · 账号、登录与终端」「即时通讯 · 网关、会话与消息写入」「同步、已读、撤回与群管理」 | C：「账号、组织与登录 · 连接层、登录与注册页」「即时通讯 · 主界面、通讯录、会话列表与文本聊天」「同步引擎、发送队列与消息状态」；B：「即时通讯 · 聊天、同步与本地库」 |
| [http/auth.md](http/auth.md) | 登录、刷新、登出、改密、自助注册、当前用户与角色 | 「账号、组织与登录 · 账号、登录与终端」 | C：「账号、组织与登录 · 连接层、登录与注册页」「管理后台与审计 · 后台框架与公共组件」；B：「账号、组织与登录 · 登录、会话列表、通讯录与“我的”」 |
| [http/org.md](http/org.md) | 通讯录、人员资料、在线状态、个人设置 | 「账号、组织与登录 · 组织、通讯录与可见性」 | C：「即时通讯 · 主界面、通讯录、会话列表与文本聊天」；B：「账号、组织与登录 · 登录、会话列表、通讯录与“我的”」 |
| [http/client.md](http/client.md) | 客户端版本检查、更新清单、下载页数据 | 交付项待确认（见该文件） | C：「部署、运维与高可用 · 安装包、自动更新与下载页」；B：「界面适配与客户端质量 · 适配、发布与兼容性」 |
| [http/convs.md](http/convs.md) | 单聊、群聊、成员与群管理、个人设置、历史分页、已读状态 | 「即时通讯 · 网关、会话与消息写入」「同步、已读、撤回与群管理」 | C：「即时通讯 · 主界面、通讯录、会话列表与文本聊天」「同步引擎、发送队列与消息状态」；B：「即时通讯 · 聊天、同步与本地库」 |
| [http/files.md](http/files.md) | 上传、秒传、分块续传、下载、票据、缩略图、预览 | 「文件与截图 · 文件上传、加密存储与下载」 | C：「文件与截图 · 文件与图片消息」「截图、标注与桌面端文件集成」；B：「文件与截图 · 文件、图片与拍照」 |
| [http/search.md](http/search.md) | 消息、文件、公告检索 | 「即时通讯 · 服务端搜索」 | C：「即时通讯 · 搜索界面」；B：「即时通讯 · 聊天、同步与本地库」 |
| [offline.md](offline.md) | 设备证书与吊销列表、地址表（p2p.peers）、降级消息补传（sync.offline）、签名格式 | 「降级模式 · 证书、地址表与补传」 | C：「降级模式 · 直连插件、降级状态机与恢复合并」；B：「降级模式 · 降级模式」 |
| [http/notices.md](http/notices.md) | 公告发布、接收、已读统计、提醒、撤回 | 「公告与文件库 · 公告、文件库与 Office 预览」 | C：「公告与文件库 · 公告、文件库与预览界面」；B：「公告与文件库 · 公告与文件库」 |
| [http/spaces.md](http/spaces.md) | 文件库空间、目录、权限、回收站、配额 | 「公告与文件库 · 公告、文件库与 Office 预览」 | 同上 |
| [http/workbench.md](http/workbench.md) | 工作台应用列表、一次性登录码 | 「工作台 · 工作台应用列表与免密打开」 | C、B：「工作台 · 工作台页」 |
| [http/admin.md](http/admin.md) | 人员与部门、导入、注册审核、可见性规则、终端管控、系统参数 | 「管理后台与审计 · 管理后台接口」 | A：「管理后台与审计 · 组织管理页面」；C：「管理后台与审计 · 后台框架与公共组件」 |
| [http/monitor.md](http/monitor.md) | 健康与就绪检查、运行指标、告警、后台任务与死信、保留期清理、集群与备份 | 「管理后台与审计 · 保留期清理、后台任务与监控告警」「后台概览与集群备份页面」 | A：「管理后台与审计 · 后台概览与集群备份页面」；运维：「部署、运维与高可用 · imctl、离线包、备份恢复与升级」「双机高可用」 |
| [http/audit.md](http/audit.md) | 审计检索、会话上下文、导出、操作日志、哈希链校验 | 「管理后台与审计 · 审计与操作日志」 | A：「管理后台与审计 · 审计控制台」 |
| [http/apps.md](http/apps.md) | 应用登记与凭证、群机器人管理、统一认证设置、应用信息 | 「开放平台与统一认证 · 应用、凭证与开放接口」「群机器人」「CAS、单点退出与签名密钥」 | A：「开放平台与统一认证 · 后台“应用与机器人”“统一认证”页面」；C：「开放平台与统一认证 · 统一登录页与群机器人界面」「应用消息与卡片显示」；B：「开放平台与统一认证 · 应用消息与卡片显示」 |
| [open.md](open.md) | 开放接口 `/open/v1` | 「开放平台与统一认证 · 应用、凭证与开放接口」「开放平台与统一认证验收」 | 第三方系统、脚本 |
| [hooks.md](hooks.md) | 群机器人 Webhook `/hooks/robot` | 「开放平台与统一认证 · 群机器人」 | 脚本、设备、构建工具 |
| [sso.md](sso.md) | 统一认证：OIDC、CAS、单点退出、统一登录页接口、工作台免密打开 | 「开放平台与统一认证 · OIDC 身份提供」「CAS、单点退出与签名密钥」 | 接入系统；C：「开放平台与统一认证 · 统一登录页与群机器人界面」 |
| [http/ai.md](http/ai.md) | ai.delta 帧、对话助手、会话总结、写作辅助、知识库问答、AI 后台、公网记录审计 | 「AI 助手」里 A 的服务端交付项 | C：「AI 助手 · 对话助手界面」「会话总结、写作辅助与公告起草界面」「知识库问答界面」；B：「AI 助手 · AI 助手会话」；A：「AI 助手 · AI 后台页面」 |

## 通用约定

### 地址

| 用途 | 地址 |
| --- | --- |
| REST 接口 | `https://<服务器>/api/v1/...`，例如 `https://im.local/api/v1/auth/login` |
| WebSocket | `wss://<服务器>/ws` |
| 开放接口 | `https://<服务器>/open/v1/...`，见 [open.md](open.md) |
| 群机器人 | `https://<服务器>/hooks/robot/<key>`，见 [hooks.md](hooks.md) |
| 统一认证 | `/.well-known/openid-configuration`、`/oauth2/*`、`/cas/*`；统一登录页 `/login?sso_req=…` 及其接口 `/api/v1/sso/*`；工作台免密打开 `/sso/workbench`，见 [sso.md](sso.md) |
| 根证书 | `http://<服务器>/ca`（端口 80，给还没信任根证书的浏览器下载），见 [offline.md](offline.md) |
| 开发环境 | `http://127.0.0.1:8080`（`make dev`），WebSocket 为 `ws://127.0.0.1:8080/ws` |
| 健康检查 | `GET /healthz`：进程存活即返回 200 `{"status":"ok","version":"..."}`；`GET /readyz`：MySQL、Redis、RabbitMQ 都可用时 200，否则 503（不检查 Elasticsearch），见 [http/monitor.md](http/monitor.md) |
| 运维接口 | `/api/v1/ops/*`：只经宿主机 Unix 套接字加令牌访问，供 imctl 回写集群状态和备份结果，443 端口上返回 404，见 [http/monitor.md](http/monitor.md#运维接口) |

### 路径与方法

- REST 路径按技术设计「REST 接口分组」：`/api/v1/<分组>/...`。路径段小写，多个词用连字符（如 `/transfer-owner`），路径参数写作 `{conv_id}`。
- 方法：
  - GET 查询；
  - POST 新建，或对某个对象做动作（`POST /.../{id}/<动作>`）；
  - PATCH 部分修改，只改请求里出现的字段；
  - PUT 整体替换，用于设置类对象；
  - DELETE 删除。
- 新建成功返回 201 和新对象；修改和动作成功返回 200 和新状态，没有内容时返回 204。

### 请求与响应

- 请求体和响应体都是 JSON，UTF-8 编码，请求头 `Content-Type: application/json`。例外：文件分块上传的请求体是二进制，下载、缩略图、预览内容的响应体是文件内容，见 [http/files.md](http/files.md)；OIDC、CAS 按各自标准，见 [sso.md](sso.md)。
- 字段名和查询参数用小写加下划线（snake_case），例如 `conv_id`、`created_at`。
- 成功：HTTP 2xx，响应体就是结果对象；没有内容时返回 204。
- 失败：HTTP 4xx 或 5xx，响应体为：

  ```json
  {"err": {"code": "wrong_password", "msg": "密码错误，还可尝试 2 次", "details": {"remaining_attempts": 2}}}
  ```

  - `code`：错误码，客户端只按它判断；
  - `msg`：可以直接展示给用户的中文短句，客户端不解析它；
  - `details`：可选，放展示或处理需要的数据。
- 开放接口 `/open/v1` 的失败格式不同，为 `{code, msg, request_id}`，见 [open.md](open.md)。
- 未知字段：服务端忽略请求里的未知字段；客户端忽略响应里的未知字段，以便服务端新增字段时不破坏旧客户端。

### 认证

- 需要登录的接口在请求头带 `Authorization: Bearer <访问令牌>`。
- 令牌一律不放进 URL，也不写进日志；唯一的例外是浏览器下载用的一次性票据，见 [http/files.md](http/files.md)，访问日志里屏蔽。
- 不需要登录的接口：`/healthz`、登录与注册（[http/auth.md](http/auth.md)）、客户端更新与下载页（[http/client.md](http/client.md)）、根证书（[offline.md](offline.md)）、应用图标 `GET /api/v1/apps/{id}/icon`（[http/apps.md](http/apps.md)）、统一认证的 `/.well-known`、`/oauth2/*`、`/cas/*` 和统一登录页接口（[sso.md](sso.md)）；开放接口和群机器人有各自的认证方式。
- 访问令牌、刷新令牌的获取和续期见 [http/auth.md](http/auth.md)。
- 每个接口在各自文档里写明谁能调：普通用户、群主或群管理员、部门管理员、系统管理员、审计员、应用凭证。系统管理员不能读任何消息内容；审计员不能改任何配置。
- 系统管理员和审计员的每个操作、文件下载与预览、单点登录、开放接口调用都写入操作日志，action 命名见 [http/audit.md](http/audit.md)。

### 数据类型

| 类型 | 格式 | 示例 |
| --- | --- | --- |
| 用户、部门、会话、文件等的 ID | JSON 数字（数据库自增整数） | `1024` |
| 消息 ID | UUIDv7 字符串，小写带连字符，由发送端生成 | `"0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60"` |
| 设备 ID | 字符串，由服务端分配，客户端原样保存和回传，不解析内容 | `"dv_8KQ2..."` |
| HLC 等超过 2^53 的 64 位整数 | 十进制字符串（JavaScript 的数字放不下，见「待确认」） | `"117942505439232001"` |
| 时间点 | RFC 3339，UTC，服务端输出带毫秒；客户端要能解析任意位数的小数秒 | `"2027-01-11T09:30:12.345Z"` |
| 时长 | 秒，整数 | `7200` |
| 文件大小 | 字节，整数 | `2516582` |
| 枚举 | 小写英文字符串，多个词用下划线 | `"same_platform_login"` |

### 通用对象

| 对象 | 字段 | 用途 |
| --- | --- | --- |
| 用户引用 `UserRef` | `id`、`display_name` | 列表、日志里引用一个用户；更多资料按 ID 查 [http/org.md](http/org.md) |
| 部门引用 `DeptRef` | `id`、`name` | 引用一个部门 |
| 消息 `Message` | 见 [messages.md](messages.md) | 所有出现消息的地方 |
| 终端类型 | `windows`、`web`、`android`、`harmony` | 登录、终端列表、地址表 |
| 状态色 `tone` | `ok` 绿、`warn` 橙红、`bad` 红、`info` 紫、`neutral` 灰 | 卡片状态、告警级别等，与设计规范的状态色一致 |

### 分页

- 列表接口用游标分页：请求参数 `limit`（默认 50，最大 200）和 `cursor`（首页不传）。
- 响应为 `{"items": [...], "next_cursor": "..."}`，`next_cursor` 为空或缺省表示没有更多；`items` 为空时返回 `[]`。
- 不分页的小列表也用 `{"items": [...]}`，以便以后加分页不改结构。
- 按会话序号补齐的消息同步不走这套，见 [ws.md](ws.md) 的 `sync.msgs`；搜索用 `search_after` 游标，见 [http/search.md](http/search.md)。
- 例外：后台的人员、注册申请、终端三个列表要显示总数和跳页，用页码分页 `page`、`page_size`，响应带 `total`，见 [http/admin.md](http/admin.md)（待确认）。

### 频率限制

超过限制时返回 429、错误码 `rate_limited`，并带 `Retry-After` 响应头（秒）；WebSocket 上没有响应头，改用 `details.retry_after`。各接口的具体限额写在各自文档里。

### 实时推送

- 服务端主动通知客户端一律走 WebSocket：新消息用 `msg.push`，已读用 `read.push`，其他变化用 `event.push`。
- `event.push` 的全部类型见 [ws.md](ws.md) 的「event.push 类型总表」，字段在各模块文件里定义。
- 推送可能丢失（断线、切换），客户端以同步接口为准：重连后先 `sync.convs` 对账，再按需拉取。

## 通用错误码

各模块自己的错误码写在各自文档里；下面这些所有接口通用。

| code | HTTP 状态 | 含义与客户端处理 |
| --- | --- | --- |
| `invalid_request` | 400 | 参数缺失或格式不对；`details.fields` 列出出错字段，如 `{"fields": {"password": "too_short"}}` |
| `unauthorized` | 401 | 没带令牌，或令牌无效、过期；客户端先刷新令牌再重试一次，刷新失败回登录页 |
| `password_change_required` | 403 | 账号必须先修改密码；客户端进入改密页，此时只能调用改密和登出接口 |
| `forbidden` | 403 | 已登录但没有权限 |
| `not_found` | 404 | 资源或接口不存在，或无权知道它是否存在 |
| `conflict` | 409 | 与现有数据冲突，例如重复创建 |
| `payload_too_large` | 413 | 请求体超过上限 |
| `rate_limited` | 429 | 请求过于频繁，按 `Retry-After` 等待后再试 |
| `internal` | 500 | 服务端内部错误；`msg` 只给通用提示，细节只写服务端日志 |
| `unavailable` | 503 | 依赖的服务暂不可用，例如搜索服务；稍后重试 |

跨模块共用的业务错误码：

| code | HTTP 状态 | 含义与客户端处理 |
| --- | --- | --- |
| `not_member` | 403 | 不是该会话的成员，或已退出、被移出；客户端把会话标为只读 |
| `file_too_large` | 413 | 超过管理员设置的单文件大小上限；`details.max_size` 给出上限（字节） |
| `file_type_not_allowed` | 400 | 文件类型被管理员禁止；`details.ext` 给出被禁止的扩展名 |
| `feature_disabled` | 403 | 功能已被管理员关闭，例如群机器人、工作台免密打开、公网模型 |
| `space_readonly` | 403 | 本人是该文件库空间的只读成员，不能上传、修改；见 [http/spaces.md](http/spaces.md) |
| `space_quota_exceeded` | 409 | 文件库空间剩余容量不足；`details` 带 `quota_bytes`、`used_bytes` |
| `ip_not_allowed` | 403 | 来源 IP 不在允许范围：登录的允许网段（[http/auth.md](http/auth.md)）、应用的 IP 白名单（[open.md](open.md)） |
| `recall_expired` | 403 | 超过撤回时限；`details.limit_seconds` 为时限（秒），见 [ws.md](ws.md) 和 [open.md](open.md) |

## 待确认

1. **HLC 的传输格式**：技术设计「帧格式」示例把 `hlc` 写成 JSON 数字（`117942505439232001`），但它超过 2^53，浏览器里的 JavaScript 会丢失精度。本文档按十进制字符串传，请技术负责人确认后同步改技术设计。
2. **设备 ID 的形式**：技术设计没有规定 devices.id 的类型。本文档定为服务端分配的不透明字符串，客户端不解析。
3. **会话类型 `app`**：技术设计的 conversations.type 只有 direct、group；应用发给个人的消息和 AI 助手需要“用户与应用之间的会话”，本文档加了 `app`，见 [http/convs.md](http/convs.md)。
4. **消息发送者类型 `system`**：技术设计的 messages.sender\_kind 只有 user、app、robot；撤回和群管理产生的系统事件用 `system`，见 [messages.md](messages.md)。
5. **新增的 REST 分组**：技术设计「REST 接口分组」里没有 `/api/v1/workbench`（[http/workbench.md](http/workbench.md)）、`/api/v1/apps`（[http/apps.md](http/apps.md)）、`/api/v1/sso`（[sso.md](sso.md)）、`/api/v1/ops` 和 `/readyz`（[http/monitor.md](http/monitor.md)），本文档按功能需要新增；技术设计里的 `/api/v1/ca` 写在 [offline.md](offline.md)。
6. **撤回和群变化走 `msg.push`**：技术设计「帧类型」把撤回、成员变化、群信息变化列在 `event.push` 里；本文档改为在会话里追加 `system` 消息，经 `msg.push` 推送，能按序号补齐，见 [ws.md](ws.md)。
7. **表结构要补的列**：各文件的「待确认」列出了技术设计数据模型缺的列（如 conversation\_members 的 `left_seq`、`mention_seq`，files 的 `purpose` 和所属消息，users 的资料字段，apps、robots、sso\_sessions 的字段），确认后由技术负责人统一改技术设计。

## 变更记录

| 模块 · 交付项 | 文件 | 变更 |
| --- | --- | --- |
| 工程与技术验证 · 服务端骨架与 CI | README.md、ws.md、http/auth.md | 建立接口文档目录、通用约定和错误码；登录与 WebSocket 连接的草案 |
| 工程与技术验证 · 服务端骨架与 CI | README.md、ws.md、http/auth.md | 开发计划先改为 A 服务端、B 手机端、C 前端与 AI，后改为按功能模块写、不再用任务卡编号；提供方、使用方和本表里的卡号全部改成「模块 · 交付项」；没有接口或字段变更 |
| 工程与技术验证 · 服务端骨架与 CI | README.md | 开发计划改分工：部署、运维与高可用交给单独的运维，管理后台业务页面连同接口归 A；备份记录、集群状态、一键备份的接口改由「管理后台与审计 · 后台概览与集群备份页面」提供；没有接口或字段变更 |
| 全部模块（开工前的接口草案） | 全部文件 | 新增 messages.md、http/org.md、http/client.md、http/convs.md、http/files.md、http/search.md、offline.md、http/notices.md、http/spaces.md、http/workbench.md、http/admin.md、http/monitor.md、http/audit.md、http/apps.md、open.md、hooks.md、sso.md、http/ai.md；补全 ws.md（消息与同步帧、关闭码、event.push 类型总表）和 http/auth.md（手机端提前到 V1、当前用户与角色、本人终端、密码规则）；README 增加文件索引、通用对象、跨模块错误码、页码分页例外和待确认；Go 协议结构补齐全部模块（server/internal/protocol），tygo 增加 time.Time 映射；操作日志的动作名按 http/audit.md 统一。全部为草案，代码没有编译、`make gen` 没有运行 |
