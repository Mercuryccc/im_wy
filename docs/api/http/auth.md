# 登录与账号接口（/api/v1/auth）

**状态**：已实现（`server/internal/auth`），和其他模块怎么配合见「实现说明」；接口桩（`IM_STUBS=on`）仍保留，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「账号、组织与登录 · 账号、登录与终端」，使用方 C 的「账号、组织与登录 · 连接层、登录与注册页」「管理后台与审计 · 后台框架与公共组件」（后台登录与角色）、B 的「账号、组织与登录 · 登录、会话列表、通讯录与“我的”」。

- 依据：技术设计「数据模型」（users、user\_roles、devices、sessions）「通信协议 · 连接生命周期」「安全设计 · 身份认证」「安全设计 · 权限」，需求「账号来源」「即时通讯 · 多端同步」「终端特性」「管理后台规则 · 登录与终端管控」「安全 · 账号安全」，原型 Login、Register、Settings（登录设备）、MobileLogin、MobileMe、AdminDevices（登录限制与密码策略的设置项）。
- Go 协议结构见 `server/internal/protocol/auth.go`；实现见 `server/internal/auth`，表结构见 `server/migrations`（users、user\_roles、devices、sessions、registrations）。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `POST /api/v1/auth/login` | 登录，取得访问令牌、刷新令牌和设备 ID；浏览器端同时建立单点登录会话 | 任何人（不登录） | 写（成功、失败、锁定） |
| `POST /api/v1/auth/refresh` | 用刷新令牌换新的访问令牌 | 持有刷新令牌的终端 | 不写（发现盗用时写） |
| `POST /api/v1/auth/logout` | 退出本终端的登录；浏览器端同时结束单点登录会话 | 已登录用户 | 写 |
| `GET /api/v1/auth/me` | 当前用户和管理角色 | 已登录用户，含必须先改密的 | 不写 |
| `POST /api/v1/auth/password` | 修改密码（含首次登录强制改密） | 已登录用户 | 写 |
| `GET /api/v1/auth/password-policy` | 当前密码规则，供注册页和改密页显示“密码要求” | 任何人（不登录） | 不写 |
| `GET /api/v1/auth/devices` | 本人已登录的终端 | 已登录用户 | 不写 |
| `POST /api/v1/auth/devices/{device_id}/logout` | 让本人的另一个终端下线 | 已登录用户 | 写 |
| `POST /api/v1/auth/logout-others` | 让本人的其他全部终端下线 | 已登录用户 | 写 |
| `GET /api/v1/auth/register/departments` | 自助注册时可选的部门 | 任何人（不登录） | 不写 |
| `POST /api/v1/auth/register` | 提交注册申请 | 任何人（不登录） | 写 |
| `POST /api/v1/auth/register/status` | 查询自己的注册申请进度 | 工号 + 申请时设置的密码 | 不写（密码错误计入失败次数） |
| `PUT /api/v1/auth/register` | 修改审核中的申请，或按退回原因修改后重新提交 | 工号 + 申请时设置的密码 | 写 |

- 管理员对账号和终端的操作（新建、禁用、重置密码、解锁、强制下线、远程擦除、注册审核，以及登录限制和密码策略的设置）见 [admin.md](admin.md)。
- 本人资料（签名、分机、头像）和在线状态见 [org.md](org.md)。
- 统一认证（OIDC、CAS 单点登录）见 [sso.md](../sso.md)；它的密码校验和失败锁定与本文共用同一套规则和计数。浏览器端登录和退出时对单点登录会话的处理见「POST /api/v1/auth/login」「POST /api/v1/auth/logout」。

## 令牌与终端

| 项目 | 规则 |
| --- | --- |
| 访问令牌 | 随机串，以 `at_` 开头，有效 2 小时；服务端只存哈希，不是 JWT，客户端不解析 |
| 刷新令牌 | 随机串，以 `rt_` 开头，绑定终端，一次性：每次刷新换发新的，旧的立即作废。**滑动续期**：新令牌的到期时间是刷新时刻起 30 天，所以终端 30 天没打开过才要重新输密码 |
| 浏览器端 | 刷新令牌放在 Cookie `im_rt` 里（`HttpOnly; Secure; SameSite=Strict; Path=/api/v1/auth/refresh`），前端读不到；访问令牌只放内存 |
| 桌面端 | 刷新令牌在响应体里返回，由客户端用 DPAPI 加密保存 |
| 手机端 | 刷新令牌在响应体里返回，由 App 用系统安全存储加密保存：安卓用 Android Keystore 里的密钥加密，鸿蒙用系统密钥库（通用密钥库 HUKS）；不写进普通配置文件，也不写进日志 |
| 终端类型 | `platform`：`windows`（桌面端）、`web`（浏览器端）、`android`（安卓 App）、`harmony`（鸿蒙 App） |
| 终端类别 | 终端数上限按类别计算：`windows`、`web`、`mobile`；安卓和鸿蒙同属“手机”（`mobile`），共用一个名额 |
| 终端数上限 | 每个账号每类终端默认 1 个，管理员可调。超过上限时默认挤掉同类最早登录的终端：服务端吊销它的令牌，推送 `kicked`（`reason` 为 `same_platform_login`）；管理员也可设为“拒绝新登录”，这时登录返回 `device_limit_reached` |
| 立即失效 | 禁用账号、强制下线、移除终端、本人让终端下线时，该终端的访问令牌和刷新令牌立即失效 |

- 桌面端按账号各存一份设备 ID：换账号登录时各用各的，不会每换一次多出一个终端；登录和刷新时把别的账号的也报上来（`device.other_ids`、`other_device_ids`），最多 20 个，再多的只留最近登录的。
- 滑动续期不影响盗用检测：已经换发过的旧刷新令牌再次出现，就吊销该终端的整个会话（见「POST /api/v1/auth/refresh」）。

### 浏览器里的多个页面

- 同一浏览器里的聊天页（可能开了多个标签页）和管理后台共用一个 `im_rt`，算同一个浏览器终端。
- 页面刷新或新开标签页时内存里没有访问令牌，先调用刷新接口；Cookie 有效就不用再输密码。
- 刷新会换发新的 `im_rt`、旧的立即作废。两个页面同时用同一个旧 `im_rt` 刷新时，后到的会被当成盗用，整个会话被吊销。所以同一浏览器里的刷新必须串行：客户端先用 Web Locks（`navigator.locks`）加锁再刷新；排在后面的页面拿到锁时，浏览器里的 `im_rt` 已是新的，照常刷新即可。
- 一个会话只有最近换到的访问令牌有效：一页刷新或登录后，其他页内存里的访问令牌就作废了。所以客户端把新令牌用 `BroadcastChannel` 发给其他标签页（只在内存里传，不写进本机存储），同一个人的直接换上。
  - 刷新时排队等过锁的页面先等一下广播（50 毫秒），前面那一页已经换好并发过来的，就不再刷新，免得又把它的作废。
  - 广播没收到的，REST 请求返回 401 `unauthorized` 时凭 Cookie 刷新一次再重试；只有刷新接口明确拒绝时才算没登录，回登录页。
  - 刷新后查出来换了人登录的，本页退出，不接那个人的令牌。
- 设备 ID 存在本机存储里，各标签页共用：登录时在锁内读和存，换令牌时跟着重新读。最近登录的一份在 `im.device_id`，另按账号各存一份 `im.device_id.<工号>`（工号转成小写），登录、换令牌时先用本账号的，成功后也写回这一份（登录期间改了工号的，换一次令牌就有了新工号的）：先后用两个账号时，各自沿用自己的终端，不会多占一个名额。远程擦除时，被擦除的那个设备 ID 在哪几份里就删哪几份。这样同一浏览器里先后登录仍是同一个终端，WebSocket 的 `auth` 帧里令牌和设备 ID 也总是同一个会话的。
- 没改初始密码就刷新页面或新开标签页：刷新接口照常可用，`GET /api/v1/auth/me` 的 `must_change_password` 为 true 时仍显示改密页，不建 WebSocket 连接。管理后台没有改密页，提示到聊天页改。
- 打开页面时刷新接口没有明确拒绝，只是没问到（断网、5xx、429）：不当成没登录。管理后台在登录页说明连不上服务器，下次换页或刷新页面时再取一次。
- 一个终端只保留一条 WebSocket 连接（见 [ws.md](../ws.md) 关闭码 4009）；管理后台只调 REST 接口，不建 WebSocket。

## 密码规则

- 默认规则：
  - 8 位以上；
  - 含大小写字母；
  - 含数字；
  - 不能与工号相同。
- 长度和复杂度由管理员在后台调整（[admin.md](admin.md#登录限制与密码策略)），接口按当前设置校验；当前设置用 `GET /api/v1/auth/password-policy` 取。
- 默认沿用注册页原型的固定规则（含大小写字母、含数字）；管理员按原型 AdminDevices 改为“至少包含 N 类字符”时启用 `char_classes`，两种可以同时启用。后台设置项和本文用同一组规则名。
- 违反规则时返回 `weak_password`，`details.failed_rules` 列出没满足的规则：

| 规则 | 含义 |
| --- | --- |
| `min_length` | 长度不够；`details.min_length` 给出当前要求的位数 |
| `upper_lower` | 没有同时包含大写和小写字母 |
| `digit` | 不含数字 |
| `char_classes` | 大写、小写、数字、符号四类中包含的类数不够；`details.min_char_classes` 给出要求的类数。管理员按“至少包含 N 类字符”设置时才启用 |
| `not_username` | 与工号相同 |

## 失败计数与锁定

- 同一账号连续输错密码 5 次，锁定 15 分钟；次数和时长管理员可在后台调整（原型 AdminDevices）。登录成功后计数清零，锁定到期后计数也清零。
- 锁定期间即使密码正确也返回 `account_locked`。
- 以下接口的密码错误都计入同一个计数：
  - 登录；
  - 查询注册进度；
  - 修改注册申请；
  - 修改密码时输错旧密码；
  - 统一认证登录页（见 [sso.md](../sso.md)）。
- 工号不存在时，接口返回和密码错误完全相同的结果（同样的错误码和剩余次数），不暴露账号是否存在。服务端对不存在的工号也计数，计数放 Redis，15 分钟过期；Redis 出错时这次请求改计在进程内存里，结果不变。
- 管理员可在后台立即解锁（[admin.md](admin.md)）。

## POST /api/v1/auth/login

登录。成功后用返回的访问令牌和设备 ID 建立 WebSocket 连接。

请求（`Content-Type` 必须是 `application/json`，不是时返回 `invalid_request`，`fields.content_type` 为 `must_be_json`：别的网站的页面发不出 JSON，防止跨站伪造登录）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `username` | string | 是 | 工号，即登录账号；超过 32 个字符返回 `invalid_request`（`too_long`），不算一次失败的登录 |
| `password` | string | 是 | 密码 |
| `device.platform` | string | 是 | `windows`、`web`、`android` 或 `harmony` |
| `device.id` | string | 否 | 本机上次登录时得到的设备 ID；属于同一账号、同一终端类型时沿用，否则服务端新建设备 |
| `device.name` | string | 否 | 终端名称，供本人和管理员在终端列表里识别，例如计算机名、浏览器名或手机型号，最多 64 字；桌面端报计算机名，建连时再报一次（[ws.md](../ws.md)「auth」） |
| `device.other_ids` | string[] | 否 | 本机还存着的、别的账号登录时得到的设备 ID，最多 20 个，多了返回 `too_many`。其中有已下达远程擦除的，密码对了就返回 `device_wiped`：换过账号登录的电脑，谁来登录都先清数据 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `access_token` | string | 访问令牌 |
| `access_expires_in` | number | 访问令牌剩余有效时间，秒（7200） |
| `refresh_token` | string | 刷新令牌，只有桌面端和手机端返回；浏览器端通过 `Set-Cookie: im_rt=...` 下发 |
| `refresh_expires_in` | number | 刷新令牌剩余有效时间，秒 |
| `device_id` | string | 设备 ID，客户端保存，下次登录和建连时带上 |
| `must_change_password` | boolean | 为 true 时必须先改密码，见「首次登录强制改密」 |
| `user.id` | number | 用户 ID |
| `user.username` | string | 工号 |
| `user.display_name` | string | 姓名 |

错误：

| code | HTTP | 含义 | details | 原型里的提示 |
| --- | --- | --- | --- | --- |
| `wrong_password` | 401 | 工号或密码错误 | `remaining_attempts`：还能再试几次 | 密码错误，还可尝试 2 次；连续输错 5 次锁定 15 分钟 |
| `account_locked` | 403 | 连续输错达到上限，账号已锁定 | `locked_until`：解锁时间；`retry_after`：还需等待的秒数 | （原型未画，草拟）连续输错 5 次，账号已锁定，请 15 分钟后再试 |
| `registration_pending` | 403 | 注册申请还在审核中 | — | 工号 IT0040 的注册申请还在审核中，审核通过后才能登录。 |
| `registration_rejected` | 403 | 注册申请被退回 | `reason`：退回原因 | 工号 IT0040 的注册申请被退回：工号与人事记录不一致，请核对后重新申请。 |
| `account_disabled` | 403 | 账号已停用；`device.id` 已被远程擦除时先返回 `device_wiped` | — | （草拟）账号已被停用，如有疑问请联系管理员 |
| `ip_not_allowed` | 403 | 当前 IP 不在允许登录的网段 | — | （草拟）当前网络不允许登录，请在单位内网的指定网段使用 |
| `device_limit_reached` | 403 | 同类终端已达上限，且管理员设为拒绝新登录 | `device_class`：终端类别；`max`：上限 | （草拟）你的账号已在另一台同类设备上登录，请先在那台设备上退出，或联系管理员 |
| `device_wiped` | 403 | 请求里的 `device.id` 或 `device.other_ids` 中的一个已被管理员远程擦除（[admin.md](admin.md)） | `device_id`：被擦除的设备 | （草拟）本设备的数据已被管理员清除，请重新登录 |
| `invalid_request` | 400 | 缺少字段或 `platform` 不合法 | `fields` | — |
| `rate_limited` | 429 | 同一 IP 请求过于频繁 | — | — |

- `wrong_password` 用 HTTP 401，但含义是“账号或密码不对”，不是“令牌过期”。
- 客户端的通用拦截器要按错误码 `unauthorized` 判断是否刷新令牌，不要只看 HTTP 状态。
- 手机端登录页的“需连接单位内网 Wi-Fi 才能登录”是客户端连不上服务器时的提示，不是服务端错误码。
- 原型 Login、MobileLogin 登录框下的“本系统的聊天记录和文件可能被审计”不再显示：本系统不做消息审计，没有任何人能查询、导出他人的聊天记录和聊天文件。

### 浏览器端登录同时建立单点登录会话

浏览器端（`device.platform` 为 `web`）登录成功时，服务端同时为这个浏览器建立单点登录会话，在同一个响应里多下发一个 Cookie `im_sso`。之后在这个浏览器里打开已接入统一认证的系统，不用再输密码。

- 会话本身的规则见 [sso.md](../sso.md#单点登录会话)：Cookie 属性、有效期 8 小时、空闲 2 小时失效、浏览器里已有同一账号或另一账号的会话时怎么处理。会话到期后，在浏览器里直接打开接入系统要在统一登录页重新输密码；从工作台点开仍然免密（[workbench.md](workbench.md)）。
- 单点登录会话与聊天的登录各自计时：刷新令牌不建立、也不延长单点登录会话；单点登录会话到期不影响聊天。
- `must_change_password` 为 true 时不建立（统一认证同样要求先改密，见 sso.md）；改密成功后也不补建，用户下次登录或在统一登录页输密码时再建立。
- 桌面端、手机端登录不建立单点登录会话；它们从工作台打开接入系统时免密（[sso.md](../sso.md#工作台免密打开)）。
- 管理后台在浏览器里用同一个登录接口，所以登录管理后台也会建立单点登录会话。
- `im_sso` 只对当时访问的主机名有效：用签发方的地址（[sso.md](../sso.md#接入前提)）打开聊天才免密，用 IP 或其他主机名打开的，打开接入系统时要在统一登录页再输一次密码。

示例：

```http
POST /api/v1/auth/login
Content-Type: application/json

{"username": "IT0002", "password": "••••••••", "device": {"platform": "windows", "name": "WIN-7F3K2"}}
```

```json
{
  "access_token": "at_…",
  "access_expires_in": 7200,
  "refresh_token": "rt_…",
  "refresh_expires_in": 2592000,
  "device_id": "dv_…",
  "must_change_password": false,
  "user": {"id": 21, "username": "IT0002", "display_name": "李娜"}
}
```

```json
{"err": {"code": "wrong_password", "msg": "密码错误，还可尝试 2 次；连续输错 5 次锁定 15 分钟", "details": {"remaining_attempts": 2}}}
```

## POST /api/v1/auth/refresh

用刷新令牌换新的访问令牌。客户端在访问令牌到期前（建议剩余 5 分钟时）调用，或在收到 `unauthorized` 后调用一次。

请求：

- 浏览器端：不带请求体，浏览器自动带上 Cookie `im_rt`。
- 桌面端和手机端：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `refresh_token` | string | 是 | 刷新令牌 |
| `device_id` | string | 是 | 设备 ID，须与刷新令牌绑定的一致 |
| `other_device_ids` | string[] | 否 | 含义同登录的 `device.other_ids`；`refresh_token` 是 `device_id` 这台终端的才看 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `access_token` | string | 新的访问令牌 |
| `access_expires_in` | number | 访问令牌剩余有效时间，秒 |
| `refresh_token` | string | 换发的新刷新令牌，只有桌面端和手机端返回 |
| `refresh_expires_in` | number | 新刷新令牌剩余有效时间，秒；滑动续期，总是从本次刷新起算 30 天（2592000） |

- 浏览器端通过 `Set-Cookie` 换发新的 `im_rt`，Cookie 的有效期同样从本次刷新起算 30 天。
- 服务端在 sessions 表里换上新令牌的哈希，并把到期时间改为本次刷新起 30 天。
- 浏览器端：返回 401、403 时清除 `im_rt`；5xx 和 429 时不清除，会话还有效，稍后凭原来的再试。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `unauthorized` | 401 | 刷新令牌无效、过期、已被吊销，或与设备不符；客户端回登录页 |
| `device_wiped` | 403 | 本终端，或者 `other_device_ids` 中的一个，已被管理员远程擦除；客户端清除本机全部本地数据后回登录页，`details.device_id` 为被擦除的设备 |

- 刷新令牌是这台终端的才返回 `device_wiped`，会话已被吊销、已过期也一样；设备 ID 对、令牌不是它的返回 `unauthorized`，擦除进度不变。
- 因为 `other_device_ids` 被拒的，本终端的会话同时吊销，长连接以 4001 断开：本地数据要全部删除，令牌也在里面。登录因为 `device.other_ids` 被拒的，本账号在这台终端上还有效的会话也一样吊销。

- 已经换发过的旧刷新令牌如果再次被使用，说明可能被盗用。
- 这时服务端吊销该终端的整个会话，写操作日志，并返回 `unauthorized`；终端自己或 `other_device_ids` 里有已被远程擦除的，返回 `device_wiped`，会话照样吊销。

## POST /api/v1/auth/logout

退出本终端的登录：

- 吊销本终端的访问令牌和刷新令牌；
- 关闭本终端的 WebSocket 连接（不推送 `kicked`）；
- 浏览器端清除 Cookie `im_rt`；
- 浏览器端请求带着 Cookie `im_sso` 时，结束这个浏览器的单点登录会话、清除 `im_sso`，并向已登录的接入系统发单点退出通知；桌面端、手机端退出时，结束从这个终端经工作台免密打开建立的单点登录会话。触发规则和通知方式见 [sso.md](../sso.md#单点退出)。

桌面端和手机端退出登录不删除本地加密库，远程擦除才删除。

- 请求：带 `Authorization` 头，无请求体。
- 响应：204。令牌已失效时也返回 204，并清除 Cookie（`im_sso` 有效时照样结束单点登录会话）。

客户端的处理（待确认 10）：

- 退出总能在本机生效：先断开连接、清掉内存里的令牌和数据、回到登录页，再调本接口；连不上服务端时不报错，登录页提示稍后会补上，之后每 30 秒、以及网络恢复时再试。
- 浏览器端：页面删不掉 `im_rt`，本接口也收不到它（Cookie 只发往刷新接口）。所以退出前先在本机记下“待吊销”（`localStorage` 的 `im.logout_pending`，只存时间）；有这个记号时不凭 Cookie 恢复登录，先调刷新接口换出访问令牌，再调本接口，成功后去掉记号。`im_rt` 可能已经换成另一个账号的（在管理后台换了人登录），所以换出的令牌和退出时手里的令牌不同时，两个都调一次本接口，换出的在前（本接口会清 Cookie）；没调成的，手里的和换出的令牌都留在内存里等下次补；这期间别的标签页已经补上、或有人登录了（记号没了），也要用它们各调一次本接口再去掉提示，这时不带 Cookie（那边退掉的是 Cookie 的会话，不一定是本人的；Cookie 也可能已经是新登录的人的）。刷新接口没有明确拒绝（断网、5xx、408、429）时，这一次不算，不能只拿手里的令牌调本接口：它可能早已换掉，调了只会清掉 Cookie，剩下的会话就没法补了。同一浏览器的其他标签页看到记号也一起退出，并各用自己手里的令牌调一次本接口（可能是另一个账号，发起退出的那一页吊销不到），不管结果；这次请求不带 Cookie（`credentials: 'omit'`），免得它晚到时清掉随后新登录的 Cookie。重新登录前先试着补一次。`localStorage` 写不进去（已满或被禁用）时，记号只留在内存里：本页照样退出和补调，但补上之前刷新页面，联网后会凭 Cookie 恢复登录。
- 桌面端：退出时删掉保存的刷新令牌，访问令牌只留在内存里用来补调；补上之前关掉程序，就不再补，服务端的会话等刷新令牌到期或下次登录时失效。

## GET /api/v1/auth/me

当前用户和管理角色。管理后台框架用它决定显示哪些菜单（「管理后台与审计 · 后台框架与公共组件」）；聊天界面用它决定导航里是否显示“管理后台”入口。

- 请求：带 `Authorization` 头，无参数。
- 必须先改密的账号也能调用，见「首次登录强制改密」。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 用户 ID |
| `username` | string | 工号 |
| `display_name` | string | 姓名 |
| `must_change_password` | boolean | 为 true 时必须先改密码 |
| `roles` | object[] | 管理角色；普通用户为空列表 `[]` |
| `roles[].role` | string | `sysadmin`（系统管理员）、`dept_admin`（部门管理员） |
| `roles[].dept` | object | 只在 `dept_admin` 时出现：被任命的部门 `{id, name}`，管理范围含它的全部下级部门（[admin.md](admin.md#角色与管理范围)）；管多个部门时有多条 `dept_admin` |

- 管理角色只有这两种；本系统不做消息审计，没有审计员角色。
- 菜单只是显示；每个后台接口仍在服务端逐一校验角色（技术设计「权限」）。
- 角色变化后，客户端下次调用本接口时生效；管理后台在每次进入和每 5 分钟调用一次。角色被撤销后，后台接口立即拒绝，菜单最多晚 5 分钟消失。

错误：`unauthorized`（401）。

示例：

```json
{
  "id": 9, "username": "IT0021", "display_name": "王强",
  "must_change_password": false,
  "roles": [{"role": "sysadmin"}]
}
```

```json
{
  "id": 21, "username": "IT0002", "display_name": "李娜",
  "must_change_password": false,
  "roles": [{"role": "dept_admin", "dept": {"id": 3, "name": "信息技术部"}}]
}
```

## POST /api/v1/auth/password

修改当前账号的密码。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `old_password` | string | 是 | 当前密码 |
| `new_password` | string | 是 | 新密码，按「密码规则」校验 |

响应 204。

- 修改成功后，`must_change_password` 清除。
- 本账号**其他终端**的令牌全部吊销，并收到 `kicked`（`reason` 为 `password_changed`）。
- 当前终端保持登录。
- 本账号的全部单点登录会话结束，并通知已登录的接入系统（[sso.md](../sso.md#单点退出)）。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `wrong_old_password` | 400 | 当前密码不对 | `remaining_attempts` |
| `account_locked` | 403 | 输错次数达到上限 | `locked_until`、`retry_after` |
| `weak_password` | 400 | 新密码不符合规则 | `failed_rules`、`min_length`、`min_char_classes` |
| `unauthorized` | 401 | 访问令牌无效 | — |

### 首次登录强制改密

- 管理员创建账号或重置密码后，用户首次登录时 `must_change_password` 为 true（管理员可在后台关闭这项要求，见原型 AdminDevices）。
- 在改密前，只能调用：修改密码、登出、刷新、`GET /api/v1/auth/me`，以及不需要登录的接口。
- 其他 REST 接口返回 403 `password_change_required`；WebSocket 的 `auth` 也返回这个错误码。
- 自助注册的账号密码是本人设置的，不需要强制改密。

## GET /api/v1/auth/password-policy

当前生效的密码规则。注册页和改密页据此显示“密码要求”清单并在提交前提示；最终以服务端校验为准。不需要登录。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `min_length` | number | 最短长度 |
| `rules` | string[] | 除长度外启用的规则：`upper_lower`、`digit`、`char_classes`、`not_username`，含义见「密码规则」 |
| `min_char_classes` | number | `char_classes` 要求的类数（2–4），只在启用 `char_classes` 时出现 |

默认规则对应的响应：

```json
{"min_length": 8, "rules": ["upper_lower", "digit", "not_username"]}
```

## GET /api/v1/auth/devices

本人已登录的终端，供“个人设置 · 登录设备”（原型 Settings）和手机“我的 · 登录设备”（原型 MobileMe）显示。

- 只列登录状态有效（刷新令牌未过期、未吊销）的终端；本终端在最前，其余按登录时间从新到旧。
- 某类终端没有出现在列表里，界面显示“未登录”。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 终端，见下表 |
| `limits` | object[] | 各类终端的上限：`class`（`windows`、`web`、`mobile`）、`max`；界面据此说明“每类设备只能登录一台”（安卓和鸿蒙手机合计算一台） |
| `on_exceed` | string | 超出上限时的处理：`kick_oldest`（新登录让同类旧终端下线）或 `reject`（拒绝新登录） |

`items` 的字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 设备 ID |
| `platform` | string | `windows`、`web`、`android`、`harmony` |
| `name` | string | 登录时上报的终端名称，例如 `IT-WQ-PC`、`Edge`；可能缺省 |
| `client_version` | string | 最近一次建连时上报的客户端版本；可能缺省 |
| `ip` | string | 最近一次登录或建连的来源 IP |
| `logged_in_at` | string | 本次登录时间 |
| `last_seen_at` | string \| null | 最近一次在线的时间；从未建连为 null |
| `online` | boolean | 现在是否有 WebSocket 连接 |
| `current` | boolean | 是否是发起本次请求的终端（界面上的“当前设备”） |

示例：

```json
{
  "items": [
    {"id": "dv_8KQ2…", "platform": "windows", "name": "IT-WQ-PC", "client_version": "1.0.3", "ip": "10.10.3.21",
     "logged_in_at": "2027-01-11T00:31:00.000Z", "last_seen_at": "2027-01-11T02:40:00.000Z", "online": true, "current": true},
    {"id": "dv_3PZ7…", "platform": "web", "name": "Edge", "client_version": "1.0.3", "ip": "10.10.3.21",
     "logged_in_at": "2027-01-11T01:02:00.000Z", "last_seen_at": "2027-01-11T02:38:00.000Z", "online": true, "current": false}
  ],
  "limits": [{"class": "windows", "max": 1}, {"class": "web", "max": 1}, {"class": "mobile", "max": 1}],
  "on_exceed": "kick_oldest"
}
```

## POST /api/v1/auth/devices/{device_id}/logout

让本人的另一个终端下线（原型 Settings 里每个终端的“下线”）。

- 吊销该终端的访问令牌和刷新令牌；它在线时先推送 `kicked`（`reason` 为 `self_logout`，见 [ws.md](../ws.md#kicked)），再以关闭码 4003 断开。
- 不删除该终端的本地加密库；要清除本地数据须由管理员远程擦除（[admin.md](admin.md)）。
- 请求：无请求体。响应：204。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 设备不存在、不属于本人，或已经下线 |
| `invalid_request` | 400 | `device_id` 是本终端；本终端退出用 `POST /api/v1/auth/logout` |

## POST /api/v1/auth/logout-others

让本人除本终端外的全部终端下线（原型 Settings 的“下线其他所有设备”）。处理同上一个接口。

- 请求：无请求体。响应：204；没有其他终端时也返回 204。

## GET /api/v1/auth/register/departments

自助注册页的“部门”下拉选项。不需要登录，只返回部门名称，不返回人员。

- 只列没有设部门隔离的部门：启用中的部门隔离规则（[admin.md](admin.md#通讯录可见性)）里的部门和它们的全部下级部门都不列出，名称也不对外显示。这些部门的人由管理员在后台新建或导入。
- 列出的部门的上级一定也在列表里（被排除的总是整棵子树）。

响应 200：

```json
{"items": [
  {"id": 3, "name": "信息技术部", "parent_id": 1},
  {"id": 4, "name": "综合办公室", "parent_id": 1}
]}
```

`parent_id` 为 null 表示顶级部门；客户端可按它显示成树或平铺列表。

## POST /api/v1/auth/register

提交注册申请。申请通过前不能登录。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 是 | 姓名，最多 32 字 |
| `dept_id` | number | 是 | 部门 ID，取自上一个接口 |
| `title` | string | 否 | 职务，最多 32 字 |
| `username` | string | 是 | 工号，即登录账号；1–32 个字符，只含字母、数字、`-` 和 `_` |
| `phone` | string | 是 | 手机号，11 位数字 |
| `password` | string | 是 | 设置密码，按「密码规则」校验 |
| `note` | string | 否 | 申请说明，最多 200 字 |
| `platform` | string | 否 | 提交申请的终端类型（`windows`、`web`、`android`、`harmony`），管理员审核列表里显示“注册终端”（原型 AdminUsers） |

响应 201：申请进度对象，见下一个接口。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `username_taken` | 409 | 该工号已有账号或已有申请；已申请的人应改用查询进度和修改申请 | — |
| `weak_password` | 400 | 密码不符合规则 | `failed_rules`、`min_length`、`min_char_classes` |
| `invalid_request` | 400 | 字段缺失、超长，部门不存在或不在注册页的部门列表里，工号、手机号格式不对 | `fields` |
| `rate_limited` | 429 | 同一 IP 提交过于频繁 | — |

- 服务端同时记下提交时的来源 IP，供管理员审核时参考。
- 申请由系统管理员，或申请部门所在管理范围的部门管理员审核（[admin.md](admin.md#注册审核)）。

## POST /api/v1/auth/register/status

用工号和申请时设置的密码查询申请进度。用 POST 是为了不把密码放进 URL。工号过长的处理同登录。

请求：`{"username": "IT0040", "password": "••••••••"}`

响应 200（申请进度对象）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `status` | string | `pending`（审核中）、`approved`（已通过）、`rejected`（已退回） |
| `username`、`name`、`dept_id`、`dept_name`、`title`、`phone`、`note` | — | 申请时填写的内容，不含密码；`title`、`note` 没填时缺省 |
| `submitted_at` | string | 提交时间；重新提交后为最近一次提交的时间 |
| `reviewed_at` | string \| null | 审核时间，未审核为 null |
| `reviewer.name`、`reviewer.role` | string | 审核人姓名和角色（`sysadmin` 或 `dept_admin`），未审核时 `reviewer` 为 null |
| `reject_reason` | string \| null | 退回原因，仅 `rejected` 时有值 |

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `wrong_password` | 401 | 工号或密码错误，计入失败次数；工号不存在时返回同样结果。工号已有另外建的账号、申请没有通过时，填申请时的密码也算错 |
| `account_locked` | 403 | 输错次数达到上限 |

示例：

```json
{
  "status": "rejected",
  "username": "IT0040", "name": "吴涛", "dept_id": 3, "dept_name": "信息技术部", "title": "运维工程师",
  "phone": "13800000000", "note": "新入职，申请开通聊天工作台账号。",
  "submitted_at": "2027-01-11T01:26:00.000Z",
  "reviewed_at": "2027-01-11T02:05:00.000Z",
  "reviewer": {"name": "系统管理员甲", "role": "sysadmin"},
  "reject_reason": "工号与人事记录不一致，请核对后重新提交。"
}
```

## PUT /api/v1/auth/register

修改申请：

- 审核中可以改（原型“修改申请”）；
- 被退回后可以改了重新提交（原型“修改后重新提交”），状态回到 `pending`，退回原因清空。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `username` | string | 是 | 当前申请的工号 |
| `password` | string | 是 | 申请时设置的密码 |
| `application` | object | 是 | 修改后的完整申请，字段同提交申请。工号写错被退回时，可以在这里改工号；`password` 可不填，不填则沿用原密码 |

响应 200：修改后的申请进度对象。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `wrong_password` | 401 | 工号或密码错误，计入失败次数 |
| `account_locked` | 403 | 输错次数达到上限 |
| `already_approved` | 409 | 申请已通过，直接登录即可 |
| `username_taken` | 409 | 改后的工号已有账号或申请 |
| `weak_password`、`invalid_request` | 400 | 同提交申请 |

## 管理后台的登录

- 管理后台不另设登录接口：用同一个 `POST /api/v1/auth/login`，`device.platform` 为 `web`；同一浏览器里已登录聊天页时，直接用刷新接口取访问令牌（见「浏览器里的多个页面」）。
- 登录后调用 `GET /api/v1/auth/me`：`roles` 为空时不进入后台，留在登录页，提示“你的账号没有后台管理权限，如有疑问请联系系统管理员。”（凭 Cookie 进来的也一样）；有角色时按角色显示菜单（系统管理员、部门管理员各一套）。
- `must_change_password` 为 true 时不进入后台，留在登录页，提示到聊天页改密（后台没有改密页）。

### 内置管理员

系统内置管理员的登录账号固定为 `admin`，没有工号和部门，不进通讯录，固定有系统管理员角色；新装的系统只有它能登录。它的账号没有接口可建，只能在服务器上用 `imctl` 创建和重置密码（读 `IM_MYSQL_DSN`，服务停着也能用）：

| 命令 | 作用 |
| --- | --- |
| `imctl admin create` | 创建 `admin`。已经有内置管理员，或工号 `admin`（不区分大小写）已经给了别人时报错，什么也不改。系统里还没有部门时，一起建好最上级部门“本单位”（名称见待确认 11） |
| `imctl admin reset-password` | 换新密码、解除锁定，并吊销它全部终端的令牌和设备证书 |

- 两条命令都随机生成初始密码（符合当时的密码规则，不少于 12 位），只在终端上显示一次；密码不能用参数指定，也不写进任何日志。标准输出不是终端（重定向到文件、管道、`/dev/null`，或容器里没带 `-it`）时不执行。
- 新装的系统没有部门，而建部门、建人员、导入和注册都要选上级或所属部门，所以最上级部门由 `create` 建：来源为 `manual`，建好后可以在后台改名，不能移动。已经有部门时不建。
- `create` 会作废工号 `admin`（不区分大小写）还没通过的注册申请，待审核和已退回的都算，并在终端上提示。
- 用这个密码登录后必须先改密（`must_change_password` 为 true），后台关掉“重置后须改密”也一样。
- 重置后令牌马上失效；还连着的终端由 im-server 在几秒内推送 `kicked`（原因 `admin`）并断开，新的吊销列表随后推给其他终端。
- 写操作日志 `ops.admin_create`、`ops.admin_reset_password`（[audit.md](audit.md#action-命名)），操作对象是内置管理员这个账号，`detail` 记下执行命令的系统账号和主机名。
- im-server 启动时还没有内置管理员，会写一条警告日志。

## 频率限制

超过限制返回 429 `rate_limited`，带 `Retry-After`。计数放 Redis（令牌桶，「即时通讯 · Redis 与异步任务框架」）。下表是草案值（待确认 1）：

| 接口 | 按什么计数 | 限额 |
| --- | --- | --- |
| `POST /auth/login` | 来源 IP | 每分钟 20 次 |
| `POST /auth/refresh` | 设备 | 每分钟 10 次 |
| `POST /auth/password` | 用户 | 每分钟 5 次 |
| `POST /auth/devices/{device_id}/logout`、`POST /auth/logout-others` | 用户 | 每分钟 10 次 |
| `POST /auth/register` | 来源 IP | 每小时 10 次 |
| `POST /auth/register/status`、`PUT /auth/register` | 来源 IP | 每分钟 10 次 |
| `GET /auth/register/departments`、`GET /auth/password-policy` | 来源 IP | 每分钟 60 次 |

- 同一账号的密码猜测另由「失败计数与锁定」限制，与按 IP 的限额同时生效。

## 操作日志

下列事件写入操作日志（技术设计「操作日志防篡改」的 audit\_log，不另建登录记录表）。动作名以 [audit.md](audit.md) 为准。操作日志由系统管理员查看。

| 事件 | 动作 | 记录 |
| --- | --- | --- |
| 登录成功 | `auth.login` | `platform`、`device_id` |
| 登录失败（含工号不存在） | `auth.login_failed` | `username`（尝试的工号）、`code`（失败原因的错误码），`device_wiped` 时加 `device_id`；不记密码 |
| 账号被锁定 | `auth.locked` | `locked_until`；还没有账号的工号另有 `username` |
| 退出登录 | `auth.logout` | `platform`、`device_id` |
| 修改密码 | `auth.password_changed` | `device_id` |
| 被挤下线，或改密后其他终端下线 | `auth.kicked` | `platform`、`device_id`（被下线的终端）、`reason` |
| 本人让其他终端下线 | `auth.device_logout` | 同上 |
| 刷新令牌被重复使用 | `auth.refresh_reused` | `device_id` |
| 登录、刷新令牌时上报的别的账号的设备 ID 已被远程擦除 | `auth.device_wiped` | `device_id`（被擦除的终端）、`by_device_id`（收到指令的终端：登录或刷新的人在那台机器上的设备 ID，第一次登录的没有）；对象是这个终端所属的账号，操作人是登录或刷新的人；几个终端都被擦除的各写一条 |
| 提交、修改注册申请 | `auth.register_submitted`、`auth.register_updated` | `username`、`name`、`dept_id`，修改时另有 `old_username` |

- 上表是 `detail`；操作人和来源 IP 在日志自己的字段里。操作人就是本人，对象 `target` 是 `user:<id>`，对象说明是“姓名（工号）”。
- 工号还没有账号时（工号不存在、注册申请还没通过）、来源 IP 不在允许网段时，操作人 ID 为 0，没有 `target`，对象说明是工号；修改注册申请的 `target` 是 `registration:<id>`。

- 普通用户的登录记录也写进 audit\_log（每天约 500–2000 条），与管理员操作共用一条哈希链。
- 管理员的操作（强制下线、重置密码、解锁、注册审核）由「管理后台与审计 · 管理后台接口」写入。
- 后台“登录与终端管控”页的锁定账号列表、最近登录时间都从这些记录和 users 表取。
- 浏览器端登录时建立单点登录会话不另写日志（`auth.login` 已记）；会话结束记 `sso.logout`（[sso.md](../sso.md)）。

## 安全

- 密码、令牌、Cookie 不写进任何日志（含操作日志和服务日志）。
- 所有接口只走 HTTPS；浏览器端页面的内容安全策略见技术设计「页面安全」。
- 手机端的刷新令牌、本地库密钥都只放系统密钥库保护的存储里；退出登录清除刷新令牌，远程擦除时删除本地库和密钥（「即时通讯 · 聊天、同步与本地库」）。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **改密后的当前终端**：保持登录，只让其他终端下线（改密的人就在这台终端上，不必再输一次密码）。
- **修改密码时输错旧密码**：计入失败次数（防止借改密页猜密码）。
- **不存在的工号**：也计入失败次数，计数放 Redis、最后一次输错后 15 分钟过期（不借剩余次数暴露账号是否存在）。
- **字段长度**：姓名、职务最多 32 字，申请说明最多 200 字，终端名称最多 64 字，手机号 11 位数字（够用且便于界面排版）；工号最多 32 个字符。超长返回 `invalid_request`，`fields` 里对应字段为 `too_long`。
- **提示文案**：账号锁定、停用、IP 限制、终端数达上限、设备已擦除的提示用「POST /api/v1/auth/login」错误表里草拟的短句（原型没有画，按界面规则写）。
- **超出终端数上限**：默认挤掉同类最早登录的终端，管理员可改为拒绝新登录（需求写的是新登录挤掉旧终端，后台原型另有“拒绝新登录”）。
- **管理后台重新取角色**：每次进入和每 5 分钟一次（后台接口实时校验，菜单晚一点消失不影响安全）。

## 实现说明

- 「开放平台与统一认证 · OIDC 身份提供」已接上：浏览器端登录时建立单点登录会话，退出、下线、改密、停用时结束，和吊销令牌在同一个事务里（单点退出通知由「CAS、单点退出与签名密钥」接上）。
- 有账号的工号锁定时，users 表另记锁定时间 `locked_at` 和最后一次输错密码的来源 IP `failed_ip`（技术设计之外补的列），给后台的锁定账号列表用。
- 管理后台停用账号、重置密码、远程擦除时，在同一个事务里吊销令牌和全部设备证书（含当时没有登录的终端的证书），提交后再通知终端。
- 登录限制与密码策略取后台保存的系统参数（[admin.md](admin.md#实现说明)），没保存过的用默认值。
- 「即时通讯 · 网关、会话与消息写入」已接上：挤下线、改密、本人让终端下线、退出、刷新令牌被盗用时推送 `kicked` 并断开 WebSocket；终端列表的 `online` 取网关的连接表，`client_version`、建连时的 IP 和 `last_seen_at` 在建连和断开时写（服务异常退出时 `last_seen_at` 停在最近一次建连的时间，见 [ws.md](../ws.md#实现说明)）。
- 「即时通讯 · Redis 与异步任务框架」已接上：
  - 频率限制按「频率限制」一节的表实现（`server/internal/ratelimit`，计数放 Redis），同一行的几个接口共用一个计数。`POST /auth/refresh` 按刷新令牌里的会话计数（一个终端一个会话），令牌格式不对时按来源 IP。Redis 不可用时放行（就绪检查此时已失败），记服务日志。
  - 不存在的工号、还没有账号的注册申请的失败计数放 Redis（键里只存工号的哈希）：Redis 重启后清零，和原来放内存时一样。

- 注册页的部门列表、提交时的部门校验、`GET /api/v1/auth/me` 里部门管理员的部门名称，都由组织模块（`server/internal/org`）给出，和通讯录读同一份部门数据和隔离规则（[org.md](org.md#实现说明)）；已删除的部门不列、不给名称。
- 数据库迁移用 `imserver migrate`；`imserver serve` 发现库没迁移到最新版本时拒绝启动（[server/migrations/README.md](../../../server/migrations/README.md)）。
- 只认连接的对端地址作为来源 IP，不信任 `X-Forwarded-For` 等头：im-server 自己终止 TLS、自己提供网页，前面没有反向代理（技术设计「关键取舍」）。

## 待确认

1. **频率限制的数值**：技术设计只说登录要限频，没给数值；「频率限制」表是草案值。手机经单位 Wi-Fi 的网关做地址转换时，多人共用一个出口 IP，按 IP 的限额可能误伤，需按实际网络调整。由信息技术部门定：「账号、组织与登录 · 账号、登录与终端」实现时与信息技术部门确认单位的网络出口情况。
2. **工号的大小写**：文档没写。实现：登录按原样比对，`IT0002` 与 `it0002` 是两个不同的写法，只差大小写的按工号不存在处理；建账号和注册时不区分大小写查重，所以不会出现只差大小写的两个工号（注册时返回 `username_taken`）。
3. **内置管理员 `admin` 怎么建**：技术设计写了内置管理员只能本人改密或用 `imctl admin reset-password` 重置，没写初始账号怎么来。实现：装好后在服务器上执行 `imctl admin create`，见「内置管理员」。要定的是：初始密码要不要设有效期（现在不设）；`imctl install` 要不要在安装的最后自动执行这一步。
4. **退出登录时访问令牌已过期**：实现：只要会话还有效（刷新令牌未过期、未吊销），也吊销这个会话，刷新令牌随之作废；接口桩只认未过期的访问令牌。
5. **带着已被远程擦除的设备 ID 登录**：实现与接口桩相同，不论这台设备属于哪个账号都返回 `device_wiped`，账号已经停用的也一样；只有它所属的账号登录时擦除进度才改为已送达。
6. **部门管理员的部门已被删除**：实现：`GET /api/v1/auth/me` 不列这条角色。部门删除时是否同时撤销任命，由「组织、通讯录与可见性」定。
7. **接口桩的待确认 1–4**（[stub.md](../stub.md#待确认)：刷新后旧访问令牌立即失效；第 5 次直接返回 `account_locked`；退出用关闭码 1000；盗用时以 4001 断开、不推 `kicked`）：实现与接口桩相同，确认后写进本文和 [ws.md](../ws.md)。
8. **新密码能否与当前密码相同**：文档没写。实现：允许（没有对应的 `failed_rules` 规则名，不自行增加）。
9. **工号的格式和长度**：已定，和后台新建人员相同（[admin.md](admin.md#时间和格式)）：1–32 个字符，只含字母、数字、`-` 和 `_`，否则返回 `invalid_request`，原因是 `too_long` 或 `invalid`。
10. **退出登录时连不上服务端**：文档没写。实现见「POST /api/v1/auth/logout」的“客户端的处理”：本机立即退出，联网后补上吊销，并在登录页告诉用户。要定的是：要不要提示用户；桌面端补上之前关掉程序时，是否要把待吊销的令牌加密保存下来、下次启动再补（现在不存，本机不留任何令牌）。
11. **新装系统的最上级部门叫什么**：文档没写谁来建、叫什么。实现：`imctl admin create` 建好，名称按原型用“本单位”，可以在后台改成单位的正式名称。要定的是：默认名称是否合适；要不要让运维在安装时填。
