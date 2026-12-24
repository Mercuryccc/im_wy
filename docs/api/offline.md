# 降级模式的服务端接口（/api/v1/ca、p2p.peers、sync.offline）

**状态**：部分已实现：`GET /api/v1/ca/certs`、`POST /api/v1/ca/device-cert`、`GET /api/v1/ca/crl`、`/ca`、根证书文件和推送 `ca_crl`、`ca_renew`、`p2p.peers` 有了真实实现（`server/internal/ca`，见「实现说明」），`sync.offline` 有了真实实现（`server/internal/im`）；全部接口（`/api/v1/ca` 三个接口、`/ca` 页面与根证书文件、`ca_crl`、`ca_renew`、`p2p.peers`、`sync.offline`）已有接口桩，桩里的行为和不模拟的部分见 [stub.md](stub.md)。提供方 A 的「降级模式 · 证书、地址表与补传」，使用方 C 的「降级模式 · 直连插件、降级状态机与恢复合并」，B 的「降级模式 · 降级模式」；证书格式和签名格式也供「工程与技术验证 · 验证：降级直连」「工程与技术验证 · 验证：手机端降级直连」使用。根证书下载页（端口 80 的 `/ca`）的页面内容由 C 的「部署、运维与高可用 · 安装包、自动更新与下载页」提供，服务端只管路由。

- 依据：技术设计「降级模式」（在线时的准备、发现与连接、直连收发、恢复补传）「安全设计 · 证书体系」「消息同步 · 显示顺序（HLC）」「部署与运维 · 网络与端口」「部署与运维 · 客户端分发」，需求「降级模式」「两种运行模式」「安全」，原型 Offline、MobileOffline。
- 结构定义在 `server/internal/protocol/offline.go`。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 范围与边界

| 内容 | 定义在 |
| --- | --- |
| 根证书下载、设备证书申请与续期、吊销列表（`/api/v1/ca`） | 本文 |
| 根证书下载页 `/ca` 的页面文字和导入说明 | C 的「部署、运维与高可用 · 安装包、自动更新与下载页」；本文只定路由和证书文件 |
| `event.push` 的 `ca_crl`、`ca_renew` | 本文 |
| `p2p.peers`：服务端下发的地址表 | 本文 |
| `sync.offline`：恢复后补传降级消息 | 本文 |
| 降级消息的签名格式（原始字节串 + 签名） | 本文；直连收发和补传共用 |
| `auth` 帧里桌面端上报的 `lan_addrs`、`p2p_port` | [ws.md](ws.md)「auth」 |
| 补传入库后的消息结构和 `msg.push` | [messages.md](messages.md)、[ws.md](ws.md) |
| 降级期间收发的文件怎么补传 | [http/files.md](http/files.md)：按正常流程上传，秒传去重 |
| 降级状态机、发现报文（UDP 47101）、直连帧（TCP 47100，TLS 1.3 双向认证，“4 字节长度 + JSON”）、`p2p.ack`、直连传文件 | C 的 docs/design/降级状态机.md；不是服务端接口，本文不定义 |

- 直连收发的消息必须用本文「签名格式」的 `{raw, sig}`，接收方原样保存，补传时原样交给服务端；两边的格式以本文为准。
- 降级期间不可用的功能（建群、改群成员、撤回、公告、文件库、搜索服务端历史、AI 助手等）见技术设计「直连收发」和需求「降级模式」。

## 哪些终端参与

| 终端 | 参与降级 | 说明 |
| --- | --- | --- |
| Windows 桌面端 | 是 | |
| 浏览器端 | 否 | 不申请证书，不收 `p2p.peers` 和 `ca_*`，不调 `sync.offline` |
| 安卓、鸿蒙 | 以验证结论为准 | 需求写明安卓可参与、鸿蒙需验证；以「工程与技术验证 · 验证：手机端降级直连」的结论为准。结论出来前，服务端用配置项只对 `windows` 开放，手机端调用证书接口返回 `p2p_not_allowed`（待确认 1） |

下文的“参与降级的终端”指当前开放的终端类型。

## 接口一览

| 接口 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/ca/certs` | 根 CA 和设备 CA 证书 | 不需登录 | 不写 |
| `POST /api/v1/ca/device-cert` | 申请或续期本终端的设备证书 | 参与降级的终端 | 不写（签发记录保存在设备证书表） |
| `GET /api/v1/ca/crl` | 吊销列表 | 参与降级的终端 | 不写 |
| `GET http://<服务器>/ca` | 根证书下载页（端口 80；页面内容由 C 提供，服务端只管路由） | 不需登录 | 不写 |
| `GET http://<服务器>/ca/root.crt`、`/ca/root.pem` | 根证书文件 | 不需登录 | 不写 |
| `event.push` · `ca_crl`（推送） | 吊销列表更新 | 服务端 → 参与降级的终端 | — |
| `event.push` · `ca_renew`（推送） | 要求立即续期设备证书 | 服务端 → 指定终端 | — |
| `p2p.peers`（推送帧） | 地址表：登录时全量，之后增量 | 服务端 → 参与降级的终端 | — |
| `sync.offline`（请求帧） | 恢复后补传降级消息 | 参与降级的终端 | 被拒绝的条目写安全日志 |

- 证书吊销由禁用账号、移除终端等管理操作和退出登录、被下线触发，那些操作的操作日志由 [http/admin.md](http/admin.md)、[http/auth.md](http/auth.md) 写。

## 证书

### 证书体系

摘自技术设计「证书体系」：

| 证书 | 有效期 | 用途 |
| --- | --- | --- |
| 根 CA | 10 年 | 签发服务 CA 和设备 CA；所有终端信任它 |
| 服务 CA | 5 年 | 签发服务器证书（HTTPS、WSS） |
| 服务器证书 | 1 年（待确认 3），到期前 30 天自动续期 | im-server 的 HTTPS、WSS；写着服务器的主机名和 IP |
| 设备 CA | 5 年 | 签发设备证书，服务进程在线使用 |
| 设备证书 | 7 天，在线时每天续期 | 降级直连的双向认证和消息签名 |

### 设备证书的内容

| 项目 | 值 |
| --- | --- |
| 密钥 | ECDSA P-256；私钥在终端上生成，不离开终端（桌面端用 DPAPI 保护；手机端放系统密钥库） |
| 签发者 | 设备 CA |
| 有效期 | 7 天；`not_before` 比签发时间早 5 分钟，容忍少量时钟偏差 |
| 序列号 | 128 位随机正整数；接口里写成小写十六进制，不带冒号 |
| Subject | `CN=<user_id>/<device_id>`，只给人看 |
| SAN | 两个 URI：`urn:im:user:<user_id>`、`urn:im:device:<device_id>`；终端和服务端都以这两项识别身份（待确认 2） |
| Key Usage | digitalSignature |
| Extended Key Usage | clientAuth、serverAuth（直连双方既当客户端也当服务端） |

- `user_id`、`device_id` 取自申请时的访问令牌；证书请求里的 Subject 和扩展一律忽略。
- 直连握手时双方校验：证书链到根 CA、在有效期内（允许过期 3 天内）、序列号不在吊销列表、SAN 里的用户与地址表一致。具体握手步骤见 docs/design/降级状态机.md。
- 续期沿用同一把密钥，已经签过名的降级消息不重签。所以直连收消息时，用连接证书的公钥验签，核对签名对象里的 `sender_id`、`device_id` 和连接证书一致；`cert_serial` 可以是这台终端续期前的证书，不要求等于连接证书的序列号，但两个序列号都不能在吊销列表里。补传验签仍按 `cert_serial` 查签发记录。

### GET /api/v1/ca/certs

取根 CA 和设备 CA 证书。不需要登录。

- 桌面端安装包已带根证书，这个接口主要给手机端（见「工程与技术验证 · 验证：手机端信任内网根证书」）取根证书，以及所有终端取设备 CA（直连校验证书链要用）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `root_pem` | string | 根 CA 证书，PEM |
| `root_sha256` | string | 根证书 DER 的 SHA-256 指纹，小写十六进制，供人工核对 |
| `device_ca_pem` | string | 设备 CA 证书，PEM |
| `device_ca_not_after` | string | 设备 CA 的到期时间 |

### http://<服务器>/ca

- 端口 80 的明文页面，给只用浏览器的电脑下载根证书，并说明如何导入（技术设计「客户端分发」）。
- 页面文字和导入说明由 C 的「部署、运维与高可用 · 安装包、自动更新与下载页」提供，在 `server/internal/ca/root_page.html`，编译进服务端；返回时填入根证书的主题、到期日期和 SHA-256 指纹。页面不引用别的文件，也没有脚本；导入说明只写 Windows。
- 页面显示根证书的 SHA-256 指纹，给出计算下载文件指纹的命令（root.crt 和 root.pem 各一条：指纹是 DER 的，不能拿 PEM 文件直接算哈希），提醒用户与信息技术部门公布的指纹核对，不要只和页面上的比（明文下载可能被篡改）。
- 文件：`/ca/root.crt`（DER，Windows 上双击导入）、`/ca/root.pem`，由服务端从根证书生成。
- 端口 80 上的其他请求一律跳转到 HTTPS（302）；这三个地址在 HTTPS 上也能访问。

### POST /api/v1/ca/device-cert

申请或续期本终端的设备证书。谁能调：参与降级的终端，按访问令牌所属的设备判断。

- 登录后本机没有有效证书时申请；之后在线时每天续期（技术设计「在线时的准备」）。
- 续期就是再申请一次，沿用原来的密钥对。只有密钥丢失（重装、加密库重建）时才换新的，换了以后，以前签名的消息不再直连发，等补传。服务端不检查是不是同一把密钥。旧证书不吊销，到期自然失效。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `csr` | string | 是 | PKCS#10 证书请求，PEM；公钥必须是 ECDSA P-256，请求的自签名必须有效 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `cert` | string | 设备证书，PEM |
| `chain` | string[] | 证书链（设备 CA），PEM；直连握手时与设备证书一起出示 |
| `serial` | string | 序列号 |
| `not_before` | string | 生效时间 |
| `not_after` | string | 到期时间，签发后 7 天 |
| `renew_after` | string | 建议的下次续期时间：签发后 24 小时 |

- 服务端在设备证书表（`device_certs`）里保存每一张签发过的设备证书（序列号、`user_id`、`device_id`、公钥、有效期、吊销时间和原因），补传验签时按序列号查找；devices 表仍只记当前证书的 `cert_serial`、`cert_expires_at`。
- 签发后把新序列号写进 devices，并通过 `p2p.peers` 增量推给能看到本终端的人。
- 终端在 `renew_after` 之后、在线时续期；登录后发现已过 `renew_after` 也立即续期；收到 `ca_renew` 时立即续期。续期失败不影响在线使用，证书过期 3 天后不能再参与直连。
- 频率限制：每个终端每小时最多 10 次。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_csr` | 400 | 证书请求无法解析、公钥不是 P-256，或自签名无效 | — |
| `p2p_not_allowed` | 403 | 本终端类型不参与降级（浏览器端，或验证结论出来前的手机端） | `platform` |
| `unauthorized` | 401 | 访问令牌无效 | — |
| `rate_limited` | 429 | 申请过于频繁 | — |

```json
{
  "cert": "-----BEGIN CERTIFICATE-----\nMIIB…\n-----END CERTIFICATE-----\n",
  "chain": ["-----BEGIN CERTIFICATE-----\nMIIB…\n-----END CERTIFICATE-----\n"],
  "serial": "5f3a9c0d7e21b4c86a0f1e2d3c4b5a69",
  "not_before": "2027-01-11T01:25:00.000Z",
  "not_after": "2027-01-18T01:30:00.000Z",
  "renew_after": "2027-01-12T01:30:00.000Z"
}
```

### 吊销

| 触发 | 来源 | `reason` |
| --- | --- | --- |
| 禁用账号 | [http/admin.md](http/admin.md) | `account_disabled` |
| 管理员移除终端 | [http/admin.md](http/admin.md) | `device_removed` |
| 远程擦除 | [http/admin.md](http/admin.md) | `device_wiped` |
| 退出登录 | [http/auth.md](http/auth.md) | `logged_out` |
| 被强制下线、被同类型终端挤下线、在其他终端改密后被下线 | [http/auth.md](http/auth.md)、[ws.md](ws.md) 的 `kicked` | `kicked` |

- 退出登录和各种被下线也吊销，避免已下线的终端还能以该账号直连；这些终端重新登录后要重新申请证书。
- 吊销该终端全部还没过期的证书。
- 吊销后：吊销列表的 `crl_number` 加 1，向全部在线的参与降级的终端推 `ca_crl`；同时用 `p2p.peers` 增量把该终端从地址表里删掉。

### GET /api/v1/ca/crl

取当前的吊销列表。谁能调：参与降级的终端。

- 每次认证成功后服务端会推一次 `ca_crl`；这个接口供启动时或推送丢失时补取。
- 终端保存 `crl_number` 最大的一份，降级期间用它校验对端证书。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `crl_number` | number | 列表版本号，每次变化加 1 |
| `updated_at` | string | 最近一次变化的时间 |
| `revoked` | object[] | 被吊销的证书，见下 |

`revoked` 的每一项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `serial` | string | 证书序列号 |
| `user_id` | number | 证书所属用户 |
| `device_id` | string | 证书所属设备 |
| `revoked_at` | string | 吊销时间 |
| `reason` | string | 见「吊销」 |

- 列表只含还没过期（含 3 天宽限）的证书，过期的自动移出，所以列表很小，每次都给全量。
- 用 JSON 而不是 X.509 CRL：经 HTTPS 和 WebSocket 下发，来源可信，不另外签发标准 CRL。

### event.push · ca_crl

服务端 → 参与降级的终端。认证成功后推一次，之后吊销列表每次变化都推。

`d`：`kind` 固定为 `"ca_crl"`，其余字段同 `GET /api/v1/ca/crl` 的响应（全量）。

```json
{"t": "event.push", "d": {"kind": "ca_crl", "crl_number": 42, "updated_at": "2027-01-11T03:12:00.000Z",
  "revoked": [{"serial": "7c1e0a9b3d5f2e4c6a8b0d1f3e5a7c9b", "user_id": 233, "device_id": "dv_3MZ8…", "revoked_at": "2027-01-11T03:12:00.000Z", "reason": "account_disabled"}]}}
```

### event.push · ca_renew

服务端 → 某一个终端：要求立即续期设备证书。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"ca_renew"` |
| `reason` | string | `expiring`：证书 24 小时内到期而终端还没续期；`ca_rotated`：设备 CA 已更换，终端还要重新取 `GET /api/v1/ca/certs` |

## 地址表 p2p.peers

服务端 → 客户端的推送帧（没有 `id`）。只推给参与降级的终端。

何时推：

- 每次认证成功后推全量。
- 之后有变化时推增量：
  - 范围内的终端上线并上报了新的局域网地址或端口；
  - 换了设备证书；
  - 终端被移除、被吊销；
  - 范围变化：加入或退出群、可见性规则变化、账号被禁用。
- 服务端可以把 5 秒内的变化合并成一帧。

范围（技术设计「在线时的准备」）：

- 本人能看到的联系人的终端（按 [http/org.md](http/org.md) 的可见性计算）；
- 加上与本人同在任何一个群的成员的终端；
- 加上本人自己的其他终端（单聊和文件传输助手的消息也要发给自己的其他可达终端）。
- 只列出：参与降级的终端类型、有没吊销且没过期的设备证书、上报过局域网地址的终端。

`d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `full` | boolean | true 为全量，false 为增量 |
| `part` | number | 全量分帧时是第几帧，从 1 开始；增量时不出现 |
| `parts` | number | 全量的总帧数；每帧最多 500 个终端 |
| `peers` | object[] | 全量：本帧的终端；增量：新增或有变化的终端 |
| `removed` | object[] | 增量：要删除的终端，每项为 `user_id`、`device_id` |
| `generated_at` | string | 生成时间 |

`peers` 的每一项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user_id` | number | 用户 ID |
| `device_id` | string | 设备 ID |
| `platform` | string | 终端类型：`windows`、`android`、`harmony` |
| `lan_addrs` | string[] | 最近一次上报的局域网 IPv4 地址 |
| `p2p_port` | number | 直连端口，默认 47100 |
| `cert_serial` | string | 当前设备证书的序列号 |
| `cert_not_after` | string | 当前设备证书的到期时间 |
| `last_seen_at` | string | 最近一次在线的时间 |

客户端处理：

- 全量：收齐 `parts` 帧后整体替换本地地址表；没收齐就断线的，保留旧表。
- 增量：按 `user_id` + `device_id` 覆盖，`removed` 里的删除。
- 地址表只提供候选地址，身份以直连握手时的证书为准（技术设计「发现与连接」）。
- 桌面端存进本地加密库，降级期间只读使用。

```json
{"t": "p2p.peers", "d": {"full": true, "part": 1, "parts": 1, "generated_at": "2027-01-11T01:30:05.000Z",
  "peers": [
    {"user_id": 17, "device_id": "dv_9QwE…", "platform": "windows", "lan_addrs": ["10.1.20.41"], "p2p_port": 47100,
     "cert_serial": "1b2c3d4e5f60718293a4b5c6d7e8f901", "cert_not_after": "2027-01-17T08:02:00.000Z", "last_seen_at": "2027-01-11T01:29:50.000Z"},
    {"user_id": 21, "device_id": "dv_4RtY…", "platform": "windows", "lan_addrs": ["10.1.30.12"], "p2p_port": 47100,
     "cert_serial": "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b", "cert_not_after": "2027-01-17T09:15:00.000Z", "last_seen_at": "2027-01-11T01:28:12.000Z"}
  ]}}
```

```json
{"t": "p2p.peers", "d": {"full": false, "generated_at": "2027-01-11T03:12:01.000Z", "peers": [], "removed": [{"user_id": 233, "device_id": "dv_3MZ8…"}]}}
```

## 签名格式

每条降级消息由发送端签名，直连收发和补传都用同一份原始字节串和签名（技术设计「直连收发」）。

做法：

1. 发送端按下表组成一个 JSON 对象，序列化成 UTF-8 字节串，这就是**原始字节串**（`raw`）。
2. 用本终端设备证书的私钥对原始字节串签名：ECDSA P-256，摘要 SHA-256，签名值为 ASN.1 DER 编码的 (r, s)。Rust ring 的 `ECDSA_P256_SHA256_ASN1`、Kotlin/Java 的 `SHA256withECDSA` 直接得到这种格式。
3. 传输时两者都用标准 Base64（RFC 4648，带填充）：`{"raw": "<Base64>", "sig": "<Base64>"}`。

编码规则：

- 签名覆盖原始字节串的全部字节。
- 接收方和服务端只解析原始字节串来读取字段，**不重新序列化**；直连保存、补传上传都用原样的 `raw` 和 `sig`，避免重新序列化导致验签失败。
- 原始字节串必须是 UTF-8 编码的 JSON 对象，不带 BOM，最长 64 KB。字段顺序和空白不作要求。
- 同一份原始字节串，两端必须读出一样的内容，否则直连收到的人和存档里看到的会不同。所以写法有歧义的整条不收（`bad_format`，接收方和服务端的规则相同）：
  - 有不认识的键。键区分大小写，`Content` 也算不认识的键。每一层认得的键：最外层为下表的 9 个；`content` 按 `kind`，文字是 `text`、`mentions`、`mention_all`、`quote`，图片是 `file`、`width`、`height`、`quote`，文件是 `file`、`quote`；`content.file` 是 `name`、`size`、`mime`、`sha256`；`content.quote` 是 `msg_id`；
  - 同一层有重复的键（用 `\u` 转义写的按转义后的算）；
  - 数字不是普通整数的写法，如 `5e0`、`5.0`；
  - 值是 `null`。没有的字段不写。
- 这和 [ws.md](ws.md) 的“忽略不认识的字段”不同：以后签名对象要加字段，必须升 `v`，旧的一端按版本不对拒收。

签名对象的字段：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `v` | number | 是 | 格式版本，当前为 1 |
| `id` | string | 是 | 消息 ID，UUIDv7，小写带连字符 |
| `conv_id` | number | 是 | 会话 ID；只能是本地已有的单聊、群聊或文件传输助手（`self`）会话。降级期间不能新建会话（从没聊过的两个人不能发起单聊），也不能给应用会话发消息 |
| `sender_id` | number | 是 | 发送者的用户 ID |
| `device_id` | string | 是 | 发送端的设备 ID |
| `cert_serial` | string | 是 | 签名所用设备证书的序列号 |
| `kind` | string | 是 | `text`、`image` 或 `file` |
| `content` | object | 是 | 消息内容，见下 |
| `hlc` | string | 是 | 发送端的 HLC，十进制字符串 |

`content`：

| kind | 内容 |
| --- | --- |
| `text` | 同 [messages.md](messages.md) 的 `text`：`text`、`mentions`、`mention_all`，引用回复的 `quote` 只填 `msg_id` |
| `image` | `file`（降级文件描述）、`width`、`height`，可选 `quote` |
| `file` | `file`（降级文件描述），可选 `quote` |

降级文件描述（降级期间还没有服务端文件 ID，用内容哈希标识文件）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `name` | string | 文件名 |
| `size` | number | 字节数 |
| `mime` | string | MIME 类型 |
| `sha256` | string | 整个文件的 SHA-256，小写十六进制；恢复后上传文件、把文件绑定到消息都靠它 |

示例（签名对象，即 `raw` 解码后的内容）：

```json
{"v": 1, "id": "0194a3b2-1c4d-7e5f-8a90-b1c2d3e4f501", "conv_id": 2048, "sender_id": 9, "device_id": "dv_8KQ2…",
 "cert_serial": "5f3a9c0d7e21b4c86a0f1e2d3c4b5a69", "kind": "text",
 "content": {"text": "是的，现在走直连，消息照常能发。"}, "hlc": "117943021539328001"}
```

```json
{"v": 1, "id": "0194a3b4-77aa-7b10-9c21-d3e4f5a6b702", "conv_id": 2048, "sender_id": 17, "device_id": "dv_9QwE…",
 "cert_serial": "1b2c3d4e5f60718293a4b5c6d7e8f901", "kind": "file",
 "content": {"file": {"name": "现场照片.zip", "size": 18874368, "mime": "application/zip", "sha256": "c0ffee00…（64 位）"}},
 "hlc": "117943022123008000"}
```

## 补传 sync.offline

客户端 → 服务端的请求帧。恢复后把本地持有的全部降级消息补传到服务端存档，自己发的和收到的都传（技术设计「恢复补传」）。

客户端的顺序：

1. WebSocket 重连并认证成功后进入“补传中”。
2. 先把降级期间收发的文件按正常流程上传（[http/files.md](http/files.md)，`purpose` 为 `chat`，`conv_id` 为消息所在会话）；同一文件多人上传时由秒传去重。
3. 再用 `sync.offline` 分批补传消息：每批最多 100 条，且整帧不超过 [ws.md](ws.md) 的单帧上限（1 MB），超出时减少本批条数；每批按 `hlc` 从小到大排序，要等文件上传的消息可以晚几批交，引用了它们的消息和它们一起晚交（文件这次没传上去、留到下次的，引用它的也留到下次；被引用的消息已经由别人补传、本机有它的序号时，不用等）；一批收到响应后再发下一批。
4. 全部批次完成后退出降级，对降级期间看过的会话上报 `read.mark`；补传中途也可以先报已经有序号的部分。

请求 `d`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `items` | object[] | 是 | 1–100 条，见下 |

`items` 的每一项：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `raw` | string | 是 | 原始字节串，Base64 |
| `sig` | string | 是 | 签名，Base64 |
| `file_id` | number | 否 | `image`、`file` 消息：本终端恢复后上传该文件得到的文件 ID；文件没能上传（例如没收完）时不填 |

服务端逐条处理，按请求里的顺序：

1. **解析**：Base64 解码，解析 JSON，写法符合「签名格式」的编码规则，`v` 为 1，必填字段齐全，`kind` 只能是 `text`、`image`、`file`。不通过：`bad_format`。
2. **去重**：消息 ID 已存在时结果为 `exists`，返回已有的 `seq`、`hlc`，不比较内容；如果已有的消息还缺文件、而本条带了有效的 `file_id`，顺便补上（`file_attached` 为 true）。
3. **找证书**：按 `cert_serial` 在设备证书表里查签发记录，必须是设备 CA 签发给 `sender_id` 和 `device_id` 的证书。不通过：`cert_unknown`。
4. **验签**：用该证书的公钥验证 `sig`。不通过：`bad_signature`。
5. **核对时间点**：消息时间点取 `hlc` 的高 48 位（毫秒）；晚于服务端当前时间时按当前时间算。
   - 时间点必须在证书有效期内：`not_before` ≤ 时间点 ≤ `not_after` + 3 天（与直连握手的宽限一致）。不通过：`cert_expired`。
   - 证书已吊销、且时间点不早于吊销时间。不通过：`cert_revoked`。按消息时间点判断吊销：被盗的终端在吊销前签的消息仍能通过，吊销之后签的一律拒绝。
   - 开启了消息保留期、且时间点早于当前的消息截止时间（[http/monitor.md](http/monitor.md#保留期清理) 的 `messages_before`）时，服务端不再保存。不通过：`retention_expired`。
6. **核对会话和成员**：
   - `conv_id` 存在，类型是 `direct`、`group` 或 `self`，且群没有解散。不通过：`conv_not_found`。
   - 发送者在时间点上是该会话的成员：最近一次入会的时间（会话成员表的 `joined_at`）不晚于时间点，且没有在时间点之前退出或被移出（`left_at`）。一人多次进出同一个群时只按最近一次判断。不通过：`not_member`。
   - 提交者是发送者本人，或在时间点上也是该会话的成员。不通过：`submitter_not_member`。
7. **核对内容**：按 `msg.send` 的规则校验（长度、`mentions` 只能是会话成员、`mention_all` 只有群主和群管理员、开启全员禁言的群里只有群主和群管理员能发，身份和群设置按当前状态判断）。不合规时整条拒绝，不只去掉不合规的部分（这条消息不进存档）。不通过：`invalid_content`。
8. **核对文件**（`image`、`file`）：
   - 带了 `file_id`：该文件必须由提交者上传、`purpose` 为 `chat`、`conv_id` 相同，`sha256` 和 `size` 与签名对象里的文件描述一致。不通过：`file_mismatch`。
   - 没带 `file_id`：消息照常入库，内容里 `file.id` 为 0，表示文件还没补传（[messages.md](messages.md)）；以后有人补传同一条消息并带上文件时再补上。
9. **入库**：分配会话序号；HLC 保留发送端的值，只在晚于服务端当前 HLC 时改为服务端当前 HLC；`origin` 记为 `p2p`；`created_at` 为入库时间；同时保存原始字节串、签名、证书序列号和发送端设备，供日后核验来源。内容按 `msg.send` 的规则补全：文件按「在消息里使用文件」（[http/files.md](http/files.md)）绑定并补全 `name`、`size`、`mime`；引用回复补全摘要，被引用的消息找不到时去掉引用（原始字节串里仍保留）。
10. **推送**：按正常流程用 `msg.push` 推给会话成员的在线终端（包括提交者和发送者自己的终端），并纳入搜索和存档。

响应 `d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `results` | object[] | 与 `items` 一一对应，顺序相同 |

`results` 的每一项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 消息 ID；`raw` 无法解析或写法有歧义时为空字符串，按 `results` 的顺序对应 |
| `result` | string | `created` 新入库；`exists` 已存在；`rejected` 被拒绝 |
| `conv_id` | number | 会话 ID（能解析时） |
| `seq` | number | `created`、`exists` 时的会话序号 |
| `hlc` | string | `created`、`exists` 时入库的 HLC（可能已被纠正） |
| `file_attached` | boolean | 本条的 `file_id` 已绑定到消息上 |
| `reason` | string | `rejected` 时的原因，见下 |

| reason | 含义 |
| --- | --- |
| `bad_format` | 原始字节串无法解码或解析，写法有歧义（见「签名格式」），版本不对，缺字段，或消息类型不允许 |
| `cert_unknown` | 证书序列号不存在，或不是签发给该用户和设备的 |
| `bad_signature` | 签名验证失败 |
| `cert_expired` | 消息时间点不在证书有效期（含 3 天宽限）内 |
| `cert_revoked` | 消息时间点证书已被吊销 |
| `retention_expired` | 消息时间点早于消息保留期的截止时间，服务端不再保存 |
| `conv_not_found` | 会话不存在、不是可补传的类型（应用会话），或群已解散 |
| `not_member` | 发送者在消息时间点不是该会话的成员 |
| `submitter_not_member` | 提交者既不是发送者，也不是该会话的成员 |
| `invalid_content` | 内容不符合 `msg.send` 的规则（含全员禁言时普通成员发言） |
| `file_mismatch` | `file_id` 不存在，或与签名对象里的文件描述不一致 |

客户端处理：

- `created`、`exists`：本地消息按 `id` 更新为纠正后的 `hlc`，标记为已存档；不必等 `msg.push`。`seq` 不从这里单独写：每批之后从 `local_max_seq` 补拉一次（`sync.msgs`），连同中间的消息一起带上；序号在本机最近一页之前、补拉不到的，先不带序号，向上翻历史翻到那一页时再带上（只给这一条写上较小的序号，往前翻会从它开始，它和最近一页之间的就取不到了）。收到 `msg.push`、`sync.msgs`、历史时都按消息 ID 合并，补上序号，并用服务端的内容替换（文件描述换成带 `file.id` 的文件引用）。没有序号期间不能撤回、转发，也不显示已读。
- `rejected`：本地保留，标记为“未能存档”，不再重传；界面怎么显示见 docs/design/降级状态机.md。`file_mismatch` 说明客户端绑定错了文件，可改正 `file_id` 后重传这一条。`retention_expired` 的消息按 [http/monitor.md](http/monitor.md#retention) 的 `retention` 规则从本地删除。
- 被拒绝的条目服务端写安全日志（提交者、消息 ID、原因，不含正文），验签失败计入运行监控。

整帧失败（`res` 的 `ok` 为 false）：

| code | 含义 |
| --- | --- |
| `invalid_request` | `items` 为空或超过 100 条 |
| `p2p_not_allowed` | 本终端类型不参与降级 |
| `rate_limited` | 同一连接上一批还没处理完就发了下一批 |

示例：

```json
{"t": "sync.offline", "id": 57, "d": {"items": [
  {"raw": "eyJ2IjoxLCJpZCI6IjAxOTRhM2IyLTFjNGQt…", "sig": "MEUCIQDx…"},
  {"raw": "eyJ2IjoxLCJpZCI6IjAxOTRhM2I0LTc3YWEt…", "sig": "MEQCIHk…", "file_id": 88302}
]}}
```

```json
{"t": "res", "id": 57, "ok": true, "d": {"results": [
  {"id": "0194a3b2-1c4d-7e5f-8a90-b1c2d3e4f501", "result": "exists", "conv_id": 2048, "seq": 412, "hlc": "117943021539328001"},
  {"id": "0194a3b4-77aa-7b10-9c21-d3e4f5a6b702", "result": "created", "conv_id": 2048, "seq": 415, "hlc": "117943022123008000", "file_attached": true}
]}}
```

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **原始字节串的大小上限**：64 KB（一条 5000 字的文字消息远小于它；补传每批还要受 [ws.md](ws.md) 单帧 1 MB 的限制）。
- **降级期间新建单聊**：不支持，签名对象只能填已有的 `conv_id`（如需支持，可在签名对象里加对方用户 ID，`v` 不变，由服务端补传时建单聊）。
- **全量地址表的推送**：每次认证成功都推全量（最多约 1000 个终端，几百 KB 以内，简单可靠）；如重连频繁导致压力，再改为按版本号只推差异。
- **续期间隔**：`renew_after` 为签发后 24 小时（7 天有效期内有多次续期机会）。
- **设备证书申请的频率限制**：每个终端每小时 10 次。

## 实现说明

- **生成证书**：在服务器上运行一次 `imctl ca init --host <主机名或 IP> [--host …]`，在数据目录的 `keys/ca` 下生成根 CA、服务 CA、设备 CA 和服务器证书，并显示根证书指纹。已经有了就拒绝，不会覆盖（换根证书会让全部终端都不信任服务器）。`imctl ca show` 再看一次指纹；主机名或 IP 变了用 `imctl ca server-cert --host …` 重签服务器证书，运行中的 im-server 一小时内换上。密钥都是 ECDSA P-256。
- **根私钥**：im-server 不读 `keys/ca/root.key`，只有签发新的服务 CA、设备 CA 时才用得到，可以挪到离线介质保存。
- **HTTPS**：im-server 设了 `IM_HTTPS_ADDR`（服务器上为 `:443`）时用服务器证书提供全部接口，`IM_HTTP_ADDR`（服务器上为 `:80`）只提供根证书下载、其余跳转；没设时（本机开发、测试）全部用 HTTP。服务器证书每小时检查一次，续期后新建的连接就用新证书，不用重启。
- 还没有生成证书、又没设 `IM_HTTPS_ADDR` 时照常启动，证书接口返回 503 `unavailable`；`make dev` 第一次运行时自动生成一套本机用的。
- **设备证书**：每次签发在 `device_certs` 表记一行，过期的也保留（终端可能隔很久才恢复连接、补传当时的消息）。会话已被吊销时不签，返回 `unauthorized`；校验失败的申请也计入每小时 10 次。
- **吊销**：和让终端下线在同一个事务里完成，证书和会话要么都吊销、要么都没有。吊销的是没过期和还在 3 天宽限期内的证书。同一台机器重新登录不吊销，原来的证书接着用。
- **`ca_crl`**：吊销提交后马上推；连续吊销时两次推送至少隔 2 秒，中间的变化合在一次里。另外每分钟核对一次版本号，漏掉的补推。从没吊销过时 `crl_number` 为 0、`revoked` 为空数组，`updated_at` 是设备 CA 的生效时间。
- **`p2p.peers`**：变化每 2 秒合并成一帧；没有变化的终端不推。只有 `last_seen_at` 变了不推；在线终端的 `last_seen_at` 是生成时间。范围里没有自己这台终端；账号停用的人不列。被移出群、可见性规则变化后，不再看得到的终端在下一次增量里删除。
- **`ca_renew`**：在线终端的证书 24 小时内到期（含已过期）推 `expiring`；签发当前证书的设备 CA 不是服务器现在用的推 `ca_rotated`。没有续期时每小时再推一次，重新建连后也再推一次。还没申请过证书的终端不推。
- **`sync.offline`**：
  - 每条单独一个事务，一批里有的被拒绝不影响别的。服务端出错时整帧回 `internal`，已入库的不撤回，终端原样重传这一批，已入库的返回 `exists`。
  - `raw`、`sig`、证书序列号存在 `message_p2p` 表，发送端设备存在消息上。
  - 成员：已离开会话的人，离开的时刻不早于时间点就算在时间点上是成员；身份按现在的，已离开的按普通成员算。
  - 内容只核对第 7 步列出的几项。单聊的对方已停用、双方在通讯录里互相看不到时，在线不能发，补传照收（消息在降级期间已经发出，待确认 4）。
  - 引用的消息 ID 格式不对也按找不到处理，去掉引用。
  - 图片、文件消息的文件名用签名里的，MIME 类型由服务端按文件名定；补传的人上传时改了文件名，不影响消息里显示的。`file_mismatch` 也包括：文件不是图片却用在图片消息里。
  - 给已入库、还缺文件的消息补文件时，按入库时存下的原始字节串核对，不看这次提交的；提交者现在要在会话中，文件要求同第 8 步，不符合时照样返回 `exists`，`file_attached` 不出现。已撤回的消息不补。补上后服务端不另外推送：已经收到 `file.id` 为 0 的在线终端自己重取，在 5 秒、15 秒、1 分钟、5 分钟、15 分钟时各取一次，打开会话、重新连上时也取（待确认 5）。
  - 被拒绝的在服务日志里记一条，有提交者、终端、消息 ID 和原因，没有正文；计入运行监控由「运行监控」接上。
  - 消息保留期取后台消息与文件设置的 `message_retention`：开启时，早于截止时间（现在减去保留年数、取那一天的 0 点，服务器时区）的消息返回 `retention_expired`。
- **终端上报的地址**：每次建连用这次 `auth` 上报的 `lan_addrs` 整体替换原来的：只收 IPv4 单播地址，回环、链路本地、组播地址和格式不对的忽略，最多 16 个。这次没有上报能用的地址时，这个终端不出现在别人的地址表里，自己照常收地址表。`p2p_port` 没传或超出范围时按 47100。
- **参与降级的终端类型**：im-server 的环境变量 `IM_P2P_PLATFORMS`，默认 `windows`；手机端验证通过后改成 `windows,android` 之类，不用改代码。

## 待确认

1. **手机端是否参与**：需求写明安卓可参与降级、鸿蒙需验证。本文在结论出来前只对 Windows 开放证书、地址表和补传，手机端调用返回 `p2p_not_allowed`；结论通过后改配置开放，不改协议。由「工程与技术验证 · 验证：手机端降级直连」的结论定。
2. **证书里写用户和设备的方式**：本文用 SAN 里的 `urn:im:user:<user_id>`、`urn:im:device:<device_id>`，需与直连原型对齐后定稿。由「工程与技术验证 · 验证：降级直连」的结论定。
3. **服务器证书的有效期**：技术设计摘录里只写了到期前 30 天自动续期，没写有效期。本文取 1 年：Apple 等系统对有效期过长的服务器证书会拒绝。由用户定。
4. **单聊的对方已停用或互相看不到时的补传**：「补传」第 7 步只列了长度、@、全员禁言几项，没有列这两种情况。本文按列出的做，照收。由用户定。
5. **补上文件后要不要通知在线终端**：文件补到已入库的消息上时，服务端不通知已经收到这条消息（`file.id` 为 0）的在线终端，由客户端按 5 秒、15 秒、1 分钟、5 分钟、15 分钟各重取一次，打开会话、重新连上时也取。15 分钟以后才补上的，要等打开会话或重新连上才看到。要更及时，可以由服务端重新推一次 `msg.push`（终端按消息 ID 合并、用服务端的内容替换）。由用户定。
