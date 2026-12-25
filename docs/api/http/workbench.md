# 工作台接口（/api/v1/workbench）

**状态**：已实现（`server/internal/workbench`，见「实现说明」）；接口桩的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「工作台 · 工作台应用列表与免密打开」，使用方 C 的「工作台 · 工作台页」、B 的「工作台 · 工作台页」；登录码的消费由 A 的「开放平台与统一认证 · OIDC 身份提供」「CAS、单点退出与签名密钥」实现（[../sso.md](../sso.md)）。

- 依据：技术设计「工作台应用入口」「统一认证」「应用与凭证」「数据模型」（apps、sso\_sessions；一次性码存 Redis），需求「开放平台与第三方对接 · 工作台应用」「统一认证」，原型 Workbench、MobileWorkbench、AdminDirSync（“从工作台免密打开”开关）、AdminApps（停用应用后工作台入口隐藏）。
- 结构定义在 `server/internal/protocol/workbench.go`。
- 工作台页上的其他数据不在本文：公告栏见 [notices.md](notices.md)；文件库卡片和最近文件见 [spaces.md](spaces.md)；“问文件库”见 [ai.md](ai.md)；问候语里的姓名和部门见 [auth.md](auth.md)、[org.md](org.md)。
- 接入系统的登记（首页地址、图标、可登录的部门和人员、停用）和“从工作台免密打开”开关见 [apps.md](apps.md)。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 写操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/workbench/apps` | 工作台“我的应用” | 已登录用户 | 否 |
| `POST /api/v1/workbench/apps/{app_id}/login-code` | 换取打开接入系统用的一次性登录码 | 有权登录该系统的用户 | 是，`workbench.login_code` |

- `/api/v1/workbench` 是在技术设计「REST 接口分组」之外新增的一组。
- 降级模式下工作台的接入系统不可用（统一认证不提供单点登录）。

## GET /api/v1/workbench/apps

工作台“我的应用”。只返回两类：

| `kind` | 内容 | 顺序 |
| --- | --- | --- |
| `builtin` | 本系统 V1 自带的功能：公告（`notices`）、文件库（`spaces`）、AI 助手（`ai`） | 固定按这个顺序，排在最前 |
| `sso` | 当前用户有权登录的、已接入统一认证并放到工作台的系统 | 按登记先后 |

- 审批、考勤、运维工单、项目工单、待办是 V2 功能，不返回；客户端也不画它们的入口。
- 接入系统同时满足下面全部条件才返回，否则不出现在列表里：
  - 应用处于启用状态（停用后对所有人隐藏，原型 AdminApps）；
  - 应用类型含单点登录，且被授予 `sso:login`；
  - 登记了工作台首页地址；
  - 当前用户在该系统的可登录范围（部门、人员）内：选部门时含下级部门，一人在多个部门时任一部门在范围内即可（[apps.md](apps.md)）。
- 手机端是否显示接入系统见「待确认」2，先不做：B 只显示 `builtin` 项。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 应用，见下表 |
| `passwordless_enabled` | boolean | “从工作台免密打开”是否开启（[apps.md](apps.md) 的统一认证设置）；为 false 时客户端直接打开 `home_url`，由接入系统跳到统一登录页输密码 |

每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | `builtin` 或 `sso` |
| `key` | string | 只有 `builtin` 有：`notices`、`spaces`、`ai`；客户端据此打开对应页面、用内置图标 |
| `app_id` | number | 只有 `sso` 有：应用 ID（apps.id，不是 OIDC 的 client\_id） |
| `name` | string | 名称，如“公告”“文件库”“AI 助手”“单点登录测试系统” |
| `desc` | string | 一句话说明，如“单位和部门公告”“部门和群的文件空间”；接入系统可缺省 |
| `icon_url` | string | 只有 `sso` 有：图标地址，本服务器上的路径，不带令牌就能加载（可直接放进 `img`），由 [apps.md](apps.md) 提供，示例里的路径只是示意；缺省时客户端显示名称首字 |
| `home_url` | string | 只有 `sso` 有：接入系统首页 |
| `available` | boolean | 当前能否使用；AI 助手和 `GET /api/v1/ai/status` 的 `available` 一样（见 [ai.md](ai.md)）：没有配置模型、没有对本人所在部门开放、模型服务都不可用、本人今天的额度用完时为 false |
| `unavailable_msg` | string | `available` 为 false 时显示的说明，AI 助手的和 `GET /api/v1/ai/status` 的 `msg` 一样 |
| `badge` | number | 角标数字，缺省为 0；V1 只有公告有，等于我的未读公告数 |

```json
{
  "items": [
    {"kind": "builtin", "key": "notices", "name": "公告", "desc": "单位和部门公告", "available": true, "badge": 1},
    {"kind": "builtin", "key": "spaces", "name": "文件库", "desc": "部门和群的文件空间", "available": true},
    {"kind": "builtin", "key": "ai", "name": "AI 助手", "desc": "问答、写作和文件库问答", "available": true},
    {"kind": "sso", "app_id": 5, "name": "单点登录测试系统", "icon_url": "/api/v1/apps/5/icon", "home_url": "https://sso-test.unit.local/", "available": true}
  ],
  "passwordless_enabled": true
}
```

## POST /api/v1/workbench/apps/{app_id}/login-code

换取一次性登录码。客户端拿到后立即打开 `open_url`，不保存。

- 无请求体。
- 每次点开都重新换取；登录码只能用一次。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `code` | string | 一次性登录码 |
| `open_url` | string | 客户端要打开的地址：`https://<服务器>/sso/workbench?code=<code>&app_id=<app_id>`；客户端原样打开，不自己拼 |
| `expires_in` | number | 剩余有效时间，秒（60） |

```json
{"code": "wl_3q2Zk8…", "open_url": "https://im.local/sso/workbench?code=wl_3q2Zk8…&app_id=5", "expires_in": 60}
```

错误：

| code | HTTP | 含义 | 客户端处理 |
| --- | --- | --- | --- |
| `feature_disabled` | 403 | “从工作台免密打开”已关闭，不再签发登录码 | 直接打开 `home_url`，用户在统一登录页输密码 |
| `not_found` | 404 | 系统不存在、已停用、不在工作台上，或当前用户无权登录（不区分原因） | 提示“无法打开这个系统”，并刷新应用列表 |
| `rate_limited` | 429 | 换取过于频繁 | 稍后再试 |

## 免密打开的流程

| 步骤 | 谁 | 做什么 |
| --- | --- | --- |
| 1 | 客户端 | `GET /api/v1/workbench/apps`；`passwordless_enabled` 为 true |
| 2 | 客户端 | 用户点开接入系统，调用 `POST .../login-code`，得到 `open_url` |
| 3 | 客户端 | 打开 `open_url`：桌面端用系统默认浏览器打开；浏览器端在新标签页打开；手机端 V1 先不做 |
| 4 | 服务端（sso 模块） | `GET /sso/workbench` 校验并作废登录码，在这个浏览器里建立单点登录会话（设置单点登录 Cookie），再 302 跳到该系统的 `home_url` |
| 5 | 接入系统 | 发现用户未登录，按 OIDC（`/oauth2/authorize`）或 CAS（`/cas/login`）跳到本系统；单点登录会话已存在，本系统直接签发授权码或票据并跳回，用户不用输密码 |

- 浏览器端（`web`）登录聊天时已经同时建立了这个浏览器的单点登录会话（[../sso.md](../sso.md#建立)「单点登录会话 · 建立」），在同一浏览器里打开接入系统本来就免密；从工作台点开仍按上面的流程换登录码，单点登录会话过期后照样免密。退出聊天时结束这个浏览器的单点登录会话。
- 关闭“从工作台免密打开”后：列表照常返回接入系统，`passwordless_enabled` 为 false；客户端直接打开 `home_url`，第 5 步时浏览器里没有有效的单点登录会话的用户要在统一登录页输入工号和密码。
- 登录码失效、已用过、与 `app_id` 或来源 IP 不符，签发它的终端已经退出或被下线，或用户已停用、已不在可登录范围时，第 4 步不建立会话，也不另显示错误页，直接跳到 `home_url`，再由接入系统带到统一登录页；应用已停用时跳到统一登录页，提示该系统已停用单点登录。以 [../sso.md](../sso.md#get-ssoworkbench)「GET /sso/workbench」为准。

## 一次性登录码

| 项目 | 规则 |
| --- | --- |
| 格式 | 以 `wl_` 开头的随机串，至少 128 位随机数，base64url 编码；客户端不解析 |
| 存放 | Redis，键为登录码的 SHA-256；值为用户 ID、应用 ID、设备 ID、签发时的来源 IP |
| 有效期 | 60 秒 |
| 次数 | 只能用一次：第 4 步取用即删除（原子的取出并删除），重放一律失败 |
| 绑定 | 绑定用户、应用和签发它的终端；`open_url` 里的 `app_id` 与登录码不符时作废并拒绝，终端退出或被下线后登录码也失效 |
| 来源 IP | 第 4 步的来源 IP 须与签发时一致（同一台电脑上的客户端和浏览器），否则拒绝（待确认 1） |
| 日志 | 登录码和含登录码的地址不写进访问日志和服务日志（与浏览器下载票据一样屏蔽）；签发写操作日志 `workbench.login_code`，消费的结果按单点登录写操作日志（[../sso.md](../sso.md)） |
| 防泄露 | 第 4 步的 302 响应带 `Referrer-Policy: no-referrer` 和 `Cache-Control: no-store`，避免登录码经 Referer 或缓存泄露 |
| 签发条件 | 每次签发都重新检查：开关开启、应用启用且在工作台上、用户在可登录范围内 |

## 与统一认证的约定

`/sso/workbench` 属于 sso 模块，写在 [../sso.md](../sso.md)。本文要求它：

1. 方法 `GET`，查询参数 `code`、`app_id`，不需要 `Authorization` 头（由浏览器直接打开）。
2. 校验登录码：存在、没过期、没用过、`app_id` 一致、来源 IP 一致；取用后立即从 Redis 删除。
3. 再次检查：用户未停用、签发登录码的终端还登录着、应用启用且类型含单点登录、用户在可登录范围内、开关开启；任何一项不满足都不建立会话。
4. 建立单点登录会话（sso\_sessions），设置与统一登录页登录相同的单点登录 Cookie（HttpOnly、Secure、SameSite=Lax），有效期和空闲超时按统一认证设置。
5. 302 跳到该应用登记的工作台首页地址（只跳这个登记过的地址，不接受参数里的跳转地址）。
6. 浏览器里已有单点登录会话（Cookie `im_sso`，可能是浏览器端登录聊天时建立的）时，同一账号沿用、另一个账号先单点退出再建立，规则见 [../sso.md](../sso.md#建立)「单点登录会话 · 建立」。
7. 写一条单点登录操作日志：谁、哪个系统、时间、IP、结果、方式为“工作台免密打开”。

## 规则

### 权限

- 列表只返回当前用户能用的项；没有权限的系统不出现，也不能换到登录码（返回 `not_found`，不说明原因）。
- 系统管理员、部门管理员与普通用户一样，只看到自己有权登录的系统。

### 频率限制

| 接口 | 限额 |
| --- | --- |
| 换取登录码 | 每人每分钟 10 次 |
| 列表 | 没有单独的限额 |

### 操作日志

| action | 记录内容 |
| --- | --- |
| `workbench.login_code` | 用户、应用 ID、设备 ID、来源 IP；不记登录码本身 |

- action 命名以 [audit.md](audit.md) 为准。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **登录码有效期**：60 秒（客户端拿到后立即打开，用不了这么久；授权码和 CAS 票据是 5 分钟）。
- **接入系统的顺序**：按登记先后（apps 表没有排序字段；需要排序时由 [apps.md](apps.md) 加字段）。
- **自带功能的描述文字**：“单位和部门公告”“部门和群的文件空间”取自原型 Workbench；AI 助手的“问答、写作和文件库问答”原型没有，为草拟。
- **换取登录码的频率**：每人每分钟 10 次。

## 实现说明

- 换取登录码按这个顺序检查：开关（`feature_disabled`）、每人每分钟 10 次（`rate_limited`，后面没通过的也算一次）、系统和可登录范围（`not_found`）。
- `open_url` 的主机名是统一认证的签发方（[../sso.md](../sso.md)），和客户端连服务器用的地址可能不同：单点登录的 Cookie 要落在接入系统跳来的那个主机名下。
- 换码的响应带 `Cache-Control: no-store`。
- 系统内置管理员没有部门，只有可登录范围是全部人员的系统才出现在它的工作台上。
- 取不到 AI 助手的状态时，其他功能和接入系统照常返回，AI 助手的 `available` 为 false、`unavailable_msg` 为“AI 助手暂不可用，请稍后再试”，记服务日志。
- 公告的角标与 `GET /api/v1/notices` 的 `unread_count` 相同。

## 待确认

1. **来源 IP 绑定**：本文要求打开登录码的浏览器与换码的客户端来源 IP 一致；经代理上网或 NAT 后 IP 不同的环境会打不开。由信息技术部门确认网络情况后定。
2. **手机端是否做接入系统和免密打开**：开发计划写的是先不做；接口照常返回，B 先只显示自带功能。由 B 的「工作台 · 工作台页」评估手机端打开接入系统的方式后定。
