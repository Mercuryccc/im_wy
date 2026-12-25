# 客户端版本、更新与下载接口（/api/v1/client）

**状态**：已实现（`server/internal/client`），见「实现说明」；接口桩（`IM_STUBS=on`）仍保留，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「账号、组织与登录 · 账号、登录与终端」（本文的服务端接口和 80 端口 `/ca` 的路由）。使用方 C 的「部署、运维与高可用 · 安装包、自动更新与下载页」、B 的「界面适配与客户端质量 · 适配、发布与兼容性」「工程与技术验证 · 手机端设计补充」（更新方式）、运维的「部署、运维与高可用 · imctl、离线包、备份恢复与升级」（离线包里的发布清单）。

- 依据：技术设计「客户端分发」「桌面端要点」（自动更新）「升级与回滚」「网络与端口」（80 端口只用于下载根证书），需求「部署与运维 · 客户端分发」「安全 · 无公网依赖」，原型 Login（下载 Windows 客户端）、Settings（关于、检查更新）、MobileLogin、MobileMe（关于）、AdminDevices（终端列表里的“旧版本”）。
- Go 协议结构见 `server/internal/protocol/client.go`。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/client/tauri/{target}/{arch}/{current_version}` | 桌面端 Tauri 更新器检查更新 | 任何人（不登录） | 不写 |
| `GET /api/v1/client/latest` | 查询某类终端的最新版本、最低版本和安装包 | 任何人（不登录） | 不写 |
| `GET /api/v1/client/downloads` | 下载页数据：各端安装包、根证书、接入文档入口 | 任何人（不登录） | 不写 |
| `GET /api/v1/client/files/{file_name}` | 下载安装包或接入文档，支持断点续传 | 任何人（不登录） | 不写 |

- 根证书的下载页和文件（`http://<服务器>/ca`、`/ca/root.crt`）定义在 [offline.md](../offline.md)，本文只在下载页数据里引用，见「根证书」。`/ca` 导入说明页的页面内容由 C 的「部署、运维与高可用 · 安装包、自动更新与下载页」提供，服务端只管路由。

- 都不需要登录：装客户端、导入根证书、自助注册之前就要用；安装包和根证书不是保密内容。
- 最低版本的强制要求在 WebSocket 建连时执行，错误码 `client_upgrade_required`，见「最低版本」。
- 管理后台“登录与终端”页标“旧版本”用的最新版本，服务端内部取同一份发布清单，接口见 [admin.md](admin.md)。

## 版本与发布清单

- 版本号用语义化版本 `主版本.次版本.修订号`（例如 `1.0.4`），按三段数字比较，不用预发布后缀。
- 每类终端（`windows`、`web`、`android`、`harmony`）各有：
  - **最新版本**：离线包里带的安装包版本；浏览器端是服务端自带页面（[README.md](../README.md#网页)）的版本。
  - **最低版本**：低于它的客户端建连时被要求升级。
- 两者都来自离线包里的发布清单（见「离线包里的发布清单」），由开发团队在 `make release` 时写定，随 `imctl upgrade` 生效。管理员不能在后台修改最低版本：误设后全员都连不上，而且只有开发团队知道哪个版本的协议不兼容。
- 安装包用开发团队持有的私钥签名，服务端只负责分发，不持有签名私钥（技术设计「桌面端要点」）。

## GET /api/v1/client/tauri/{target}/{arch}/{current_version}

桌面端 Tauri 2 更新器（updater 插件）的检查地址。响应格式由 Tauri 规定。

- 桌面端在 Rust 侧按本机配置的服务器地址设置更新地址：`https://<服务器>/api/v1/client/tauri/{{target}}/{{arch}}/{{current_version}}`，三个变量由 Tauri 替换。
- 桌面端启动时检查，后台下载，下次启动时安装；签名校验由 Tauri 用内置公钥完成，签名不对的安装包被拒绝。
- 更新地址必须是 HTTPS（Tauri 正式版强制）；内网根证书由安装包装进本机受信任根证书，所以能通过校验。

路径参数：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `target` | string | 系统，V1 只有 `windows` |
| `arch` | string | 架构。只支持 64 位 Windows，只有 `x86_64`；其他架构返回 204 |
| `current_version` | string | 本机当前版本 |

响应：

- 没有更新（最新版本不高于 `current_version`，或 `target`、`arch` 不支持）：204，无响应体。
- 有更新：200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `version` | string | 新版本号 |
| `pub_date` | string | 发布时间 |
| `url` | string | 安装包地址，即 `GET /api/v1/client/files/{file_name}` 的完整地址 |
| `signature` | string | 安装包签名文件（`.sig`）的全部内容，不是路径或地址 |
| `notes` | string | 更新说明，可能缺省 |

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | `current_version` 不是合法的版本号 |
| `rate_limited` | 429 | 请求过于频繁 |

示例：

```http
GET /api/v1/client/tauri/windows/x86_64/1.0.3
```

```json
{
  "version": "1.0.4",
  "pub_date": "2027-02-20T08:00:00.000Z",
  "url": "https://im.local/api/v1/client/files/im-desktop_1.0.4_x64.msi",
  "signature": "dW50cnVzdGVkIGNvbW1lbnQ6IHNpZ25hdHVyZSBmcm9tIHRhdXJpIHNlY3JldCBrZXkK…",
  "notes": "修复截图在 150% 缩放下的坐标偏移。"
}
```

## GET /api/v1/client/latest

查询某类终端的最新版本、最低版本和安装包。用于：

- 桌面端“设置 · 关于”显示最新版本和是否必须升级（原型 Settings；下载和安装仍走 Tauri 更新器）；
- 手机端检查更新（安卓、鸿蒙是否走这套，见待确认 1）；
- 浏览器端判断页面是否需要刷新。

请求（查询参数）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `platform` | string | 是 | `windows`、`web`、`android`、`harmony` |
| `version` | string | 否 | 本机当前版本；传了才计算 `update_available` 和 `upgrade_required` |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `platform` | string | 查询的终端类型 |
| `latest_version` | string | 最新版本 |
| `min_version` | string | 最低版本 |
| `update_available` | boolean | `version` 低于最新版本；没传 `version` 时为 false |
| `upgrade_required` | boolean | `version` 低于最低版本；没传 `version` 时为 false |
| `package` | object \| null | 最新版本的安装包，字段见「安装包对象」；浏览器端、或该端还没有发布安装包时为 null |

安装包对象：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `platform` | string | `windows`、`android`、`harmony` |
| `name` | string | 显示名称，例如“Windows 客户端”“安卓 App”“鸿蒙 App” |
| `version` | string | 版本号 |
| `file_name` | string | 文件名 |
| `size` | number | 字节数（原型 Login 的“约 10 MB”由它算出） |
| `sha256` | string | 文件的 SHA-256，十六进制小写；手机端下载后先校验再安装 |
| `url` | string | 下载地址 |
| `pub_date` | string | 发布时间 |
| `notes` | string | 更新说明，可能缺省 |
| `min_os` | string | 支持的系统，显示用，例如“Windows 10 / 11”“Android 10 及以上”，可能缺省 |

- 安卓：App 下载 APK、校验 `sha256` 后交给系统安装器；系统会再校验 APK 签名与已装版本一致。
- 鸿蒙：安装包能否在单位手机上侧载、用什么格式，按「工程与技术验证 · 验证：鸿蒙后台提醒与安装分发」的结论；不能侧载时 `package` 为 null，界面按结论提示安装方式（待确认 1）。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | `platform` 不合法或 `version` 不是合法的版本号 |

示例：

```json
{
  "platform": "android",
  "latest_version": "1.0.1",
  "min_version": "1.0.0",
  "update_available": true,
  "upgrade_required": false,
  "package": {
    "platform": "android", "name": "安卓 App", "version": "1.0.1",
    "file_name": "im-android-1.0.1.apk", "size": 31457280,
    "sha256": "9f2c…", "url": "https://im.local/api/v1/client/files/im-android-1.0.1.apk",
    "pub_date": "2027-02-20T08:00:00.000Z", "min_os": "Android 10 及以上"
  }
}
```

## GET /api/v1/client/downloads

下载页需要的全部数据（「部署、运维与高可用 · 安装包、自动更新与下载页」；登录页的“下载 Windows 客户端”也用它）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `packages` | object[] | 各端最新的安装包，按 `windows`、`android`、`harmony` 排列，字段见「安装包对象」；还没发布的端不出现 |
| `root_ca` | object | 内网根证书，见下表 |
| `docs` | object[] | 文档入口：`title` 标题、`desc` 一句话说明（可能缺省）、`url` 地址 |

`root_ca` 的字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `cert_url` | string | 根证书文件地址，`http://<服务器>/ca/root.crt` |
| `guide_url` | string | 导入说明页地址，`http://<服务器>/ca` |
| `sha256_fingerprint` | string | 根证书的 SHA-256 指纹，冒号分隔的十六进制大写，导入前核对 |
| `subject` | string | 证书主题 |
| `not_after` | string | 到期时间（根证书 10 年有效） |

- `docs` 放「开放平台与统一认证 · 开放平台与统一认证验收」产出的接入文档：OpenAPI 描述、Java、Python、curl 示例和接入指南（含根证书导入说明），见 [open.md](../open.md)。示例打成一个压缩包，免得每个文件名都要带版本号（Java 的类名必须和文件名一致，改不了）。文件随离线包分发，经 `GET /api/v1/client/files/{file_name}` 下载。

示例：

```json
{
  "packages": [
    {"platform": "windows", "name": "Windows 客户端", "version": "1.0.4", "file_name": "im-desktop_1.0.4_x64.msi",
     "size": 10747904, "sha256": "4b1d…", "url": "https://im.local/api/v1/client/files/im-desktop_1.0.4_x64.msi",
     "pub_date": "2027-02-20T08:00:00.000Z", "min_os": "Windows 10 / 11"},
    {"platform": "android", "name": "安卓 App", "version": "1.0.1", "file_name": "im-android-1.0.1.apk",
     "size": 31457280, "sha256": "9f2c…", "url": "https://im.local/api/v1/client/files/im-android-1.0.1.apk",
     "pub_date": "2027-02-20T08:00:00.000Z", "min_os": "Android 10 及以上"}
  ],
  "root_ca": {
    "cert_url": "http://im.local/ca/root.crt",
    "guide_url": "http://im.local/ca",
    "sha256_fingerprint": "3A:7F:…:C2",
    "subject": "CN=局域网聊天工作台 内网根证书",
    "not_after": "2036-12-20T00:00:00.000Z"
  },
  "docs": [
    {"title": "开放接口接入指南", "desc": "含根证书导入说明", "url": "https://im.local/api/v1/client/files/open-guide-1.0.4.pdf"},
    {"title": "开放接口描述（OpenAPI 3）", "url": "https://im.local/api/v1/client/files/openapi-1.0.4.yaml"},
    {"title": "开放接口示例", "desc": "Java、Python、curl", "url": "https://im.local/api/v1/client/files/open-examples-1.0.4.zip"}
  ]
}
```

## GET /api/v1/client/files/{file_name}

下载发布清单里登记的安装包和文档。

- 只提供发布清单里登记的文件，其他文件名一律 404，防止借路径读服务器上的文件。
- 响应头：`Content-Disposition: attachment`、`X-Content-Type-Options: nosniff`、`ETag`；支持 `Range`，大文件可断点续传。
- 文件内容不变，可以长期缓存（文件名里带版本号）。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 文件不存在或不在发布清单里 |
| `rate_limited` | 429 | 同一 IP 同时下载过多 |

## 根证书

只用浏览器的电脑要先手工导入内网根证书，才能无警告地打开 HTTPS 页面（技术设计「客户端分发」）。根证书放在 80 端口，用 HTTP 也能取到。

- 地址和文件格式见 [offline.md](../offline.md)：导入说明页 `http://<服务器>/ca`，根证书文件 `http://<服务器>/ca/root.crt`（DER）和 `/ca/root.pem`。根证书由 ca 模块管理（「降级模式 · 证书、地址表与补传」）。
- 下载页数据里的 `root_ca` 给出这两个地址和证书指纹，下载页据此显示“下载根证书”和导入说明入口。
- 导入说明页的内容（导入步骤只写 Windows；显示主题、到期时间和指纹）由 C 的「部署、运维与高可用 · 安装包、自动更新与下载页」写；服务端只把 `/ca` 路由到这个页面，并提供证书文件（[offline.md](../offline.md)）。
- HTTP 下载的证书可能被同一网段内的人替换：说明页提示用户核对指纹，指纹另由信息技术部门公布（待确认 2）。
- 手机端怎样信任根证书按「工程与技术验证 · 验证：手机端信任内网根证书」的结论，可能不需要用户手工导入；结论要求手工安装时，再在说明页补手机的步骤。

## 最低版本

客户端在 WebSocket 的 `auth` 帧里带 `client_version`（[ws.md](../ws.md)）。低于本终端类型的最低版本时，`auth` 失败：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `client_upgrade_required` | —（只在 WebSocket `auth` 响应里出现） | 客户端版本低于最低版本，必须升级后才能使用 | `min_version`：最低版本；`latest_version`：最新版本；`download_url`：最新安装包地址，浏览器端缺省 |

```json
{"t": "res", "id": 1, "ok": false, "err": {"code": "client_upgrade_required", "msg": "当前版本过低，请升级到 1.0.4 后使用", "details": {"min_version": "1.0.2", "latest_version": "1.0.4", "download_url": "https://im.local/api/v1/client/files/im-desktop_1.0.4_x64.msi"}}}
```

- `download_url` 是最新安装包本身的地址（安卓可直接下载安装）；要显示下载页时，客户端用服务器地址自己拼。[ws.md](../ws.md) 的 `auth` 错误按本节的 details。
- 服务端回完这个响应后以 4010 断开（专用关闭码，见 [ws.md](../ws.md) 的关闭码表）；客户端按错误码判断，收到 `client_upgrade_required` 后不自动重连，进入下面的升级处理。
- 客户端收到后：

| 终端 | 处理 |
| --- | --- |
| 桌面端 | 不等下次启动，立即用 Tauri 更新器下载、校验并安装，界面提示“当前版本过低，正在升级”；下载失败时显示下载页地址 |
| 浏览器端 | 刷新页面载入新版本；5 分钟内最多自动刷新一次，仍然失败时提示“请刷新页面或清除浏览器缓存” |
| 安卓 | 提示必须升级，下载 APK、校验 `sha256` 后交给系统安装器 |
| 鸿蒙 | 按「工程与技术验证 · 验证：鸿蒙后台提醒与安装分发」的结论提示安装方式 |

- 实现（聊天客户端）：浏览器端已按上表做，自动刷新的时间记在标签页的 `sessionStorage` 里；桌面端的更新器随「部署、运维与高可用 · 安装包、自动更新与下载页」接入，在那之前按“下载失败”处理，显示 `download_url`。
- 低版本客户端调 REST 接口不拦截：它连不上 WebSocket 就收不到消息，REST 只剩登录、刷新这些，不会造成数据问题。
- 降级模式不经过服务端，不检查版本。
- 技术设计「升级与回滚」要求数据库迁移保证旧版本客户端在新服务端上仍可用，直到达到最低版本要求；所以只有协议不兼容时才提高最低版本。

## 离线包里的发布清单

服务端从离线包带来的发布清单读出各端的版本和安装包，不在后台上传。清单是 `make release` 和服务端之间的文件约定，不是网络接口，没有 Go 协议结构（服务端在 client 相关代码里自己解析）。

- 位置：离线包里的 `clients/release.json` 和同目录的安装包、签名文件、文档；`imctl upgrade` 把整个目录复制到服务器上的客户端目录（具体路径见待确认 3），服务端启动时读取。im-server 用环境变量 `IM_CLIENT_DIR` 指向这个目录。
- 文件名（`file_name`、`sig_file`）只能用字母、数字和 `.`、`_`、`-`，以字母或数字开头，最多 128 个字符；不合格的文件不提供下载。文件只从客户端目录里读，经链接也读不到目录外的文件。
- 写入方：`make release`。桌面端安装包和签名由「部署、运维与高可用 · 安装包、自动更新与下载页」产出；手机端安装包由「界面适配与客户端质量 · 适配、发布与兼容性」交给它；接入文档由「开放平台与统一认证 · 开放平台与统一认证验收」产出：描述是仓库的 `open/openapi.yaml`，示例是 `open/examples/` 整个目录打成的压缩包。

```json
{
  "packages": [
    {"platform": "windows", "arch": "x86_64", "name": "Windows 客户端", "version": "1.0.4", "min_version": "1.0.2",
     "file_name": "im-desktop_1.0.4_x64.msi", "sig_file": "im-desktop_1.0.4_x64.msi.sig",
     "size": 10747904, "sha256": "4b1d…", "pub_date": "2027-02-20T08:00:00Z",
     "notes": "修复截图在 150% 缩放下的坐标偏移。", "min_os": "Windows 10 / 11"},
    {"platform": "android", "name": "安卓 App", "version": "1.0.1", "min_version": "1.0.0",
     "file_name": "im-android-1.0.1.apk", "size": 31457280, "sha256": "9f2c…", "pub_date": "2027-02-20T08:00:00Z",
     "min_os": "Android 10 及以上"}
  ],
  "web": {"version": "1.0.4", "min_version": "1.0.2"},
  "docs": [
    {"title": "开放接口接入指南", "desc": "含根证书导入说明", "file_name": "open-guide-1.0.4.pdf"},
    {"title": "开放接口描述（OpenAPI 3）", "file_name": "openapi-1.0.4.yaml"},
    {"title": "开放接口示例", "desc": "Java、Python、curl", "file_name": "open-examples-1.0.4.zip"}
  ]
}
```

- 服务端启动时校验每个文件的大小和 `sha256`，对不上的安装包不提供下载并写服务日志；离线包整体的签名已由 `imctl upgrade` 校验（技术设计「升级与回滚」）。
- 某一端的 `min_version` 高于 `version` 时 im-server 拒绝启动，日志里写明是哪一端：照这样发布，这一端的人全都连不上。
- 某端没有安装包时，`min_version` 仍可单独写（例如浏览器端写在 `web` 里）。

## 频率限制

超过返回 429 `rate_limited`，带 `Retry-After`。

| 接口 | 按什么计数 | 限额 |
| --- | --- | --- |
| `GET /client/tauri/...`、`GET /client/latest`、`GET /client/downloads` | 来源 IP | 每分钟 60 次 |
| `GET /client/files/{file_name}` | 来源 IP | 同时最多 4 个下载 |

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **低版本客户端的 REST 请求**：不拦截，只在 WebSocket `auth` 时要求升级（连不上 WebSocket 就收不到消息，REST 不会造成数据问题；如需拦截，再要求 REST 请求带客户端版本头）。
- **检查更新和下载页数据的频率**：同一 IP 每分钟 60 次（客户端只在启动和打开“关于”时查）。
- **下载并发**：同一 IP 同时最多 4 个下载（集中安装时，例如试点当天，可能要放宽）。

## 实现说明

- 管理后台终端列表的“旧版本”（[admin.md](admin.md)）取同一份发布清单。

- 下载页的 `root_ca` 取自 ca 模块（[offline.md](../offline.md)）；服务器还没有生成证书（`imctl ca init`）时只有 `cert_url`、`guide_url`，`sha256_fingerprint`、`subject` 为空字符串，`not_after` 为 `0001-01-01T00:00:00Z`。
- WebSocket `auth` 的最低版本检查已由「即时通讯 · 网关、会话与消息写入」接上（`client_upgrade_required`、关闭码 4010）：用同一份发布清单，终端类型按令牌所属的终端取；清单里没有这一端时不检查。
- 没设置 `IM_CLIENT_DIR`、或目录里没有 `release.json` 时照常启动，各端都没有版本和安装包（见待确认 4）；目录打不开或清单格式不对（终端类型、版本号不合法，同一终端出现两次）时 im-server 不启动。
- 安装包的大小或 SHA-256 对不上、签名文件缺失、Windows 安装包不是 `x86_64` 时，只是不提供这个安装包（`package` 为 null、Tauri 返回 204），版本号仍按清单返回，并写服务日志。
- 频率限制已由「即时通讯 · Redis 与异步任务框架」接上（`server/internal/ratelimit`，计数放 Redis）：检查更新、`latest`、下载页数据共用同一 IP 每分钟 60 次；同一 IP 同时最多 4 个下载，超过时 `Retry-After` 为 10 秒，下载进行中进程退出没释放的名额 30 分钟后自动释放。Redis 不可用时放行（就绪检查此时已失败），记服务日志。
- 下载地址按请求的 `Host` 拼出；im-server 自己终止 TLS，所以 HTTPS 访问时地址是 `https://`。

## 待确认

1. **手机端是否走同一套**：本文让安卓、鸿蒙用 `GET /api/v1/client/latest` 和同一份发布清单，鸿蒙不能侧载时 `package` 为 null。由 B 定：「工程与技术验证 · 手机端设计补充」确认更新方式，「工程与技术验证 · 验证：鸿蒙后台提醒与安装分发」确认鸿蒙的安装方式。
2. **根证书指纹的公布方式**：80 端口的 HTTP 下载可能被替换，本文要求说明页提示核对指纹；指纹怎么公布（内部通知、打印张贴）由信息技术部门定。
3. **客户端目录的位置**：离线包里客户端文件复制到服务器上的哪个目录，由运维的「部署、运维与高可用 · imctl、离线包、备份恢复与升级」定；网页目录（`IM_WEB_DIR`）同样。
4. **发布清单里没有某一端时 `GET /api/v1/client/latest` 返回什么**：文档没写。实现：照常返回 200，`latest_version`、`min_version` 为空字符串，`update_available`、`upgrade_required` 为 false，`package` 为 null；客户端看到空版本时按“暂无版本信息”处理。
