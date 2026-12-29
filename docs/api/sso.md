# 统一认证（OIDC、CAS、单点退出、统一登录页、工作台免密打开）

**状态**：已实现（`server/internal/sso`；工作台的登录码由「工作台 · 工作台应用列表与免密打开」签发）；接口桩（`IM_STUBS=on`）仍保留，单点退出通知不真的发出，桩里的行为和不模拟的部分见 [stub.md](stub.md)。提供方 A 的「开放平台与统一认证 · OIDC 身份提供」「开放平台与统一认证 · CAS、单点退出与签名密钥」；使用方：接入统一认证的内网系统；C 的「开放平台与统一认证 · 统一登录页与群机器人界面」（统一登录页接口）；A 的「工作台 · 工作台应用列表与免密打开」（免密打开地址）、C 的「工作台 · 工作台页」。

- 依据：技术设计「统一认证」「应用与凭证」「工作台应用入口」「安全与审计」「数据模型」（apps、sso\_sessions；授权码和票据存 Redis）「网络与端口」（出站到单点退出地址），需求「开放平台与第三方对接 · 统一认证」「开放平台与第三方对接 · 工作台应用」「安全 · 第三方接入」，原型 Login（从接入系统跳转来的状态）、AdminDirSync、AdminApps、Workbench。
- 接入系统在后台“应用与机器人”登记为勾选了“单点登录”的应用，统一认证的设置（会话时长、单点退出开关、免密打开开关、签名密钥）见 [http/apps.md](http/apps.md)。
- OIDC、CAS 接口照各自的标准实现，**错误格式也按标准**（OAuth 的 `{error, error_description}`、CAS 的 XML），不用本系统的 `{"err": …}`；只有 `/api/v1/sso/...` 用本系统的格式。
- Go 结构见 `server/internal/protocol/sso.go`。文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /.well-known/openid-configuration` | OIDC 发现文档 | 任何人 | 不写 |
| `GET /oauth2/jwks` | id\_token 验签公钥（JWKS） | 任何人 | 不写 |
| `GET`、`POST /oauth2/authorize` | OIDC 授权码流程入口，浏览器跳转 | 员工的浏览器 | 写（`sso.login`） |
| `POST /oauth2/token` | 用授权码换 id\_token 和访问令牌 | 接入系统后端；没有后端的系统用 PKCE | 写（`sso.code_exchange`） |
| `GET`、`POST /oauth2/userinfo` | 取用户信息 | 带 `/oauth2/token` 发的访问令牌 | 不写 |
| `GET /cas/login` | CAS 登录入口，浏览器跳转 | 员工的浏览器 | 写（`sso.login`） |
| `GET /cas/serviceValidate` | CAS 2.0 票据校验 | 接入系统后端 | 写（`sso.code_exchange`） |
| `GET /cas/p3/serviceValidate` | CAS 3.0 票据校验（带属性） | 接入系统后端 | 写（`sso.code_exchange`） |
| `GET /cas/logout` | 退出单点登录，通知已登录的系统 | 员工的浏览器 | 写（`sso.logout`） |
| `GET /api/v1/sso/requests/{req_id}` | 统一登录页：取接入系统名称和请求状态 | 统一登录页（不需要登录） | 不写 |
| `POST /api/v1/sso/login` | 统一登录页：提交工号和密码，登录后跳回接入系统 | 统一登录页（不需要登录） | 写（`sso.login`） |
| `GET /sso/workbench` | 工作台免密打开：校验一次性登录码，建立单点登录会话，跳到接入系统 | 员工的浏览器（由客户端打开） | 写（`sso.login`） |

- 单点退出通知由服务端主动发出（不是本系统的接口），见「单点退出」。
- 浏览器端登录聊天、退出聊天时同时建立、结束单点登录会话；这两个接口在 [http/auth.md](http/auth.md)，会话的规则见「单点登录会话」。

## 基本概念

| 概念 | 说明 |
| --- | --- |
| 接入系统 | 在后台登记、权限范围含 `sso:login` 的应用。每个接入系统选一种协议：`oidc` 或 `cas`（[http/apps.md](http/apps.md) 的 `sso_protocol`） |
| client\_id | OIDC 的 client\_id 就是应用的 `app_id`；client\_secret 就是 `app_secret`（轮换后旧 secret 24 小时内仍有效） |
| 回跳地址白名单 | 应用登记的“登录回跳地址”（`redirect_uris`）：OIDC 的 `redirect_uri`、CAS 的 `service` 必须在其中 |
| 可登录范围 | 应用的可见范围（`visible_scope`）：范围外的人登录时显示“无权访问” |
| 单点登录会话 | 浏览器里的单点登录状态，Cookie `im_sso`，见下节。浏览器端登录聊天时同时建立，但有效期与聊天的登录（[http/auth.md](http/auth.md)）各算各的 |
| 登录请求 | 浏览器从接入系统跳来、还没完成登录时，服务端暂存的请求（Redis，10 分钟），统一登录页按 `sso_req` 参数取它 |

地址（以服务器名 `im.local` 为例，取服务器证书里的内网 DNS 名称）：

| 用途 | 地址 |
| --- | --- |
| 签发方（issuer） | `https://im.local` |
| OIDC 发现 | `https://im.local/.well-known/openid-configuration` |
| CAS 前缀 | `https://im.local/cas` |
| 统一登录页 | `https://im.local/login`（C 的登录页，带 `sso_req` 或 `sso_error` 参数时显示统一认证状态） |

- 只走 HTTPS；接入系统后端调用 `/oauth2/token`、`/oauth2/userinfo`、`/cas/*serviceValidate` 时要信任内网根证书（同 [open.md](open.md#接入前提)）。
- 签发方取服务器证书里的第一个域名，证书里没有域名时才取第一个 IP（和 HTTPS 端口），不看请求里的主机名；要固定成别的地址时，给 im-server 和 im-worker 设环境变量 `IM_SSO_ISSUER`，写成 `https://主机名[:端口]`，结尾不带 `/`。
- `im_sso` 只对浏览器当时访问的主机名有效，接入系统总是跳到签发方的地址。所以员工要用签发方的地址打开聊天才能免密；用 IP 或证书里的其他主机名打开的，要在统一登录页再输一次密码，退出聊天也只结束当时那个主机名下的会话。部署时对员工只公布一个地址，和签发方一致。
- issuer 一经接入系统配置不能随意改：服务器名变化后，所有接入系统都要更新配置。

## 单点登录会话

| 项目 | 规则 |
| --- | --- |
| Cookie | `im_sso=<随机串>; HttpOnly; Secure; SameSite=Lax; Path=/; Max-Age=<会话剩余有效秒数>`；值是 32 字节随机数，库里只存哈希。它和聊天的刷新令牌 Cookie `im_rt`（[http/auth.md](http/auth.md#令牌与终端)）是两个 Cookie，互不替代 |
| 存储 | sso\_sessions 表：用户、建立方式、记在哪个聊天终端下（设备 ID，可空）、创建时间、登录时间、到期时间、最近使用时间、已登录的接入系统（OIDC 的 `sid`、CAS 的票据）、吊销时间 |
| 有效期 | 默认 8 小时（可选 4、8、12 小时），从登录时间（输入密码或工作台免密打开的时间）算起，不顺延；聊天的刷新令牌续期不延长它 |
| 空闲超时 | 默认 2 小时（可选 30 分钟、1、2、4 小时）：从建立时或最近一次用它登录接入系统时算起，超过这么久没有用它登录任何接入系统即失效；在聊天里的使用不算 |
| 建立 | 见下节「建立」 |
| 使用 | `/oauth2/authorize`、`/cas/login` 看到有效会话时直接签发授权码或票据，不再要密码；同一浏览器打开第二个接入系统不用再输密码 |
| 结束 | 见「单点退出 · 触发」；会话自然到期时不发退出通知 |

- 修改有效期只影响之后新建的会话；空闲超时按当前设置判断。
- 有效会话还要求用户是启用状态；账号停用后会话立即失效。
- 会话到期后，浏览器端的聊天仍然登录着（聊天靠 `im_rt`），但打开接入系统要在统一登录页重新输密码；从工作台点开仍然免密。

### 建立

| 方式 | 何时 | 记在哪个聊天终端下 |
| --- | --- | --- |
| 统一登录页 | `POST /api/v1/sso/login` 成功 | 不记 |
| 浏览器端登录聊天 | `POST /api/v1/auth/login` 成功，`device.platform` 为 `web`，且 `must_change_password` 为 false（[http/auth.md](http/auth.md#post-apiv1authlogin)）；管理后台的登录走同一接口，也一样 | 这个浏览器终端 |
| 工作台免密打开 | `GET /sso/workbench` 校验通过，见「工作台免密打开」 | 签发登录码的终端 |

- 建立时下发 `Set-Cookie: im_sso=…`；浏览器端登录聊天时，它和 `im_rt` 在同一个响应里下发。
- 浏览器已带着**同一账号**的有效会话：沿用它，`sid` 不变，已登录的接入系统不受影响。输入了密码的（统一登录页、登录聊天）把登录时间和到期时间按这次重新计算、刷新最近使用时间，并重新下发 Cookie；工作台免密打开只刷新最近使用时间。沿用时会话改记在这次的聊天终端下（统一登录页不改）。
- 浏览器带着**另一个账号**的有效会话：先按单点退出结束它（发退出通知），再为新账号建立。
- 登录聊天失败（密码错误、锁定、终端数已满等），或登录成功但须先改密码时，不建立会话，也不动浏览器里原有的会话。须先改密码的账号改完密码后，下次输入密码登录（聊天或统一登录页）时再建立。
- 浏览器端登录聊天建立会话不另写单点登录的操作日志（`auth.login` 已记）；之后用它登录接入系统按 `sso.login` 记，方式为 `session`。

## 登录流程

### OIDC（授权码流程）

1. 接入系统把浏览器跳到 `/oauth2/authorize?response_type=code&client_id=…&redirect_uri=…&scope=openid%20profile&state=…&nonce=…`（没有后端的系统加 `code_challenge`）。
2. 服务端校验参数，然后：
   - 浏览器有有效的单点登录会话、用户在可登录范围内：直接 302 跳回 `redirect_uri?code=…&state=…`。
   - 有会话但用户不在范围内：302 到统一登录页 `/login?sso_req=<请求 ID>`，页面显示“无权访问”。
   - 没有会话：暂存登录请求，302 到 `/login?sso_req=<请求 ID>`。
3. 统一登录页用 `GET /api/v1/sso/requests/{req_id}` 取接入系统名称，显示“某系统请求用你的账号登录”；员工输入工号和密码，页面调 `POST /api/v1/sso/login`，拿到 `redirect_url` 后跳过去（“登录并返回该系统”）。
4. 接入系统后端用授权码调 `/oauth2/token` 换 id\_token 和访问令牌；需要时再调 `/oauth2/userinfo`。

### CAS

1. 接入系统把浏览器跳到 `/cas/login?service=<接入系统地址>`。
2. 有有效会话且在范围内：302 到 `service?ticket=ST-…`；否则同 OIDC 走统一登录页，登录后跳到 `service?ticket=ST-…`。
3. 接入系统后端调 `/cas/serviceValidate` 或 `/cas/p3/serviceValidate` 校验票据，得到工号和属性。

## OIDC

### GET /.well-known/openid-configuration

发现文档，接入系统按它自动配置。

```json
{
  "issuer": "https://im.local",
  "authorization_endpoint": "https://im.local/oauth2/authorize",
  "token_endpoint": "https://im.local/oauth2/token",
  "userinfo_endpoint": "https://im.local/oauth2/userinfo",
  "jwks_uri": "https://im.local/oauth2/jwks",
  "response_types_supported": ["code"],
  "response_modes_supported": ["query"],
  "grant_types_supported": ["authorization_code"],
  "subject_types_supported": ["public"],
  "id_token_signing_alg_values_supported": ["RS256"],
  "scopes_supported": ["openid", "profile"],
  "claims_supported": ["sub", "name", "preferred_username", "employee_no", "dept_id", "dept_name", "depts", "auth_time", "nonce", "sid"],
  "token_endpoint_auth_methods_supported": ["client_secret_basic", "client_secret_post", "none"],
  "code_challenge_methods_supported": ["S256"],
  "backchannel_logout_supported": true,
  "backchannel_logout_session_supported": true,
  "request_parameter_supported": false,
  "request_uri_parameter_supported": false
}
```

- 不支持：隐式流程和混合流程（`response_type` 只能是 `code`）、`request` 和 `request_uri` 参数、刷新令牌、`end_session_endpoint`、动态注册。OIDC 接入系统要让员工退出整个单点登录时，也把浏览器跳到 `/cas/logout`。

### GET /oauth2/jwks

id\_token 和退出令牌的验签公钥，含当前密钥和轮换后 24 小时内的旧密钥。

```json
{"keys": [
  {"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "k-20270111-01", "n": "…", "e": "AQAB"},
  {"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "k-20261221-01", "n": "…", "e": "AQAB"}
]}
```

- 响应带 `Cache-Control: max-age=300`；接入系统遇到不认识的 `kid` 时应重新拉取。
- 内部错误（例如解不开签名密钥）：HTTP 500，`{"error": "server_error", …}`。
- `/oauth2/`、`/.well-known/` 下没有的路径和不支持的方法：HTTP 404，`{"error": "invalid_request", "error_description": "接口不存在"}`。

### GET、POST /oauth2/authorize

浏览器跳转的入口。`POST` 时参数放在 `application/x-www-form-urlencoded` 请求体里，含义相同。

查询参数：

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `response_type` | 是 | 固定为 `code` |
| `client_id` | 是 | 应用的 `app_id` |
| `redirect_uri` | 是 | 必须与登记的某个回跳地址**完全相同**（含路径和查询参数，不做通配） |
| `scope` | 是 | 必须含 `openid`；含 `profile` 时才给姓名、工号、部门等声明 |
| `state` | 建议 | 原样带回，接入系统用它防跨站请求伪造 |
| `nonce` | 否 | 原样写进 id\_token |
| `code_challenge` | 没有后端的系统必填 | PKCE：`BASE64URL(SHA256(code_verifier))` |
| `code_challenge_method` | 同上 | 只支持 `S256` |
| `prompt` | 否 | `none`：没有会话时不显示登录页，直接回跳 `error=login_required`；`login`：即使有会话也要重新输入密码。其他值忽略 |
| `max_age` | 否 | 秒；会话的登录时间早于它时要求重新输入密码 |
| `login_hint` | 否 | 工号，统一登录页预先填进账号框；超过 32 个字符的忽略 |
| `id_token_hint` | 否 | 以前拿到的 id\_token，表示要的就是这个人（只看 `sub`，不验签名，过期的也认）。当前会话是另一个人，或看不出是谁时，按没有会话处理：`prompt=none` 跳回 `login_required`，否则去统一登录页输密码；在那里换了另一个人登录的，会话照样建立，但不签发授权码，跳回 `login_required` |

- 按来源 IP 限每分钟 60 次，同一个单点登录会话每分钟 30 次，都和 `/cas/login` 共用一个计数；超过时直接返回 429（本系统的格式，带 `Retry-After`），不跳转。
- `state`、`nonce` 各最多 2048 字节，其他参数最多 4096 字节；要暂存的内容合起来最多 8 KB。超过时按 `invalid_request` 跳回，`state` 照样带回，超过 4096 字节的才不带。请求行和请求头合起来最多 96 KB，超过返回 431；HTTP/2 上单独一个地址或请求头就超过的，直接断开这条连接，没有响应（各接口都一样）。各参数都到上限、全部写成 `%XX` 也放得下。

处理结果：

| 情况 | 结果 |
| --- | --- |
| `client_id` 不存在，或 `redirect_uri` 不在白名单 | **不跳回接入系统**（防止被利用跳到任意地址），302 到 `/login?sso_error=invalid_client` 或 `invalid_redirect_uri` |
| 应用已停用，或没有 `sso:login` 权限、协议不是 `oidc` | 302 到 `/login?sso_error=app_unavailable` |
| 带了 `request` 或 `request_uri` | 302 到 `redirect_uri?error=request_not_supported&state=…` 或 `request_uri_not_supported` |
| `response_type` 不是 `code` | 302 到 `redirect_uri?error=unsupported_response_type&state=…` |
| `scope` 不含 `openid` | 302 到 `redirect_uri?error=invalid_scope&state=…` |
| 其他参数不对（没有后端的系统没带 PKCE、`code_challenge_method` 不是 `S256`、`code_challenge` 不是 43 个字符、`max_age` 不是非负整数、参数重复或太长） | 302 到 `redirect_uri?error=invalid_request&error_description=…&state=…` |
| `prompt=none` 且没有有效会话 | 302 到 `redirect_uri?error=login_required&state=…` |
| `prompt=none` 且不在可登录范围 | 302 到 `redirect_uri?error=access_denied&state=…` |
| 有有效会话、在范围内、不要求重新登录 | 签发授权码，302 到 `redirect_uri?code=…&state=…` |
| 有有效会话但不在范围内 | 302 到 `/login?sso_req=…`，统一登录页显示“无权访问” |
| 没有有效会话，或要求重新登录 | 暂存登录请求，302 到 `/login?sso_req=…` |
| 内部错误（例如 Redis 不可用） | 302 到 `redirect_uri?error=server_error&state=…`；`client_id`、`redirect_uri` 还没核对完时直接返回 500 |

- 回跳地址自己带的查询参数原样保留，`code`、`state` 接在后面。

授权码：

- 随机串，存 Redis，**5 分钟有效、只能用一次**（取用即删除）；绑定 `client_id`、`redirect_uri`、用户、会话、`nonce` 和 PKCE 参数。
- 签发授权码即算一次单点登录：把这个接入系统记进会话的已登录系统，写操作日志。

### POST /oauth2/token

接入系统用授权码换令牌。请求体 `application/x-www-form-urlencoded`。

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `grant_type` | 是 | 固定为 `authorization_code` |
| `code` | 是 | 授权码 |
| `redirect_uri` | 是 | 必须与申请授权码时的完全相同 |
| `client_id` | 视认证方式 | 用 `client_secret_post` 或没有后端（`none`）时必填 |
| `client_secret` | 视认证方式 | `client_secret_post` 时填；也可以用 HTTP Basic（`client_secret_basic`）：`Authorization: Basic base64(client_id:client_secret)` |
| `code_verifier` | 用了 PKCE 时必填 | PKCE 原文，43–128 个字符 |

客户端认证：

- **有后端的系统**（登记时 `oidc_public_client` 为 false）：必须带 client\_secret；用了 PKCE 也要带。
- **没有后端的系统**（`oidc_public_client` 为 true）：不带 secret，必须用 PKCE。
- 应用设了 IP 白名单时，有后端的系统调用本接口的来源 IP 必须在白名单里；没有后端的系统从员工浏览器调用，不检查 IP。
- **跨源**：没有后端的系统从自己的网页里调 `/oauth2/token`、`/oauth2/userinfo`、`/oauth2/jwks` 和发现文档，服务端对这四个地址返回 `Access-Control-Allow-Origin`，只给启用中的“没有后端”的 OIDC 应用登记的回跳地址所在的来源（协议、主机、端口都相同），其他网站没有；不返回 `Access-Control-Allow-Credentials`。预检允许 `Authorization`、`Content-Type` 请求头。

响应 200（带 `Cache-Control: no-store`）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `access_token` | string | 访问令牌，以 `sat_` 开头的随机串，只能用来调 `/oauth2/userinfo`；存 Redis，10 分钟有效 |
| `token_type` | string | `Bearer` |
| `expires_in` | number | 访问令牌有效时间，秒（600） |
| `id_token` | string | 签名的 JWT，见「id\_token」 |
| `scope` | string | 实际授予的范围，如 `openid profile` |

- 不发刷新令牌：接入系统自己维护登录状态，过期后重新走一次授权（有会话时不用输密码）。

失败（OAuth 格式，HTTP 400；客户端认证失败为 401）：

```json
{"error": "invalid_grant", "error_description": "授权码无效、已过期或已使用"}
```

| error | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 缺少参数 |
| `invalid_client` | 401 | client\_id 不存在、secret 不对、应用已停用，或来源 IP 不在白名单 |
| `invalid_grant` | 400 | 授权码无效、过期、已使用，`redirect_uri` 对不上，或 PKCE 校验失败 |
| `unauthorized_client` | 400 | 应用没有 `sso:login` 权限或协议不是 `oidc` |
| `unsupported_grant_type` | 400 | `grant_type` 不是 `authorization_code` |

- 授权码取出来就作废，后面的检查（`redirect_uri`、PKCE 等）没通过时也要重新走一次授权。申请时没带 `code_challenge` 却带了 `code_verifier` 的按 PKCE 校验失败处理。
- 签发授权码以后单点登录会话已结束，或账号已停用的，返回 `invalid_grant`。
- 用 HTTP Basic 认证失败时带 `WWW-Authenticate: Basic`。
- 同一个授权码被第二次使用时，除了返回 `invalid_grant`，还吊销第一次用它换出的访问令牌（OAuth 2.0 的建议做法）。

### GET、POST /oauth2/userinfo

请求头 `Authorization: Bearer sat_…`，响应 200 为用户声明（字段同 id\_token 的用户声明，只给 `scope` 授予的部分）：

```json
{"sub": "21", "name": "李娜", "preferred_username": "IT0002", "employee_no": "IT0002",
 "dept_id": 3, "dept_name": "信息技术部", "depts": [{"id": 3, "name": "信息技术部", "is_primary": true}]}
```

- 令牌无效或过期：HTTP 401，响应头 `WWW-Authenticate: Bearer error="invalid_token"`。
- 用户在令牌签发后被停用，或应用已停用：同样返回 401。

### id\_token

JWT，RS256 签名，头部 `kid` 指向 JWKS 里的密钥。

| 声明 | 类型 | 取值 |
| --- | --- | --- |
| `iss` | string | 签发方，`https://<服务器>` |
| `sub` | string | 用户 ID 的十进制字符串，如 `"21"`；同一个人永远不变，接入系统应按它对应本地账号 |
| `aud` | string | 接入系统的 client\_id |
| `exp` | number | 过期时间（Unix 秒）：签发后 10 分钟 |
| `iat` | number | 签发时间（Unix 秒） |
| `auth_time` | number | 单点登录会话的登录时间（Unix 秒）：最近一次输入密码（统一登录页或浏览器端登录聊天）的时间；从工作台免密打开建立的会话为打开的时间 |
| `nonce` | string | 授权请求里有 `nonce` 时原样带回 |
| `sid` | string | 单点登录会话的编号（不是 Cookie 值），单点退出时用它指明哪个会话 |
| `at_hash` | string | 访问令牌的哈希（OIDC 标准算法） |
| `name` | string | 姓名（users.display\_name），`profile` 时给 |
| `preferred_username` | string | 登录账号，即工号（users.username），`profile` 时给 |
| `employee_no` | string | 工号（users.employee\_no），`profile` 时给；普通账号与 `preferred_username` 相同，系统内置管理员没有工号，不给 |
| `dept_id` | number | 主部门 ID，`profile` 时给；没有主部门时不给 |
| `dept_name` | string | 主部门名称，`profile` 时给 |
| `depts` | object[] | 全部所属部门：`id`、`name`、`is_primary`，`profile` 时给 |

- 不给手机号、职务、角色；需要时有系统要接再加（只增不改）。
- 时间声明按 JWT 标准用 Unix 秒，不用 RFC 3339。

## CAS

支持 CAS 2.0 和 3.0 的登录、票据校验和退出；不支持代理票据（`/cas/proxy`、`/cas/proxyValidate`）和 CAS 1.0 的 `/cas/validate`。

### GET /cas/login

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `service` | 是 | 登录后跳回的地址。去掉查询参数和片段后，必须与登记的某个回跳地址完全相同（不同 CAS 客户端会在 service 里带当前页面的参数） |
| `renew` | 否 | `true`：即使有会话也要重新输入密码 |
| `gateway` | 否 | `true`：没有会话时不显示登录页，直接跳回 `service`（不带票据） |

处理结果：

| 情况 | 结果 |
| --- | --- |
| 没有 `service` | 302 到 `/login`（普通登录页） |
| `service` 不在白名单 | 302 到 `/login?sso_error=invalid_redirect_uri`，不跳回 |
| 应用已停用、没有 `sso:login` 权限或协议不是 `cas` | 302 到 `/login?sso_error=app_unavailable` |
| 有有效会话、在范围内、没有 `renew` | 签发票据，302 到 `service?ticket=ST-…`（`service` 已有查询参数时用 `&ticket=`） |
| 有有效会话但不在范围内 | 302 到 `/login?sso_req=…`，显示“无权访问” |
| 没有有效会话（`gateway=true` 除外），或 `renew=true` | 暂存登录请求，302 到 `/login?sso_req=…` |

- 按来源 IP 限每分钟 60 次，同一个单点登录会话每分钟 30 次，都和 `/oauth2/authorize` 共用一个计数；超过时返回 429，不跳转。
- `renew` 和 `gateway` 都为 `true` 时只看 `renew`。`service` 超过 4096 字节，或者暂存的内容超过 8 KB 时，按不在白名单处理。
- 几个应用登记了同一个地址时，用其中能用 CAS 登录的那个。

票据（ST）：`ST-` 加随机串，只含字母、数字和 `-`，存 Redis，**5 分钟有效、只能用一次**，绑定 `service` 原文、用户和会话；签发即算一次单点登录（写操作日志）。

### GET /cas/serviceValidate、GET /cas/p3/serviceValidate

接入系统后端校验票据。

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `service` | 是 | 必须与签发票据时的 `service` 原文完全相同 |
| `ticket` | 是 | 票据 |
| `renew` | 否 | `true` 时，只接受用户刚输入过密码签发的票据 |
| `format` | 否 | `XML`（默认）或 `JSON`，不区分大小写；其他值返回 `INVALID_REQUEST`，票据还能再用 |
| `pgtUrl` | 否 | 不支持代理，忽略 |

- 应用设了 IP 白名单时，来源 IP 必须在白名单里，否则按 `INVALID_SERVICE` 失败；没设时不限来源。
- 票据取出来就作废，后面的检查没通过时也要重新登录一次。
- 响应 `Content-Type: application/xml; charset=utf-8`（`format=JSON` 时是 `application/json; charset=utf-8`），HTTP 200（成功和失败都是 200，按 CAS 标准）。
- `/cas/serviceValidate`（2.0）只返回 `cas:user`；`/cas/p3/serviceValidate`（3.0）另返回属性。`cas:user` 是工号（users.username）。

3.0 成功：

```xml
<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas">
  <cas:authenticationSuccess>
    <cas:user>IT0002</cas:user>
    <cas:attributes>
      <cas:user_id>21</cas:user_id>
      <cas:name>李娜</cas:name>
      <cas:employee_no>IT0002</cas:employee_no>
      <cas:dept_id>3</cas:dept_id>
      <cas:dept_name>信息技术部</cas:dept_name>
      <cas:authenticationDate>2027-01-11T02:05:12Z</cas:authenticationDate>
      <cas:isFromNewLogin>true</cas:isFromNewLogin>
      <cas:longTermAuthenticationRequestTokenUsed>false</cas:longTermAuthenticationRequestTokenUsed>
    </cas:attributes>
  </cas:authenticationSuccess>
</cas:serviceResponse>
```

失败：

```xml
<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas">
  <cas:authenticationFailure code="INVALID_TICKET">票据无效、已过期或已使用</cas:authenticationFailure>
</cas:serviceResponse>
```

`format=JSON` 时字段相同，`user_id` 是字符串，`dept_id` 是数字：

```json
{"serviceResponse": {"authenticationSuccess": {"user": "IT0002", "attributes": {
  "user_id": "21", "name": "李娜", "employee_no": "IT0002", "dept_id": 3, "dept_name": "信息技术部",
  "authenticationDate": "2027-01-11T02:05:12Z", "isFromNewLogin": true, "longTermAuthenticationRequestTokenUsed": false}}}}
```

```json
{"serviceResponse": {"authenticationFailure": {"code": "INVALID_TICKET", "description": "票据无效、已过期或已使用"}}}
```

| code | 含义 |
| --- | --- |
| `INVALID_REQUEST` | 缺少 `service` 或 `ticket`，或者 `format` 不认识 |
| `INVALID_TICKET` | 票据不存在、过期、已使用，签发后账号已停用或单点登录会话已结束，或 `renew=true` 而票据不是刚输入密码签发的 |
| `INVALID_SERVICE` | `service` 与签发时不同，应用已停用，或来源 IP 不在白名单 |
| `INTERNAL_ERROR` | 服务端内部错误 |

### GET /cas/logout

结束这个浏览器的单点登录会话，按「单点退出」通知已登录的接入系统。

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `service` | 否 | 退出后跳去的地址；在回跳地址白名单里（同 `/cas/login` 的比较方法）才跳，否则 302 到 `/login` |

- 没有会话时也按成功处理，照样跳转。

## 单点退出

### 触发

| 触发 | 结束哪些会话 | 发退出通知 |
| --- | --- | --- |
| 浏览器访问 `/cas/logout` | 这个浏览器的会话 | 是 |
| 浏览器端退出聊天（`POST /api/v1/auth/logout`，[http/auth.md](http/auth.md#post-apiv1authlogout)） | 请求带着的 `im_sso` 指向的会话，以及记在这个浏览器终端下的会话；响应同时清除 `im_sso` Cookie（`Max-Age=0`） | 是 |
| 桌面端、手机端退出聊天 | 记在这个终端下的会话（经工作台免密打开建立的） | 是 |
| 聊天终端被下线：本人让它下线（含“让其他终端全部下线”）、被同类终端挤下线、它的刷新令牌被重复使用，登录、刷新时因为别的账号在这台机器上的终端已被远程擦除而被拒（`device_wiped`） | 记在这个终端下的会话 | 是 |
| 统一登录页、浏览器端登录聊天、`prompt=login`、`renew=true` 时换了另一个账号登录 | 原账号在这个浏览器的会话 | 是 |
| 账号被停用、修改密码、管理员重置密码、管理员对它的任一终端强制下线或远程擦除 | 该账号的全部会话 | 是 |
| 会话到期（有效期或空闲超时） | — | 否 |

- 退出聊天的请求里访问令牌已失效时（[http/auth.md](http/auth.md#post-apiv1authlogout) 照样返回 204），仍按 `im_sso` 结束这个浏览器的会话并清除 Cookie。
- 修改密码、管理员重置密码时结束全部会话，是为了不让旧会话继续登录接入系统；本人修改密码后，当前浏览器下次输入密码时再建立会话。
- 系统管理员在后台“统一认证”关闭“单点退出”后，会话照样结束，但不发退出通知。
- 退出通知经 outbox 和 RabbitMQ 交给 im-worker 发送；会话在请求里立即结束，对方没有响应不影响本次退出。

### 发往哪里

- 只发往应用登记的**单点退出地址**（`logout_url`，必须是 `https://`）；没登记的接入系统不发，停用的应用照样发（员工在那边可能还登录着）。服务端不连接任何其他地址，不跟随重定向（技术设计「安全与审计」）。
- 校验对方证书（信任内网根证书和操作系统证书库）；连接超时 5 秒，一次请求最多 5 秒，一条通知的全部请求（CAS 每张票据一个）最多 30 秒，超过按失败算。
- 按应用分在 4 条队列里（`sso.logout`、`sso.logout_2` 到 `sso.logout_4`），每条同时发 2 条通知：某个系统响应很慢时，只影响和它同一条队列的。
- 会话在哪一刻结束，就按那一刻的设置和登记决定发给谁；发送时地址已改的，发到新地址，已去掉的不再发。
- 按员工登录时用的协议发：登录以后应用改了协议，或者去掉了 `sso:login`，照样通知。
- 对方返回 2xx 算成功；否则按 10 秒、1 分钟、5 分钟、30 分钟重试，仍失败进入死信队列，后台“调用记录”显示失败，可手动“立即重发”（[http/apps.md](http/apps.md)）。

### OIDC 后端退出通知

按 OpenID Connect Back-Channel Logout 1.0：`POST <logout_url>`，`Content-Type: application/x-www-form-urlencoded`，请求体 `logout_token=<JWT>`。

退出令牌（RS256，与 id\_token 同一套密钥）：

| 声明 | 取值 |
| --- | --- |
| `iss` | 签发方 |
| `aud` | 接入系统的 client\_id |
| `iat` | 签发时间（Unix 秒） |
| `exp` | 签发后 2 分钟 |
| `jti` | 随机编号，接入系统可据此去重 |
| `sub` | 用户 ID（同 id\_token） |
| `sid` | 单点登录会话编号（同 id\_token） |
| `events` | `{"http://schemas.openid.net/event/backchannel-logout": {}}` |

- 每次重试都重新签发，`jti` 也换新的。
- 退出令牌不含 `nonce`。接入系统按 `sid` 结束对应的本地登录。

### CAS 退出请求

`POST <logout_url>`，`Content-Type: application/x-www-form-urlencoded`，参数 `logoutRequest` 为 SAML 格式（CAS 标准）；会话里记录的每张票据各发一次（每个系统最多记最近的 20 张，免得接入系统出错来回跳转时越积越多）。从最新的一张发起；对方对某一张返回 3xx、4xx 时接着发其余的，连不上、超时或返回 5xx 时不再发其余的；这次都按失败算，重试时全部重发：

```xml
<samlp:LogoutRequest xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" xmlns:saml="urn:oasis:names:tc:SAML:2.0:assertion"
  ID="LR-1b7f3c…" Version="2.0" IssueInstant="2027-01-11T09:31:08Z">
  <saml:NameID>IT0002</saml:NameID>
  <samlp:SessionIndex>ST-9d41c0b7…</samlp:SessionIndex>
</samlp:LogoutRequest>
```

- CAS 标准把退出请求发到登录时的 `service`；本系统只发到登记的单点退出地址（可以与 `service` 相同），没登记退出地址的接入系统收不到退出通知。

## 签名密钥

| 项目 | 规则 |
| --- | --- |
| 算法 | RSA 2048，RS256 |
| `kid` | `k-<创建日期>-<序号>`，例如 `k-20270111-01` |
| 保存 | 私钥用主密钥加密保存，随主备切换 |
| 轮换 | 系统管理员在后台“统一认证”轮换（[http/apps.md](http/apps.md)）；新密钥立即用于签名，旧密钥在 JWKS 里保留 24 小时供验签，之后删除 |
| 首个密钥 | im-server 第一次启动时生成 |

- 24 小时内再次轮换时，更早的旧密钥立即从 JWKS 删除（只保留一个旧密钥）。

## 统一登录页接口

统一登录页复用本系统登录页（C 的「开放平台与统一认证 · 统一登录页与群机器人界面」）。页面地址是 `/login`，参数：

| 参数 | 页面显示 |
| --- | --- |
| `sso_req=<请求 ID>` | 先调 `GET /api/v1/sso/requests/{req_id}`，按 `status` 显示“某系统请求用你的账号登录”或“无权访问” |
| `sso_error=invalid_client` | 接入系统没有登记。文案草拟：“该系统没有在本系统登记，无法用本系统账号登录，请联系信息技术部门。” |
| `sso_error=invalid_redirect_uri` | 回跳地址不在白名单。文案草拟：“该系统的登录地址没有登记，为了安全已停止登录，请联系信息技术部门。” |
| `sso_error=app_unavailable` | 应用已停用或没有开通单点登录。文案草拟：“该系统已停用单点登录，请联系信息技术部门。” |

### GET /api/v1/sso/requests/{req_id}

取登录请求的状态和接入系统名称。不需要登录；浏览器带着 `im_sso` Cookie（如果有）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `status` | string | `login_required`：要输入工号和密码；`access_denied`：当前会话的账号不在该系统的可登录范围。接入系统要求重新登录时（`prompt=login`、超过 `max_age`、CAS 的 `renew=true`）总是 `login_required`，可以换一个账号 |
| `app.id` | number | 接入系统的应用 ID |
| `app.name` | string | 接入系统名称，如“单点登录测试系统” |
| `app.icon_url` | string | 图标地址，没有时不出现 |
| `protocol` | string | `oidc` 或 `cas` |
| `login_hint` | string | 预填的工号，没有时不出现 |
| `user` | object | `access_denied` 时出现：当前会话的账号（`id`、`display_name`） |

```json
{"status": "login_required", "app": {"id": 5, "name": "单点登录测试系统"}, "protocol": "oidc"}
```

- 页面文案照原型 Login：“单点登录测试系统 请求用你的账号登录。登录后自动返回该系统；在本浏览器登录过一次，其他内网系统也不用再输入密码。”
- `access_denied` 时页面显示“无权访问”。文案草拟：“你（李娜）不在单点登录测试系统的可登录范围内，请联系信息技术部门开通。”

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `sso_request_not_found` | 404 | 请求不存在、已过期（10 分钟）、已经用它登录过，或回跳地址已从应用的登记里去掉。文案草拟：“登录请求已过期，请回到原系统重新登录。” |

### POST /api/v1/sso/login

在统一登录页输入工号和密码。成功后建立单点登录会话，返回跳回接入系统的地址。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `req_id` | string | 是 | 登录请求 ID（页面地址里的 `sso_req`） |
| `username` | string | 是 | 工号 |
| `password` | string | 是 | 密码 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `redirect_url` | string | 接入系统的回跳地址，已带授权码（`code`、`state`）或票据（`ticket`）；页面用 `location.href` 跳过去 |

同时下发 `Set-Cookie: im_sso=…`。浏览器已有会话时沿用或先结束，见「单点登录会话 · 建立」。

规则：

- 密码校验、失败计数和锁定与聊天登录**完全相同、共用一个计数**（[http/auth.md](http/auth.md) 的「失败计数与锁定」）；密码策略、登录 IP 段限制同样生效。
- 必须先改密码的账号不能单点登录，返回 `password_change_required`，页面提示先登录聊天工作台修改密码。
- 用户不在接入系统的可登录范围内：返回 `sso_access_denied`，**不建立会话**，写操作日志。
- 只接受 `Content-Type: application/json`（跨站页面无法不经预检发出），防止跨站伪造登录。
- 频率限制与 `POST /api/v1/auth/login` 相同。
- 页面提交前，如果这个浏览器还有聊天的“待吊销”记号（[http/auth.md](http/auth.md) 的 `POST /api/v1/auth/logout`），先补一次退出再调本接口：以后才补的话，会带上新的 `im_sso`，把刚建立的会话结束掉。本接口不影响聊天的登录，成功后不去掉记号，没补上的以后照常再补。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 缺少字段 | `fields` |
| `wrong_password` | 401 | 工号或密码错误（工号不存在时结果相同） | `remaining_attempts` |
| `account_locked` | 403 | 连续输错已锁定 | `locked_until`、`retry_after` |
| `registration_pending`、`registration_rejected` | 403 | 注册申请审核中、被退回 | 同 [http/auth.md](http/auth.md) |
| `account_disabled` | 403 | 账号已停用 | — |
| `ip_not_allowed` | 403 | 当前 IP 不在允许登录的网段 | — |
| `password_change_required` | 403 | 须先修改密码 | — |
| `sso_access_denied` | 403 | 不在该系统的可登录范围 | `app_name` |
| `sso_app_unavailable` | 403 | 接入系统在此期间被停用 | — |
| `sso_request_not_found` | 404 | 登录请求不存在或已过期 | — |
| `rate_limited` | 429 | 请求过于频繁 | — |

- `wrong_password`、`account_locked` 等错误码和提示文案与 [http/auth.md](http/auth.md) 相同，不在本模块重复定义。

## 工作台免密打开

桌面端、手机端（以及浏览器端）已登录聊天时，员工在工作台点开接入系统，不用再输密码（技术设计「工作台应用入口」）。浏览器端登录聊天时已经建立了单点登录会话，会话到期后从工作台点开仍然免密。

1. 客户端调工作台接口换一次性登录码和打开地址，见 [http/workbench.md](http/workbench.md)。
2. 客户端用系统浏览器（浏览器端用新窗口）打开地址：`https://<服务器>/sso/workbench?code=<一次性登录码>&app_id=<应用 ID>`。
3. 服务端校验登录码，在这个浏览器里建立单点登录会话，再跳到接入系统的工作台首页地址；接入系统发现未登录，按 OIDC 或 CAS 跳到本系统，此时已有会话，直接拿到授权码或票据，完成登录。

### GET /sso/workbench

查询参数（以 [http/workbench.md](http/workbench.md) 为准）：

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `code` | 是 | 一次性登录码 |
| `app_id` | 是 | 应用的数字 ID（apps.id，与工作台应用列表里的一致，不是开放接口用的字符串 `app_id`） |

校验与处理：

| 步骤 | 规则 | 不满足时 |
| --- | --- | --- |
| 1 | 应用存在、启用、有 `sso:login` 权限、登记了工作台首页地址（`home_url`） | 302 到 `/login?sso_error=app_unavailable` |
| 2 | 后台“从工作台免密打开”开关是开的 | 不建会话，302 到 `home_url`（走正常登录，要输密码） |
| 3 | 登录码存在、未过期（60 秒，见 [http/workbench.md](http/workbench.md#一次性登录码)）、未用过，是为这个 `app_id` 签发的，来源 IP 与签发时一致，且签发它的终端还登录着；取用即删除（Redis 原子取出并删除），不符时也作废 | 同上：不建会话，302 到 `home_url` |
| 4 | 登录码对应的用户仍是启用状态，且在应用的可登录范围内 | 不建会话，302 到 `home_url`（接入系统跳来后由统一登录页显示“无权访问”） |
| 5 | 建立单点登录会话，记在签发登录码的终端下（见「单点退出 · 触发」），下发 `im_sso` Cookie | — |
| 6 | 302 到 `home_url` | — |

- 登录码失效、已用过或不符时不另显示错误页：跳到 `home_url` 后，接入系统会把员工带到统一登录页输入密码，与关闭免密打开时的体验相同。
- 浏览器已有同一账号的有效会话时，沿用它，只刷新最近使用时间；已有**另一个账号**的会话时，先按单点退出结束它，再为新账号建立会话（见「单点登录会话 · 建立」）。
- 响应带 `Referrer-Policy: no-referrer` 和 `Cache-Control: no-store`；服务日志里不记录 `code`。
- 通过前 3 步的写操作日志（`sso.login`，方式记为“工作台”，结果记成功或失败原因）；前 3 步不满足的不写，员工随后在统一登录页登录时另有记录。
- 降级模式下服务端不可达，无法免密打开，也无法单点登录。

## 规则

### 访问控制

- 只有启用、权限范围含 `sso:login` 的应用能单点登录；应用停用后新的登录立即被拒绝（已在接入系统里登录的会话由接入系统自己维护，不受影响）。
- 可登录范围就是应用的可见范围；范围外的人登录时显示“无权访问”，写操作日志。
- 账号被停用后，它的单点登录会话立即失效。
- 回跳地址：OIDC 完全相同比较；CAS 去掉查询参数后比较；都只允许 `https://`（待确认 1）。

- 过期满 7 天的会话由定时任务 `sso_sessions` 每天 05:00 删除（多留 7 天是因为重发 CAS 退出请求要用里面的票据）（[http/monitor.md](http/monitor.md#定时任务)），`stats` 的键是 `sessions_deleted`；只删记录，不发退出通知。

### 可用性

- 统一认证随主备切换；授权码、票据、登录请求在 Redis，切换时可能丢失，员工重新点一次登录即可。
- 服务端不可用时接入系统无法新登录，已在接入系统里登录的会话不受影响；降级模式下不提供单点登录。

### 操作日志

每次单点登录都写操作日志：谁、哪个系统、时间、IP、结果（技术设计「统一认证 · 安全」）。动作命名按 [http/audit.md](http/audit.md#action-命名) 的规则：

| 动作 | 何时写 | 记什么 |
| --- | --- | --- |
| `sso.login` | 签发授权码或票据；统一登录页登录成功或失败；被拒绝（不在范围、账号停用、应用停用）；工作台免密打开。带着会话来、不在范围的，同一人同一应用 1 分钟只写一条 | 用户（工号不存在时记输入的工号）、应用、协议、方式（密码、已有会话、工作台）、IP、结果 |
| `sso.code_exchange` | `/oauth2/token`、`/cas/*serviceValidate`；同一应用同一 IP 同样的失败 1 分钟只写一条，`client_id` 不存在时不写 | 应用、用户、IP、结果 |
| `sso.logout` | 单点登录会话结束（触发见「单点退出」）；一个会话一条 | 用户、触发原因、IP；经 `/cas/logout` 退出、带着登记过的 `service` 时另有应用和协议。管理员的操作引起的 `actor_role` 为 `system`、不记 IP，是谁操作的看同时写的那条管理日志。因为别的账号的终端被远程擦除而结束的，是他自己登录、刷新时发生的，操作人记他自己，触发原因同样是 `device_wiped`，同时有一条 `auth.device_wiped` |
| `sso.logout_notify` | 每个接入系统的退出通知（`actor_role` 为 `system`），每试一次一条；同一条通知的几次 `target` 相同，都是 `sso_notice:<通知编号>` | 应用、用户、第几次、结果（`success`、`notify_retrying`、`notify_failed`）、对方返回的 HTTP 状态、耗时 |
| `sso.session.cleanup` | 定时清理过期的单点登录会话（自动任务，`actor_role` 为 `system`）；没有要清理的不写 | 清理的会话数 |

- 日志里不记密码、授权码、票据、令牌和 Cookie。
- `sso.login` 的结果取 [http/apps.md](http/apps.md#get-apiv1adminssologins) 的 `result`；统一登录页返回的其他错误（`ip_not_allowed`、`registration_pending`、`registration_rejected`、`password_change_required`）直接写错误码。缺少字段、登录请求已过期时不写。
- 系统管理员在后台“统一认证 · 最近登录”看最近 90 天的摘要（[http/apps.md](http/apps.md#get-apiv1adminssologins)）；完整记录在操作日志页查（[http/audit.md](http/audit.md)），也由系统管理员查看。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **`/oauth2/token` 的令牌时长**：访问令牌和 id\_token 都是 10 分钟，不发刷新令牌（只用于登录时取用户信息，接入系统自己维护登录状态）。
- **登录请求的有效期**：10 分钟，存 Redis（过期后统一登录页提示回原系统重新登录）。
- **CAS 的 service 比较方法**：去掉查询参数和片段后与登记地址完全相同；票据校验时 service 必须与签发时原文相同（不同 CAS 客户端会在 service 里带当前页面的参数）。
- **OIDC 由接入系统发起的退出**：不提供 `end_session_endpoint`，OIDC 接入系统也跳 `/cas/logout`（需要标准的 RP 发起退出时再加接口，只增不改）。

## 待确认

1. **回跳地址只允许 https**：内网老系统可能只有 http。本文按最保守的方式只允许 `https://`（授权码和票据在地址里，明文会被截获）；有只能用 http 的系统时是否例外，由信息技术部门定。
