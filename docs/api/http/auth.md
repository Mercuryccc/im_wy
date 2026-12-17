# 登录与账号接口（/api/v1/auth）

**状态**：草案。提供方 A 的「账号、登录与终端」，使用方 C 的「连接层、登录与注册页」、B 的「登录、会话列表、通讯录与“我的”」。

- 依据：技术设计「通信协议 · 连接生命周期」「安全设计 · 身份认证」，需求「账号来源」「登录与终端管控」「账号安全」，原型 Login、Register。
- 「账号、登录与终端」开工时，按本文写 Go 协议结构和接口桩，再把状态改为「接口桩」。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

| 方法与路径 | 用途 | 认证 |
| --- | --- | --- |
| `POST /api/v1/auth/login` | 登录，取得访问令牌、刷新令牌和设备 ID | 无 |
| `POST /api/v1/auth/refresh` | 用刷新令牌换新的访问令牌 | 刷新令牌 |
| `POST /api/v1/auth/logout` | 退出本终端的登录 | 访问令牌 |
| `POST /api/v1/auth/password` | 修改密码（含首次登录强制改密） | 访问令牌 |
| `GET /api/v1/auth/register/departments` | 自助注册时可选的部门 | 无 |
| `POST /api/v1/auth/register` | 提交注册申请 | 无 |
| `POST /api/v1/auth/register/status` | 查询自己的注册申请进度 | 工号 + 申请时设置的密码 |
| `PUT /api/v1/auth/register` | 修改审核中的申请，或按退回原因修改后重新提交 | 工号 + 申请时设置的密码 |

## 令牌与终端

| 项目 | 规则 |
| --- | --- |
| 访问令牌 | 随机串，以 `at_` 开头，有效 2 小时；服务端只存哈希，不是 JWT，客户端不解析 |
| 刷新令牌 | 随机串，以 `rt_` 开头，有效 30 天，绑定终端；每次刷新换发新的，旧的立即作废 |
| 浏览器端 | 刷新令牌放在 Cookie `im_rt` 里（`HttpOnly; Secure; SameSite=Strict; Path=/api/v1/auth/refresh`），前端读不到；访问令牌只放内存 |
| 桌面端 | 刷新令牌在响应体里返回，由客户端用 DPAPI 加密保存 |
| 终端类型 | `platform`：`windows`（桌面端）或 `web`（浏览器端）；安卓为 V2 |
| 终端数上限 | 每个账号每种终端类型默认 1 个，管理员可调。超过上限时，同类型最早登录的终端被挤下线：服务端吊销它的令牌，推送 `kicked`（`reason` 为 `same_platform_login`） |
| 立即失效 | 禁用账号、强制下线、移除终端时，该终端的访问令牌和刷新令牌立即失效 |

## 密码规则

- 默认规则：
  - 8 位以上；
  - 含大小写字母；
  - 含数字；
  - 不能与工号相同。
- 长度和复杂度由管理员在系统设置里调整，接口按当前设置校验。
- 违反规则时返回 `weak_password`，`details.failed_rules` 列出没满足的规则：

| 规则 | 含义 |
| --- | --- |
| `min_length` | 长度不够；`details.min_length` 给出当前要求的位数 |
| `upper_lower` | 没有同时包含大写和小写字母 |
| `digit` | 不含数字 |
| `not_username` | 与工号相同 |

## 失败计数与锁定

- 同一账号连续输错密码 5 次，锁定 15 分钟；登录成功后计数清零，锁定到期后计数也清零。
- 锁定期间即使密码正确也返回 `account_locked`。
- 以下接口的密码错误都计入同一个计数：
  - 登录；
  - 查询注册进度；
  - 修改注册申请；
  - 修改密码时输错旧密码（待确认）。
- 工号不存在时，接口返回和密码错误完全相同的结果（同样的错误码和剩余次数），不暴露账号是否存在。服务端对不存在的工号也计数，计数放 Redis，15 分钟过期（待确认）。

## POST /api/v1/auth/login

登录。成功后用返回的访问令牌和设备 ID 建立 WebSocket 连接。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `username` | string | 是 | 工号，即登录账号 |
| `password` | string | 是 | 密码 |
| `device.platform` | string | 是 | `windows` 或 `web` |
| `device.id` | string | 否 | 本机上次登录时得到的设备 ID；属于同一账号、同一终端类型时沿用，否则服务端新建设备 |
| `device.name` | string | 否 | 终端名称，供管理员在终端列表里识别，例如计算机名或浏览器名，最多 64 字 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `access_token` | string | 访问令牌 |
| `access_expires_in` | number | 访问令牌剩余有效时间，秒（7200） |
| `refresh_token` | string | 刷新令牌，只有桌面端返回；浏览器端通过 `Set-Cookie: im_rt=...` 下发 |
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
| `account_locked` | 403 | 连续输错 5 次，账号已锁定 | `locked_until`：解锁时间；`retry_after`：还需等待的秒数 | （原型未画，草拟）连续输错 5 次，账号已锁定，请 15 分钟后再试 |
| `registration_pending` | 403 | 注册申请还在审核中 | — | 工号 IT0040 的注册申请还在审核中，审核通过后才能登录。 |
| `registration_rejected` | 403 | 注册申请被退回 | `reason`：退回原因 | 工号 IT0040 的注册申请被退回：工号与人事记录不一致，请核对后重新申请。 |
| `account_disabled` | 403 | 账号已停用 | — | （草拟）账号已被停用，如有疑问请联系管理员 |
| `ip_not_allowed` | 403 | 当前 IP 不在允许登录的网段 | — | （草拟）当前网络不允许登录，请在单位内网的指定网段使用 |
| `invalid_request` | 400 | 缺少字段或 `platform` 不合法 | `fields` | — |
| `rate_limited` | 429 | 同一 IP 请求过于频繁 | — | — |

- `wrong_password` 用 HTTP 401，但含义是“账号或密码不对”，不是“令牌过期”。
- 客户端的通用拦截器要按错误码 `unauthorized` 判断是否刷新令牌，不要只看 HTTP 状态。

示例：

```http
POST /api/v1/auth/login
Content-Type: application/json

{"username": "IT0021", "password": "••••••••", "device": {"platform": "windows", "name": "WIN-7F3K2"}}
```

```json
{
  "access_token": "at_…",
  "access_expires_in": 7200,
  "refresh_token": "rt_…",
  "refresh_expires_in": 2592000,
  "device_id": "dv_…",
  "must_change_password": false,
  "user": {"id": 21, "username": "IT0021", "display_name": "李娜"}
}
```

```json
{"err": {"code": "wrong_password", "msg": "密码错误，还可尝试 2 次；连续输错 5 次锁定 15 分钟", "details": {"remaining_attempts": 2}}}
```

## POST /api/v1/auth/refresh

用刷新令牌换新的访问令牌。客户端在访问令牌到期前（建议剩余 5 分钟时）调用，或在收到 `unauthorized` 后调用一次。

请求：

- 浏览器端：不带请求体，浏览器自动带上 Cookie `im_rt`。
- 桌面端：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `refresh_token` | string | 是 | 刷新令牌 |
| `device_id` | string | 是 | 设备 ID，须与刷新令牌绑定的一致 |

响应 200：

- 字段同登录响应里的 `access_token`、`access_expires_in`、`refresh_token`（仅桌面端）、`refresh_expires_in`。
- 浏览器端通过 `Set-Cookie` 换发新的 `im_rt`。
- 新刷新令牌的到期时间沿用登录时算出的 30 天，不顺延（待确认）。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `unauthorized` | 401 | 刷新令牌无效、过期、已被吊销，或与设备不符；客户端回登录页 |

- 已经换发过的旧刷新令牌如果再次被使用，说明可能被盗用。
- 这时服务端吊销该终端的整个会话，并返回 `unauthorized`。

## POST /api/v1/auth/logout

退出本终端的登录：

- 吊销本终端的访问令牌和刷新令牌；
- 关闭本终端的 WebSocket 连接（不推送 `kicked`）；
- 浏览器端清除 Cookie `im_rt`。

桌面端退出登录不删除本地加密库，远程擦除才删除。

- 请求：带 `Authorization` 头，无请求体。
- 响应：204。令牌已失效时也返回 204，并清除 Cookie。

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
- 当前终端保持登录（待确认）。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `wrong_old_password` | 400 | 当前密码不对 | `remaining_attempts` |
| `account_locked` | 403 | 输错次数达到上限 | `locked_until`、`retry_after` |
| `weak_password` | 400 | 新密码不符合规则 | `failed_rules`、`min_length` |
| `unauthorized` | 401 | 访问令牌无效 | — |

### 首次登录强制改密

- 管理员创建账号或重置密码后，用户首次登录时 `must_change_password` 为 true。
- 在改密前，只能调用这三个接口：修改密码、登出、刷新。
- 其他 REST 接口返回 403 `password_change_required`；WebSocket 的 `auth` 也返回这个错误码。
- 自助注册的账号密码是本人设置的，不需要强制改密。

## GET /api/v1/auth/register/departments

自助注册页的“部门”下拉选项。不需要登录，只返回部门名称，不返回人员。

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
| `username` | string | 是 | 工号，即登录账号 |
| `phone` | string | 是 | 手机号，11 位数字 |
| `password` | string | 是 | 设置密码，按「密码规则」校验 |
| `note` | string | 否 | 申请说明，最多 200 字 |

响应 201：申请进度对象，见下一个接口。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `username_taken` | 409 | 该工号已有账号或已有申请；已申请的人应改用查询进度和修改申请 | — |
| `weak_password` | 400 | 密码不符合规则 | `failed_rules`、`min_length` |
| `invalid_request` | 400 | 字段缺失、超长，部门不存在或手机号格式不对 | `fields` |
| `rate_limited` | 429 | 同一 IP 提交过于频繁 | — |

## POST /api/v1/auth/register/status

用工号和申请时设置的密码查询申请进度。用 POST 是为了不把密码放进 URL。

请求：`{"username": "IT0040", "password": "••••••••"}`

响应 200（申请进度对象）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `status` | string | `pending`（审核中）、`approved`（已通过）、`rejected`（已退回） |
| `username`、`name`、`dept_id`、`dept_name`、`title`、`phone`、`note` | — | 申请时填写的内容，不含密码 |
| `submitted_at` | string | 提交时间；重新提交后为最近一次提交的时间 |
| `reviewed_at` | string \| null | 审核时间，未审核为 null |
| `reviewer.name`、`reviewer.role` | string | 审核人姓名和角色（如 `sysadmin`），未审核时 `reviewer` 为 null |
| `reject_reason` | string \| null | 退回原因，仅 `rejected` 时有值 |

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `wrong_password` | 401 | 工号或密码错误，计入失败次数；工号不存在时返回同样结果 |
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
| `already_approved` | 409 | 申请已通过，直接登录即可 |
| `username_taken` | 409 | 改后的工号已有账号或申请 |
| `weak_password`、`invalid_request` | 400 | 同提交申请 |

## 日志与安全

- 密码、令牌、Cookie 不写进任何日志。
- 登录成功、失败、锁定、改密、被挤下线都写入安全日志，供后台“登录与终端管控”查看。
- 管理员的操作（强制下线、重置密码）由「管理后台与审计 · 管理后台接口」写入操作日志。
- 所有接口只走 HTTPS；浏览器端页面的内容安全策略见技术设计「页面安全」。

## 待确认

1. **刷新令牌是否滑动续期**：本文按“换发新令牌但到期时间不变”（登录后满 30 天必须重新登录）。如希望常用的终端不掉线，可改为每次刷新顺延 30 天。
2. **改密后当前终端是否保持登录**：本文保持登录，只踢其他终端。
3. **修改密码时输错旧密码是否计入锁定**：本文计入。
4. **不存在的工号也计数**：本文计数，避免借剩余次数判断账号是否存在，计数放 Redis。
5. **注册页的部门列表**：不登录即可看到全部部门名称。如果有部门要对外隐藏（可见性规则中的部门隔离），需要确认这个列表是否也要隐藏。
6. **字段长度**：姓名、职务最多 32 字，申请说明最多 200 字，终端名称最多 64 字，手机号为 11 位数字，均为草拟。
7. **账号锁定、停用、IP 限制的提示文案**：原型没有画，表中是按界面规则草拟的短句。
8. **登录接口的频率限制**：技术设计只说登录要限频，没给数值；「账号、登录与终端」实现时定具体限额并写进本文。
