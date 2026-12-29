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
- 文档里还没定下来的规则，列在各文件末尾的「待确认」里，写明由谁定；确认前按最保守的方式实现。各文件末尾的「可调的默认值」是已确认的默认数值，实现时可按实测调整，改了要同步文档。

## 文件

提供方、使用方都写「模块 · 交付项」；同一模块内省略模块名。

| 文件 | 内容 | 提供方（A） | 使用方 |
| --- | --- | --- | --- |
| README.md（本页） | 通用约定、通用对象、通用错误码、变更记录 | — | 全部 |
| [stub.md](stub.md) | 接口桩：启动方法、示例数据、各模块接口在桩里的行为、不模拟的部分和待确认 | 「工程与技术验证 · 服务端骨架与 CI」（临时，各模块真实实现合并时删掉对应部分，全部合并后删除） | C、B 的全部界面交付项 |
| [messages.md](messages.md) | 消息结构与各类消息的内容 | 「即时通讯 · 网关、会话与消息写入」「同步、已读、撤回与群管理」 | 全部聊天界面；搜索、开放接口、AI |
| [ws.md](ws.md) | WebSocket 连接、帧格式、消息与同步帧、event.push 类型总表 | 「账号、组织与登录 · 账号、登录与终端」「即时通讯 · 网关、会话与消息写入」「同步、已读、撤回与群管理」 | C：「账号、组织与登录 · 连接层、登录与注册页」「即时通讯 · 主界面、通讯录、会话列表与文本聊天」「同步引擎、发送队列与消息状态」；B：「即时通讯 · 聊天、同步与本地库」 |
| [http/auth.md](http/auth.md) | 登录、刷新、登出、改密、自助注册、当前用户与角色 | 「账号、组织与登录 · 账号、登录与终端」 | C：「账号、组织与登录 · 连接层、登录与注册页」「管理后台与审计 · 后台框架与公共组件」；B：「账号、组织与登录 · 登录、会话列表、通讯录与“我的”」 |
| [http/org.md](http/org.md) | 通讯录、人员资料、头像、部门群入口、在线状态、个人设置 | 「账号、组织与登录 · 组织、通讯录与可见性」；在线状态：「即时通讯 · 网关、会话与消息写入」 | C：「即时通讯 · 主界面、通讯录、会话列表与文本聊天」；B：「账号、组织与登录 · 登录、会话列表、通讯录与“我的”」 |
| [http/client.md](http/client.md) | 客户端版本检查、更新清单、下载页数据 | 「账号、组织与登录 · 账号、登录与终端」 | C：「部署、运维与高可用 · 安装包、自动更新与下载页」；B：「界面适配与客户端质量 · 适配、发布与兼容性」 |
| [http/convs.md](http/convs.md) | 单聊、群聊、部门群、文件传输助手、成员与群管理、全员禁言、转发与合并转发、单独提醒未读、个人设置与从列表移除、历史分页、已读状态 | 「即时通讯 · 网关、会话与消息写入」「同步、已读、撤回与群管理」 | C：「即时通讯 · 主界面、通讯录、会话列表与文本聊天」「同步引擎、发送队列与消息状态」；B：「即时通讯 · 聊天、同步与本地库」 |
| [http/stickers.md](http/stickers.md) | 收藏的表情：列表、添加、删除、排序 | 「文件与截图 · 文件上传、加密存储与下载」 | C：「文件与截图 · 文件与图片消息」；B：「文件与截图 · 文件、图片与拍照」 |
| [http/files.md](http/files.md) | 上传、秒传、分块续传、下载、票据、缩略图、预览 | 「文件与截图 · 文件上传、加密存储与下载」 | C：「文件与截图 · 文件与图片消息」「截图、标注与桌面端文件集成」；B：「文件与截图 · 文件、图片与拍照」 |
| [http/search.md](http/search.md) | 消息、文件、公告检索 | 「即时通讯 · 服务端搜索」 | C：「即时通讯 · 搜索界面」；B：「即时通讯 · 聊天、同步与本地库」 |
| [offline.md](offline.md) | 设备证书与吊销列表、地址表（p2p.peers）、降级消息补传（sync.offline）、签名格式 | 「降级模式 · 证书、地址表与补传」 | C：「降级模式 · 直连插件、降级状态机与恢复合并」；B：「降级模式 · 降级模式」 |
| [http/notices.md](http/notices.md) | 公告草稿、发布、接收、已读统计、提醒、撤回 | 「公告与文件库 · 公告、文件库与 Office 预览」 | C：「公告与文件库 · 公告、文件库与预览界面」；B：「公告与文件库 · 公告与文件库」 |
| [http/spaces.md](http/spaces.md) | 文件库空间（部门、群、个人）、目录、共享给指定的人、历史版本、链接、权限、回收站、配额 | 「公告与文件库 · 公告、文件库与 Office 预览」 | 同上 |
| [http/workbench.md](http/workbench.md) | 工作台应用列表、一次性登录码 | 「工作台 · 工作台应用列表与免密打开」 | C、B：「工作台 · 工作台页」 |
| [http/admin.md](http/admin.md) | 人员与部门、导入、注册审核、可见性规则、终端管控、系统参数 | 「管理后台与审计 · 管理后台接口」 | A：「管理后台与审计 · 组织管理页面」；C：「管理后台与审计 · 后台框架与公共组件」 |
| [http/monitor.md](http/monitor.md) | 健康与就绪检查、运行指标、告警、后台任务与死信、保留期清理、集群与备份状态（只读） | 「管理后台与审计 · 保留期清理、后台任务与监控告警」「后台概览与集群备份页面」 | A：「管理后台与审计 · 后台概览与集群备份页面」；运维：「部署、运维与高可用 · imctl、离线包、备份恢复与升级」「双机高可用」 |
| [http/audit.md](http/audit.md) | 操作日志、哈希链校验 | 「管理后台与审计 · 操作日志」 | A：「管理后台与审计 · 操作日志页面」 |
| [http/apps.md](http/apps.md) | 应用登记与凭证、群机器人管理、统一认证设置、应用信息 | 「开放平台与统一认证 · 应用、凭证与开放接口」「群机器人」「CAS、单点退出与签名密钥」 | A：「开放平台与统一认证 · 后台“应用与机器人”“统一认证”页面」；C：「开放平台与统一认证 · 统一登录页与群机器人界面」「应用消息与卡片显示」；B：「开放平台与统一认证 · 应用消息与卡片显示」 |
| [open.md](open.md) | 开放接口 `/open/v1` | 「开放平台与统一认证 · 应用、凭证与开放接口」「开放平台与统一认证验收」 | 第三方系统、脚本 |
| [hooks.md](hooks.md) | 群机器人 Webhook `/hooks/robot` | 「开放平台与统一认证 · 群机器人」 | 脚本、设备、构建工具 |
| [sso.md](sso.md) | 统一认证：OIDC、CAS、单点退出、统一登录页接口、工作台免密打开 | 「开放平台与统一认证 · OIDC 身份提供」「CAS、单点退出与签名密钥」 | 接入系统；C：「开放平台与统一认证 · 统一登录页与群机器人界面」 |
| [http/ai.md](http/ai.md) | ai.delta 帧、AI 对话与模型选择、对话助手、会话总结、写作辅助、知识库问答、AI 后台 | 「AI 助手」里 A 的服务端交付项 | C：「AI 助手 · 对话助手界面」「会话总结、写作辅助与公告起草界面」「知识库问答界面」；B：「AI 助手 · AI 助手会话」；A：「AI 助手 · AI 后台页面」 |

## 通用约定

### 地址

| 用途 | 地址 |
| --- | --- |
| 网页 | `https://<服务器>/`（聊天）、`/login`、`/download`、`/admin/`（管理后台），见下面「网页」 |
| REST 接口 | `https://<服务器>/api/v1/...`，例如 `https://im.local/api/v1/auth/login` |
| WebSocket | `wss://<服务器>/ws` |
| 开放接口 | `https://<服务器>/open/v1/...`，见 [open.md](open.md) |
| 群机器人 | `https://<服务器>/hooks/robot/<key>`，见 [hooks.md](hooks.md) |
| 统一认证 | `/.well-known/openid-configuration`、`/oauth2/*`、`/cas/*`；统一登录页 `/login?sso_req=…` 及其接口 `/api/v1/sso/*`；工作台免密打开 `/sso/workbench`，见 [sso.md](sso.md) |
| 根证书 | `http://<服务器>/ca`（端口 80，给还没信任根证书的浏览器下载），见 [offline.md](offline.md) |
| 开发环境 | `http://127.0.0.1:8080`（`make dev`），WebSocket 为 `ws://127.0.0.1:8080/ws` |
| 健康检查 | `GET /healthz`：进程存活即返回 200 `{"status":"ok","version":"..."}`；`GET /readyz`：MySQL、Redis、RabbitMQ 都可用时 200，否则 503（不检查 Elasticsearch），见 [http/monitor.md](http/monitor.md) |
| 运维接口 | `/api/v1/ops/*`：只经宿主机 Unix 套接字加令牌访问，供 imctl 回写集群状态和备份结果，443 端口上返回 404，见 [http/monitor.md](http/monitor.md#运维接口) |

### 网页

- 网页由 im-server 自己提供，和接口同源，前面不另设反向代理。环境变量 `IM_WEB_DIR` 指向网页目录，下面的 `client`、`admin` 各是聊天页和管理后台的前端构建产物（`dist` 的内容）；启动时读进内存，换了文件要重启。缺了哪一个都不启动；不设这个变量时不提供网页，只有接口（本机开发用前端的开发服务器）。
- 返回聊天页的路径：`/`、`/login`（统一登录页）、`/download`（下载页）、`/notices/…`、`/spaces/…`（消息里的公告、文件链接），由页面自己按地址显示。管理后台在 `/admin/` 下，页面地址在 `#` 后面。聊天页要增加别的路径时，服务端也要加（`server/internal/web`）。
- 其余不存在的路径仍返回 JSON 的 404 `not_found`；不存在的脚本、样式也是 404，不回退到网页。
- 缓存：`assets/`、`pdfjs/` 下的文件名或路径带哈希、版本号，可以一直缓存；其余的（含 `index.html`）每次向服务器核对（`no-cache` 加 `ETag`）。
- 页面只能加载本站的脚本、样式和字体，不能有内联脚本和内联样式，见下面的「安全响应头」；页面要用别的来源时，服务端也要改。

### 跨源访问

- 浏览器端和接口同源，用不到。桌面端的页面从安装包里加载，来源是 `http://tauri.localhost`，访问服务器属于跨源：服务端只对这一个来源的 `/api/` 和 `/readyz` 返回跨源响应头（预检结果缓存 2 小时，可读响应头 `Content-Range`、`Retry-After`），其他来源一律没有，浏览器会拦下。
- 跨源请求不能带 Cookie（不返回 `Access-Control-Allow-Credentials`）：桌面端请求时用 `credentials: 'omit'`，令牌放在请求头和请求体里。
- 允许的请求头：`Authorization`、`Content-Type`、`Range`、`If-Range`、`X-Chunk-SHA256`。接口要用别的请求头时，服务端也要加（`server/internal/httpapi/cors.go`）。

### 安全响应头

- 所有响应（包括出错的、80 端口的根证书页）都带下面几个响应头，由服务端统一加（`server/internal/httpapi/headers.go`）：

  | 响应头 | 值 | 作用 |
  | --- | --- | --- |
  | `X-Content-Type-Options` | `nosniff` | 浏览器按写明的类型处理，不自己猜 |
  | `X-Frame-Options` | `DENY` | 不能被别的网页嵌入 |
  | `Referrer-Policy` | `same-origin` | 打开别的系统时不把本系统的地址带过去 |
  | `Content-Security-Policy` | 按响应分三种，见下 | 限制页面能加载和执行什么 |

- 内容安全策略：
  - 聊天页和管理后台：脚本、样式、字体、连接（含 WebSocket）只能是本站的；图片另外允许 `blob:`、`data:`，连接另外允许 `blob:`；脚本另外允许编译 WebAssembly（PDF 预览要用），不允许 `eval`；不能有内联脚本、内联样式和 `<iframe>`。
  - 根证书页 `/ca`：只允许自带的内联样式，没有脚本。
  - 接口和下载：什么都不能加载和执行，文件即使被当作网页打开也没有作用。
- 桌面端的页面不是服务器给的，内容安全策略写在桌面端自己的配置里。
- 不返回 `Strict-Transport-Security`：证书由本系统自己签发，重装证书机构后浏览器会要求重新信任，带了这个响应头用户就没有办法继续打开。

### 访问日志

- 每个请求结束时记一条 JSON 日志：时间、方法、路径、状态码、耗时、字节数、客户端 IP、用户 ID（已登录时）和查询参数名。健康检查和网页文件成功时不记；5xx 记为警告。80 端口（根证书页和跳转 HTTPS）也记。
- 不记请求头、请求体和响应体。查询参数只记名字，值都写成 `***`（里面有下载票据、登录码和搜索关键词）；路径里超过 40 个字符的一段也写成 `***`（群机器人的地址带密钥）。
- 其他服务日志同样不含密码、令牌、票据、消息和文件正文、搜索关键词，也不含各依赖服务的密码；出错时只记编号和错误类型。`server/cmd/imserver/logs_test.go` 按正式方式启动服务核对。

### 路径与方法

- REST 路径按技术设计「REST 接口分组」：`/api/v1/<分组>/...`。路径段小写，多个词用连字符（如 `/transfer-owner`），路径参数写作 `{conv_id}`。
- 方法：
  - GET 查询；
  - POST 新建，或对某个对象做动作（`POST /.../{id}/<动作>`）；
  - PATCH 部分修改，只改请求里出现的字段；
  - PUT 整体替换，用于设置类对象；
  - DELETE 删除。
- 路径末尾多一个斜杠的当作没有这个接口，返回 404，不自动跳转。
- 新建成功返回 201 和新对象；修改和动作成功返回 200 和新状态，没有内容时返回 204。

### 请求与响应

- 请求体要在 30 秒内发完，上传分块、头像、后台导入和开放接口上传文件是 5 分钟；到时间没有发完的，连接直接断开。
- 一次请求的请求头最多 500 个，超过返回 431。HTTP/2 上几个响应轮流发，不按客户端标的优先级（`priority` 请求头、`PRIORITY_UPDATE`）。
- JSON 响应从开始发送算起要在 1 分钟内收完，否则断开；下载、导出和 WebSocket 没有这个限制。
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
- 给接入系统和脚本调的接口，失败格式不同：开放接口 `/open/v1` 为 `{code, msg, request_id}`（[open.md](open.md)），群机器人 `/hooks/robot` 为 `{errcode, errmsg, code}`（[hooks.md](hooks.md)），单点登录 `/oauth2`、`/.well-known` 为 `{error, error_description}`（[sso.md](sso.md)）。这些前缀下不存在的路径和服务端内部错误也用各自的格式。
- 缓存：`/api/` 下的响应默认带 `Cache-Control: no-store`（含错误响应）；能缓存的（头像、应用图标、安装包等）在各自的文档里写明。
- 未知字段：服务端忽略请求里的未知字段；客户端忽略响应里的未知字段，以便服务端新增字段时不破坏旧客户端。

### 认证

- 需要登录的接口在请求头带 `Authorization: Bearer <访问令牌>`。
- 令牌一律不放进 URL，也不写进日志；唯一的例外是浏览器下载用的一次性票据，见 [http/files.md](http/files.md)，访问日志里屏蔽。
- 不需要登录的接口：`/healthz`、登录与注册（[http/auth.md](http/auth.md)）、客户端更新与下载页（[http/client.md](http/client.md)）、根证书（[offline.md](offline.md)）、应用图标 `GET /api/v1/apps/{id}/icon`（[http/apps.md](http/apps.md)）、统一认证的 `/.well-known`、`/oauth2/*`、`/cas/*` 和统一登录页接口（[sso.md](sso.md)）；开放接口和群机器人有各自的认证方式。
- 访问令牌、刷新令牌的获取和续期见 [http/auth.md](http/auth.md)。
- 每个接口在各自文档里写明谁能调：普通用户、群主或群管理员、部门管理员、系统管理员、应用凭证。管理角色只有系统管理员和部门管理员，不设审计员；系统管理员不能读任何消息内容，也没有任何人能查询、导出他人的聊天记录和文件。
- 管理员的写操作和查看个人信息的操作、文件下载与预览、单点登录、开放接口调用都写入操作日志，由系统管理员查看，action 命名见 [http/audit.md](http/audit.md)。

### 数据类型

| 类型 | 格式 | 示例 |
| --- | --- | --- |
| 用户、部门、会话、文件等的 ID | JSON 数字（数据库自增整数） | `1024` |
| 消息 ID | UUIDv7 字符串，小写带连字符，由发送端生成 | `"0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60"` |
| 设备 ID | 字符串，由服务端分配，客户端原样保存和回传，不解析内容 | `"dv_8KQ2..."` |
| HLC 等超过 2^53 的 64 位整数 | 十进制字符串（JavaScript 的数字放不下 2^53 以上的整数） | `"117942505439232001"` |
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
- 例外：后台的人员、注册申请、终端三个列表要显示总数和跳页，用页码分页 `page`、`page_size`，响应带 `total`，见 [http/admin.md](http/admin.md)。

### 频率限制

超过限制时返回 429、错误码 `rate_limited`，并带 `Retry-After` 响应头（秒）；WebSocket 上没有响应头，改用 `details.retry_after`。各接口的具体限额写在各自文档里，没有写的就没有限额；没有对所有接口统一的限额。计数放在 Redis，Redis 不可用时不限制。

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
| `forbidden` | 403 | 已登录但没有权限。少数接口带 `details.fields`，是越权字段名的**数组**，如 `{"fields": ["depts"]}`（管理后台，见 [http/admin.md](http/admin.md)），与 `invalid_request` 的对象不同 |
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
| `space_readonly` | 403 | 本人在这里只有只读权限（只读成员、群解散后的原群主、共享权限为 `view`），不能上传、修改；见 [http/spaces.md](http/spaces.md) |
| `space_quota_exceeded` | 409 | 文件库空间剩余容量不足；`details` 带 `quota_bytes`、`used_bytes` |
| `ip_not_allowed` | 403 | 来源 IP 不在允许范围：登录的允许网段（[http/auth.md](http/auth.md)）、应用的 IP 白名单（[open.md](open.md)） |
| `recall_expired` | 403 | 超过撤回时限；`details.limit_seconds` 为时限（秒），见 [ws.md](ws.md) 和 [open.md](open.md) |

## 变更记录

| 模块 · 交付项 | 文件 | 变更 |
| --- | --- | --- |
| 工程与技术验证 · 服务端骨架与 CI | README.md、ws.md、http/auth.md | 建立接口文档目录、通用约定和错误码；登录与 WebSocket 连接的草案 |
| 工程与技术验证 · 服务端骨架与 CI | README.md、ws.md、http/auth.md | 开发计划先改为 A 服务端、B 手机端、C 前端与 AI，后改为按功能模块写、不再用任务卡编号；提供方、使用方和本表里的卡号全部改成「模块 · 交付项」；没有接口或字段变更 |
| 工程与技术验证 · 服务端骨架与 CI | README.md | 开发计划改分工：部署、运维与高可用交给单独的运维，管理后台业务页面连同接口归 A；备份记录、集群状态、一键备份的接口改由「管理后台与审计 · 后台概览与集群备份页面」提供；没有接口或字段变更 |
| 全部模块（开工前的接口草案） | 全部文件 | 新增 messages.md、http/org.md、http/client.md、http/convs.md、http/files.md、http/search.md、offline.md、http/notices.md、http/spaces.md、http/workbench.md、http/admin.md、http/monitor.md、http/audit.md、http/apps.md、open.md、hooks.md、sso.md、http/ai.md；补全 ws.md（消息与同步帧、关闭码、event.push 类型总表）和 http/auth.md（手机端提前到 V1、当前用户与角色、本人终端、密码规则）；README 增加文件索引、通用对象、跨模块错误码、页码分页例外和待确认；Go 协议结构补齐全部模块（server/internal/protocol），tygo 增加 time.Time 映射；操作日志的动作名按 http/audit.md 统一。全部为草案，代码没有编译、`make gen` 没有运行 |
| 全部模块（待确认项逐条定稿） | 全部文件 | 291 条待确认逐条定稿：草案数值改为「可调的默认值」，与技术设计不同的写法整体采纳（技术设计另行同步），重复项删除，等验证或其他部门的保留并写明由谁定。产品决定：不设审计员、不做消息审计（http/audit.md 只剩操作日志和哈希链，由系统管理员查看；删掉审计员角色和全部审计检索、导出接口）；新增文件传输助手、部门群、全员禁言、合并转发（`chat_record`）、单独提醒未读（`msg_remind`）、从列表移除、自定义表情包（`sticker`、新文件 http/stickers.md）、上传头像、公告草稿、个人空间与共享、历史版本、文件库链接、回收站彻底删除、AI 多对话与模型选择；刷新令牌滑动续期；群人数上限后台可调；部门管理员范围含下级并放开审核、重置密码、新建、禁用、调整部门；集群与备份页只读，删掉一键备份接口；群机器人支持 @ 人；开放接口支持按邮箱换 ID；浏览器登录即建立单点登录会话；删掉 `ai_context_cleared` 系统事件。删除的接口：/api/v1/audit 的消息、文件、会话检索与导出，/api/v1/audit/ai-*，`POST /api/v1/ai/conv`、`POST /api/v1/ai/chat/clear-context`，`POST /api/v1/admin/backups`、`GET /api/v1/ops/backups/queued`；新增错误码 `conv_muted`、`remind_expired`、`sticker_full`、`ai_model_not_allowed`，删除 `role_conflict`、`id_type_unsupported`、`export_*`、`backup_running`、`backup_not_queued`；新增 event.push `msg_remind`、`stickers_changed`、`ai_chat_updated`，告警 `cpu_high`、`ai_queue_backlog`、`ai_providers_down`、`ai_kb_backlog`。仍为草案，代码没有编译、`make gen` 没有运行 |
| 工程与技术验证 · 服务端骨架与 CI（登录接口桩） | stub.md、http/auth.md、README.md | 新增登录接口桩（`server/internal/stub`，`make stub` 或 `IM_STUBS=on` 启动，数据只在内存里）：`/api/v1/auth` 的 login、refresh、logout、me、password、password-policy。新增 stub.md 写明示例账号、各接口在桩里的行为、不模拟的部分和 3 条待确认。协议结构没有改，`make gen` 不涉及；代码没有编译 |
| 工程与技术验证 · 服务端骨架与 CI（WebSocket 接口桩） | stub.md、ws.md、README.md | 新增 WebSocket 接口桩：auth、ping、msg.send、msg.push、sync.convs、sync.msgs、read.mark、read.push（本人其他终端）、conv.watch、kicked；登录接口桩的挤下线、改密、退出改为同时推送 `kicked` 或断开对应连接。stub.md 增加示例会话、WebSocket 的行为和 2 条待确认（退出登录用的关闭码、发现刷新令牌盗用时已建立连接的处理）。协议结构没有改，`make gen` 不涉及；代码没有编译 |
| 工程与技术验证 · 服务端骨架与 CI（其余接口桩） | stub.md、README.md、ws.md、messages.md、offline.md、open.md、hooks.md、sso.md、http/ 下全部文件 | 补全其余接口的接口桩（只经宿主机 Unix 套接字访问的 `/api/v1/ops/*` 除外）：本人终端、自助注册、通讯录与在线状态、客户端发布、会话与群管理、撤回、文件上传下载与预览、收藏表情、文件库、搜索、公告、AI 助手、开放平台、群机器人、统一认证、工作台、降级模式、运行监控、管理后台、操作日志，以及对应的 WebSocket 帧和 `event.push`。登录接口桩补上停用账号 `account_disabled` 和远程擦除 `device_wiped`。各文件的状态改为「接口桩」；stub.md 增加示例部门、示例文件和各模块的示例数据、行为、不模拟的部分和待确认。协议结构没有改动，不需要重新生成类型 |
| 工程与技术验证 · 服务端骨架与 CI（文档与协议结构对齐） | README.md、messages.md、stub.md、http/admin.md、http/ai.md、http/apps.md、http/audit.md、http/client.md、http/convs.md、http/files.md、http/monitor.md、http/notices.md、http/org.md、http/search.md | 修掉文档与协议结构不一致的地方。协议改动（已重新生成 TypeScript 类型）：`PUT /org/presence/idle` 的 `idle`、`conv.watch` 的 `conv_id` 改为必填且能区分没传；本人在线状态的 `manual` 为 false 时也返回；终端对象的 `ip` 总是返回；后台“整体替换”的数组（部门领导、所属部门、可见性规则）能表达清空；文件库详情的 `path` 在根目录下返回空数组；机器人的 `ip_allowlist` 对群主、群管理员总是返回（空数组表示不限制）；可见范围的 `depts`、`users` 总是返回；搜索的 `total_capped`、`degraded`、`important` 总是返回；AI 知识库的 `rebuild_started_at` 从没重建过为 null；公告名单的 `dept_id=0` 表示没有主部门的人；告警规则新增 `bad_condition`；撤回事件新增 `msg_sender_kind`；新增自带应用的固定 ID（AI 助手 1、公告助手 2、系统通知 3）、远程擦除响应结构，以及文件、文件库、表情、公告、统一认证、后台越权错误的 details 结构。文档改动：最低版本断开用 4010；`space_quota_exceeded` 带 `need_bytes`；`forbidden` 的 `details.fields` 是数组；部门成员 `sort` 从 1 开始；`sso.session.cleanup` 的中文名统一为“清理过期的单点登录会话”；`switchover_ready` 与 `redundant` 条件相同；备份 `finished_at` 可为 null；补全概览示例的集群数据；公告列表示例按发布时间倒序；`scope-count` 补 `not_found`；提醒未读、图片和表情消息写明 `fields` 原因；ai.md 示例的会话和人员与公共示例一致。stub.md 删掉因此解决的 9 条待确认 |
| 工程与技术验证 · 服务端骨架与 CI（TypeScript 类型生成修正） | README.md | 只修 TypeScript 类型的生成：5 个任意键对象字段（`Error.details`、`AuditLogEntry.detail`、`MonitorJobRun.stats`、`MonitorOpsEvent.detail`、`SSOLogoutTokenClaims.events`）的 `tstype` 标签里有逗号，tygo 在逗号处截断，生成了 `Record<string;` 这样的语法错误。标签改为不含逗号的 `{ [key: string]: unknown }` 写法后重新生成。JSON 格式和接口行为都没有变 |
| 账号、组织与登录 · 账号、登录与终端（登录、刷新、退出、当前用户） | http/auth.md、stub.md、README.md | `POST /api/v1/auth/login`、`/refresh`、`/logout` 和 `GET /api/v1/auth/me` 有了真实实现（`server/internal/auth`，MySQL 表 users、user\_roles、devices、sessions、registrations，`imserver migrate` 建表）；http/auth.md 状态改为「部分已实现」，新增「实现说明」（频率限制、`kicked` 推送、操作日志、后台的登录设置、单点登录会话等要等其他交付项接上）和待确认 2–7；stub.md 写明登录相关的桩文件保留到全部真实实现合并。接口、字段和协议结构都没有改 |
| 账号、组织与登录 · 账号、登录与终端（本人终端与改密） | http/auth.md、README.md | 改密、密码规则、本人终端列表、让本人的其他终端下线有了真实实现；「实现说明」补上终端在线状态，新增待确认 8。接口、字段和协议结构都没有改 |
| 账号、组织与登录 · 账号、登录与终端（自助注册） | http/auth.md、stub.md、README.md | 自助注册的 4 个接口有了真实实现，http/auth.md 状态改为「已实现」；工号最多 64 字；「实现说明」补上注册页的部门（等「组织、通讯录与可见性」接上），新增待确认 9。接口、字段和协议结构都没有改 |
| 账号、组织与登录 · 账号、登录与终端（客户端版本与下载） | http/client.md、README.md | `/api/v1/client` 有了真实实现（`server/internal/client`，读 `IM_CLIENT_DIR` 下的 release.json，启动时校验文件），状态改为「已实现」；新增「实现说明」（最低版本检查、根证书信息、频率限制要等其他交付项接上）、文件名规则和待确认 4。接口、字段和协议结构都没有改 |
| 账号、组织与登录 · 组织、通讯录与可见性（通讯录与可见性） | http/org.md、README.md | `/api/v1/org` 的通讯录同步、部门、部门成员、人员资料、本人资料和改签名分机有了真实实现（`server/internal/org`，新表 departments、user\_departments、visibility\_rules、org\_state，users 加资料列）；http/org.md 状态改为「部分已实现」（头像、在线状态仍只有接口桩），新增「实现说明」和「待确认」1–4。接口、字段和协议结构都没有改 |
| 账号、组织与登录 · 组织、通讯录与可见性（注册页的部门） | http/auth.md、http/org.md、README.md | 自助注册页的部门列表和提交时的部门校验改用组织模块的真实部门：启用中的部门隔离规则里的部门及其下级不列出；auth.md「实现说明」去掉“注册页的部门列表”一行。接口、字段和协议结构都没有改 |
| 即时通讯 · Redis 与异步任务框架（连接与就绪检查） | http/monitor.md、README.md | `GET /readyz` 有了真实实现（`server/internal/health`）：MySQL、Redis、RabbitMQ 每项 2 秒超时、结果缓存 5 秒，不检查 Elasticsearch；monitor.md 状态改为「部分已实现」。im-server 新增环境变量 `IM_REDIS_ADDR`、`IM_REDIS_PASSWORD`、`IM_RABBITMQ_URL`。接口和协议结构都没有改 |
| 即时通讯 · Redis 与异步任务框架（消费者、重试与死信） | http/monitor.md | 「死信」补实现说明：死信转存、重新投递、放弃的服务端函数已有，三个管理接口仍是接口桩；进死信时 `attempts` 为 5，不可重试的错误第一次就进死信，被取走 20 次没处理完的也进死信。运行概览 `queues` 的 `unacked`、`oldest_seconds` 暂给 0（待确认）。接口和协议结构都没有改 |
| 即时通讯 · Redis 与异步任务框架（worker 与定时任务） | http/monitor.md | 「定时任务」补实现说明：im-worker 的调度器用 Redis 锁、到点写运行记录并投递 `task.job`，错过 6 小时内补跑（待确认）；「数据存放」的 `job_runs` 多一列 `scheduled_for`；每日清理在 05:00 后执行，另清理 `task_done`（30 天，待确认）。`imserver worker` 有了真实实现。接口和协议结构都没有改 |
| 即时通讯 · Redis 与异步任务框架（接上频率限制和失败计数） | http/auth.md、http/org.md、http/client.md | 三个模块已实现的接口按各自「频率限制」表接上限频（Redis 令牌桶，同一行共用计数；Redis 不可用时放行），客户端下载按 IP 限 4 个并发；不存在的工号的失败计数改放 Redis。各文档「实现说明」去掉对应的“接上前”行。接口和协议结构都没有改 |
| 即时通讯 · 网关、会话与消息写入（WebSocket 连接与认证） | ws.md、http/auth.md、http/client.md、http/org.md、README.md | `/ws` 有了真实实现（`server/internal/gateway`）：`auth`（令牌、设备、远程擦除、必须改密、最低版本）、`ping`/`pong`、10 秒认证超时、60 秒空闲断开、同一设备的连接替换、`kicked`、`org_changed`（10 秒合并）；其余帧暂时只有接口桩。ws.md 新增「实现说明」和待确认 3（`client_version` 不合格时的处理）；auth.md、client.md、org.md 的「实现说明」去掉已接上的行。在线终端写 Redis，终端表在建连和断开时写客户端版本、IP 和最近在线时间。接口、字段和协议结构都没有改 |
| 即时通讯 · 网关、会话与消息写入（在线状态） | http/org.md、README.md | `GET /api/v1/org/presence`、`PUT /api/v1/org/presence/me`、`PUT /api/v1/org/presence/idle` 有了真实实现（`server/internal/org/presence.go`，状态存 Redis），按「频率限制」表限频；org.md 状态和「实现说明」随之更新。`user_ids` 超过 500 个时 `fields.user_ids` 为 `too_many`。接口、字段和协议结构都没有改 |
| 即时通讯 · 网关、会话与消息写入（会话和消息的表） | http/convs.md、README.md | 新表 conversations、conversation\_members、messages（`server/internal/im`）；convs.md 新增「实现说明」，写明技术设计之外补的 `status` 列、文件传输助手借 `direct_key` 唯一、先建撤回的三列，以及序号分配和重复消息的处理。接口、字段和协议结构都没有改 |
| 即时通讯 · 网关、会话与消息写入（发消息与推送） | ws.md、README.md | `msg.send`、`msg.push` 有了真实实现（`server/internal/im`）：文字消息的校验、@、引用、全员禁言、单聊的停用和可见性检查、幂等和 `conflict`、每人每秒 20 条限频，提交后推给在会话中的成员的在线终端（不含发出的那条连接）。ws.md「实现说明」写明先查重发、HLC 在拿到行锁后取、@ 不记发送者本人，以及文件类消息、应用会话、`mention_apps` 在相关交付项接上前的处理；新增待确认 4。接口、字段和协议结构都没有改 |
| 即时通讯 · 网关、会话与消息写入（会话列表与详情） | ws.md、http/convs.md、README.md | `sync.convs` 和 `GET /api/v1/convs/{conv_id}` 有了真实实现（`server/internal/im`）：返回本人的会话（含已离开的群，不含没有消息的单聊和文件传输助手、从列表移除后没有新消息的会话），带成员数、单聊对方姓名、最后一条消息、未读数和 `readonly_reason`，置顶优先、按最后一条消息时间倒序。ws.md、convs.md「实现说明」写明排序时间相同时怎么排、未读数和 `readonly_reason` 的取法。接口、字段和协议结构都没有改 |
| 即时通讯 · 网关、会话与消息写入（单聊与建群） | http/convs.md、http/org.md、README.md | `POST /api/v1/convs/direct`、`POST /api/v1/convs/groups` 有了真实实现（`server/internal/im`）：单聊按 `direct_key` 只建一个，建群在同一事务里写 `group_created` 并推给全部初始成员；群人数上限暂用默认值 500。通讯录的 `limited`（同在会话里但看不到的人）接上会话数据，org.md「实现说明」去掉对应的“接上前”行。convs.md「实现说明」补上这两个接口的细节，新增「待确认」1（已有单聊不判断对方状态）。接口、字段和协议结构都没有改 |
| 即时通讯 · 同步、已读、撤回与群管理（补齐与历史） | ws.md、http/convs.md、README.md | `sync.msgs` 和 `GET /api/v1/convs/{conv_id}/messages` 有了真实实现（`server/internal/im`）：只返回本人可见范围 (`joined_seq`, `left_seq`] 里的消息，已撤回的不带内容；ws.md、convs.md「实现说明」写明超出可见范围的 `after_seq`、`before_seq` 怎么截断和参数错误的 `fields`。接口、字段和协议结构都没有改 |
| 即时通讯 · 同步、已读、撤回与群管理（已读） | ws.md、http/convs.md、README.md | `read.mark`、`read.push`、`conv.watch` 和 `GET /api/v1/convs/{conv_id}/reads` 有了真实实现（`server/internal/im`、`server/internal/gateway`）：已读只增不减、不超过本人可见的最大序号，变化时立即推给本人的其他终端，在会话中的成员的变化每 2 秒合并一次推给打开该会话的终端。ws.md、convs.md「实现说明」写明什么时候不推、合并中的变化重启时丢失和参数错误的 `fields`。接口、字段和协议结构都没有改 |
| 即时通讯 · 同步、已读、撤回与群管理（撤回） | ws.md、README.md | `msg.recall` 有了真实实现（`server/internal/im`）：发送者本人 2 分钟内、群主和群管理员随时可以撤回，原消息标为已撤回并在同一事务里追加 `recall` 事件，推给在会话中的成员；已撤回的再撤回返回原来的 `recalled`。ws.md「实现说明」写明检查顺序、时限边界和暂用默认时限；新增「待确认」5（撤回带 @ 的消息后“[有人@我]”是否消失）。接口、字段和协议结构都没有改 |
| 即时通讯 · 同步、已读、撤回与群管理（会话设置、文件传输助手与共同群组） | ws.md、http/convs.md、README.md | `PATCH /api/v1/convs/{conv_id}/settings`（置顶、免打扰、从列表移除，改完推 `conv_settings`）、`POST /api/v1/convs/self` 和 `GET /api/v1/convs/common-groups` 有了真实实现（`server/internal/im`）。convs.md「实现说明」写明已离开的会话也能改设置、重复移除和参数错误的处理。接口、字段和协议结构都没有改 |
| 即时通讯 · 同步、已读、撤回与群管理（群资料与成员列表） | http/convs.md、README.md | `PATCH /api/v1/convs/{conv_id}`（改群名、群公告，开关全员禁言，按顺序生成 `group_renamed`、`group_notice`、`group_mute_all`）和 `GET /api/v1/convs/{conv_id}/members` 有了真实实现（`server/internal/im`）；会话对象带上 `notice`。新增迁移 000018 给 conversations 加群公告的三列。convs.md「实现说明」写明检查顺序、去空白和并发处理。接口、字段和协议结构都没有改 |
| 即时通讯 · 同步、已读、撤回与群管理（加人、移人） | http/convs.md、README.md | `POST /api/v1/convs/{conv_id}/members` 和 `DELETE /api/v1/convs/{conv_id}/members/{user_id}` 有了真实实现（`server/internal/im`）：生成 `members_added`、`member_removed`，新成员从加入事件开始可见，重新加入按新成员处理，超过人数上限回 `group_full`。convs.md「实现说明」写明有不能加的人时整个请求不加、并发处理和参数错误的 `fields`。接口、字段和协议结构都没有改 |
| 即时通讯 · 同步、已读、撤回与群管理（群管理员、转让、退群与解散） | http/convs.md、README.md | `PUT`/`DELETE /api/v1/convs/{conv_id}/admins/{user_id}`、`POST …/transfer-owner`、`POST …/leave`、`POST …/dissolve` 有了真实实现（`server/internal/im`），账号停用时的群主转让有了内部服务。convs.md「实现说明」写明参数错误的 `fields`、取消群管理员和重复退群的处理；新增「待确认」2（停用账号和群主转让是否同一事务）。接口、字段和协议结构都没有改 |
| 即时通讯 · 同步、已读、撤回与群管理（提醒未读与会话文件） | ws.md、http/convs.md、README.md | `POST /api/v1/convs/{conv_id}/messages/{msg_id}/remind`（推 `msg_remind`）和 `GET /api/v1/convs/{conv_id}/files` 有了真实实现（`server/internal/im`）。新增迁移 000019 给 messages 加按类型翻页的索引。convs.md「实现说明」写明检查顺序、30 分钟计数放 Redis、游标的含义和参数错误的 `fields`。接口、字段和协议结构都没有改 |
| 即时通讯 · 同步、已读、撤回与群管理（转发） | http/convs.md、README.md | `POST /api/v1/convs/{conv_id}/forward` 有了真实实现（`server/internal/im`），新增迁移 000020（表 `forward_requests`）。convs.md「实现说明」写明现在能转发的消息、检查顺序、参数错误的 `fields`、重试和聊天记录的标题；新增「待确认」3（转发暂不支持的消息）。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（上传） | http/files.md、README.md | 上传的 7 个接口（`GET /api/v1/files/policy`、`POST /api/v1/files/uploads`、`GET`/`DELETE /api/v1/files/uploads/{upload_id}`、`POST …/proof`、`PUT …/chunks/{index}`、`POST …/complete`）有了真实实现（`server/internal/file`）：块收到即按 1 MB 分段加密写盘，完成时整文件校验后移入正式存储。新增迁移 000021–000023（blobs、files、upload\_sessions）和环境变量 `IM_DATA_DIR`。files.md「实现说明」写明数据目录与主密钥、加密格式、各接口的检查顺序和暂不支持的用途；关闭「待确认」2（浏览器端大文件哈希：该验证已通过，`sha256` 保持必填）。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（访问权限） | http/files.md、README.md | `GET /api/v1/files/{file_id}` 有了真实实现（`server/internal/file`），按「访问权限」逐次校验：聊天文件看所在消息的序号和本人的成员状态，所在消息已撤回的对原本有权访问的人回 `file_gone`（`recalled`）。files.md「实现说明」写明各用途现在的访问规则。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（下载与票据） | http/files.md、README.md | `GET /api/v1/files/{file_id}/download`（单段 Range、If-Range，边解密边输出）和 `POST …/download-ticket`（一次性票据存 Redis，5 分钟）有了真实实现（`server/internal/file`），下载写操作日志 `file.download`，同一终端对同一文件 10 分钟内只记一条。files.md「实现说明」写明 Range 的容错、输出中途出错时的表现和票据的存放。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（预览与缩略图） | http/files.md、README.md | `GET /api/v1/files/{file_id}/preview`、`…/preview/content`（图片、PDF 返回原文件，写操作日志 `file.preview`，10 分钟内合并）和 `…/thumbnail`（按 blob 的缩略图状态返回）有了真实实现（`server/internal/file`）。缩略图生成任务还没接上，在那之前图片的 `thumb_status` 都是 `none`、取缩略图回 `preview_unavailable`。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（发图片、文件和表情） | ws.md、http/files.md、README.md | `msg.send` 的 `image`、`file`、`sticker` 有了真实实现（`server/internal/im` 调 `server/internal/file`）：服务端补全文件名、大小和类型；本会话还没被引用的聊天文件直接绑定到这条消息，其他情况（再发一次、发到别的会话、发表情）为本会话新建文件记录，和写消息在同一事务里。ws.md「实现说明」写明检查顺序和检索文本。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（转发带文件的消息） | http/convs.md、http/files.md、README.md | `POST /api/v1/convs/{conv_id}/forward` 能转发用户发的 `image`、`file`、`sticker` 和条目里带这几类的聊天记录：转发人要能访问其中的每个文件，写入每个目标时在同一事务里为目标会话新建文件记录；图片、文件去掉引用回复。convs.md「实现说明」和「待确认」3 改为只剩应用、机器人发的消息不能转发。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（收藏表情：列表和添加） | http/stickers.md、README.md | `GET`、`POST /api/v1/stickers` 有了真实实现（`server/internal/file`），新增迁移 000024（表 `user_stickers`）；添加后推 `stickers_changed`。stickers.md 补「实现说明」：检查顺序和宽高的读法。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（收藏表情：删除和排序） | http/stickers.md、ws.md、README.md | `DELETE /api/v1/stickers/{sticker_id}` 和 `PUT /api/v1/stickers/order` 有了真实实现（`server/internal/file`），改完推 `stickers_changed`；stickers.md 状态改为已实现，「实现说明」补删除别人的和不存在的区别、排序的 `fields`；ws.md 状态里加上 `stickers_changed`。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（缩略图任务） | http/files.md、README.md | 完成上传、秒传答对时，名称是 JPG、PNG、GIF 的 blob 由 im-worker 生成缩略图（最长边 400、按 EXIF 方向转正、白底 JPEG），`thumb_status` 会经过 `pending` 到 `ready` 或 `failed`；WebP、BMP 等新增依赖同意后再接上，在那之前仍为 `none`。files.md 状态和「实现说明」补「缩略图任务」。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（头像文件） | http/files.md、README.md | `server/internal/file` 加上给 org 用的头像文件存取（用途 `avatar`，同一内容不重复存储，不生成缩略图）；表情加进收藏、换上头像时给文件记录记下 `bound_at`，避免被“上传后 7 天没用掉”的清理误删。files.md「实现说明」补这两条。接口、字段和协议结构都没有改 |
| 账号、组织与登录 · 组织、通讯录与可见性（头像，在文件交付项之后补做） | http/org.md、README.md | `PUT`、`DELETE /api/v1/org/me/avatar` 和 `GET /api/v1/org/users/{user_id}/avatar` 有了真实实现，接上频率限制；人员对象开始带 `avatar_ver`；新增迁移 000025（users 的 `avatar_file_id`、`avatar_ver`）。org.md 状态和「实现说明」更新：版本只增不减、检查顺序、已停用的人取头像回 `not_found`。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（WebP、BMP 缩略图） | http/files.md、README.md | 新增依赖 `golang.org/x/image` v0.36.0，WebP、BMP 也由 im-worker 生成缩略图（动图 WebP 记为 `failed`）。files.md 状态和「缩略图任务」更新。接口、字段和协议结构都没有改 |
| 文件与截图 · 文件上传、加密存储与下载（正文抽取） | http/files.md、README.md | im-worker 抽取 PDF、纯文本的前 1 MB 正文，存成派生 blob（给「服务端搜索」用，客户端看不到）；新增迁移 000026（blobs 的 `text_status`）；新增依赖 `github.com/ledongthuc/pdf`（PDF 解析放在子进程里，限时 30 秒、限 64 MB），`golang.org/x/text` 改为直接依赖（GB18030）。files.md「实现说明」补「正文抽取任务」。接口、字段和协议结构都没有改 |
| 即时通讯 · 服务端搜索（索引与分词） | http/search.md、README.md | 「关键词」一节的 ngram 子字段从二元改为一元加二元，单字才搜得到；查询不变。im-server、im-worker 新增环境变量 `IM_ES_URL`、`IM_ES_USER`、`IM_ES_PASSWORD`，不设时搜索关闭。接口、字段和协议结构都没有改 |
| 即时通讯 · 服务端搜索（消息搜索） | http/search.md、README.md | `GET /api/v1/search/messages` 有了真实实现，接上频率限制；会话内退回 MySQL 在下一次提交。search.md 状态更新，新增「实现说明」。接口、字段和协议结构都没有改 |
| 即时通讯 · 服务端搜索（退回 MySQL、聊天文件搜索） | http/search.md、README.md | Elasticsearch 不可用时会话内消息搜索退回 MySQL 最近 1 万条；`GET /api/v1/search/files` 的 `scope=chat` 有了真实实现。search.md 状态和「实现说明」更新：跨两种来源翻页、文件库接上前 `scope=space` 的返回。接口、字段和协议结构都没有改 |
| 即时通讯 · 服务端搜索（全量重建） | http/search.md、http/monitor.md、README.md | `imctl search reindex` 和定时任务 `search_reindex` 有了真实实现。monitor.md 写明 `new_index` 的写法、索引名和写不进去时的处理；search.md「实现说明」补全量重建。接口、字段和协议结构都没有改 |
| 即时通讯 · 服务端搜索（每日对账） | http/search.md、http/monitor.md、README.md | 定时任务 `search_reconcile` 有了真实实现。monitor.md 写明 `stats` 多一个 `items`（逐索引结果）、撤回标记和正文没跟上的也补写、只比 10 分钟以前的内容、超过 1% 时不补写。接口、字段和协议结构都没有改 |
| 即时通讯 · 服务端搜索（人员索引） | http/search.md、README.md | search.md「实现说明」补人员索引的内容和更新方式；后台的 `GET /api/v1/admin/user-search` 还是接口桩，由「管理后台与审计」接上。接口、字段和协议结构都没有改 |
| 即时通讯 · 服务端搜索（扩展词典） | http/search.md、README.md | im-server 新增环境变量 `IM_DICT_ADDR`，在容器内网给 IK 插件提供扩展词典；search.md「实现说明」补这一条。客户端用的接口、字段和协议结构都没有改 |
| 即时通讯 · 服务端搜索（对账的下限） | http/monitor.md、http/search.md、README.md | 对账时差异不超过 100 条的总是照常补，超过 100 条并且超过 1% 才标 `reindex`；开始前先等建索引队列做完，等 20 分钟还没做完时这次不对账、记为 `partial`。search.md 写明扩展词典怎么打开、不打开时的差别。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（空间与权限） | http/spaces.md、README.md | `GET`/`POST /api/v1/spaces` 和 `GET /api/v1/spaces/{space_id}` 有了真实实现（`server/internal/space`），新增迁移 000027、000028（spaces、space\_acl）。spaces.md 新增「实现说明」：空间状态和空间管理员按当前数据算、不存库。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（目录列表与详情） | http/spaces.md、README.md | `GET /api/v1/spaces/{space_id}/entries` 和 `GET /api/v1/spaces/{space_id}/entries/{entry_id}` 有了真实实现，新增迁移 000029、000030（space\_entries、space\_shares）。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（新建目录） | http/spaces.md、README.md | `POST /api/v1/spaces/{space_id}/dirs` 有了真实实现。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（目录变化的推送） | http/spaces.md、README.md | 新建目录后推 `space_entries_changed`，同一空间 2 秒内合并。spaces.md 写明被共享的人只收到他看得到的目录 ID。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（改名、移动） | http/spaces.md、README.md | `PATCH /api/v1/spaces/{space_id}/entries/{entry_id}` 和 `POST .../entries/{entry_id}/move` 有了真实实现。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（删除） | http/spaces.md、README.md | `DELETE /api/v1/spaces/{space_id}/entries/{entry_id}` 有了真实实现。spaces.md「实现说明」写明单独删除的下级仍是回收站里单独的一项。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（上传检查与文件权限） | http/files.md、http/spaces.md、README.md | 用途为 `space` 的上传在创建和完成时检查写权限、目录和剩余容量；文件库文件（含历史版本）的信息、下载、预览、缩略图、“发到会话”按所在目录项的权限判断。新增迁移 000031（space\_file\_versions）。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（登记文件与存入文件库） | http/spaces.md、README.md | `POST /api/v1/spaces/{space_id}/files` 有了真实实现：上传后登记、聊天文件存入文件库、从别的空间复制，同名文件成为新版本，保留最近 20 个。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（历史版本） | http/spaces.md、README.md | `GET /api/v1/spaces/{space_id}/entries/{entry_id}/versions` 和 `POST .../versions/{version}/restore` 有了真实实现。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（回收站列表与恢复） | http/spaces.md、README.md | `GET /api/v1/spaces/{space_id}/trash` 和 `POST .../trash/{entry_id}/restore` 有了真实实现，新增迁移 000032（回收站列表的索引）。spaces.md 写明放回原目录会超过 20 级时恢复到根目录。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（彻底删除与到期清理） | http/spaces.md、README.md | `DELETE /api/v1/spaces/{space_id}/trash` 和 `DELETE .../trash/{entry_id}` 有了真实实现；新增定时任务 `space_trash_purge`，每天 03:00 彻底删除进回收站满 30 天的项。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（共享文件夹） | http/spaces.md、README.md | `GET`、`PUT /api/v1/spaces/{space_id}/entries/{entry_id}/shares` 有了真实实现，共享的人按通讯录可见性规则检查。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（共享给我与最近修改） | http/spaces.md、README.md | `GET /api/v1/spaces/recent` 和 `GET /api/v1/spaces/shared-with-me` 有了真实实现；停用账号时删除共享的服务已备好，等后台的停用操作调用。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（空间成员） | http/spaces.md、README.md | `GET /api/v1/spaces/{space_id}/members` 和 `PATCH .../members/{user_id}` 有了真实实现。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（空间容量和删除空间） | http/spaces.md、README.md | `GET /api/v1/spaces/quotas`、`PUT /api/v1/spaces/{space_id}/quota`、`DELETE /api/v1/spaces/{space_id}` 有了真实实现，文件库的接口都已实现。spaces.md 写明删除空间时没登记到目录的上传按无人引用的文件清理。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（群变化的推送和缓存头） | http/spaces.md、http/convs.md、README.md | 群改名、解散和成员变化时，开过群空间的推 `space_updated`；README.md「通用约定」写明 `/api/` 下的响应默认带 `Cache-Control: no-store`，原来只有文件下载和文件库带。字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（文本预览） | http/files.md、README.md | `GET /api/v1/files/{file_id}/preview`、`…/preview/content` 接上文本与代码的预览：状态为 `ready`，内容是前 1 MB 转成 UTF-8；补写截断、解码、`Range` 和 `ETag` 的实现说明。接口字段没有改动 |
| 公告与文件库 · 公告、文件库与 Office 预览（Office 转换） | http/files.md、README.md | Office 文件的预览接上 Gotenberg 转换：上传后自动排队，`GET /api/v1/files/{file_id}/preview`、`…/preview/content` 按转换进度返回。im-server、im-worker 新增环境变量 `IM_GOTENBERG_URL`，不设时 Office 文件不能预览；Gotenberg 要加的启动参数见「实现说明」。接口字段和错误码没有改动 |
| 公告与文件库 · 公告、文件库与 Office 预览（Office 正文与补排） | http/files.md、http/search.md、README.md | Office 文件转成 PDF 后抽取正文，聊天里的 Office 文件从这时起能按正文搜到；没排过转换的（如接上转换之前上传的）在请求预览时补排；WPS 的 `wps`、`et`、`dps` 按文件头换成 Office 的扩展名再转换。接口没有改动 |
| 工作台打开接入系统（文档改正） | http/workbench.md、README.md | 登录码失效等情况下显示的页面，改成与 sso.md 一致：不另显示错误页，直接跳到 `home_url`；应用已停用时跳到统一登录页。去掉过时的建议，接口行为不变 |
| 公告与文件库 · 公告、文件库与 Office 预览（发布范围） | http/notices.md | `GET /api/v1/notices/compose-options`、`POST /api/v1/notices/scope-count` 有了真实实现（`server/internal/notice`）。接口、字段和协议结构都没有改；文档没写的几处在「实现说明」里写明 |
| 公告与文件库 · 公告、文件库与 Office 预览（公告附件） | http/files.md | 用途 `notice` 可以上传了；公告附件的信息、下载、缩略图和预览按「访问权限」判断：发布人始终可以，接收人在公告撤回后不可以（返回 `not_found`）。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（公告草稿） | http/notices.md | 草稿的 5 个接口有了真实实现，附件从文件库选择时填写 `source`。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（公告详情） | http/notices.md | `GET /api/v1/notices/{notice_id}` 有了真实实现。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（发布公告） | http/notices.md | `POST /api/v1/notices` 有了真实实现，推送 `notice_new`；“公告助手”的卡片还没有接上。补充说明：范围里没有能接收的人时返回 `invalid_request`（`fields.scope` 为 `no_recipients`），接口桩原来就这样返回。协议结构没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（我收到的公告） | http/notices.md | `GET /api/v1/notices` 有了真实实现。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（已读和“已阅”） | http/notices.md | `GET /api/v1/notices/published`、`POST …/read`、`POST …/ack` 有了真实实现，推送 `notice_state`。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（阅读统计和名单） | http/notices.md | `GET …/stats`、`GET …/recipients` 有了真实实现。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（提醒未读和撤回） | http/notices.md | `POST …/recall` 有了真实实现，推送 `notice_recalled`。`POST …/remind` 在“公告助手”接上前，有未读的人时返回 `unavailable`（503，新增的错误码说明），没有未读的人时照常返回 0。协议结构没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（公告索引） | http/monitor.md | 搜索新增一类索引 `im-notice`（公告）。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（公告搜索） | http/search.md | `GET /api/v1/search/notices` 有了真实实现。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（搜索文件库的文件） | http/search.md | `GET /api/v1/search/files` 的 `scope=space` 有了真实实现；写明 `path` 从本人看得到的一级开始。接口、字段和协议结构都没有改 |
| 公告与文件库 · 公告、文件库与 Office 预览（名称按拼音、“全员”和重复发布） | http/spaces.md、http/notices.md、stub.md | 用户 2026-12-23 定的规则：目录列表和空间列表里按名称的地方都改成按拼音，升级前发出的目录列表 `cursor` 不能再用；公告的接收人不含系统内置管理员，`all_user_count`、人数预估、统计和名单一致；同一 `request_id` 始终只发布一次（原来写的是 24 小时内）。接口、字段和协议结构都没有改，接口桩一起改了 |
| 降级模式 · 证书、地址表与补传（内网证书与 HTTPS） | offline.md、http/client.md | `GET /api/v1/ca/certs`、`/ca`、`/ca/root.crt`、`/ca/root.pem` 有了真实实现，下载页数据的 `root_ca` 有了指纹、主题和到期时间；新增 `imctl ca init`、`server-cert`、`show`，im-server 新增环境变量 `IM_HTTPS_ADDR`。接口、字段和协议结构都没有改 |
| 降级模式 · 证书、地址表与补传（申请设备证书） | offline.md | `POST /api/v1/ca/device-cert` 有了真实实现，新增迁移 000038（`device_certs`）、000039（devices 的四列）；im-server 新增环境变量 `IM_P2P_PLATFORMS`。接口、字段和协议结构都没有改 |
| 降级模式 · 证书、地址表与补传（吊销与吊销列表） | offline.md | 退出登录和各种下线会吊销设备证书；`GET /api/v1/ca/crl` 和推送 `ca_crl` 有了真实实现，新增迁移 000040（`ca_state`）。接口、字段和协议结构都没有改 |
| 降级模式 · 证书、地址表与补传（终端上报的地址） | offline.md、ws.md | `auth` 上报的 `lan_addrs`、`p2p_port` 存进终端表。接口、字段和协议结构都没有改 |
| 降级模式 · 证书、地址表与补传（地址表） | offline.md | 推送 `p2p.peers`（全量和增量）有了真实实现。接口、字段和协议结构都没有改 |
| 降级模式 · 证书、地址表与补传（续期提醒） | offline.md | 推送 `ca_renew` 有了真实实现。接口、字段和协议结构都没有改 |
| 降级模式 · 证书、地址表与补传（补传文字消息） | offline.md | `sync.offline` 的文字消息有了真实实现（图片、文件消息在下一次提交，这之前按 `invalid_content` 拒绝），新增迁移 000041（`message_p2p`）；offline.md 待确认加一条。接口、字段和协议结构都没有改 |
| 降级模式 · 证书、地址表与补传（补传图片和文件） | offline.md | `sync.offline` 的图片、文件消息有了真实实现，文件可以在入库后再补上；offline.md 待确认加一条。接口、字段和协议结构都没有改 |
| 工程与技术验证 · 接口桩（合并转发的文件） | stub.md | 修正接口桩：合并转发后，目标会话的成员能下载聊天记录里的文件、取缩略图（原来返回 404）；消息撤回前没有人访问过它的文件时，撤回后也返回 410 `file_gone`（原来上传人还能下载，别人得到 404）。接口、字段和协议结构都没有改 |
| 部署、运维与高可用 · 安装包、自动更新与下载页 | offline.md、http/client.md | 根证书下载页 `/ca` 换成正式页面：导入步骤只写 Windows，手机的步骤等验证结论；写明 root.crt 和 root.pem 分别怎样核对指纹。接口、字段和协议结构都没有改 |
| 开放平台与统一认证 · 应用消息与卡片显示 | messages.md | 定下 `markdown` 消息能用的写法（原来写“最终范围由 C 确定”），各端照同一范围显示；`title` 只用作摘要。接口、字段和协议结构都没有改 |
| 降级模式 · 直连插件、降级状态机与恢复合并 | offline.md | 直连收消息不再要求 `cert_serial` 等于连接证书的序列号，两个序列号都查吊销；续期写明沿用原来的密钥对；补传时要等文件上传的消息和引用了它们的可以晚几批交，被引用的消息已经有序号时不用等，中途可以先上报已读。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（系统参数的存储） | http/admin.md、http/auth.md、http/org.md | 新增迁移 000042（`settings`）；登录限制与密码策略、资料字段可见范围改为读系统参数，没保存过的仍是默认值。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（系统参数生效） | http/convs.md、http/files.md、http/spaces.md、http/admin.md、ws.md、offline.md | 撤回时限、群成员上限、文件大小和类型、空间默认容量、回收站天数、降级补传的消息保留期限改为读系统参数，没保存过的仍是默认值。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（权限检查和操作日志入口） | http/admin.md | `internal/admin` 建立：角色和管理范围检查、频率限制、`admin.denied` 日志；读 `settings/login`、`settings/messages` 有了真实实现。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（修改系统参数和保留期预估） | http/admin.md | `PUT settings/login`、`PUT settings/messages`、`retention/preview` 有了真实实现，保存后立即生效。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（人员列表和详情） | http/admin.md | `GET users`、`GET users/{user_id}` 有了真实实现，部门管理员只看到管理范围内的人。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（新建人员） | http/admin.md | `POST users` 有了真实实现；admin.md「实现说明」列出 `depts` 不合格的各种原因。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（修改人员） | http/admin.md | `PATCH users/{user_id}` 有了真实实现：部门管理员按管理范围逐个字段检查，离开所管部门时撤销部门管理员角色。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（后台强制下线的服务） | http/auth.md | 新增迁移 000043（users 的 `locked_at`、`failed_ip`）；账号模块提供在后台事务里吊销登录和设备证书的函数。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（禁用和恢复账号） | http/admin.md、http/spaces.md | `users/{user_id}/disable`、`enable` 有了真实实现：吊销令牌和设备证书，撤销管理角色，转让群主，删除文件夹共享；所属部门变化时推 `space_updated`。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（重置密码、解锁、批量操作和人员检索） | http/admin.md | `users/{user_id}/reset-password`、`unlock`、`users/batch`、`locked-users`、`user-search` 有了真实实现；人员检索用 Elasticsearch 的人员索引。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（管理角色） | http/admin.md、http/spaces.md | `roles`、`users/{user_id}/roles` 有了真实实现；部门管理员任免后给本人推所管部门（含下级）空间的 `space_updated`。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（部门树和新建部门） | http/admin.md | `depts` 的查看和新建有了真实实现。写明部门名称、编号不区分大小写比较，编号超过 32 字返回 `code` 为 `too_long`；接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（修改和移动部门） | http/admin.md、http/spaces.md | `PATCH depts/{dept_id}` 有了真实实现；部门改名、移动后给成员推相关部门空间的 `space_updated`。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（部门排序、部门管理员和删除部门） | http/admin.md | `depts/sort`、`DELETE depts/{dept_id}`、`depts/{dept_id}/admins` 有了真实实现；删除部门时一并删除空的部门空间。接口、字段和协议结构都没有改 |
| 管理后台与审计 · 管理后台接口（注册审核） | http/admin.md | `registrations` 的列表、通过和退回有了真实实现；通过的错误里补写 `conflict`（手机号已被使用、申请的部门已删除）。申请人修改申请和管理员审核互斥，刚通过的申请再修改返回 `already_approved`。字段和协议结构没有改 |
| 管理后台与审计 · 管理后台接口（可见性规则和预览） | http/admin.md | `visibility/rules`、`visibility/preview` 有了真实实现。移动部门补写一条限制：会让启用中的部门隔离规则的双方成为上下级时返回 `invalid_request`（`parent_id` 为 `isolated`）。字段和协议结构没有改 |
| 管理后台与审计 · 管理后台接口（资料字段的可见范围） | http/admin.md | `visibility/fields` 的读取和保存有了真实实现；补写错误原因。字段和协议结构没有改 |
| 管理后台与审计 · 管理后台接口（终端管控） | http/admin.md | `devices` 列表、强制下线和远程擦除有了真实实现；说明 `status=all` 也列出下达过远程擦除的终端、重复下达的行为。字段和协议结构没有改 |
| 管理后台与审计 · 管理后台接口（人员导出和导入模板） | http/admin.md | `users/export`、`import/template` 有了真实实现；补写 `user_ids` 与筛选条件的关系。字段和协议结构没有改 |
| 管理后台与审计 · 管理后台接口（导入文件的校验规则） | http/admin.md | 补写大小写、文件内重复、「部门」表的问题类型和多余列的处理。字段和协议结构没有改 |
| 管理后台与审计 · 管理后台接口（上传导入文件和校验报告） | http/admin.md | `import` 的上传、`import/{import_id}`、`import/{import_id}/issues` 有了真实实现；问题清单补写「部门」工作表。字段和协议结构没有改 |
| 管理后台与审计 · 管理后台接口（确认写入导入的人员和部门） | http/admin.md | `import/{import_id}/confirm` 有了真实实现，由 im-worker 写入；补写实现说明。字段和协议结构没有改 |
| 管理后台与审计 · 管理后台接口（导入完成的通知和初始密码清单） | http/admin.md | `import/{import_id}/passwords` 有了真实实现；补写完成后的推送、结果日志和超时的处理，`admin.import.confirm` 的 `detail` 补 `ok_rows`、`error`。字段和协议结构没有改 |
| 管理后台与审计 · 管理后台接口（越权和读消息的验收测试，状态收尾） | http/admin.md、http/auth.md、http/org.md、http/client.md | 管理后台接口全部有了真实实现，状态改为“已实现”，列出还要等其他交付项的部分；其他文档去掉“写入的接口还没有”。字段和协议结构没有改 |
| 管理后台与审计 · 操作日志（动作登记表和 audit_log 表） | http/audit.md | 动作名和中文名的登记表移到 `audit` 包，接口桩和真实实现用同一份。字段和协议结构没有改 |
| 管理后台与审计 · 操作日志（写入和哈希链） | http/audit.md | `audit` 包的写入函数和 `audit_log` 表有了实现（各模块还没接上）。哈希的“本条内容”加上 `target_label` 和 `summary`，改这两列也能查出来；补写批量写入和写不进去时的处理。字段和协议结构没有改 |
| 管理后台与审计 · 操作日志（哈希链校验和每日锚定） | http/audit.md、http/monitor.md | 每日任务 `audit_verify` 有了实现；写明 `anchors.log` 的格式、断裂时照写锚点、链尾被截掉算 `anchor_mismatch`；`audit_verify` 的运行记录断裂时仍是 `succeeded`。接口桩的哈希也按新的“本条内容”算。字段和协议结构没有改 |
| 管理后台与审计 · 操作日志（imctl audit verify 和 imctl audit prune） | http/audit.md | 两个命令有了实现：写明校验当场运行、断裂时退出码为 1，清理要用单独的数据库账号、链断了不清理、清理后直接写一条 `ops.audit_prune`。字段和协议结构没有改 |
| 管理后台与审计 · 操作日志（哈希链状态和手动校验的接口） | http/audit.md | `actions`、`chain`、`chain/verify` 三个接口有了真实实现。补写进行中的校验怎么填范围和条数；手动校验拆成发起、结果两条日志（任务在 im-worker 里跑，拿不到发起人的 IP）。字段和协议结构没有改 |
| 管理后台与审计 · 操作日志（查询操作日志） | http/audit.md | `logs` 有了真实实现，4 个接口都已实现，状态改为“已实现”。补写没登录的人的 `actor_id` 和名字、`q` 的长度和大小写、同一毫秒的排序。字段和协议结构没有改 |
| 管理后台与审计 · 操作日志（各模块接上操作日志） | http/audit.md、http/auth.md、http/files.md、http/spaces.md、http/notices.md、http/admin.md | 登录、文件、文件库、公告、管理后台和索引任务的日志改写进 audit\_log，不再只写服务日志；写明各动作的 `target`（新增类型 `space_entry`、`notice_draft`）和 `detail` 字段，去掉“接上前”的说法。接口和协议结构没有改 |
| 管理后台与审计 · 操作日志（数据库账号的权限） | http/audit.md | `imserver migrate` 设了 `IM_MYSQL_ADMIN_DSN` 时，迁移后限制应用账号：`audit_log` 只能查和写；启动时账号权限过大写 `WARN`。`make dev` 也按这个做。接口没有改 |
| 管理后台与审计 · 审查后的修正（注册审核） | http/admin.md、http/auth.md、stub.md | 注册申请对象加 `version`；通过、退回的请求必须带上看到的 `version`，申请人后来改过时返回 409 `registration_reviewed`（通过原来没有请求体）。新增迁移 000047。注册的工号按后台的格式检查（1–32 个字符，只含字母、数字、`-` 和 `_`），以前提交的不合格申请不能通过、只能退回 |
| 管理后台与审计 · 审查后的修正（重置密码和禁用账号） | http/admin.md、http/convs.md、stub.md | 部门管理员不能重置还担任管理范围外部门的部门管理员的人的密码，返回 403 `forbidden`。禁用账号的响应加 `incomplete`；对已禁用的账号再调用时补做没做完的转让群主和删除共享，没有可补做的才返回 409。转让群主时对方正在被停用的会被拒绝 |
| 管理后台与审计 · 审查后的修正（导入文件） | http/admin.md | 数字格式是补零的工号、部门编号按显示的内容读，读不出显示内容的特殊格式报 `invalid`；写明解压后的上限；名称里有“、”的部门在「部门」表里能认出来；「部门」表里上传时有问题的行不再在写入时建出来。字段和协议结构没有改 |
| 管理后台与审计 · 审查后的修正（邮箱、排序和文件策略） | http/admin.md、http/files.md | 邮箱只收英文字母、数字和符号；和以前存的邮箱、工号只差全半角或重音时返回 409（原来是 500），导入时指出是哪一行。自动排的序号不超过 1000000。files.md 改正一处：上传期间改了文件策略的，完成时按新的检查 |
| 管理后台与审计 · 操作日志审查后的修正（长度、校验和清理） | http/audit.md、http/auth.md | 写进日志的字符串都有长度上限，后台拒绝日志的路径最多 200 字；登录和查申请时工号超过 32 个字符返回 400 `invalid_request`（`too_long`），原来按工号或密码不对处理。校验能查出插在起点之前的记录，同一条锚定过几次的以最早为准；锚点文件读不了时 `GET /audit/chain` 照常返回，`latest_anchor` 为 null（原来是 500）；清理中断时也写 `ops.audit_prune`。新增迁移 000048。协议结构没有改 |
| 管理后台与审计 · 操作日志审查后的修正（漏记的日志） | http/audit.md、http/admin.md、http/apps.md、http/monitor.md、http/spaces.md、stub.md | 查看个人信息的列表和操作日志：直接从后面的页查起、自己拼 `cursor` 也写日志，接着翻页仍不重复写（原来只看是不是第一页）；批量操作里有人越权时写一条 `admin.denied`；新增动作 `space.trash_purge`（回收站到期清理）；imctl 重建索引记下系统账号和主机名。接口桩查操作日志的参数检查、大小写，手动校验写两条日志，和真实接口一致。协议结构没有改 |
| 管理后台与审计 · 管理后台接口复核后的修正（导入校验） | http/admin.md | 导入的校验结果有上限：一个人最多 20 个部门，`name`、`msg` 引用的原文最多 100 字，问题超过 20000 条返回 `import_bad_file`（`too_large`）。工号、部门编号是日期格式时报 `invalid`（原来按 YYYY-MM-DD 导入）；问题清单里读不出的工号、部门编号写成“（请重新填写）”。协议结构没有改 |
| 管理后台与审计 · 管理后台接口复核后的修正（禁用账号） | http/admin.md、http/audit.md、http/convs.md | 批量禁用的结果加 `incomplete`（没做完时才有）；转让群主到了时限时返回 200 和 `incomplete`，原来是 500；禁用账号的日志分成两条：`admin.user.disable` 在账号禁用后立即写，转让群主和删除共享的结果写新动作 `admin.user.disable_cleanup` |
| 降级模式 · 签名原文解析改严 | offline.md | `sync.offline`：签名原文里有不认识的键（区分大小写）、重复的键、`5e0` 或 `5.0` 这样的数字、`null` 时整条按 `bad_format` 拒收，`id` 为空字符串；原来忽略不认识的字段。以后签名对象加字段要升 `v`。和桌面端直连接收的规则一致。协议结构没有改 |
| 管理后台与审计 · 操作日志（数据库收权复核后的修正） | http/audit.md | 写明管理、应用、清理三个数据库账号要分开，配成同一个时 `imserver migrate` 报错、不改权限；接口没有变化 |
| 账号、组织与登录 · 内置管理员 | http/auth.md、http/admin.md、http/audit.md | 新增「内置管理员」：`admin` 只能在服务器上用 `imctl admin create` 创建、`imctl admin reset-password` 重置，初始密码只在终端显示一次，登录后必须先改密；接口没有变化。新增操作日志动作 `ops.admin_create`、`ops.admin_reset_password` |
| 账号、组织与登录 · 内置管理员（断开在线终端） | http/auth.md | 用 `imctl admin reset-password` 重置后，内置管理员还连着的终端几秒内收到 `kicked`（原因 `admin`）并断开；接口没有变化 |
| 部署、运维与高可用 · 网页托管和桌面端跨源访问 | README.md、http/auth.md、http/client.md、stub.md | im-server 用 `IM_WEB_DIR` 提供聊天页和管理后台，新增「网页」；只对桌面端页面 `http://tauri.localhost` 返回跨源响应头，新增「跨源访问」；auth.md 改正“前面有反向代理”的说法。原有接口没有变化 |
| 降级模式 · 接口桩（没有上报局域网地址的终端） | stub.md | 接口桩改为和 offline.md 一致：Windows 终端没有上报能用的 `lan_addrs` 时照常收 `ca_crl` 和地址表，只是不出现在别人的地址表里。接口和字段没有改 |
| 管理后台与审计 · 操作日志与管理后台接口第二次复核的修正 | http/audit.md、http/admin.md、stub.md | 清理操作日志中断时，正在删的一批回滚，`deleted` 与实际一致，SSH 断开也写日志；锚点文件读到一半出错时按没有锚点返回；翻页不重复写的 10 分钟从最近一次写日志算起；接口桩的登录、查申请也检查工号长度，`admin.user.disable_cleanup` 带 `removed_shares`；写明导入的两个上限。接口和字段没有改 |
| 工作台 · 工作台应用列表与免密打开（自带功能） | http/workbench.md | `GET /api/v1/workbench/apps` 的自带功能有了真实实现，公告带未读数角标，AI 助手标为暂不可用；接入系统和登录码等开放平台、统一认证做好后接上。接口和字段没有改 |
| AI 助手 · 对话助手界面（复核修正） | http/ai.md | 写明 `ai.delta` 的 `quota_used_pct` 是提问人的额度，群里别人的回答不能用来更新本人的；会话列表里的“AI 助手”入口一直显示、不给置顶、免打扰和从列表移除；桌面端、浏览器端通讯录也有入口。接口没有变 |
| 局域网降级 · 直连与降级复核的修正 | ws.md | `sync.convs` 的客户端处理补一条：最后一条是补传的降级消息时，浏览器端对账后也在后台拉最近一页，用来确定哪条最晚。接口和字段不变 |
| 即时通讯 · 同步引擎、发送队列与消息状态（对账与补拉的修正） | ws.md、http/convs.md、messages.md、offline.md | 客户端的做法改了几处，接口没有变化：本地还没有消息的会话从最近一页开始拉（原来写从 `joined_seq`），并在拉取之前就记下起点；`sync.convs` 出错或超时而连接还在时，客户端隔一会再调，直到成功；对账响应里没有的会话，写明哪些不移除；收到撤回时本地没有原消息的也要记下；往前翻历史用本机最小的序号；补传结果里的 `seq` 不单独写给本机最近一页之前的消息，翻到那一页再带上；写明重发已撤回的消息会得到带原文的第一次结果，本机不写回；补拉带回了标着“发送失败”的消息时改为已发送；桌面端对账后在后台补齐没打开的会话（原来就这样写，客户端现在照做）；取会话对象的途中收到 `conv_settings` 的，置顶、免打扰、从列表移除以推送为准。协议注释里 `sync.msgs` 的 `after_seq` 改成同样的起点 |
| 文件与图片 · 上传（慢网络） | http/files.md | 写明客户端的做法：一块传了 1 分钟以上连接还是断了，全部上传合计改成一次只传一块，免得几块平分带宽、都赶不上服务端 5 分钟的时限；没有正在传的文件时恢复并发。接口没有变化 |
| 账号、组织与登录 · 内置管理员与网页托管复核的修正 | http/auth.md、http/admin.md、http/audit.md、README.md | `imctl admin create` 在没有部门的系统里一起建好最上级部门“本单位”，并作废工号 `admin` 还没通过的注册申请；没有最上级部门时导入返回 409 `conflict`；工号已有另外建的账号时，申请人的密码不再能查申请进度，也不会清零输错次数；两条命令的操作日志补上操作对象；输出到 `/dev/null` 时也不执行；跨源响应可以读 `Retry-After`；用 `nohup` 运行的 `imctl audit` 不受 SSH 断开影响。字段没有改 |
| 开放平台与统一认证 · 应用消息与卡片显示 | messages.md | `markdown` 的写法写清楚：`_` 挨着汉字不算强调，文件名、路径里的 `*` 不算斜体，代码块开头一行不像语言名的文字当代码第一行、不丢掉，直接写的网址到哪里结束，链接能看到实际地址；粗体里的文件名、路径（含 `src/**/*.ts`）也一样，链接的地址（含 `<地址>`、直接写的网址）、不合法的网址里的转义照常去掉，` ``` ` 后面的一行 JSON 是代码内容；没有字段变更 |
| 开放平台与统一认证 · 统一登录页 | sso.md | 统一登录页的地址定为 `/login?sso_req=…`、`/login?sso_error=…`，去掉对应的待确认；写明提交登录前先补上聊天没完成的退出。接口和字段不变 |
| 管理后台与审计 · 组织管理页面复核的修正 | http/admin.md | 恢复账号的说明补上：禁用时删除的文件夹共享也不恢复（接口没有变） |
| 降级直连 · 补传的文件怎样在别的终端上显示 | offline.md | 写明补上文件后由客户端按 5 秒、15 秒、1 分钟、5 分钟、15 分钟重取，打开会话、重新连上时也取，服务端不另外推送（接口没有变） |
| 账号、组织与登录 · 允许登录的 IP 段 | http/admin.md | 保存和登录改用同一套解析：`10.0.0.0/08` 这类登录时不认的写法，保存时按 `invalid` 拒绝（原来存得进去却不起作用）；保存后返回统一的写法。字段没有变化 |
| 账号、组织与登录 · 终端列表显示工号 | http/admin.md | 终端对象（`AdminDevice`）新增 `username`（工号），后台的终端列表和确认框用它区分同名的人 |
| 账号、组织与登录、开放平台 · IP 名单 | http/admin.md、http/apps.md | 允许登录的 IP 段、应用和机器人的 IP 白名单用同一套规则：保存时统一写法，换完一样的只留第一条；条数上限按提交的条数算。字段没有变化 |
| 公告与文件库 · 空间容量列表显示工号 | http/spaces.md | 空间对象新增 `owner_username`（个人空间主人的工号），只有系统管理员的容量列表和调整容量的响应里有；后台的“全部空间”和删除确认用它区分同名的人 |
| 管理后台与审计 · 导入时跳过的行 | http/admin.md | 导入结果 `result` 新增 `late_issues`：校验时没有问题、写入时才跳过的是哪几行、什么原因；问题清单也包括这些行 |
| 管理后台与审计 · 后台框架与公共组件（会话复核的修正） | http/auth.md | 「浏览器里的多个页面」补上客户端的做法：新令牌广播给其他标签页、返回 401 时刷新后重试、设备 ID 各标签页共用并按账号各存一份、没改初始密码就刷新页面仍要先改密、打开页面时没问到服务器不当成没登录。「POST /api/v1/auth/logout」补上两个账号共用浏览器时怎么退出（从哪一页退出，两个账号的会话都吊销）、刷新接口暂时出错时不算补完、没补上就换了人登录时手里的令牌也要退掉；换令牌后设备 ID 也写回本账号那一份；「管理后台的登录」改正：后台没有改密页。接口没有变化 |
| 开放平台与统一认证 · 应用、凭证与开放接口（自带应用和应用信息） | http/apps.md | `GET /api/v1/apps/lookup` 有了真实实现：自带的“AI 助手”“公告助手”“系统通知”和登记的应用；群机器人还没有，`robots` 是空数组。字段没有变化 |
| 开放平台与统一认证 · 应用、凭证与开放接口（以应用身份发消息） | http/convs.md、ws.md | 服务端内部能以应用身份给个人发消息、撤回，应用会话在第一次发时新建；后台任务发的最多晚 1 秒推送。应用发的卡片和 Markdown 能合并转发，不再返回 `invalid_request`。字段没有变化 |
| 开放平台与统一认证 · 应用、凭证与开放接口（公告助手） | http/notices.md | 发布公告后“公告助手”给每个接收人发卡片，撤回公告时一并撤回；`POST …/remind` 真正发提醒卡片，不再返回 `unavailable`。补充实现说明：按钮的服务器地址怎么取、重试和撤回。字段没有变化 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（保留期清理） | http/monitor.md | 每天 01:00 按保留期限删除到期的消息和聊天文件，搜索索引一起删，写操作日志。01:00 以后保存过设置的当天不清理；没做完的几类记在 `stats.unfinished`；补传消息的原始字节随消息删除；新增表 `expired_files`。补充实现说明，字段没有变化 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（过期的文件和上传） | http/files.md、audit.md | 过了保留期、已经删掉的聊天文件返回 `file_gone`（`expired`），不再是 `not_found`。每天 03:20 清理到期的上传会话、7 天没用掉的文件和移出收藏的表情图片，新增操作日志动作 `file.upload_cleanup` |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（回收没有引用的文件） | http/monitor.md、files.md | 每天 03:30 回收没有引用的 blob（宽限 24 小时），`blobs` 表加 `orphaned_at`。补充实现说明，字段没有变化 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（通知终端） | http/monitor.md | 清理做完后最多 1 分钟推送 `retention`，每次 `auth` 成功后也推一次；截止时间是最近一次清理实际用的。补充实现说明，字段没有变化 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（死信） | http/monitor.md | 死信的三个接口接上真实数据，字段没有变化；补充实现说明 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（定时任务） | http/monitor.md | `GET /api/v1/admin/jobs`、`GET /api/v1/admin/jobs/schedules` 接上真实数据，字段没有变化 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（搜索状态、队列等待时间） | http/monitor.md | `GET /api/v1/admin/search/status` 接上真实数据；队列的 `unacked`、`oldest_seconds` 不再是 0，由 im-worker 的进度推算。字段没有变化 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（主机用量） | 无 | im-server 新增环境变量 `IM_HOST_NAME`（这台服务器的主机名，后台概览里显示），由 imctl install 写入；不设置时为空，其余照常 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（运行概览） | http/monitor.md | `GET /api/v1/admin/monitor/overview` 接上真实数据，字段没有变化；备份、集群、告警和今天的在线峰值还没有接上，补充实现说明 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（在线曲线、最近事件） | http/monitor.md | `GET /api/v1/admin/monitor/online-history`、`GET /api/v1/admin/monitor/events` 接上真实数据，概览有了今天的在线峰值；字段没有变化。最近事件暂时只有定时任务 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（告警表） | 无 | 新增迁移 000054，建告警表 `alerts`，字段和 http/monitor.md「数据存放」一致；接口还没有接上 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（告警规则） | http/monitor.md | im-server 每 30 秒按规则判断一次，概览的 `alerts` 有了真实数据；备份、集群和 AI 的几条还没有接上，补充实现说明 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（告警通知） | http/monitor.md | 告警开始、升级为严重和恢复时，由“系统通知”给全部账号正常的系统管理员发卡片，补充实现说明；接口没有变化 |
| 管理后台与审计 · 保留期清理、后台任务与监控告警（告警列表和规则） | http/monitor.md | `GET /api/v1/admin/alerts`、`GET /api/v1/admin/alert-rules` 接上真实数据，字段没有变化；最近事件有了告警的开始和恢复 |
| 安全加固（访问日志和安全响应头） | README.md | 新增「安全响应头」「访问日志」两节：所有响应带 `nosniff`、`X-Frame-Options`、`Referrer-Policy` 和内容安全策略，页面不能有内联脚本和内联样式；访问日志不记查询参数的值；接口没有变化 |
| 安全加固（频率限制核对） | README.md、http/spaces.md、http/notices.md | 逐个接口核对了限额，数值没有变化；去掉“服务端的通用限额”的说法（没有这样的限额） |
| 安全加固（日志脱敏复查） | README.md | 复查全部服务日志：RabbitMQ 地址写错时不再把地址里的密码写进日志；接口没有变化 |
| 审查修正（开放平台、登录、操作日志） | http/apps.md、http/notices.md、http/auth.md、http/audit.md | 公告卡片的消息 ID 加上随机部分，被占用时换一个再发；应用图标的版本号只增不减；刷新接口出内部错误时不清除 `im_rt`；查出断裂但锚点写不进文件的校验记录按 `broken` 返回；字段没有变化 |
| 审查修正（保留期清理） | http/monitor.md、http/convs.md、http/files.md | 清理中途停下时索引照样清、数量不漏记；`retention` 的截止时间取历次最晚的；运行记录的 `stats` 新增 `messages_cleared_before`、`files_cleared_before`；`mention_seq` 所指的消息已过保留期时不出现；回收文件内容的 24 小时从再次没有人引用时重新算 |
| 审查修正（任务队列） | http/monitor.md | 死信的 `queue` 总是工作队列；重新投递跳过已经不用的队列；`task.job` 进死信时运行记录改为 `failed`；`unacked`、`oldest_seconds` 算上已取到、还没开始的；做得太久被退回队列的不算在等 |
| 审查修正（概览和告警） | http/monitor.md | 每一项采集单独限时，一个依赖不回应不影响别的各项和告警；RabbitMQ 停着时 outbox 积压、死信照常告警；已经不用的队列有待处理死信时也列出来；在线曲线在 Redis 停着时人数为 0；同一个告警只有一行没恢复的 |
| 审查修正（操作日志页面） | http/audit.md | 哈希链状态加 `anchor_unreadable`：锚点文件读不了、被改坏或不见了时为 true |
| 审查修正（未读数） | ws.md | `read.mark` 的响应和 `read.push` 的 `self` 加 `max_seq`：未读数算到的序号，客户端据此不重复加还没入库的消息，@我 的照样记；原有字段不变 |
| 审查修正（清理、死信和告警的复核） | http/monitor.md | 清理途中存的 `stats` 带上 `unfinished`，没做完就进死信的不当成清到了截止时间；清搜索索引放到最后，最多 30 分钟；没做成的哈希链校验不会让断裂告警恢复；重新投递的定时任务一定再运行一次；积压告警里的数量算上 im-worker 手上的 |
| 审查修正（操作日志的复核） | http/audit.md | `anchor_unreadable`：锚点文件丢过、又由每日任务新建的，也为 true，这时 `latest_anchor` 可能有值 |
| 审查修正（安全加固的复核） | README.md、http/monitor.md、http/workbench.md、http/auth.md | 请求体要在 30 秒内发完（上传分块、头像、后台导入 5 分钟），到时间断开；地址末尾多一个斜杠的返回 404，不再自动跳转（`/admin` 仍跳到 `/admin/`）；补上监控接口的限额，工作台列表没有单独的限额；Redis 停着时，不存在的工号登录仍返回 `wrong_password` |
| 管理后台与审计 · 后台概览与集群备份页面（集群状态） | http/monitor.md | `GET /api/v1/admin/cluster` 和概览里的 `cluster` 有了真实实现，新增迁移 000056（`cluster_status`）、000057（`monitor_events`，存集群变化、备份结束和运维操作的最近事件）；写明上报内容的检查和过期怎么算 |
| 管理后台与审计 · 后台概览与集群备份页面（运维通道） | http/monitor.md | 运维接口的 `health`、`metrics`、`cluster` 有了真实实现；im-server 新增环境变量 `IM_OPS_SOCKET`（给本机 imctl 用的 Unix 套接字，服务器上设为 `/run/im/ops.sock`），令牌在数据目录的 `keys/ops-token`；写明 `data_disk` 的含义和通道启动不了时的处理 |
| 管理后台与审计 · 后台概览与集群备份页面（备份登记） | http/monitor.md | 运维接口的备份登记和回写有了真实实现，新增迁移 000058（`backups`）；登记加可选的 `started_at`，回写加可选的 `finished_at`，补发时用实际时间；重复登记返回原来那条 |
| 管理后台与审计 · 后台概览与集群备份页面（备份列表、运维事件和告警） | http/monitor.md | `GET /api/v1/admin/backups`、`POST /api/v1/ops/events` 和概览的 `last_backup` 有了真实实现；`backup_failed`、`redundancy_lost` 和 `cluster_report` 三条告警开始判断。备份列表按开始时间排；运维事件写明重复的只记一次 |
| 开放平台与统一认证 · 应用、凭证与开放接口（查看应用） | http/apps.md | 实现应用列表和详情；说明解散了的群仍列在 `groups` 里 |
| 开放平台与统一认证 · 应用、凭证与开放接口（登记应用） | http/apps.md | 实现登记应用；写明名称不分大小写、不能与自带应用同名，没有 `sso:login` 时不能填 `sso_protocol`，地址最多 2048 字符，已选的部门、人员和群后来被删除或解散时不妨碍改别的设置 |
| 开放平台与统一认证 · 应用、凭证与开放接口（修改、停用与轮换） | http/apps.md | 实现修改、停用、启用和轮换凭证；写明没有变化时不写操作日志 |
| 开放平台与统一认证 · 应用、凭证与开放接口（图标与选群） | http/apps.md | 实现图标的上传、删除和读取，以及按群名选群；写明图标边长最大 2048 像素 |
| 开放平台与统一认证 · 应用、凭证与开放接口（令牌表） | http/apps.md | 新增迁移 000059（`app_tokens`）；重新启用应用时，停用前签发的令牌一并删除 |
| 开放平台与统一认证 · 应用、凭证与开放接口（换访问令牌） | open.md | 实现换访问令牌；写明反复失败的调用合并写日志、认不出应用的请求不写操作日志 |
| 即时通讯 · 会话与消息（应用消息） | messages.md | 应用能给群发消息、更换卡片内容（接口随后接上）；引用链接、卡片、Markdown 时，摘要按「消息类型」表写成 `[链接] 标题`、`[卡片] 标题`、Markdown 的标题 |
| 开放平台与统一认证 · 应用、凭证与开放接口（发消息） | open.md、http/apps.md | 实现给个人和群发文字、Markdown、链接、卡片；写明每分钟 20 条按任意一段 60 秒算，`last_called_at` 最多晚 10 秒 |
| 开放平台与统一认证 · 应用、凭证与开放接口（撤回与更新卡片） | open.md | 实现撤回和更新卡片；写明已被群主、群管理员撤回的再撤回也按成功返回 |
| 开放平台与统一认证 · 应用、凭证与开放接口（通讯录） | open.md | 实现查部门、查人员和换 user_id；写明系统内置管理员查不到、也不能给他发消息，人员按用户 ID 排 |
| 开放平台与统一认证 · 应用、凭证与开放接口（上传文件） | open.md | 实现上传文件和发图片、文件、带配图的链接；写明同一个 `file_id` 可以在多条消息里引用、`name` 的位置和 5 分钟的时限 |
| 开放平台与统一认证 · 应用、凭证与开放接口（调用记录） | http/apps.md、http/audit.md | 实现调用记录（开放接口调用部分）；写明只传 `to` 时的时间范围；操作日志里应用的 `actor_name` 是现在的应用名 |
| 开放平台与统一认证 · 应用、凭证与开放接口（转发应用的消息） | http/convs.md | 「能转发哪些消息」表里应用发的消息都已接上；写明链接的配图也按文件的规则处理 |
| 开放平台与统一认证 · 群机器人（全局设置、列表） | http/apps.md | 实现群机器人的全局设置和本群的列表；写明 `scope` 为 `all` 时不保存部门、已解散的群返回 `not_found` |
| 开放平台与统一认证 · 群机器人（添加） | http/apps.md | 实现在群里添加机器人；写明 Webhook 地址里的服务器地址怎么来、检查顺序 |
| 开放平台与统一认证 · 群机器人（修改、停用、重置、删除） | http/apps.md | 实现修改、停用、启用、重置地址、重置签名密钥和删除；写明全局关闭时只是不能添加和修改，重复停用、启用按成功返回，系统管理员停用的可以删除 |
| 开放平台与统一认证 · 群机器人（后台查看和停用、显示信息） | http/apps.md | 实现后台的机器人列表、停用和恢复，应用信息查询开始返回机器人；写明列表的先后，已解散的群里的不返回 |
| 审查修正（事务里另要数据库连接） | http/files.md、http/apps.md | 完成上传和秒传应答每人同时最多 6 个请求；群主、群管理员管理机器人每人每分钟 30 次。服务端改为事务里只用自己的连接，接口不变 |
| 开放平台与统一认证 · 群机器人（转发机器人的消息） | http/convs.md | 「能转发哪些消息」：群机器人发的消息已接上，文字能逐条和合并转发，链接、卡片和 Markdown 只能合并转发；写明群解散后机器人的推送返回 `not_found` |
| 开放平台与统一认证 · 群机器人（推送） | hooks.md | 实现 Webhook；写明每分钟 20 条怎么计、没通过检查的失败 1 分钟合并一条操作日志、405 的响应体 |
| 开放平台与统一认证 · 群机器人（操作日志里的名称） | http/audit.md | `actor_name` 对机器人推送给出机器人的名称；写明 `actor_role` 为 `app` 时怎么区分应用和机器人 |
| 开放平台与统一认证 · OIDC 身份提供（发现文档和签名密钥） | sso.md | 实现发现文档和 JWKS；写明签发方取服务器证书里的第一个主机名，im-server 和 im-worker 新增环境变量 `IM_SSO_ISSUER` 可以改；首个签名密钥改成 im-server 第一次启动时生成 |
| 开放平台与统一认证 · OIDC 身份提供（授权入口） | sso.md | 实现 `/oauth2/authorize`；补上内部错误时的结果、参数的长度上限和 `code_challenge` 的长度，回跳地址原有的查询参数原样保留 |
| 开放平台与统一认证 · OIDC 身份提供（统一登录页接口） | sso.md | 实现 `GET /api/v1/sso/requests/{req_id}`、`POST /api/v1/sso/login`；`sso_request_not_found` 补上用过了和回跳地址已去掉的情况；写明 `sso.login` 日志的结果值 |
| 开放平台与统一认证 · OIDC 身份提供（换令牌和用户信息） | sso.md | 实现 `/oauth2/token`、`/oauth2/userinfo`；写明授权码取出即作废、会话已结束或账号已停用时返回 `invalid_grant`、应用停用后访问令牌失效，以及 `sso.code_exchange` 的合并规则 |
| 开放平台与统一认证 · OIDC 身份提供（和聊天登录联动） | sso.md、http/auth.md | 浏览器端登录聊天建立单点登录会话，退出、下线、改密、停用、擦除时结束；写明 `sso.logout` 的写法 |
| 开放平台与统一认证 · OIDC 身份提供（工作台打开、跨源和定时清理） | sso.md、http/workbench.md | 实现 `/sso/workbench`；写明签发登录码的终端已下线时不建立会话、哪些情况不写 `sso.login`；写明没有后端的系统跨源调用的规则；加定时任务 `sso_sessions` |
| 开放平台与统一认证 · OIDC 身份提供（复核后的修正） | sso.md、http/auth.md | `/oauth2/authorize` 按来源 IP 限每分钟 60 次，`state`、`nonce` 限 1024 字节，暂存的登录请求限 8 KB；接入系统要求重新登录时，登录请求的 `status` 总是 `login_required`；没填 IP 白名单的应用换令牌不检查来源 IP；`POST /auth/login` 只接受 `application/json`。接口和协议结构都没有改 |
| 开放平台与统一认证 · CAS、单点退出与签名密钥（CAS 登录、票据校验和退出） | sso.md | 实现四个 `/cas/*` 接口；写明 `renew` 和 `gateway` 同时出现、几个应用登记同一个地址、票据取出即作废、`INVALID_TICKET` 的另两种情况，每个系统最多记 100 张票据，以及 `/cas/login` 的频率限制和长度上限 |
| 开放平台与统一认证 · CAS、单点退出与签名密钥（退出通知） | sso.md、http/audit.md | 实现向接入系统发退出通知；写明停用的应用照样发、一次请求最多 15 秒、发送时地址已改或去掉怎么办、重试时重新签发退出令牌；`sso.logout_notify` 每试一次一条，`target` 是新类型 `sso_notice`；过期的会话多留 7 天再删 |
| 开放平台与统一认证 · CAS、单点退出与签名密钥（后台设置和换密钥） | http/apps.md | 实现 `GET /api/v1/admin/sso`、`PUT …/settings`、`POST …/keys/rotate`；写明设置的四个字段缺一不可、今日次数含没成功的、接入的系统含停用的 |
| 开放平台与统一认证 · CAS、单点退出与签名密钥（最近登录） | http/apps.md、sso.md | 实现 `GET /api/v1/admin/sso/logins`；写明退出通知的几次尝试合并成一条、`result` 还会是统一登录页的几个错误码、`logout` 什么时候有应用 |
| 开放平台与统一认证 · CAS、单点退出与签名密钥（调用记录和立即重发） | http/apps.md | 调用记录加上单点登录和单点退出通知，“立即重发”可用；写明这两类记录的 `result`、`error_code`、`can_retry` 怎么取，重发就是重新投递死信 |
| 工作台 · 工作台应用列表与免密打开（接入系统和登录码） | http/workbench.md、http/audit.md | 工作台列出当前用户能登录的接入系统，实现 `POST /api/v1/workbench/apps/{app_id}/login-code`；写明检查顺序和 `open_url` 用哪个主机名 |
| 审查修正（开放平台与统一认证的复核，一） | open.md、hooks.md、sso.md、README.md、http/convs.md | 被停用、来源 IP 不对、缺权限的开放接口请求和没通过检查的机器人推送另计每秒 50 次，日志 1 分钟合并一条；群机器人地址后面直接接 `&timestamp=…&sign=…` 也认；开放接口、群机器人、单点登录的地址写错和内部错误用各自的格式；合并转发的检索文字截到 60000 字节 |
| 审查修正（后台概览的复核，服务端） | http/monitor.md | 改备份计划不再误报漏做；im-server 重启后头几分钟不判断收不到上报和漏做的备份，已有的告警保持原样；写明恢复和回滚以后 imctl 补发备份记录的顺序；没有配置备份时间时 `policy.times` 为 `[]` |
| 审查修正（开放平台与统一认证的复核，二） | hooks.md | 写明企业微信、钉钉 Markdown 消息的标题怎么取：超长截断不再报错，没写标题时取正文第一行，并补上取法的例子；字段不对时报所选格式的字段名 |
| 审查修正（开放平台与统一认证的复核，三） | open.md、http/apps.md | 还没读到发给谁就被拒绝的发消息记为新的 `send` 事件，不再当成“发给个人”；图片宽高按 EXIF 方向转正；IP 白名单按填的条数算上限；登记和轮换凭证在提交前读好应用，不会提交了却看不到凭证 |
| 审查修正（开放平台与统一认证的复核，四） | sso.md、http/apps.md、http/auth.md、http/audit.md、http/workbench.md、stub.md | 授权入口按单点登录会话每分钟限 30 次，被拒绝的登录 1 分钟合并一条；带 `request`、`request_uri` 时返回标准的错误码，发现文档写明不支持；支持 `id_token_hint`，换了别人登录时结果记 `wrong_account`；`state`、`nonce` 放宽到 2048 字节，太长时错误里也带回 `state`；写明员工要用签发方的地址打开聊天才免密；工作台登录码的规则和操作日志的接入情况按实际补齐 |
| 审查修正（概览、清理、对账和开放平台的复核，五） | http/audit.md、http/monitor.md、open.md、README.md | 哈希链状态：`anchor_unreadable` 分清是锚点文件读不到，还是前面的日志不在了；最近 30 次校验都没有做成时，`history` 末尾另加最近一次有结论的，`state` 不再变成 `unknown`。搜索对账每一步都有时限。开放接口上传文件的请求体时限是 5 分钟 |
| 审查修正（应用与机器人、统一认证页面的复核） | http/apps.md | 换图标时写明 `Content-Type` 不对返回 `fields.content_type` 为 `invalid`，图片解不开返回 `fields.body` 为 `invalid_image`；接口没有变 |
| 审查修正（接口桩的统一认证，六） | stub.md | 接口桩补上 sso.md 的规则：跨源响应头、参数和 `code_challenge` 的长度、没申请 PKCE 却带了原文、会话结束后的授权码、停用应用的访问令牌、回跳地址去掉以后的登录请求；跳回时原样保留回跳地址的查询参数 |
| 审查修正（CAS、单点退出和统一认证设置的复核） | sso.md、http/apps.md、http/admin.md、stub.md | 停用账号时照样发退出通知；CAS 票据只含字母、数字和 `-`，校验接口支持 `format=JSON`；一张票据发送失败时其余的照样发，退出通知按登录时用的协议发；经 `/cas/logout` 退出的记录带上协议；保存统一认证设置时开关为 null 和没给一样；接口桩跟上这些规则 |
| 开放平台 | [open.md](open.md) | 新增 OpenAPI 3 描述 `open/openapi.yaml`，由协议结构和本文的表格生成；换令牌补上请求体超过 64 KB 时返回 `payload_too_large`（一直如此，原来漏写）。接口没有变 |
| 审查修正（开放平台验收） | [open.md](open.md) | 上传文件：没有权限、超过上限时收完请求体（最多 101 MB）再返回错误，客户端看得到错误码；建议大文件带 `Expect: 100-continue`。更新卡片、换 user_id 的错误表补上 `payload_too_large`（一直如此，原来漏写） |
| 审查修正（开放平台验收） | [open.md](open.md) | 上传文件：HTTP/2 被拒绝时马上返回错误，不用传完；写明请求体超过 101 MB、带了 `Expect` 却不等 100 时会断在半路。接口没有变 |
| 开放平台 | [open.md](open.md) | 新增 Python、curl、Java 和群机器人的示例 `open/examples/`。接口没有变 |
| AI 助手 | http/ai.md | 后台的 AI 设置（额度、排队、上下文、出网代理）已实现；补充 `proxy_url` 的写法 |
| AI 助手 | http/ai.md | 模型提供方的表和列表已实现；接口没有变 |
| AI 助手 | http/ai.md | 添加、修改、删除模型提供方已实现；写明 `base_url`、`api_key`、`models` 的限制 |
| AI 助手 | http/ai.md | 能力路由的查询和修改已实现；被路由引用的提供方和模型不能删除。接口没有变 |
| AI 助手 | http/ai.md | 测试连接已实现；写明失败原因的写法和对模型服务的要求 |
| AI 助手 | http/ai.md | 调用记录和每日额度的计数已实现，测试连接记一条调用记录；写明计数的过期时间。接口没有变 |
| AI 助手 | http/ai.md | `GET /api/v1/ai/status`、`GET /api/v1/ai/models` 已实现；写明哪些失败会换下一个候选、计入 `down`：除连接失败、超时、5xx、429 外，还有 401 到 404 和格式不对 |
| AI 助手 | http/ai.md | 写明排队时提供方停用、轮到时设置已改怎么处理，排队位置每秒最多推送一次 |
| 审查修正（AI 助手） | http/ai.md | 换了地址的协议、主机名或端口时必须重新填写密钥；内网平台只能是内网地址（`public_address`）；密钥解不开时换备选，测试连接写明原因，中途关掉页面也有记录；路由里后来被删除的部门不再列出，不妨碍改别的设置。字段没有变 |
| 审查修正（AI 助手） | http/ai.md、stub.md | 写明全部不可用时取哪个原因、模型服务中途停下算失败、失败和停止时怎么计用量、达到上限就计一次触达、生成太长的提示；自选模型的提供方在排队时停用改用后面的候选；接口桩跟上后台设置的检查。字段没有变 |
| AI 助手 | http/ai.md、messages.md | AI 对话的列表、新建、重命名、删除已实现，消息的 `ai` 可以存取；写明参数不对时的错误、已撤回的消息不返回 `ai`、还没有消息的对话怎么删除。字段没有变 |
| AI 助手 | http/ai.md | 对话助手的 `ai.delta` 和 `GET /api/v1/ai/tasks/{task_id}` 已实现；写明开始帧在交给模型时就推，换了模型再推一次。字段没有变 |
| AI 助手 | http/ai.md、ws.md、messages.md、stub.md | 在 AI 对话里用 `msg.send` 提问、停止任务已实现；写明撤回时 `content` 和 `ai` 一起清，新建时还没有消息的对话删除过也再用，自动取标题时合并空白，`rate_limited` 带 `retry_after`。字段没有变 |
| AI 助手 | http/ai.md、stub.md | AI 对话的上下文已实现：写明一轮怎么算、更早的内容怎么摘要、摘要计入额度、摘要时的排队帧没有 `queue_pos`、引用的内容带给模型；AI 对话里不能发只有空白的提问。字段没有变 |
| AI 助手 | http/ai.md | `POST /api/v1/ai/chat/regenerate` 已实现（对话模式）；补上 `invalid_request` 的说明。字段没有变 |
| AI 助手 | http/ai.md | AI 对话原样带入的内容合计最多 2 万字，模型不接受时少带一些再试一次；摘要每一轮都有内容、最多 1 分钟、没做成的 5 分钟内不再试，正在摘要时不带排队位置 |
| AI 助手 | http/ai.md、ws.md、messages.md | 群里 @AI 助手已实现：`content.mention_apps` 不再返回 `unsupported`，补上它的错误；写明每条消息最多带 2000 字、途中离开和群解散时怎么办、任务太多和太频繁时怎么告诉提问人。字段没有变 |
| AI 助手 | http/ai.md、http/convs.md、http/apps.md、messages.md | `POST /api/v1/ai/forward` 已实现（会话总结等总结服务接上），补上各字段的错误、`forbidden` 和 `conflict`；会话里的逐条、合并转发可以带 AI 助手的回答，聊天记录条目的 `ai` 改为和逐条转发一样（`forwarded` 为 true、没有 `reply_to`）；群里 @AI 助手带入的消息合计最多 2 万字；`GET /api/v1/apps/lookup` 里 AI 助手有了能做什么、不能做什么。字段没有变 |
| AI 助手 | http/ai.md | 提问撤回以后停止生成、不写回答，AI 对话和群里一样；提问或回答撤回以后，任务接口不再返回 `text` 和 `ai`；出错的结束帧也带 `reply_to`；群里带入的引用标明发送人和时间，应用和群机器人发的另外标明，引用算在合计 2 万字里；`POST /api/v1/ai/chat/regenerate` 太频繁时带 `Retry-After` 响应头。字段没有变 |
| AI 助手 | http/ai.md | `POST /api/v1/ai/summary` 已实现：写明每段的字数、分段期间的帧、发起以后来的和排队期间撤回的不算、已经离开的不能总结；没交给模型就结束的任务，结束帧里没有 `result`；带给模型的卡片加上字段；AI 助手的应用信息加上总结。字段没有变 |
| AI 助手 | http/ai.md | `POST /api/v1/ai/writing` 已实现：写明各字段的错误、回复建议带哪些消息；AI 助手的应用信息加上写作。字段没有变 |
| 文件 | http/files.md | 抽取的正文每页后面有换页符；有密码的文件 `text_status` 记为 `locked`；没转成 PDF 的 Office 文件记为 `failed`（以前停在 `none`）。都是服务端内部的状态，接口没有变 |
| AI 助手 | http/ai.md、http/monitor.md、http/search.md | 知识库索引的建法：文件放进文件库、换版本、进出回收站、彻底删除后跟着更新；新增队列 `ai.kb_index` 和索引 `im-kb`。接口没有变 |
| 文件库 | http/spaces.md、http/search.md | 目录项和详情开始返回 `kb_status`；每日对账也检查 AI 知识库的索引。字段没有变 |
| AI 助手 | http/ai.md | 后台的知识库统计和文件列表已实现，不含回收站里的文件；重建的开始时间含 `imctl search reindex`。字段没有变 |
| AI 助手 | http/ai.md、http/monitor.md | 后台重试失败文件和知识库全量重建已实现：写明从哪一步重试、没接 Elasticsearch 时返回 `unavailable`；新增任务类型 `ai_kb_rebuild`。字段没有变 |
| AI 助手 | http/ai.md | 知识库问答的问这个文件已实现：写明检索出错怎么告诉提问人、旧版本不能问；新增错误 `unavailable`。字段没有变 |
| AI 助手 | http/ai.md | 知识库问答写进 AI 对话、按知识库模式重新生成已实现：写明重发时返回什么；新增错误 `conflict`。字段没有变 |
| AI 助手 | http/ai.md、http/files.md | 知识库的切片和发给模型前的截短不再切断数字、号码、邮箱和地址；转换超时的文件可以重试；扩展名改对以后再抽取一次正文；AES-256 加密的 PDF 记为有密码；“保护工作簿”的 Excel 照常转换。字段没有变 |
| AI 助手 | http/ai.md、http/monitor.md | 后台知识库文件列表里个人空间、群空间的 `file_name` 为空；知识库回答里 `[1,2]`、`【1】` 等写法结束时统一改成 `[1][2]`；全量重建有进度；对账也核对知识库各文件的状态；知识库索引的 `doc_count` 按文件数算。字段没有变 |
| AI 助手 | http/ai.md | 写明公网脱敏认得出哪些写法。接口没有变 |
| AI 助手 | http/ai.md | 实现公网敏感词表的两个接口；写明看哪些内容、什么时候告诉用户。接口没有变 |
| AI 助手 | http/ai.md、http/monitor.md | 发往公网的请求接上脱敏和留存：新表 `ai_public_logs`（迁移 000068），保留期清理时一起删，`stats` 有了 `ai_logs_deleted`；写明先留存再发出。接口没有变 |
| AI 助手 | http/ai.md | 实现开启、关闭公网总开关；写明关闭时排队和还没有发出的重新选模型。接口没有变 |
| AI 助手 | http/ai.md、http/monitor.md | 公网脱敏认得出更多写法（旁边有别的数字、各种分组和分隔、0086、IPv6 的 `::1` 等），不同的邮箱用不同的占位符，模型换了括号的占位符也换得回来；敏感词不能只有零宽字符。字段没有变 |
| AI 助手 | http/ai.md、stub.md | `POST /api/v1/ai/forward` 的 `targets` 里会话、消息 ID 重复时返回 `duplicate`；补传的消息按发出的时间总结；写明摘要怎么分字数、什么时候不带知识库的问答。字段没有变 |
| AI 助手 | http/ai.md | 会话总结分段时不再平分时限，模型嫌太长时拆成两半；写明一个任务调用几次模型时怎么标来源。字段没有变 |
| 管理后台与审计；降级模式 | http/monitor.md、offline.md | 接口不变。写明定时任务按容器的 `TZ` 算、程序自带时区数据；启动时把时区写进日志，时区是 UTC、没有设 `IM_HTTPS_ADDR`（全部接口走明文 HTTP）时各警告一条；概览页显示待激活人数 |
| 即时通讯 · 服务端搜索 | http/search.md | 接口不变。新建的索引等分片能查了才放进搜索用的别名：第一次部署、每月的第一条消息前后，搜索不再有一小会儿报“搜索服务暂不可用” |
| AI 助手 | http/ai.md | 按有敏感词的内容写成的摘要、分段总结和回答也不发往公网；用户写的内容已经命中时不去公网模型那里排队；回复建议里本人的名字也看敏感词。接口没有变 |
| AI 助手 | http/ai.md、stub.md | 敏感词表全空时不能开启公网：`ai_public_confirm_required` 的 `missing` 增加 `sensitive_words`；公网开着时不能清空词表，`fields.custom` 为 `public_enabled`；写明 `custom` 必须出现；写清关闭公网时排队的和还没有连上的怎么重新选模型。接口桩一致 |
| AI 助手、运维监控 | http/ai.md、http/monitor.md | 写清脱敏认得出和认不出的分组；知识库回答里代码中的方括号不当编号；知识库先核对各文件的状态再对账，补完还差很多的才提示重建；只有知识库索引坏了时搜索状态照常返回。字段没有变 |
| AI 助手 | http/ai.md、stub.md | `Message.ai` 增加 `sensitive`、`from_kb`：写的时候内容里有敏感词、带着知识库内容的，以后都不自动发往公网，界面不用显示。群里提问、会话总结、回复建议也按这条规则；没有能用的内网模型时不带它们，照常回答，不再返回 `ai_sensitive_blocked` |
| AI 助手 | http/ai.md、stub.md | 接口不变。补传的消息：群里提问、回复建议按发出的先后取最近几条，会话总结先排好再分段。会话总结：首选一时出错时后面各段仍先用它；只在还有备选时才提前不等首个片段，也不算提供方的失败；段数多时每段的时限和字数按段数分；只有一段时停止或中断，`msg_count` 是实际带上的条数 |
| AI 助手、运维监控 | http/ai.md | 接口不变。脱敏：旁边的工号、邮编、日期不再和分组写的手机号、银行卡号的第一组凑成身份证号；域名里“.”和“。”混着写的邮箱也认；共享路径换回来时不再少一个反斜杠。写明同一个值有几种写法时，都换成第一次出现的那种。知识库回答里一行中间没有结束的代码块记号不当成代码块，后面的编号照常算出处。知识库索引出错时，消息、文件、公告照常对账 |
| AI 助手 | http/ai.md | 实现用量统计；写明请求次数怎么算、没有主部门的归到哪里、翻页固定在第一页的时刻和错误的字段说明。接口没有变 |
| AI 助手 | http/ai.md、http/monitor.md | 实现用量导出，写明文件名和列。保留期清理时一起删调用记录，`stats` 有了 `ai_usage_deleted`。接口没有变 |
| AI 助手、管理后台与审计 | http/ai.md、http/monitor.md | 实现模型服务指标和三条 AI 告警；写明首字延迟、失败率按哪些调用算，`ai_providers_down` 到成功一次才算恢复。接口没有变 |
| AI 助手、管理后台与审计 | http/ai.md、http/monitor.md、stub.md | 公网提供方密钥解不开的不算请求次数；模型名分大小写；删掉的提供方写成“已删除的提供方（ID）”；桩的用量导出按真服务出列和文件名。`ai_providers_down`：只对部分部门开放的公网模型不算还能用，关掉公网就恢复，刚启动时保持原样。接口没有变 |
| 客户端版本与下载 | http/client.md | 接口不变。发布清单和下载页的示例补上开放接口描述和示例压缩包（`open/examples/` 打成一个 zip） |
| AI 助手、管理后台与审计 | http/ai.md、http/monitor.md、stub.md | 接口不变。没有能用的内网模型时，正文里有敏感词的 AI 回答和有标记的一样不带，照常回答；换回内网模型时更早的内容从另存的摘要接上。`ai_providers_down` 的条件写准：没有配内网模型的，公网首选和备选坏了一家不告警，`GET /api/v1/admin/alert-rules` 的 `condition` 跟着改。接口桩的群里提问、回复建议按发出的先后取最近几条 |
| AI 助手 | http/ai.md | 写明只有对话助手和知识库问答能由提问的人选模型，后台编辑会话总结、写作辅助时不显示“用户可选的模型”；接口没有变化 |
| AI 助手、管理后台与审计 | http/ai.md、http/monitor.md | 接口不变。脱敏：两张 4 位一组的卡号中间隔着四位数的、8 加 8 位的卡号前面有 8 位日期或工号的，不再剩下后面一截；域名是 IP 的邮箱后面跟着“。”和英文时，英文不再并进去；补写一种认不出来的。`ai_providers_down` 的恢复条件写准：没有配内网模型、公网只开放给部分部门的，这些部门能用的恢复一个就算 |
| 公告、文件库与预览 | http/files.md | 接口不变。Office 转换改用自己构建的镜像 `deploy/gotenberg`：宋体、仿宋、楷体类的字体换成思源宋体，黑体、雅黑、等线类的换成思源黑体 |
| AI 助手 | http/ai.md、stub.md | `GET /api/v1/ai/tasks/{task_id}` 和 `.../stop` 的响应增加 `space_ids`：在 AI 对话里问文件库时指定的空间，没答成的也有，供重新生成时沿用。`[]` 是没有指定（全部有权限的空间），不出现是不知道或不是在对话里问文件库 |
| AI 助手 | http/ai.md、stub.md | `PUT /api/v1/admin/ai/routes/{feature}` 的 `selectable_models` 里和首选相同的原来会去掉，现在照样保存、照样返回；列给用户的不变，仍然只列一次。临时把首选换成用户可选的模型，换回来以后还在 |
| 组织架构 | http/admin.md | 人员对象、新建和修改人员增加可选的 `office`（办公室，最多 64 字）；导入模板的「人员」表最后加一列选填的“办公室”，以前下载的模板没有这一列也能导入 |
| 即时通讯 | messages.md、http/convs.md、http/org.md | 接口不变。被引用的消息撤回后，引用里的 `summary` 为空，原来只写了没有做到，现在推送、补拉、历史、按 ID 取、`last_msg`、搜索结果都清掉；过了保留期删掉的也一样；写明客户端收到 `recall` 时把本机引用的摘要也清掉。`GET /api/v1/convs/common-groups` 写明 `user_id` 可以传本人，返回本人在的全部群，含从列表移除的；“我的群组”从 `sync.convs` 和它一起取 |
| AI 助手 | http/ai.md | 接口不变。写明敏感词按原样保存和匹配，管理后台保存前去掉词两头的引号；增加一条待确认 |
| AI 助手 | http/ai.md | 接口不变。写明 AI 设置立即生效、调低每日上限时今天就起作用，以及同时修改、没有收到结果时管理后台怎么处理 |
| AI 助手 | http/ai.md | `GET /api/v1/admin/ai/kb/stats` 增加 `available`（服务端有没有接 Elasticsearch）和 `rebuild_status`（最近一次全量重建的结果）；`GET /api/v1/admin/ai/metrics` 的 `providers[]` 增加 `failing`（连续失败以后还没有成功过，`status` 变回 `ok` 时仍为 true）；用量导出的部门写成“信息技术部/运维组” |
| 即时通讯 | ws.md | 接口不变。`msg_remind`：桌面端和浏览器端照样弹出，响不响改为看本人的提示音开关和免打扰时段，原来写的是桌面端一定响铃 |
| 即时通讯 | http/convs.md | 接口不变。部门群已实现：服务端按组织数据自动建群、加减成员、改名和设群管理员，已有的部门在升级后第一次启动时补建。写明事件的顺序和谁收得到、没有人的部门删除后不写 `group_dissolved`；增加一条待确认 |
| 账号、组织与登录；管理后台与审计 | http/org.md、http/admin.md | 接口不变。部门对象的 `group_conv_id` 已接上，本人所在的部门群有变化时通讯录同步也返回全量；后台改人员、部门、部门管理员和导入以后部门群跟着调整，批量操作做完再调整 |
| 降级模式；即时通讯；账号、组织与登录 | offline.md、http/convs.md、http/org.md、http/admin.md | 接口不变。`p2p.peers` 的范围改为看得到的人和同在**普通群**的人，只同在部门群的不算，免得被隐藏的人的内网地址发给全单位；写明部门群开着全员禁言而没有群管理员时怎么办。各加一条待确认 |
| 即时通讯 | messages.md | 引用增加 `expired`：被引用的消息过了保留期、已经删掉时为 `true`，这时 `summary` 仍为空，客户端显示“原消息已过保留期”，不再显示成“该消息已撤回”。只由服务端填 |
| 即时通讯 | ws.md、stub.md | `auth` 响应增加可选的 `recall_window`（撤回时限，秒），新增 `event.push` 的 `msg_settings`：管理员改了撤回时限时推给全部在线终端。客户端按它算撤回的剩余时间，不再写死 2 分钟；接口桩的撤回时限改为读后台设置 |
| 工作台、客户端版本与下载 | http/workbench.md、http/client.md | 接口不变。真实服务端上工作台的 AI 助手原来固定为不可用，现在和 `GET /api/v1/ai/status` 一致；发布清单里最低版本高于最新版本时 im-server 拒绝启动。各文档的「状态」按现在的实现改过，写明部门群还没有做 |
| 降级模式 · 证书、地址表与补传、管理后台与审计 | offline.md、http/audit.md | 接口不变。写明服务 CA、设备 CA 到期前后会怎样、换了以后各端要不要动，恢复数据库以后锚点文件怎么处理、备份时的先后；怎么更换、怎么接续仍是待确认 |
| 即时通讯 · 服务端搜索 | http/search.md | 接口不变。新建的索引等到主分片能查才放进搜索用的别名，不只等到 `yellow`；重建切换时正好有新月份的第一条消息，下一次重建不再丢掉旧月份的索引 |
| 管理后台 · 运行监控 | http/monitor.md | 接口不变。停 im-worker 时，对账在等建索引队列、重建在等 Elasticsearch 恢复的，不再等下去（对账原来最多要等 20 分钟）：任务退回队列，运行记录还是 `running`，下次启动后从头再执行 |
| 即时通讯 | messages.md | 接口不变。写明 system 事件的 `user_ids` 很多时怎么显示：不超过 10 人全部列出，更多时只列前 3 个和总人数；查不到姓名的不连写“某同事” |
| 文件 | http/files.md | 接口不变。Redis 不可用时，同一终端对同一文件 10 分钟内的下载、预览改在 im-server 的内存里合并，不再每个 `Range` 请求都记一条操作日志 |
| 即时通讯 · 服务端搜索 | http/search.md | 接口不变。Elasticsearch 返回 401（刚启动，或者口令配错）时，搜索返回 503 `unavailable`、会话内搜索退回 MySQL，原来返回 500；建索引的任务留着，不进死信。另写明 Elasticsearch 的 CPU 不够时会怎样 |
| 全部接口 | http/apps.md | 接口不变。客户端没等到响应就断开、因此没做成的请求（刷新页面、取消上传、下载到一半取消），访问日志和开放接口的调用记录里状态记 499，不再记成 500，也不记错误日志。原来就回 400 的（传到一半断开的 JSON 和开放接口上传的文件）不变 |
| 管理后台 · 人员与部门、通讯录可见性 | http/admin.md | 部门对象的 `admins`、可见性规则的 `hidden_users` 和 `visible_users` 每人加上 `dept_name`（主部门名称）、`title`（在主部门的职务），没有时是空字符串；原有字段不变 |
| 管理后台 · 运行监控、操作日志 | http/monitor.md、http/audit.md | 接口不变，只改文字。告警规则的条件改成中文说法，不写字段名和英文状态，条件对应的字段另列在规则表下面；“死信”在界面和操作日志里统一叫“失败的后台任务”；“主节点”叫“主机”；恢复说明改成复制弹窗上方的命令；操作日志摘要里的姓名、部门前后不再有空格，只影响以后写入的 |
| 实时通信 · 连接，管理后台 · 人员、终端 | ws.md、http/admin.md | 接口不变。建连和下线同时发生时，新连接登记以后再核对一次登录，已经下线的回错误并断开；对登录已失效、长连接还在的终端再次强制下线返回 204，对已禁用的账号再次禁用时断开他还连着的终端 |
| 实时通信 · 连接、同步，即时通讯 · 历史 | ws.md、http/convs.md、stub.md | 字段不变。`sync.msgs` 和历史消息一页编码后最多约 1 MB，条数可能不到 `limit`，以 `has_more` 为准；`sync.msgs`、`sync.convs` 按人限频，超出返回 `rate_limited`；每条连接排着的帧超过 16 MB 也以 1011 断开；被下线、被替换的连接丢掉还没写出的帧，收到的请求不再处理，最多 5 秒断开 |
| 通讯录 · 头像，文件 · 在线预览 | http/org.md、http/files.md | 接口不变。上传的 JPEG 头像只留主图，附加的图的标记去掉，不重新编码；写明客户端显示 JPEG 原图时只用主图 |
| 即时通讯 · 转发、历史，实时通信 · 同步，AI 助手 | messages.md、ws.md、http/convs.md、http/ai.md、stub.md | 字段不变。会话的 `last_msg` 只带摘要（文字前 200 字，聊天记录、卡片、链接只有标题，没有引用），不能当作消息存下来。合并成的一条超过 256 KB、逐条转发合计超过 1 MB 时返回 `invalid_request`，`fields.msg_ids` 为 `too_large`。按 ID 取消息也按约 1 MB 截断，`has_more` 可能为 true，要用剩下的 ID 接着取。历史消息每人每分钟 600 次，超出返回 `rate_limited`。AI 一次最多生成 30000 字 |
| 全部接口 | README.md | 接口不变。JSON 响应从开始发送算起要在 1 分钟内收完，否则断开；下载、导出和 WebSocket 不受影响 |
| 全部接口、文件 · 下载 | http/files.md | 接口不变。HTTP/2 连接上有内容要发、对方超过 1 分钟一个字节都不收时断开整条连接，下载按 `Range` 续传 |
| 全部接口 | README.md | 服务端换到 Go 1.27.5。请求头最多 500 个，超过返回 431（以前只限总大小）；带冒号又没有加方括号的主机名（例如 `http://::1/`、`http://a:1:2/`）不再当成合法地址。其余不变，HTTP/2 上的响应仍然轮流发 |
| 公告与文件库 · 文件库，即时通讯 · 群管理，运行监控 | http/spaces.md、http/convs.md、http/monitor.md | 字段不变。文件库的写接口、改群的接口每人同时最多 6 个，超过返回 429 `rate_limited`。`/readyz` 查 MySQL 用单独的一条连接 |
| 即时通讯 · 转发、建群、会话对象 | http/convs.md、ws.md、offline.md | 字段不变。转发的内容合计每人每分钟 10 MB、逐条转发的文件和图片每人每分钟 300 个（最多攒到 900 个；发到几个会话就算几份；`msg.send`、`sync.offline` 用已经发过的文件也算在里面）、建群每人每分钟 20 次，超过返回 `rate_limited`；选中的聊天记录明显放不下时不取内容就返回 `too_large`；改群公告以后，会话的 `last_msg` 不再带公告全文 |
| 搜索 · 消息搜索 | http/search.md | 字段不变。会话内搜索退回 MySQL 时：每人同时 1 次、合计 4 次，等 2 秒轮不到返回 `rate_limited`；5 秒没扫完返回 `search_too_broad`。退回 MySQL 时的游标在搜索服务恢复以后返回 `invalid_request`，要从首页重新搜 |
| 即时通讯 · 历史，开放平台，降级模式，接口桩 | http/convs.md、open.md、offline.md、stub.md | 接口不变。补上按 ID 取消息时 `has_more` 的说明；降级消息的 `mentions` 不重复，只有群聊能带 |
| 公告与文件库 · 文件库 | http/spaces.md | 接口不变。写接口合计每人每分钟 600 次，移动、删除、恢复文件夹合计每人每分钟 30 次，超过返回 `rate_limited` |
| 搜索 · 索引写入 | http/search.md、http/ai.md | 接口不变。写明建索引的任务合并、分段的办法，和写不完时怎么重试 |
| 搜索 · 建索引、管理后台 · 运行概览 | http/search.md、http/monitor.md | 接口不变。补文件正文的任务排队以后文件又改过的跳过，由后来的任务补；做不完重新排队的任务带着最早那次的时间，`lag_seconds`、`oldest_seconds` 按它算 |
| AI · 知识库、管理后台 · 对账 | http/ai.md、http/monitor.md | 接口不变。从回收站恢复大目录时把里面的子目录移走，里面的文件照样进知识库；对账开始前也等 im-worker 正在处理的任务 |
| 降级模式 · 补传 | offline.md、ws.md、stub.md | `sync.offline` 新入库的消息按签名里的发送者限频：持续每秒 20 条，突发 1000 条，超出时整帧返回 `rate_limited` 和 `retry_after`。客户端按 `retry_after` 等，不计入失败次数；`details.sender_id` 是超出的那个发送者，别人的消息先交，不用等他 |
| 搜索 · 建索引、管理后台 · 运行概览 | http/search.md、http/monitor.md | 接口不变。文件的正文改在单独的队列 `im.search.index_text` 里写，积压时不耽误新消息、新公告和文件名；文件改名、移动后，正文要等重新写进索引才搜得到。`lag_seconds` 算上这个队列 |
| 文件 · 缩略图 | http/files.md | 接口不变。扫描超过 100 次的渐进式 JPEG、20 秒还没解码完的图记为 `failed`，不重试；WebP 的像素上限按每一帧自己写的宽高算 |
| 降级模式 · 补传 | offline.md、stub.md | `sync.offline` 的 `reason` 增加 `id_conflict`：消息 ID 已被别人的消息或别的会话的消息占用，不再当作 `exists`。客户端要保留原文，自己发的换一个消息 ID 重签再补传。接口桩一致 |
| 降级模式 · 补传 | offline.md | 字段不变。发送者已经离开会话的，只收仍在会话里的成员代交的，本人提交返回 `not_member`；补传的文件一律用签名里的文件名（搜索、下载也是），文件名是文件策略不允许的类型时返回 `file_mismatch`。接口桩一致 |
| 降级模式 · 吊销列表，开放平台 · 群机器人，文件库 · 登记文件，接口桩 | offline.md、ws.md、hooks.md、http/apps.md、http/spaces.md、stub.md | 吊销列表（`GET /api/v1/ca/crl`、`ca_crl`）的每一项只剩 `serial`，去掉 `user_id`、`device_id`、`revoked_at`、`reason`，终端只按序列号判断。存进文件库时没给名称的，先从原名里去掉改变文字方向的字符。接口桩的应用上传、补传按文件名规则检查。写明机器人推送地址不随添加人失效。待确认：添加人离开要不要提醒（apps.md）、看不见的消息要不要拒绝（ws.md） |
| 文件 · 预览转换与正文抽取，管理后台 · 运行监控 | http/files.md | 接口不变。同一个人短时间内传得多时，超出的抽取、转换任务进新的慢队列 `file.text_slow`（正文抽取（大批））、`file.preview_slow`（文件预览转换（大批）），`queues` 里多出这两条；抽取 PDF 的子进程占用内存太多时退出，时限由 30 秒改为 10 秒 |
| AI · 公网敏感词、知识库问答 | http/ai.md | 接口不变。敏感词的两个汉字之间隔着空格、换行、`·`、`-` 等不超过 4 个时也算命中。知识库问答的提示词要求模型不写网址和链接；写明 AI 写的内容里外部地址不能点 |
| 账号与登录，管理后台 · 远程擦除、重置密码，文件 · 下载票据 | http/auth.md、http/admin.md、http/files.md、stub.md | 字段不变。带着已被远程擦除的设备 ID 登录仍返回 `device_wiped`，但只有这台终端所属的账号登录才把进度改为已送达；登录失败的日志加 `device_id`。重置密码、再次下达擦除时，登录已失效、长连接还在的终端也断开。下载票据在签发时的那次登录结束或账号停用后作废（`download_ticket_invalid`） |
| 账号与登录 · 刷新令牌与建连，管理后台 · 远程擦除 | http/auth.md、http/admin.md、ws.md、stub.md | 字段不变。刷新令牌、WebSocket `auth` 时，令牌是被擦除的那台终端的才返回 `device_wiped`、把擦除进度改为已送达；只有设备 ID 对得上的返回 `unauthorized` |
| 即时通讯 · 会话对象 | http/convs.md | 已退出、被移出、群已解散的群聊，会话对象里的 `name` 是离开时的群名，`owner_id`、`mute_all` 不出现，`member_count` 为 0 |
| 文件 · 预览转换 | http/files.md | 接口不变。同一个人 20 分钟里 Office 转换用时合计超过 5 分钟以后，还没转的进慢队列 |
| 文件 · 正文抽取，AI · 公网敏感词 | http/files.md、http/ai.md | 接口不变。PDF 解析超时的在慢队列里再试一次，给 30 秒；部首编码的字换成正常汉字再存，判断敏感词时也算一样；群消息材料里每行开头的竖线不算进汉字之间的间隔 |
| 即时通讯 · 会话对象 | http/convs.md、messages.md | 已退出、被移出、群已解散的群聊，会话对象里的 `name` 是离开时的群名，`owner_id`、`mute_all` 不出现，`member_count` 为 0；转发已离开的群的消息时，聊天记录标题用离开时的群名 |
| 文件 · 文件名规则 | http/files.md、http/spaces.md、offline.md、stub.md | 文件名、目录名不能含改变文字方向的字符（U+061C、U+200E、U+200F、U+202A–U+202E、U+2066–U+2069），上传、重命名、应用上传返回 `invalid_char`，补传判为 `invalid_content`；U+200D（表情用）不受影响 |
| 管理后台 · 人员，统一认证 · OIDC | http/admin.md、sso.md、stub.md | `GET /api/v1/admin/user-search` 的 `q` 最多 100 字，超过返回 `invalid_request`（`fields.q` 为 `too_long`）。请求行和请求头合起来最多 96 KB，超过返回 431；HTTP/2 上单独一个地址或请求头就超过的，直接断开这条连接，没有响应 |
| 开放平台与统一认证 · 单点退出，管理后台 · 运行监控 | sso.md | 接口不变。退出通知一次请求最多等 5 秒、一条通知最多 30 秒；CAS 的对方返回 5xx 时不再发其余票据，等重试；每个系统最多记 20 张票据；按应用分成 4 条队列，`queues` 里多出 `sso.logout_2` 到 `sso.logout_4` |
| 即时通讯 · 消息收发 | ws.md | 待确认加一条：普通成员一条消息最多 @ 多少人（建议 20，等负责人定），现在不限 |
| 文件 · 缩略图与正文抽取，开放平台 · 应用管理，管理后台 · 运行监控 | http/files.md、http/apps.md、offline.md | 接口不变。有分量重复扫描的普通 JPEG、各次扫描的分量数合计 × 像素太多的渐进式 JPEG、帧和画布大小不同的带透明 WebP 的缩略图记为 `failed`；同一个人 10 分钟里超过 60 张的缩略图进新的慢队列 `file.thumbnail_slow`（缩略图（大批）），`queues` 里多出这一条；应用图标扫描超过 100 次返回 `invalid_image`；名称是文本、内容是 PDF 或 Office 文件的，不再按文本抽取；占内存多的图一次只解一张，快队列里没有轮到的转到慢队列；im-worker 加内存软上限 `IM_WORKER_MEMORY_MB`，默认 4096 |
| 收藏表情，即时通讯 · 消息内容，公告 · 正文 | http/stickers.md、messages.md、http/notices.md、stub.md | 表情图片的宽、高最大 2048 像素，加收藏、发送时超过返回 `invalid_request`（`too_large_dimensions`）；表情消息的 `width`、`height` 由服务端按图片改写。公告正文里一张表格算上跨列、跨行后超过 100 列的，去掉这张表的全部跨列、跨行 |
| 降级模式 · 补传 | offline.md、http/files.md | 字段不变。补传的文件改成签名里的名称以后，按新的扩展名补排缩略图、预览转换和正文抽取；图片消息上传时和签名里的文件名都要是图片，接口桩改成一致 |
| 文件上传、加密存储与下载，公告与文件库 · 文件库，账号、组织与登录，即时通讯 · 会话 | http/files.md、http/spaces.md、http/auth.md、http/convs.md | 只改说明，接口和字段不变：去掉“等其他交付项接上”这类过时的话；公告附件按能不能看公告判断；部门空间在第一次用到时建立 |
| 降级模式 · 签名格式 | offline.md、stub.md | 签名原文的 `content.quote` 加可选的 `sender_id`（`v` 仍是 1），客户端一律要带，补传时和查到的消息不是同一个发送者就去掉引用。写明 `cert_serial` 最长 32、`mime` 最长 127 个字符、`quote.msg_id` 是 UUIDv7；原文用紧凑写法，直连接收方不收超过 2 倍长的；`rate_limited` 没有给 `retry_after` 时等 1 秒 |
| 即时通讯 · 消息内容 | messages.md | 接口不变。写明 AI 写的内容里只有本服务器的文件库和公告地址能点（和 http/ai.md 一致） |
| 搜索 · 消息 | http/search.md | 字段不变。结果里的 `message` 除文字外只带摘要（聊天记录、卡片、链接只有标题，Markdown 只有前 200 字，没有引用），不能当作消息存下来；接口桩一样 |
| 搜索 · 建索引 | http/search.md | 接口不变。批量写入按编码后的大小分批，太大时拆开重写，一份写不进去不影响其他的；正文里的控制字符换成空格再写 |
| 文件上传、加密存储与下载，即时通讯 · 会话，公告与文件库 · 公告，开放平台 · 群机器人 | http/stickers.md、http/files.md、http/convs.md、http/ai.md、http/notices.md、http/apps.md | 字段不变。改收藏表情、创建和取消上传、改会话（加上建群、转发、提醒未读、会话设置和 AI 对话）、公告的写接口、管理群机器人，每人同时各最多 6 个，超过返回 429 `rate_limited` |
| 即时通讯 · 服务端搜索 | http/search.md | 字段不变。按字数截的命中片段（退回 MySQL、没有高亮时），前面、后面截掉了的加“…”，片段比 100 字最多长 2 个字；Elasticsearch 给的不变。接口桩一致 |
| 降级模式 · 补传 | offline.md | 接口不变。被引用的先交，引用了同一批里某条消息的放到下一批（一串引用最多这样分 10 层）；被引用的那条编号被占用时先换编号、改引用；要等别人先交被引用的那条时，连着的时候最多等 30 秒（断开过的重新连上后至少再等 10 秒），不等正在传的文件 |
| AI 助手 · 知识库索引 | http/ai.md | 接口不变。移动目录时，里面上次没进知识库（`failed`）的文件也再试一次：上级目录刚恢复、有文件等着重试时移走子目录，不用再等第二天的对账 |
| 管理后台与审计 · 管理后台接口（终端管控），账号与登录 | http/admin.md、http/auth.md、stub.md | `GET /api/v1/admin/devices` 的 `status` 加 `logged_out`：列出登录已经失效、上面可能还有本地数据的桌面端和手机端（被挤下线、改密码、停用、强制下线、过期），远程擦除送达了的除外，按最近在线从新到旧，可以下达远程擦除；`online`、`all` 不变。带着已被远程擦除的设备 ID 登录时，停用的账号也返回 `device_wiped`，原来是 `account_disabled` |
| 账号与登录，即时通讯 · 网关，管理后台与审计 · 终端管控 | http/auth.md、ws.md、http/admin.md、http/audit.md、sso.md、offline.md、stub.md | 登录加可选的 `device.other_ids`，刷新令牌加可选的 `other_device_ids`（最多 20 个）：上报本机存着的别的账号的设备 ID，其中有已下达远程擦除的，返回 `device_wiped`；进度仍只在它自己的账号来时改为 `delivered`，别的账号来的写一条操作日志 `auth.device_wiped`，那个账号在这台终端上的会话同时吊销。`auth` 帧加可选的 `device_name`，更新终端列表里的名称 |
| 账号与登录，管理后台与审计 · 终端管控（桌面端） | http/auth.md、http/admin.md | 接口不变。桌面端按账号各存一份设备 ID，登录、刷新时把别的账号的也报上来，登录和建连时报计算机名；远程擦除先删数据、删干净了才删设备 ID，没删干净时如实提示，再登录或重新打开程序时先接着删；断网时退出登录、联网后得到 `device_wiped` 的也照样擦除 |
| AI 助手 · 公网模型通道与管控，开放平台，公告（界面） | http/ai.md、stub.md | 接口不变。截短要发给模型的内容、切知识库片段时，脱敏认得出来的号码都不从中间切断，中间隔着破折号、全角横线、零宽字符或 3 个空格的也一样（用空格或横线连成一排的 4 位一组、8 加 8 位的卡号除外）；9558 开头、4 位一组的卡号前面紧挨 6 位数和日期时也整个换掉，认不出来的写法补一种。会话总结时首选马上出错、备选排过队的，等备选不再只等一半时限。接口桩和真实服务不同的地方补一条：被拒绝的开放接口请求不计频率 |
