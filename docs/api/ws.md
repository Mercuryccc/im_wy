# WebSocket 连接与帧

**状态**：全部帧和推送已实现；连接、认证、心跳和帧的分发在 `server/internal/gateway`（见「实现说明」），各种帧和推送由对应的模块处理。接口桩（`IM_STUBS=on`）仍保留，桩里的行为和不模拟的部分见 [stub.md](stub.md)。提供方 A 的「账号、组织与登录 · 账号、登录与终端」（auth 的令牌校验、强制下线）、「即时通讯 · 网关、会话与消息写入」（连接、心跳、`msg.send`、`msg.push`、`sync.convs`）、「即时通讯 · 同步、已读、撤回与群管理」（`sync.msgs`、`read.mark`、`read.push`、`conv.watch`、`msg.recall`、`conv_settings`、`msg_remind`）、「文件与截图 · 文件上传、加密存储与下载」（`stickers_changed`），使用方 C 的「账号、组织与登录 · 连接层、登录与注册页」「即时通讯 · 主界面、通讯录、会话列表与文本聊天」「即时通讯 · 同步引擎、发送队列与消息状态」、B 的「账号、组织与登录 · 登录、会话列表、通讯录与“我的”」「即时通讯 · 聊天、同步与本地库」。

- 依据：技术设计「通信协议」「消息同步」「数据模型 · 关键设计」「安全设计 · 页面安全」，需求「即时通讯」「终端特性」，原型 Main、ChatActions、GroupSettings、MobileChat。
- 结构定义在 `server/internal/protocol/conv.go`；帧类型常量在 `frame_types.go`，消息在 `message.go`。
- 消息的结构和各类型内容见 [messages.md](messages.md)；会话对象、群管理、历史分页、群已读状态、转发、提醒未读见 [http/convs.md](http/convs.md)；收藏表情见 [http/stickers.md](http/stickers.md)。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 帧一览

| 帧 | 方向 | 用途 | 定义 |
| --- | --- | --- | --- |
| `auth` | 客户端 → 服务端 | 连接后的第一帧 | 本文 |
| `ping` / `pong` | 客户端发 `ping`，服务端回 `pong` | 心跳 | 本文 |
| `res` | 服务端 → 客户端 | 请求帧的响应 | 本文 |
| `msg.send` | 客户端 → 服务端 | 发消息 | 本文 |
| `msg.push` | 服务端 → 客户端 | 新消息，含 system 消息 | 本文 |
| `msg.recall` | 客户端 → 服务端 | 撤回消息 | 本文 |
| `sync.convs` | 客户端 → 服务端 | 拉取全部会话，对账 | 本文 |
| `sync.msgs` | 客户端 → 服务端 | 按序号拉取某会话的消息 | 本文 |
| `read.mark` | 客户端 → 服务端 | 上报已读 | 本文 |
| `read.push` | 服务端 → 客户端 | 已读变化 | 本文 |
| `conv.watch` | 客户端 → 服务端 | 声明当前打开的会话 | 本文 |
| `event.push` | 服务端 → 客户端 | 事件：强制下线、会话设置同步、提醒未读、收藏表情、公告、文件库、证书等 | 本文「event.push 类型总表」，各 kind 的字段在负责的文件里 |
| `sync.offline` | 客户端 → 服务端 | 恢复后补传降级期间的消息 | [offline.md](offline.md) |
| `p2p.peers` | 服务端 → 客户端 | 降级用的地址表 | [offline.md](offline.md) |
| `ai.delta` | 服务端 → 客户端 | AI 输出的增量文本 | [http/ai.md](http/ai.md) |

## 连接

- 地址：`wss://<服务器>/ws`；开发环境为 `ws://127.0.0.1:8080/ws`。
- 先用 REST 接口登录拿到访问令牌和设备 ID（见 [http/auth.md](http/auth.md)），再建连。
- 令牌放在 `auth` 帧里，不放在 URL 里，避免进入访问日志。
- 每个设备同时只保持一条连接（见「关闭码」4009，待确认 1）。

## 帧格式

所有帧都是一个 JSON 对象（WebSocket 文本消息）：

| 帧 | 结构 | 说明 |
| --- | --- | --- |
| 请求帧 | `{"t": "<类型>", "id": 42, "d": {...}}` | 客户端发出；`id` 在本连接内从 1 递增 |
| 响应帧 | `{"t": "res", "id": 42, "ok": true, "d": {...}}`<br>`{"t": "res", "id": 42, "ok": false, "err": {"code": "...", "msg": "..."}}` | 服务端对每个请求帧回且只回一个，`id` 与请求相同 |
| 推送帧 | `{"t": "<类型>", "d": {...}}` | 服务端主动发出，没有 `id` |

- `err` 的结构与 REST 失败响应里的 `err` 相同，通用错误码见 [README.md](README.md#通用错误码)。WebSocket 上没有 HTTP 状态和响应头，需要等待的秒数放在 `details.retry_after`。
- 请求帧的类型未知或 `d` 不合法时，响应 `invalid_request`。客户端发来的、没有 `id` 的帧（`ping` 除外）服务端忽略。
- 帧不是合法 JSON 或缺少 `t` 时，服务端以关闭码 4000 断开。
- **大小上限**：客户端发出的单帧最大 1 MB，超过时服务端以关闭码 1009 断开。服务端发出的帧不设上限：一条消息最多 256 KB（[messages.md](messages.md#大小上限)），`sync.msgs` 一页最多约 1 MB，`sync.convs` 随会话数增长，每个会话的 `last_msg` 只有摘要。客户端的读取上限不要低于 8 MB。
- **处理顺序**：同一连接上的 `msg.send` 按收到的顺序处理和分配序号，客户端可以连续发出而不必逐条等待响应；其他请求可能并发处理，响应顺序不保证，客户端按 `id` 对应。
- **未知字段**：双方都忽略不认识的字段；客户端遇到不认识的帧类型、`event.push` 的 `kind` 时忽略，不报错，以便服务端先升级。

## 连接过程

1. **认证**：建连后 10 秒内发送 `auth` 帧，收到 `auth` 的响应前不要发别的帧。超时、认证前发了别的帧，服务端以关闭码 4001 断开；认证失败时，服务端先回 `res`（带错误码），再断开，客户端按错误码处理（错误码和对应的关闭码见「auth」）。
2. **对账**：认证成功后先发 `sync.convs`，按各会话的 `max_seq` 补齐缺失的消息（见「sync.convs」）。认证成功后服务端可能马上开始推送 `msg.push`、`p2p.peers`、`ca_crl`、`retention` 等，对账完成前收到的 `msg.push` 先缓存，对账后按序号合并。
3. **心跳**：客户端每 25 秒发一次 `ping`；服务端 60 秒内收不到任何帧，以关闭码 4008 断开。
4. **重连**：按 1、2、3、5、5…… 秒的间隔重试，每次加随机抖动，保证服务端重启后 10 秒内重连上。
   - 桌面端连续 30 秒连不上，进入降级模式，同时继续每 5 秒重试；手机端是否参与降级见 [offline.md](offline.md)。
   - 浏览器端连续 30 秒连不上，显示服务器不可达。
   - 只有建连失败、超时才计入这 30 秒；连上了但被关闭（4001、4003、4009 等）说明服务端可达，不进入降级。
5. **令牌过期**：`auth` 返回 `unauthorized` 时，客户端先调用刷新接口拿新令牌，再重连；刷新失败则回登录页。连接建立后访问令牌到期，服务端不断开已认证的连接，避免每 2 小时重连一次；令牌被吊销（强制下线、停用、改密、移除终端）时服务端推送 `kicked` 后断开。
6. **强制下线**：服务端先推送 `event.push`（`kind` 为 `kicked`），再以关闭码 4003 断开。客户端清空令牌，回到登录页并提示原因，不自动重连。这时还没写给它的帧都丢掉，之后收到的请求不再处理，也不回响应；5 秒内没有关好的直接断开，读得慢的客户端可能收不到 `kicked`。

### 关闭码

| 关闭码 | 原因 | 客户端处理 |
| --- | --- | --- |
| 1001 | 服务端重启或停机 | 按重连间隔重连 |
| 1009 | 客户端发出的帧超过 1 MB | 记录日志，丢弃这一帧（发送队列里的消息标为失败），按重连间隔重连 |
| 1011 | 服务端内部错误 | 按重连间隔重连 |
| 4000 | 帧不是合法 JSON 或缺少 `t` | 记录日志后按重连间隔重连 |
| 4001 | 未认证：10 秒内没有 `auth`、认证前发了别的帧，或认证失败（`unauthorized`、`password_change_required`） | 收到了 `auth` 的失败响应时按错误码处理；没收到时刷新令牌后重连，刷新失败回登录页 |
| 4003 | 被强制下线或远程擦除（已先推送 `kicked`、`device_wipe`，或 `auth` 回了 `device_wiped`） | 不重连，回登录页；擦除时先清除本地数据 |
| 4008 | 60 秒没收到任何帧 | 按重连间隔重连 |
| 4009 | 同一设备建立了新连接，本连接被替换 | 不自动重连，提示“已在其他窗口或标签页打开，本页已断开”（草拟），由用户点“在本页使用”再连；两个页面都不能自动重连，否则会互相抢 |
| 4010 | 客户端版本低于最低版本（已先回 `client_upgrade_required`） | 不重连，按 [http/client.md](http/client.md)「最低版本」升级 |

## auth

客户端 → 服务端，连接后的第一帧。

请求 `d`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `token` | string | 是 | 访问令牌 |
| `device_id` | string | 是 | 登录时服务端返回的设备 ID；须与令牌绑定的设备一致 |
| `client_version` | string | 是 | 客户端版本号，例如 `"1.0.0"` |
| `lan_addrs` | string[] | 参与降级的终端必填 | 本机局域网 IPv4 地址，降级直连用；Windows 桌面端必填，安卓、鸿蒙按 [offline.md](offline.md)（待确认 2）；浏览器端不传 |
| `p2p_port` | number | 参与降级的终端必填 | 本机直连端口，默认 47100；浏览器端不传 |
| `device_name` | string | 否 | 终端名称，供本人和管理员在终端列表里识别；桌面端报计算机名。超过 64 字的截短，不传时不改原来的 |

成功时响应 `d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user_id` | number | 当前用户 ID |
| `server_time` | string | 服务端当前时间，客户端据此估计时钟偏差 |
| `ping_interval` | number | 心跳间隔，秒，当前为 25 |
| `idle_timeout` | number | 服务端断开空闲连接的时间，秒，当前为 60 |
| `recall_window` | number | 可选，发送者撤回自己消息的时限，秒，默认 120。在线期间改了推 [msg\_settings](#msg_settings)。服务端一时取不到时不返回，客户端沿用上次的，没有就按 120 |

失败的错误码：

| code | 含义 | details | 关闭码 | 客户端处理 |
| --- | --- | --- | --- | --- |
| `unauthorized` | 令牌无效、过期、已被吊销，或与 `device_id` 不符 | — | 4001 | 刷新令牌后重连；刷新失败回登录页 |
| `password_change_required` | 账号必须先修改密码 | — | 4001 | 进入改密页（[http/auth.md](http/auth.md)），改完再连 |
| `device_wiped` | 本终端已被管理员远程擦除（离线时下达、上线才生效）。令牌要是这台终端的，已被吊销、过期的也算；访问令牌已经换过的先得到 `unauthorized`，刷新令牌时再得到 `device_wiped` | `device_id` | 4003 | 清除本机全部本地数据，回登录页，不重连；见 [http/admin.md](http/admin.md) |
| `client_upgrade_required` | 客户端版本低于本终端类型的最低版本 | `min_version` 最低版本；`latest_version` 最新版本；`download_url` 最新安装包地址，浏览器端没有 | 4010 | 不再自动重连，按终端类型升级：桌面端立即用更新器升级，浏览器端刷新页面，手机端提示下载安装；详见 [http/client.md](http/client.md)「最低版本」 |

- 错误码常量 `CodeClientUpgradeRequired` 和 details 结构在 `client.go`（账号起草）。

示例：

```json
{"t": "auth", "id": 1, "d": {"token": "at_…", "device_id": "dv_…", "client_version": "1.0.0", "lan_addrs": ["10.1.20.37"], "p2p_port": 47100}}
{"t": "res", "id": 1, "ok": true, "d": {"user_id": 9, "server_time": "2027-01-11T09:30:12.345Z", "ping_interval": 25, "idle_timeout": 60, "recall_window": 120}}
{"t": "res", "id": 1, "ok": false, "err": {"code": "client_upgrade_required", "msg": "当前版本过低，请升级到 1.0.4 后使用", "details": {"min_version": "1.0.2", "latest_version": "1.0.4", "download_url": "https://im.local/api/v1/client/files/im-desktop_1.0.4_x64.msi"}}}
```

## ping / pong

- 客户端发 `{"t": "ping"}`，服务端回 `{"t": "pong"}`；两者都没有 `id` 和 `d`，没有 Go 结构。
- 服务端收到任何帧都会重新计算空闲时间，所以有其他帧往来时也照常每 25 秒发 `ping`，实现最简单。

## msg.send

客户端 → 服务端，发一条消息。用户只能发 `text`、`image`、`file`、`sticker`（[messages.md](messages.md#消息类型)）；多选转发、合并转发用 [http/convs.md](http/convs.md#post-apiv1convsconv_idforward) 的转发接口。

请求 `d`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | string | 是 | 消息 ID：客户端生成的 UUIDv7，小写带连字符；重发时用同一个 |
| `conv_id` | number | 是 | 会话 ID |
| `kind` | string | 是 | `text`、`image`、`file`、`sticker` |
| `content` | object | 是 | 内容，结构见 [messages.md](messages.md#消息类型)；引用只填 `quote.msg_id`，文件和表情只填 `file.id`，其余由服务端补全 |
| `hlc` | string | 否 | 本机 HLC，十进制字符串；在线发送时服务端用自己的 HLC 覆盖 |
| `model_id` | string | 否 | 只对 AI 对话里的提问有效：从本人可选的模型里选一个（[http/ai.md](http/ai.md)），不带时用该能力的首选；发往其他会话时忽略 |

成功时响应 `d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `seq` | number | 服务端分配的会话内序号 |
| `hlc` | string | 服务端写库时的 HLC，十进制字符串 |
| `created_at` | string | 服务端写库时间 |
| `content` | object | 服务端补全后的内容：文件引用补上 `name`、`size`、`mime`，引用回复补上摘要等。转发文件、发表情时服务端为本会话新建文件记录，`file.id` 会变（[http/files.md](http/files.md)「在消息里使用文件」），发送端以这里为准，因为发出这条消息的连接收不到它的 `msg.push` |

错误：

| code | 含义 | details |
| --- | --- | --- |
| `invalid_request` | 字段缺失或格式不对；`id` 不是 UUIDv7；`kind` 不是 `text`、`image`、`file`、`sticker`；文字超过 5000 字；@ 了不在会话里的人；在单聊、应用会话或文件传输助手里 @所有人；引用的消息不在本会话或本人看不到；表情不是支持的图片或超过大小上限 | `fields`，如 `{"content.text": "too_long"}`、`{"content.quote.msg_id": "not_found"}` |
| `not_found` | 会话不存在或你从没加入过；引用的文件不存在或你无权使用 | — |
| `not_member` | 你已退出、被移出，或群已解散 | `status`：`left`、`removed`、`dissolved` |
| `conv_muted` | 群开启了全员禁言，你是普通成员 | — |
| `forbidden` | 普通成员 @所有人；普通应用的通知会话不能回复；单聊双方在通讯录里互相看不到 | — |
| `peer_disabled` | 单聊对方账号已停用 | — |
| `conflict` | 这个消息 ID 已被别的会话或别的发送者用过 | — |
| `rate_limited` | 超过每人每秒 20 条，或用已经发过的文件太多（见「频率限制」） | `retry_after`：秒 |

AI 对话里发消息的额外错误（额度、排队、暂不可用、所选模型不可用）见 [http/ai.md](http/ai.md)。

服务端规则：

- **序号**：在一个事务里分配序号、写库，提交后推送（技术设计「会话序号」）。
- **幂等**：同一发送者在同一会话里重复发送同一 `id`，只入库一次，返回第一次的 `seq`、`hlc`、`created_at`，不再推送；同一 `id` 出现在别的会话或别的发送者时返回 `conflict`，防止借用别人的消息 ID。
- **HLC**：在线消息一律用服务端 HLC，所以显示顺序与序号一致。
- **@**：`mentions` 只能是本会话在会话中的成员；`mention_all` 只有群主和群管理员能用。被 @ 的人（@所有人时全体成员）的 `mention_seq` 更新为这条消息的序号（[http/convs.md](http/convs.md#会话对象)）。
- **单聊**：对方账号已停用时拒绝；双方任一方能在通讯录里看到另一方才能发（[http/convs.md](http/convs.md#通讯录可见性)）。
- **应用会话**：普通应用的会话不能发；AI 助手的会话按 [http/ai.md](http/ai.md)。
- **全员禁言**：群开启了全员禁言（`mute_all`）时，只有群主和群管理员能发，普通成员返回 `conv_muted`；应用、群机器人和群里 @AI 助手后 AI 的回答不受影响（[http/convs.md](http/convs.md#patch-apiv1convsconv_id)）。
- **文件传输助手**：`self` 会话按单聊的规则发，不能 @ 人。
- **转发**：单条转发可以直接用 `msg.send` 把原消息的内容作为新消息发出（文件、表情填原文件 ID，服务端为本会话新建文件记录）；多选转发、合并转发和转发 AI 回答用 [http/convs.md](http/convs.md#post-apiv1convsconv_idforward) 的转发接口，由服务端按消息 ID 组装。
- 发送不会自动推进本人的 `read_seq`；本人发的消息不计入本人的未读数。

客户端规则（技术设计「发送可靠性」）：

- 先把消息放进发送队列（桌面端存本地库，浏览器端在内存），界面显示“发送中”，再发帧。
- 5 秒没收到响应，用同一个 `id` 重发；2 分钟仍没成功，标为“发送失败”，用户可以手动重发（仍用同一个 `id`）。
- 收到成功响应后标为“已发送”，记下 `seq`、`hlc`、`created_at`，用响应里的 `content` 替换本地内容，并用服务端的 `hlc` 推进本地 HLC 时钟。重发得到的是第一次的结果：本机这条已经标了撤回时，只记 `seq`、`hlc`、`created_at`，不写回 `content`。
- 响应没收到，而 `sync.msgs`、`msg.push` 或历史带回了同一个 `id`：服务端已经存下，本机标着“发送中”“发送失败”的改为“已发送”。
- 断线时队列暂停；重连并完成 `sync.convs` 后按队列顺序重发。
- `rate_limited` 按 `retry_after` 等待后自动重发；其他错误标为“发送失败”并显示 `msg`，不自动重发。
- 发出这条消息的连接不会再收到它的 `msg.push`；本人的其他终端会收到。

示例：

```json
{"t": "msg.send", "id": 42, "d": {"id": "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60", "conv_id": 1024, "kind": "text", "content": {"text": "@王强 降级模式那部分你帮忙看一下，重点是群聊补传。", "mentions": [9]}, "hlc": "117942505439232001"}}
{"t": "res", "id": 42, "ok": true, "d": {"seq": 356, "hlc": "117942505439232002", "created_at": "2027-01-11T02:15:12.345Z", "content": {"text": "@王强 降级模式那部分你帮忙看一下，重点是群聊补传。", "mentions": [9]}}}
{"t": "res", "id": 43, "ok": false, "err": {"code": "not_member", "msg": "你已被移出该群聊", "details": {"status": "removed"}}}
```

## msg.push

服务端 → 客户端，新消息。`d` 是一条完整的[消息对象](messages.md#消息对象)。

- **推送对象**：该会话里状态为 `active` 的成员的全部在线终端，包括发送者自己的其他终端，不包括发出 `msg.send` 的那条连接。
- **system 消息**：建群、加人、移人、退群、改群资料、开关全员禁言、转让群主、设管理员、解散、撤回，以及部门群随组织变化的自动调整，都以 `system` 消息推送（[messages.md](messages.md#system)），推送给谁见 [http/convs.md](http/convs.md#写操作与-system-事件)；被移出、退群的人也收到这一条。操作人发起 REST 请求的终端同样会收到。
- **应用、机器人、AI 的消息**也走 `msg.push`；后台任务以应用身份发的（“公告助手”“系统通知”的卡片）最多晚 1 秒推送；AI 回答生成过程中的增量见 `ai.delta`（[http/ai.md](http/ai.md)）。

客户端处理（技术设计「序号与补齐」）。每个会话记一个本地最大序号 `local_max_seq`，本地还没有消息时从最近一页开始，取 `max(max_seq - 200, joined_seq)`，并在第一次拉取之前就记下来（推送、打开会话、后台拉取都从它开始，中间不留缺口；更早的上翻历史时取）：

| 情况 | 处理 |
| --- | --- |
| 本地没有这个 `conv_id`，或本人已把它从列表移除 | 调 [GET /api/v1/convs/{conv_id}](http/convs.md#get-apiv1convsconv_id) 取会话对象，加入会话列表（新消息使 `max_seq` 超过 `hidden_seq`，会话重新出现），再按下面处理 |
| `seq` 等于 `local_max_seq + 1` | 追加，`local_max_seq` 更新为 `seq` |
| `seq` 大于 `local_max_seq + 1` | 有缺口：先缓存这条，用 `sync.msgs` 从 `local_max_seq` 补齐 |
| `seq` 不大于 `local_max_seq` | 重复推送，丢弃；本地有同一 `id` 但没有序号的降级消息时，按 [offline.md](offline.md) 合并 |

- `kind` 为 `system` 时更新本地会话资料：成员、群名、公告、全员禁言、群主、角色；`user_ids` 含本人的 `member_removed` 把本人状态改为 `removed`，本人发起的 `member_left` 改为 `left`，`group_dissolved` 改为 `dissolved`，之后不能再发消息。字段不够时重新取会话详情。
- `system` 的 `recall`：把 `msg_id` 对应的原消息换成撤回提示，删除本地缓存的原内容，`content` 和 `ai` 一起清（[messages.md](messages.md#system)）。本地还没有原消息时也要记下 `msg_id`：撤回之前发出的历史、补拉请求，响应可能晚到、还带着原文，入库时去掉。
- 不是本人发的、不是 `system` 的消息，且该会话当前不在屏幕上时，未读数加 1；`mentions` 含本人或 `mention_all` 为 true 时记下 `mention_seq`。
- 提醒：开了免打扰的会话不弹窗、不响铃；@本人、@所有人、群公告（`group_notice`）仍提醒，提醒未读见「msg\_remind」。

## sync.convs

客户端 → 服务端，拉取本人全部会话，每次认证成功后调一次。

- 请求：`d` 省略或为 `{}`。
- 成功时响应 `d`：`{"items": [会话对象, ...]}`，会话对象见 [http/convs.md](http/convs.md#会话对象)，按置顶优先、最后一条消息时间倒序。
- 请求得太快时回 `rate_limited`（见「频率限制」）。
- 返回本人的会话，含已退出、被移出、群已解散的；不含还没有任何消息的单聊、应用会话和文件传输助手（避免对方刚点开、还没发消息的单聊出现在列表里），也不含本人从列表移除、之后没有新消息的会话（`max_seq` 不大于 `hidden_seq`，[http/convs.md](http/convs.md#从列表移除)）。一人通常不超过几百个，不分页。

客户端处理：

- 出错或超时而连接还在时，隔一会再调（5、10、20、40 秒，之后每 60 秒，再随机加上最多一半），直到成功；断线就停，重连后重新开始。
- 用响应替换本地的会话资料、置顶、免打扰、`read_seq`、未读数和 `mention_seq`。AI 对话也在里面（带 `title`），客户端不在主会话列表里逐个显示，只显示一个“AI 助手”入口（[http/ai.md](http/ai.md)）。
- `max_seq` 大于本地 `local_max_seq` 的会话，按最近活跃顺序逐个用 `sync.msgs` 在后台补齐，没打开的也补。浏览器端不保存消息，只在打开会话时拉取；会话列表直接用 `last_msg` 显示摘要；它不是完整的消息（见 [http/convs.md](http/convs.md#会话对象)），两端都不能当作消息存下来或显示在会话里。例外：最后一条是补传的降级消息（`origin` 为 `p2p`）时，它的序号最大、时间却可能更早，两端都在对账后到后台拉最近一页，按 `(hlc, id)` 确定哪条最晚。
- 桌面端首次登录时，每个会话预取最近 200 条：`after_seq` 取 `max(max_seq - 200, joined_seq)`。
- 本地有、响应里没有的会话，从会话列表移除；桌面端本地缓存的消息保留，会话重新出现时照常显示。响应里没有的不一定真的该移除（取响应的同时又来了消息，或者是还没有消息的新会话），所以：
  - 只跟发出 `sync.convs` **之前**本机已有的会话比，之后新加进来的不移除；
  - 移除每一个之前再看一次，`max_seq` 比那时大的不移除；
  - 收到 `msg.push`、`msg.send` 成功以后，等正在进行的对账结束，会话不在列表里的用 [GET /api/v1/convs/{conv_id}](http/convs.md#get-apiv1convsconv_id) 取回来。

## sync.msgs

客户端 → 服务端，拉取某会话 `after_seq` 之后的消息，用于补缺口和对账。向上翻历史用 [GET /api/v1/convs/{conv_id}/messages](http/convs.md#get-apiv1convsconv_idmessages)。

请求 `d`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `conv_id` | number | 是 | 会话 ID |
| `after_seq` | number | 是 | 返回 seq 大于它的消息，填本地的 `local_max_seq`（本地还没有消息时怎么取见「msg.push」） |
| `limit` | number | 否 | 本页最多条数，默认 200，最大 200。一页编码后超过约 1 MB 时提前截断，至少有一条，所以条数可能不到 `limit`，还有没有以 `has_more` 为准 |

成功时响应 `d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | Message[] | 按 seq 升序的消息 |
| `has_more` | boolean | 为 true 表示还有，用最后一条的 `seq` 作 `after_seq` 继续拉 |

- 只返回本人可见范围内的消息：seq 大于 `joined_seq`，已退出时不大于 `left_seq`（[http/convs.md](http/convs.md#可见范围)）。`after_seq` 小于 `joined_seq` 时从 `joined_seq` 之后开始。
- 第一条的 seq 可能大于 `after_seq + 1`（更早的已过保留期被清理）；客户端以返回结果为准，不再当作缺口。
- 已撤回的消息照常返回，不带 `content` 和 `ai`，带 `recalled`。

错误：

| code | 含义 | details |
| --- | --- | --- |
| `invalid_request` | 缺少字段，或 `limit` 超过 200 | `fields` |
| `not_found` | 会话不存在，或你从没加入过 | — |
| `rate_limited` | 请求得太快（见「频率限制」） | `retry_after`：需要等待的秒数 |

示例：

```json
{"t": "sync.msgs", "id": 7, "d": {"conv_id": 1024, "after_seq": 350}}
{"t": "res", "id": 7, "ok": true, "d": {"items": [{"conv_id": 1024, "seq": 351, "id": "0193f2c4-…", "sender_kind": "user", "sender_id": 21, "kind": "text", "hlc": "117942505439232001", "created_at": "2027-01-11T02:40:12.345Z", "origin": "online", "recalled": {"by": 21, "at": "2027-01-11T02:41:03.120Z"}}], "has_more": false}}
```

## read.mark

客户端 → 服务端，上报本人在某会话已读到的序号。

请求 `d`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `conv_id` | number | 是 | 会话 ID |
| `read_seq` | number | 是 | 已读到的序号 |

成功时响应 `d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `read_seq` | number | 服务端记下的已读序号 |
| `unread` | number | 更新后的未读数 |
| `max_seq` | number | 未读数算到的序号，不小于 `read_seq`：序号不大于它的消息，没读的都已经算在 `unread` 里 |

- 服务端只增不减：新值取原值和请求值中较大的；超过本人可见的最大序号时按最大序号记。
- 更新后：立即用 `read.push`（`self`）通知本人的其他终端；同时把本人的新位置合并进该会话给 `conv.watch` 打开者的成员已读推送。
- 已退出的会话也能上报（只影响本人的未读数）。

错误：

| code | 含义 | details |
| --- | --- | --- |
| `invalid_request` | 缺少字段，或 `read_seq` 为负数 | `fields` |
| `not_found` | 会话不存在，或你从没加入过 | — |

客户端规则：

- 消息进入可见区域、且窗口在前台（浏览器标签页可见）时上报，取可见的最大序号；同一会话 1 秒内最多上报一次，离开会话时补报最后一次。
- 降级期间看过的会话，补传完成后再上报（[offline.md](offline.md)）。

## read.push

服务端 → 客户端，已读变化。有两种来源，可能出现在同一帧，也可能分开发：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `conv_id` | number | 会话 ID |
| `self` | object | 本人在其他终端上报的已读进度：`read_seq`、`unread`、`max_seq`（同 `read.mark` 的响应）；没有时不出现。上报后立即推送，不发给上报的那个终端 |
| `members` | object[] | 成员已读位置的变化：`user_id`、`read_seq`；不含本人。只发给用 `conv.watch` 打开了该会话的终端，每 2 秒合并一次；没有时不出现 |

- `self`：客户端用它覆盖本地的 `read_seq` 和未读数，多端的未读数因此同步清零（需求「多端同步」）。
- 未读数和 `read.mark` 响应里的一样算到 `max_seq` 为止：`msg.push` 是另外推的，可能比它先到，也可能后到。客户端收下后，序号不大于 `max_seq` 的消息再入库不加未读（@我 的照样要记，见 `mentions`：这里的结果不带 `mention_seq`），大于它的才加；已经加过、序号大于 `max_seq` 的留着，加在收到的 `unread` 上。
- `members`：客户端更新本地的成员已读表，重算已读人数和名单（算法见 [http/convs.md](http/convs.md#get-apiv1convsconv_idreads)）。单聊同样，对方读了就推。
- `read_seq` 只增不减，客户端取本地值和推送值中较大的，所以推送和 REST 快照的先后顺序不影响结果。

```json
{"t": "read.push", "d": {"conv_id": 2048, "self": {"read_seq": 88, "unread": 0, "max_seq": 88}}}
{"t": "read.push", "d": {"conv_id": 1024, "members": [{"user_id": 21, "read_seq": 356}, {"user_id": 12, "read_seq": 352}]}}
```

## conv.watch

客户端 → 服务端，声明本连接当前打开的会话。服务端只向打开者推送该会话的成员已读变化，避免大群的已读通知放大成全员推送（技术设计「已读回执」）。

请求 `d`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `conv_id` | number | 是 | 当前打开的会话；`0` 表示不再看任何会话 |

- 成功时响应 `d` 为 `{}`。
- 每条连接只记一个，新的替换旧的；断线后失效，重连后客户端要重新声明。
- 只有在会话中的成员能声明，否则返回 `not_found`（从没加入过）或 `not_member`（已退出）。

客户端规则：

- 打开会话时先发 `conv.watch`，再调 [GET /api/v1/convs/{conv_id}/reads](http/convs.md#get-apiv1convsconv_idreads) 取全部成员的已读位置，之后靠 `read.push` 增量更新。
- 切到别的会话时发新的 `conv_id`；关闭聊天区、桌面端窗口最小化到托盘、浏览器标签页隐藏时发 `0`，回到前台时重新声明并重取已读位置。

## msg.recall

客户端 → 服务端，撤回一条消息。降级模式下不支持。

请求 `d`：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `conv_id` | number | 是 | 会话 ID |
| `msg_id` | string | 是 | 要撤回的消息 ID |

成功时响应 `d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `recalled.by` | number | 撤回人的用户 ID |
| `recalled.at` | string | 撤回时间 |

- 谁能撤回（需求「即时通讯」的撤回规则）：
  - 发送者本人，在撤回时限内；时限由系统管理员设置，默认 2 分钟（[http/admin.md](http/admin.md) 消息与文件设置的 `recall_window`）。
  - 群主和群管理员，随时可以撤回本群任何人的消息，包括应用和群机器人发的。
  - 单聊里不能撤回对方的消息；应用会话里只能撤回自己发的。应用撤回自己的消息走开放接口（[open.md](open.md)）。
- 时限从消息的 HLC 时间（高 48 位的毫秒）算起：在线消息与 `created_at` 相同；降级补传的消息按当时发出的时间算，补传后通常已超时，只有群主和群管理员能撤回。
- 服务端：把原消息标为已撤回（`recalled_at`、`recalled_by`），在会话里追加一条 `system` 消息（`event` 为 `recall`，带 `actor_id`、`msg_id`、`msg_sender_id`），推送给在会话中的成员，含撤回人自己的全部终端；搜索里排除这条消息，消息里的文件不能再下载；原文按保留期存档在服务端，任何接口都不再返回。
- 已经撤回过的消息再撤回，返回原来的 `recalled`，不再追加事件。
- `system` 消息不能撤回。

错误：

| code | 含义 | details |
| --- | --- | --- |
| `invalid_request` | 缺少字段；要撤回的是 `system` 消息 | `fields` |
| `not_found` | 会话或消息不存在，或这条消息不在你的可见范围内 | — |
| `not_member` | 你已退出、被移出，或群已解散 | `status` |
| `forbidden` | 不是你发的，你也不是群主或群管理员 | — |
| `recall_expired` | 超过撤回时限 | `limit_seconds`：当前时限，秒 |

客户端规则：

- 撤回成功后，本人看到“你撤回了一条消息”，文字消息旁显示“重新编辑”；原文只在本机内存里保留，不从服务端取（[messages.md](messages.md#system)）。
- 菜单里的“撤回 剩 1 分 20 秒”按服务端时钟估算：用 `auth` 返回的 `server_time` 校正本机时钟偏差（原型 ChatActions）；时限用 `auth` 返回的 `recall_window`，收到 [msg\_settings](#msg_settings) 时换成新值。
- 收到 `recall_expired` 时，本机的时限改用 `details.limit_seconds`。

```json
{"t": "msg.recall", "id": 51, "d": {"conv_id": 1024, "msg_id": "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60"}}
{"t": "res", "id": 51, "ok": true, "d": {"recalled": {"by": 21, "at": "2027-01-11T02:41:03.120Z"}}}
{"t": "res", "id": 52, "ok": false, "err": {"code": "recall_expired", "msg": "已超过 2 分钟，不能撤回", "details": {"limit_seconds": 120}}}
```

## 频率限制

| 对象 | 限额 | 超出时 |
| --- | --- | --- |
| `msg.send` | 每人每秒 20 条（技术设计「页面安全」），同一账号的全部终端合计，计数放 Redis。`file`、`image` 用已经发过的文件时，另和逐条转发合用每人每分钟 300 个的限额（[http/convs.md](http/convs.md#频率限制)）；刚上传第一次用的、表情、重发同一条不算 | 返回 `rate_limited`，`details.retry_after` 为需要等待的秒数 |
| `sync.msgs` | 每人每分钟 2000 次，可以一口气用完，之后约每秒补 33 次。留够了首次登录、离线很久以后逐个会话补齐的量 | 同上 |
| `sync.convs` | 每人每分钟 120 次 | 同上 |
| `sync.offline` | 新入库的消息按签名里的发送者计：持续每秒 20 条，突发 1000 条（[offline.md](offline.md#可调的默认值)）。带的文件是已经发过的，按提交的人另算，和 `msg.send` 同一份限额。同一连接一次只能补传一批 | 整帧返回 `rate_limited`，`retry_after` 同上；发送者超出的另带 `sender_id`。已入库的不撤回 |

其他帧不单独限频。

## event.push 类型总表

服务端 → 客户端。`d` 是一个带 `kind` 的扁平对象：`{"kind": "<类型>", ...该类型的字段}`。每种 kind 的字段由负责的模块定义在自己的文件里，Go 结构里有 `Kind string json:"kind"` 字段，kind 常量命名为 `Event<名字>`。客户端遇到不认识的 kind 时忽略。

| kind | 用途 | 负责 | 字段定义 |
| --- | --- | --- | --- |
| `kicked` | 强制下线，随后以 4003 断开 | IM（`WSKickedEvent`）；由「账号、组织与登录 · 账号、登录与终端」和「管理后台与审计 · 管理后台接口」触发 | 本文「kicked」 |
| `conv_settings` | 置顶、免打扰、从列表移除的多端同步 | IM（`ConvSettingsEvent`） | 本文「conv\_settings」 |
| `msg_remind` | 消息发送者单独提醒本人查看一条还没读的消息 | IM（`MsgRemindEvent`） | 本文「msg\_remind」 |
| `msg_settings` | 管理员改了撤回时限 | IM（`MsgSettingsEvent`） | 本文「msg\_settings」 |
| `stickers_changed` | 本人的收藏表情有变化，客户端重新取列表 | IM（`StickersChangedEvent`，在 sticker.go） | [http/stickers.md](http/stickers.md#stickers_changed) |
| `device_wipe` | 远程擦除本终端的本地数据，随后以 4003 断开 | 后台（`AdminDeviceWipeEvent`） | [http/admin.md](http/admin.md#device_wipe) |
| `retention` | 保留期清理后通知终端删除早于截止时间的本地缓存（`files_before` 只针对聊天文件，文件库、公告附件、头像、表情不受影响）；`auth` 成功后只要开启了清理也推一次 | 后台（`MonitorRetentionEvent`） | [http/monitor.md](http/monitor.md#retention) |
| `org_changed` | 组织数据或可见性规则有变化，客户端重新同步通讯录 | 账号（`EventOrgChanged`） | [http/org.md](http/org.md) |
| `presence_*` | 不做：在线状态不推送，客户端每 60 秒查一次 | 账号 | [http/org.md](http/org.md) |
| `notice_new`、`notice_recalled`、`notice_state` | 新公告送达、公告撤回、本人在其他终端读了或点了“已阅” | 公告（`EventNotice…`） | [http/notices.md](http/notices.md) |
| `space_entries_changed`、`space_updated` | 文件库目录变化；`space_updated`：共享名单增减或改权限、空间状态变化、空间被删除、彻底删除后已用容量变化 | 公告（`EventSpace…`） | [http/spaces.md](http/spaces.md) |
| `ca_crl`、`ca_renew` | 吊销列表更新、要求立即续期设备证书 | 文件（`CACRLEvent`、`CARenewEvent`） | [offline.md](offline.md) |
| `card_updated` | 应用更新了已发出的卡片 | 开放（`OpenCardUpdatedEvent`） | [open.md](open.md) |
| `ai_chat_updated` | AI 对话的标题变了（重命名或自动取标题），推给本人全部在线终端 | AI（`AIChatUpdatedEvent`） | [http/ai.md](http/ai.md#ai_chat_updated) |
| `ai_*` | 留给 AI 模块；生成中的文字走 `ai.delta` 帧 | AI | [http/ai.md](http/ai.md) |

- 撤回、成员变化、群信息变化（含全员禁言）不走 `event.push`，而是在会话里追加 `system` 消息、经 `msg.push` 推送（见「msg.push」）：它们占序号，推送丢了也能按序号补齐，离线终端通过正常同步得知，不需要另一套补发机制。被移出群、群解散也这样得知：被移出的人和全体成员都会收到 `member_removed` 或 `group_dissolved`，重连后 `sync.convs` 里的 `status` 也已改变。
- 前缀分别留给负责的模块：`conv_*`、`msg_*`、`stickers_*` 归本模块，`notice_*`、`space_*` 归公告，`ca_*` 归文件，`ai_*` 归 AI，`presence_*`、`org_*` 归账号。新增 kind 时同步更新本表。

### kicked

服务端 → 客户端，强制下线前推送，随后以关闭码 4003 断开。

`d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"kicked"` |
| `reason` | string | 下线原因，见下表 |
| `msg` | string | 展示给用户的中文提示 |

| reason | 触发 | msg 示例 |
| --- | --- | --- |
| `same_platform_login` | 同类型的新终端登录，超过每人终端数上限，本终端被挤下线 | 你的账号在另一台 Windows 电脑上登录，本机已下线 |
| `admin` | 管理员强制本账号下线，或重置了密码（[http/admin.md](http/admin.md)） | 管理员已将你的账号下线，请重新登录 |
| `password_changed` | 账号在其他终端修改了密码 | 账号密码已在其他终端修改，请用新密码重新登录 |
| `account_disabled` | 账号被停用 | 账号已被停用，如有疑问请联系管理员 |
| `device_removed` | 管理员移除了这个终端 | 管理员已移除本终端的登录，请重新登录 |
| `self_logout` | 本人在其他终端的“登录设备”里让本机下线（[http/auth.md](http/auth.md)） | 你已在其他设备上让本机下线，请重新登录 |

```json
{"t": "event.push", "d": {"kind": "kicked", "reason": "same_platform_login", "msg": "你的账号在另一台 Windows 电脑上登录，本机已下线"}}
```

### conv\_settings

服务端 → 客户端，本人在某个终端改了会话的置顶、免打扰，或把会话从列表移除（[PATCH /api/v1/convs/{conv_id}/settings](http/convs.md#patch-apiv1convsconv_idsettings)）后，推送给本人的全部在线终端，含发起修改的终端。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"conv_settings"` |
| `conv_id` | number | 会话 ID |
| `pinned` | boolean | 修改后的置顶状态 |
| `muted` | boolean | 修改后的免打扰状态 |
| `hidden_seq` | number | 修改后的“从列表移除”序号，0 表示没有移除 |

- 客户端直接用推送的值覆盖本地；重复收到无害。
- 会话的 `max_seq` 不大于 `hidden_seq` 时，客户端把它从会话列表里去掉（[http/convs.md](http/convs.md#从列表移除)）；之后收到这个会话的 `msg.push` 时重新显示。
- 取会话对象（`sync.convs`、`GET /convs/{conv_id}` 等）的请求发出之后又收到本推送的，`pinned`、`muted`、`hidden_seq` 以推送为准，晚到的会话对象不能改回去。
- 离线的终端在下次 `sync.convs` 时拿到最新值。

```json
{"t": "event.push", "d": {"kind": "conv_settings", "conv_id": 1024, "pinned": true, "muted": false, "hidden_seq": 0}}
```

### msg\_remind

服务端 → 客户端，消息发送者在已读名单里“单独提醒未读的人”（[POST /api/v1/convs/{conv_id}/messages/{msg_id}/remind](http/convs.md#post-apiv1convsconv_idmessagesmsg_idremind)）后，推给被提醒的人当时在线的全部终端。不保存，不在线的终端不补发。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"msg_remind"` |
| `conv_id` | number | 消息所在的会话 |
| `msg_id` | string | 被提醒查看的消息 ID |
| `seq` | number | 这条消息的序号，客户端据此跳转 |
| `sender` | object | 发出提醒的人（`UserRef`），即这条消息的发送者 |
| `summary` | string | 消息摘要，规则同引用回复的 `summary`（[messages.md](messages.md#引用)） |

- 客户端弹强提醒：桌面端弹出提醒窗口，手机端发通知，浏览器端在页面内弹出提醒；会话开了免打扰也提醒。桌面端和浏览器端响不响看本人的设置：打开了提示音、又不在免打扰时段里才响。点开后打开会话并定位到这条消息。
- 本人已经读过这条消息（本地 `read_seq` 不小于 `seq`）时，客户端可以不弹。
- 不产生聊天消息，也不改变未读数。

```json
{"t": "event.push", "d": {"kind": "msg_remind", "conv_id": 1024, "msg_id": "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60", "seq": 356, "sender": {"id": 21, "display_name": "李娜"}, "summary": "明天上午十点评审，地点三楼 301，记得带电脑。"}}
```

### msg\_settings

服务端 → 客户端，系统管理员在后台改了撤回时限（[http/admin.md](http/admin.md) 消息与文件设置的 `recall_window`）后，推送给全部在线终端。只改了别的设置时不推。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"msg_settings"` |
| `recall_window` | number | 现在的撤回时限，秒，60–86400 且为 60 的整数倍 |

- 客户端直接用推送的值覆盖 `auth` 响应里的，对已经发出的消息也按新值算；重复收到无害。
- 离线的终端在下次 `auth` 时拿到新值。

```json
{"t": "event.push", "d": {"kind": "msg_settings", "recall_window": 300}}
```

## 实现说明

- 连接表在 im-server 进程内（技术设计「实时推送不经过队列」，单活）；按用户推送时只推给本进程上的连接。
- 登记进连接表以后、写出 `auth` 响应以前，令牌、设备和版本再查一次，不通过时和第一次一样回错误并断开：建连的同时被下线的，推 `kicked` 时可能还找不到这条连接。
- `auth` 先校验令牌和设备，再检查版本：最低版本按令牌所属终端的类型取（[http/client.md](http/client.md#最低版本)）。`client_version` 没传或不是三段数字时回 `invalid_request`（`fields.client_version` 为 `required` 或 `invalid`）并以 4001 断开（待确认 3）。
- 认证成功后在 Redis 里记终端在线（`server/internal/kv` 的 `Presences`），每次 `ping` 续期，90 秒没续期算离线；终端表的 `client_version`、来源 IP、`last_seen_at` 在建连和断开时写，服务异常退出时 `last_seen_at` 停在最近一次建连的时间。
- `lan_addrs`、`p2p_port` 只对参与降级的终端类型有用，存进终端表，处理规则见 [offline.md](offline.md)「实现说明」；没传或不合格不影响认证，只是这个终端不进地址表。
- 每条连接同时处理最多 8 个可并发的请求帧，`msg.send` 这类按顺序处理的帧最多排队 64 个，满了暂停读这条连接；写给客户端的帧最多排队 256 个；排着的已经超过 16 MB 时也不再排。16 MB 是按转发定的：一次最多 9 份 1 MB，一个人每分钟最多 10 MB（[http/convs.md](http/convs.md#频率限制)），以后放宽这两项要一起改。超过说明客户端读得太慢，以 1011 断开，排着的帧丢掉。单独一帧再大，只要前面没有积压就能写出。被下线、被新连接替换、空闲超时的连接同样丢掉排着的帧，5 秒内没有关好就直接断开；停机时先写完排着的，也最多 5 秒。已开始处理的请求不随连接断开而取消（已写库的消息照常推给其他人）。
- `msg.send`（`server/internal/im`）：
  - 先看消息 ID 是否已有：同一发送者、同一会话的直接返回第一次的结果（之后被移出、禁言也一样），别的会话或别的发送者用过的回 `conflict`；然后才做其余校验。
  - HLC 和 `created_at` 在拿到会话行锁、分配序号之后才取，所以同一会话里 HLC 的顺序和序号一致。
  - 被 @ 的人里不含发送者本人：@ 自己、群主和管理员 @所有人时，本人的 `mention_seq` 不变。
  - `image`、`file`、`sticker`（文件模块 `server/internal/file`）：
    - 按 `content.file.id` 必填、`width` 和 `height` 必填（`file` 不要）、表情不能带引用、引用的消息、文件能否使用、图片格式、表情大小的顺序检查；字段问题一次列全。
    - 用户能访问但所在消息已撤回的文件也回 `not_found`。
    - 绑定文件或为本会话新建文件记录，和写消息在同一事务里：消息没写成时不留记录；两条消息同时绑定同一个文件时，后写的改为新建记录。
    - 检索文本：`image`、`file` 是文件名，`sticker` 没有。
  - AI 对话里可以提问（[http/ai.md](http/ai.md)），其他应用会话一律回 `forbidden`。群里可以用 `content.mention_apps` @AI 助手，消息写入以后 AI 才开始处理，不影响发送。
  - 限频按「频率限制」表，计数放 Redis；Redis 不可用时放行，记服务日志。
- `sync.convs`：
  - 排序先置顶，再按最后一条消息的时间倒序；没有消息的群按建群时间排，时间相同的按会话 ID 倒序。
  - 未读数按会话对象的口径逐个会话现数（只数 `read_seq` 和 `joined_seq` 之后的），没有未读的会话不查。
  - `readonly_reason` 的取法：已退出、被移出、群已解散时就是 `status`；在会话中时，群看全员禁言，单聊看对方是否停用（查不到对方也算停用），除 AI 助手外的应用会话是 `app_notice`。
- `sync.msgs`：`after_seq` 小于 `joined_seq` 时从 `joined_seq` 之后开始，最多到本人可见的最大序号；`after_seq` 为负数、`limit` 不在 0 到 200 之间时回 `invalid_request`（`fields` 为 `invalid`）。没有消息时 `items` 是空数组。
- `read.mark`、`read.push`：
  - 缺少 `read_seq` 时回 `invalid_request`（`fields.read_seq` 为 `required`）；
  - 已读序号没有变化时不推 `self`，也不进成员已读推送；
  - 已退出、被移出的人和群解散后上报的，只推 `self`，不进成员已读推送；
  - 成员已读推送按会话合并：会话的第一个变化开始计时，2 秒后推一次；推送时收件人已不在会话中的不推（`conv.watch` 只在声明时检查成员身份）；
  - 合并中的变化只在进程内存里，服务重启时丢失，客户端重新打开会话时调 `GET …/reads` 重取。
- `conv.watch`：`conv_id` 为负数时回 `invalid_request`（`fields.conv_id` 为 `invalid`）。
- `msg.recall`：
  - 撤回时限取后台消息与文件设置的 `recall_window`（默认 2 分钟），改了立即生效，已发出的消息也按新值算；正在登录的终端不会漏掉改动：`auth` 响应里是旧值时，随后一定收到 `msg_settings`；
  - 依次检查：参数（`msg_id` 不是 UUIDv7 时 `fields.msg_id` 为 `invalid`，是 `system` 消息时为 `system`）→ 在会话中 → 消息在本会话、在本人可见范围内 → 是本人发的，或者在群里是群主、群管理员 → 已撤回过就返回原来的 `recalled` → 时限；所以本人超时后重试已撤回的消息仍成功，别人重试仍是 `forbidden`；
  - 恰好等于时限还能撤回，超过才回 `recall_expired`；
  - 原消息标为已撤回和追加 `recall` 事件在同一事务里，并发撤回同一条只追加一个事件；
  - `recall` 事件推给在会话中的成员的全部在线终端，发出请求的那条连接可能先收到这条 `msg.push`，再收到响应；
  - 撤回后消息里的文件谁都不能再访问（[http/files.md](http/files.md#访问权限) 回 `file_gone`）；搜索排除已撤回的消息由「即时通讯 · 服务端搜索」接上。
- `org_changed` 在第一次变化后 10 秒推给全部在线终端，这 10 秒内的变化合并成一次。
- 服务停机时以 1001 关闭全部连接。认证成败写服务日志（用户、设备、来源 IP、错误码），不记令牌。

## 待确认

1. **同一设备的第二条连接**：本文定为新连接替换旧连接，旧连接以 4009 关闭。浏览器端同一浏览器开多个标签页时共用设备 ID，后开的标签页会挤掉先开的；是否改为允许多个标签页同时在线，由 C 的「账号、组织与登录 · 连接层、登录与注册页」确认。
2. **手机端的 `lan_addrs`、`p2p_port`**：安卓、鸿蒙能否参与降级以「工程与技术验证 · 验证：手机端降级直连」的结论为准，届时由 [offline.md](offline.md) 定是否必填。
3. **`client_version` 不合格**：「auth」的错误表没有这种情况；现在按请求参数不对回 `invalid_request` 并以 4001 断开。也可以改为按低于最低版本处理（`client_upgrade_required`、4010），让旧客户端走升级。
4. **`mention_apps`**：已定，群里 @AI 助手已经接上，见 [http/ai.md](http/ai.md)。
5. **撤回带 @ 的消息**：需求和本文都没说被 @ 的人的“[有人@我]”要不要随撤回消失。现在 `mention_seq` 不回退（只增不减，也不知道上一次 @ 的序号），客户端在这条消息之后读过才清掉；如果要消失，需要客户端按 `recall` 事件自己判断，或者服务端改为记录每次 @。
6. **普通成员一条消息最多 @ 多少人**：需求只写了 @所有人 限群主和群管理员，没有写逐个 @ 的人数。现在不限，普通成员把全部成员逐个 @ 上，效果和 @所有人 一样（开了免打扰的人也会提醒）。建议普通成员一次最多 20 人，和群机器人一致，群主、群管理员不限；定了以后服务端、客户端和直连一起改，超出时返回 `fields` 里的 `content.mentions` 为 `too_many`。
7. **看不见的消息**：文字只查不能为空，只有空格、零宽字符或控制字符的也收，对方看到的是一条空白消息。要不要按空消息拒绝。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **单帧大小上限**：客户端发出的单帧最大 1 MB（足够一条 5000 字的消息；`sync.offline` 分批时还要按字节数控制每批大小，见 [offline.md](offline.md)）；服务端发出的帧不设上限。
- **kicked 的提示文案**：「kicked」表中的 msg 是草拟的（原型里没有对应界面，按界面规则用短句说明发生了什么和怎么办）。
