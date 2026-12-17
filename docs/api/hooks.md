# 群机器人 Webhook（/hooks/robot）

**状态**：草案。提供方 A 的「开放平台与统一认证 · 群机器人」；使用方：往群里推送通知的脚本、设备和构建工具。机器人的添加、停用和全局设置见 [http/apps.md](http/apps.md)（C 的「开放平台与统一认证 · 统一登录页与群机器人界面」、A 的「开放平台与统一认证 · 后台“应用与机器人”“统一认证”页面」使用）。

- 依据：技术设计「群机器人」「开放接口」「网络与端口」「技术验证」（机器人格式兼容），需求「开放平台与第三方对接 · 群机器人」「安全 · 第三方接入」，原型 GroupSettings、AppMessages、AdminApps。
- 消息内容的结构见 [messages.md](messages.md)；Go 结构见 `server/internal/protocol/robot.go`。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `POST /hooks/robot/{key}` | 往机器人所在的群发一条消息 | 持有 Webhook 地址的脚本或设备（开启签名时还要有签名密钥） | 写 |

- 只有这一个接口。机器人只能发、不能收：读不到群聊内容，也收不到 @ 它的消息（收消息要等以后做了事件回调）。
- 对这个地址的 GET 等其他方法返回 405。

## 地址与密钥

| 项目 | 规则 |
| --- | --- |
| Webhook 地址 | `https://<服务器>/hooks/robot/<key>`，例如 `https://im.local/hooks/robot/Qx3m…`；`key` 是 32 字节随机数的 base64url 编码（43 个字符），服务端只存哈希 |
| 地址怎么得到 | 群主或群管理员在群设置里添加机器人时显示一次；忘记了只能“重置地址”，旧地址立即失效（见待确认 1） |
| 签名密钥 | 可选。开启签名时得到一个以 `SEC` 开头的密钥（`SEC` + 64 个十六进制字符），同样只显示一次；服务端用主密钥加密保存 |
| 作用范围 | 一个地址只能往添加它的那个群发消息 |
| 网络 | 只在内网可用，只走 HTTPS；调用方要信任内网根证书（同 [open.md](open.md#接入前提)） |
| 来源 IP | 机器人设了 IP 白名单时，只接受白名单里的地址；按 TCP 连接的对端地址判断，不看 `X-Forwarded-For` |

## 请求

- 方法 `POST`，请求体是 JSON（UTF-8），最大 64 KB；按 JSON 解析请求体，不检查 `Content-Type`，兼容没写这个头的旧脚本。
- 开启签名时，在地址后面加查询参数 `timestamp` 和 `sign`，见「签名」。
- 请求体按机器人添加时选的**兼容格式**解析（本系统格式、企业微信、钉钉）；与所选格式对不上时返回 `robot_format_mismatch`。

各格式支持的消息：

| 兼容格式 | 支持 | 落库的消息类型 | 不支持（返回 `robot_msgtype_unsupported`） |
| --- | --- | --- | --- |
| 企业微信（`wecom`） | `text`、`markdown` | `text`、`markdown` | `markdown_v2`、`image`、`news`、`file`、`voice`、`template_card` |
| 钉钉（`dingtalk`） | `text`、`markdown` | `text`、`markdown` | `link`、`actionCard`、`feedCard` |
| 本系统（`native`） | `text`、`markdown`、`link`、`card` | 同左 | `image`、`file`（机器人不能上传文件） |

### 企业微信格式

```json
{"msgtype": "text", "text": {"content": "夜间全量备份完成：db-01，耗时 42 分钟，共 186 GB。", "mentioned_list": ["@all"], "mentioned_mobile_list": []}}
```

```json
{"msgtype": "markdown", "markdown": {"content": "**[已恢复]** 数据库主机磁盘使用率\n> 主机：db-01（10.10.2.21）\n> 当前：/data 磁盘使用率 71%"}}
```

| 字段 | 转成本系统消息 |
| --- | --- |
| `msgtype` = `text`，`text.content` | `text` 消息，`content.text` = `text.content` |
| `msgtype` = `markdown`，`markdown.content` | `markdown` 消息，`content.text` = `markdown.content`；`content.title` 取正文第一行去掉 Markdown 标记后的前 64 字 |
| `text.mentioned_list`、`text.mentioned_mobile_list` | 忽略，不 @ 任何人（待确认 3） |

- 企业微信 Markdown 里的 `<font color="...">` 标签不渲染，按客户端的 Markdown 白名单显示为纯文本（白名单见 [messages.md](messages.md#markdown)）。

### 钉钉格式

```json
{"msgtype": "text", "text": {"content": "构建成功：im-server #482"}, "at": {"atMobiles": [], "atUserIds": [], "isAtAll": false}}
```

```json
{"msgtype": "markdown", "markdown": {"title": "构建失败", "text": "#### im-server #483 构建失败\n- 分支：open-robot\n- [查看日志](https://ci.example.local/job/483)"}, "at": {"isAtAll": false}}
```

| 字段 | 转成本系统消息 |
| --- | --- |
| `msgtype` = `text`，`text.content` | `text` 消息 |
| `msgtype` = `markdown`，`markdown.title`、`markdown.text` | `markdown` 消息，`content.title` = `markdown.title`，`content.text` = `markdown.text` |
| `at.atMobiles`、`at.atUserIds`、`at.isAtAll` | 忽略，不 @ 任何人（待确认 3） |

- 钉钉的字段名是驼峰（`atMobiles`、`isAtAll`），按钉钉原样接收。

### 本系统格式

```json
{"kind": "card", "content": {
  "title": "数据库主机磁盘使用率超过 90%",
  "status": {"text": "严重", "tone": "bad"},
  "fields": [{"label": "级别", "value": "严重"}, {"label": "主机", "value": "db-01（10.10.2.21）"}, {"label": "指标", "value": "/data 磁盘使用率 92%"}, {"label": "时间", "value": "09:42:10"}],
  "buttons": [{"text": "查看详情", "url": "https://monitor.example.local/alert/123"}]
}}
```

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | string | 是 | `text`、`markdown`、`link`、`card` |
| `content` | object | 是 | 结构同 [messages.md](messages.md)，规则和字数上限同 [open.md](open.md#post-openv1messages) 的发消息：`text` 不支持 `mentions`、`mention_all`、`quote`；`link` 不支持 `image` |

### 内容上限

- 文字、Markdown 正文最多 5000 字；卡片和链接的字数上限同 [open.md](open.md#post-openv1messages)（都是草案值）。
- 内容为空、超长时返回 `invalid_request`。

## 签名

机器人开启“签名校验”后，每个请求都必须带签名；没开启时带了也不校验。算法与钉钉自定义机器人的加签相同，已按钉钉加签的脚本只改地址和密钥即可。

| 项目 | 规则 |
| --- | --- |
| 参数位置 | 查询参数：`?timestamp=<毫秒>&sign=<签名>` |
| `timestamp` | 发送时的 Unix 时间，毫秒 |
| 待签名字符串 | `timestamp + "\n" + 签名密钥`（`\n` 是换行符） |
| 签名 | `Base64( HMAC-SHA256(key = 签名密钥, message = 待签名字符串) )`，放进查询参数前做 URL 编码 |
| 时间窗口 | `timestamp` 与服务器时间相差不超过 5 分钟（钉钉为 1 小时，见待确认 4）；超出返回 `robot_timestamp_expired` |
| 校验失败 | 缺少参数或签名不对返回 `robot_sign_invalid` |

- 服务器和发送端都应从内网 NTP 同步时间。
- 签名比较用定长比较，防止计时攻击。

Python 示例：

```python
import base64, hashlib, hmac, time, urllib.parse, requests

secret = "SEC…"
url = "https://im.local/hooks/robot/Qx3m…"
ts = str(round(time.time() * 1000))
sign = base64.b64encode(hmac.new(secret.encode(), f"{ts}\n{secret}".encode(), hashlib.sha256).digest()).decode()
resp = requests.post(f"{url}?timestamp={ts}&sign={urllib.parse.quote_plus(sign)}",
                     json={"msgtype": "text", "text": {"content": "巡检完成，无异常"}},
                     verify="im-root-ca.crt")
assert resp.json()["errcode"] == 0, resp.text
```

Shell 示例：

```bash
TS=$(($(date +%s%N)/1000000))
SIGN=$(printf '%s\n%s' "$TS" "$SECRET" | openssl dgst -sha256 -hmac "$SECRET" -binary | base64 | jq -sRr @uri)
curl --cacert im-root-ca.crt -H 'Content-Type: application/json' \
  -d '{"msgtype":"text","text":{"content":"巡检完成，无异常"}}' \
  "https://im.local/hooks/robot/Qx3m…?timestamp=$TS&sign=$SIGN"
```

## 响应

响应体统一为下面的 JSON，三种格式都一样。企业微信和钉钉的脚本按 `errcode == 0` 判断成功，原样可用。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `errcode` | number | 0 表示成功；失败时等于 HTTP 状态码（400、401、403、404、413、429、500、503） |
| `errmsg` | string | 成功为 `ok`；失败时是中文短句 |
| `code` | string | 失败时出现：本系统的错误码，见「错误」 |
| `message_id` | string | 成功时出现：落进群里的消息 ID |

- HTTP 状态码如实反映结果：成功 200，失败 4xx、5xx（企业微信和钉钉失败时也回 200，本系统不这样做，见待确认 5）。
- 429 时带 `Retry-After` 响应头（秒）。

```json
{"errcode": 0, "errmsg": "ok", "message_id": "0193f2c9-5d10-7b2e-8a41-3c9e0f1d2b7a"}
```

```json
{"errcode": 401, "errmsg": "签名不正确，请检查签名密钥和算法", "code": "robot_sign_invalid"}
```

## 错误

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 请求体不是 JSON、缺少字段、内容为空或超长 |
| `robot_format_mismatch` | 400 | 请求体不是机器人所选的兼容格式，例如企业微信格式的机器人收到了 `{"kind": …}` |
| `robot_msgtype_unsupported` | 400 | 该格式下不支持的消息类型，见「请求」 |
| `robot_sign_invalid` | 401 | 开启了签名，但没带 `timestamp`、`sign`，或签名不对 |
| `robot_timestamp_expired` | 401 | `timestamp` 超出 5 分钟窗口 |
| `feature_disabled` | 403 | 系统管理员已全局关闭群机器人 |
| `robot_dept_not_allowed` | 403 | 系统管理员只允许指定部门的群使用机器人，本群不在其中 |
| `robot_disabled` | 403 | 机器人已被群主、群管理员或系统管理员停用 |
| `robot_ip_not_allowed` | 403 | 来源 IP 不在机器人的 IP 白名单里 |
| `not_found` | 404 | 地址不存在、已重置、机器人已删除或所在群已解散 |
| `payload_too_large` | 413 | 请求体超过 64 KB |
| `rate_limited` | 429 | 超过频率限制 |
| `internal` | 500 | 服务端内部错误 |
| `unavailable` | 503 | 服务暂不可用（例如主备切换中），稍后重试 |

- 检查顺序：地址 → 机器人是否停用 → 全局开关与部门 → IP 白名单 → 签名 → 频率 → 请求体。
- 聊天敏感词拦截是 V2 功能，V1 不检查；V2 加入后对机器人消息同样生效。

## 规则

### 落库与显示

- 消息以 `sender_kind` = `robot`、`sender_id` = 机器人 ID 写进机器人所在的群，`origin` 为 `online`；和人发的消息一样分配序号、推送、进入搜索和审计（原型 AdminApps：“机器人消息同样受审计”）。
- 消息 ID 由服务端生成（UUIDv7）。Webhook 没有幂等键：调用方超时后重试，可能出现两条相同的消息。
- 客户端显示机器人名称和“机器人”标识；卡片底部的“来自 …”显示机器人的说明（例如“巡检脚本”），没有说明时显示机器人名称。机器人信息按 ID 查，见 [http/apps.md](http/apps.md#get-apiv1appslookup)。

### 全局关闭与部门限制

- 系统管理员可以全局关闭群机器人，或只允许指定部门的群添加和使用机器人，见 [http/apps.md](http/apps.md#系统管理员群机器人)。
- 这两项在**每次推送时**检查：关闭后原有机器人的请求一律返回 `feature_disabled`，配置保留；重新开启后按各自的状态恢复（原型 AdminApps）。
- “群所在的部门”：部门群是它对应的部门；普通群是群主的主部门（待确认 2）；指定部门含下级部门。

### 频率限制

| 限制 | 默认值 | 说明 |
| --- | --- | --- |
| 每个机器人 | 每分钟 20 条 | 与企业微信、钉钉群机器人的限制相同，原有脚本不用改（待确认 6） |

计数放在 Redis；超出返回 429 `rate_limited`，带 `Retry-After`。

### 操作日志

- 每次推送都写操作日志（动作 `open.robot.push`，命名规则见 [http/audit.md](http/audit.md#action-命名)）：机器人、所在群、来源 IP、结果（成功或失败的 `code`），不记消息内容和签名。
- 地址不存在（`not_found`）的请求找不到机器人，不写操作日志，只写服务日志，避免被无效请求刷满操作日志。
- 群主、群管理员和系统管理员对机器人的管理操作见 [http/apps.md](http/apps.md#操作日志)。

## 待确认

1. **Webhook 地址能否再次查看**：原型 AdminApps 写“地址在群设置里查看和重置”，计划也写“复制 Webhook 地址”；但技术设计的 robots 表只存 `key_hash`，服务端无法还原地址。本文照技术设计：地址只在添加和重置时显示一次，之后只能重置。如果要能随时查看，需要把 `key_hash` 改为加密保存，请技术负责人确认。
2. **“所在部门”的含义**：技术设计说“只允许指定部门的群添加”，没说普通群属于哪个部门。本文取部门群对应的部门，普通群取群主的主部门（群主转让后随之变化），指定部门含下级部门。
3. **@ 人**：企业微信的 `mentioned_list`、`mentioned_mobile_list` 和钉钉的 `at` 本文全部忽略，不提醒任何人，也不支持 @所有人（群里只有群主和群管理员能 @所有人）。如需按手机号 @ 人，请产品负责人确认。
4. **签名时间窗口**：技术设计没写。本文取 5 分钟（钉钉是 1 小时），更难重放；发送端时钟偏差超过 5 分钟时会被拒绝。
5. **失败时的 HTTP 状态码**：企业微信、钉钉失败时也回 HTTP 200，靠 `errcode` 区分。本文失败时回真实的 4xx、5xx，同时 `errcode` 非 0；只看 `errcode` 的脚本照常工作，只看 HTTP 状态的脚本也能发现失败。请在「技术验证」的机器人格式兼容验证里用单位现用的工具确认。
6. **频率限制**：技术设计没写机器人的限额。本文每个机器人每分钟 20 条。
7. **兼容的消息类型**：本文只兼容企业微信、钉钉的 `text` 和 `markdown`（技术设计「群机器人」的范围）；钉钉的 `link`、`actionCard` 等，以及企业微信的 `image`、`news` 等返回 `robot_msgtype_unsupported`。技术验证中如发现单位现用工具依赖其他类型，再补充。
