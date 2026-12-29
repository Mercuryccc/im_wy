# 接口桩（联调用）

**状态**：接口桩。代码在 `server/internal/stub`，提供方 A。使用方是 C 和 B 的全部界面交付项：浏览器端、Windows 桌面端、管理后台、安卓和鸿蒙 App 在服务端真实实现合并前，照着它开发界面和协议层。

接口桩按 docs/api 全部文档的协议响应：HTTP 接口、WebSocket 帧、开放接口、群机器人和统一认证都有，只有 `/api/v1/ops/*` 例外（只经宿主机 Unix 套接字访问，443 端口上本来就是 404）。数据只放在内存里，不连数据库，重启后恢复成下面的示例数据。

- 代码按模块分文件（`auth.go`、`ws.go`、`convs.go`、`files.go`……），公共部分在 `stub.go`、`core.go`。
- 某个交付项的真实实现合并时，删掉对应模块的文件和本文件里对应的小节。
  - 例外：登录与令牌的真实实现在 `server/internal/auth`（「账号、登录与终端」分几个合并请求陆续合并），但桩里的其他模块都用 `auth.go` 的内存会话认证，所以 `auth.go`、`auth_devices.go`、`auth_register.go` 保留到全部真实实现合并。接口桩（`IM_STUBS=on`）和真实实现不混用：开了接口桩就全部走桩。
- 全部真实实现合并后，删除 `server/internal/stub` 和本文件。
- 改了接口桩的行为，要同步本文件。

## 启动

```bash
make stub    # 即 cd server && IM_STUBS=on go run ./cmd/imserver serve
```

- 不需要 Docker 和任何依赖服务。
- 默认监听 `:8080`，局域网里的手机和其他电脑也能连。
  - REST：`http://<运行接口桩的电脑>:8080/api/v1/...`
  - WebSocket：`ws://<运行接口桩的电脑>:8080/ws`
  - 可用 `IM_HTTP_ADDR` 改端口。
- 环境变量 `IM_STUBS` 取 `on`、`true` 或 `1` 时开启，默认关闭；开启时启动日志有一条警告。**生产环境不得开启。**
- 浏览器端：
  - 用前端开发服务器把 `/api` 和 `/ws` 代理到接口桩，让页面和接口同源。
  - Cookie `im_rt` 带 `Secure` 属性，浏览器只在 `https` 或 `http://localhost` 下保存它，所以开发时用 localhost 打开页面。
- 桌面端打包后的页面（来源 `http://tauri.localhost`）可以跨源调用接口，规则和真实服务相同（[README.md](README.md#跨源访问)）。设了 `IM_WEB_DIR` 时接口桩也提供网页，可以直接用构建产物联调。
- WebSocket 只接受同源、`localhost`、`127.0.0.1` 和 `tauri.localhost` 页面发起的连接；安卓、鸿蒙 App 不带 `Origin` 头，不受限制。

## 示例账号

全部示例账号的密码都是 `Test1234`。

| 工号 | 姓名 | 用户 ID | 部门 | 用途 |
| --- | --- | --- | --- | --- |
| IT0021 | 王强 | 9 | 信息技术部 | 系统管理员（`/me` 的 `roles` 为 `sysadmin`）；会话最多，主要用它联调 |
| IT0002 | 李娜 | 21 | 信息技术部（主）、综合办公室 | 信息技术部（含下级）的部门管理员；部门群的群管理员；手机号不公开 |
| IT0010 | 赵磊 | 12 | 信息技术部 | 部门主任；手机号不公开 |
| IT0012 | 张伟 | 17 | 运维组 | 普通用户；与王强单聊，不在线时自动回复 |
| IT0019 | 吴昊 | 19 | 网络与安全组 | 普通用户，不在任何示例会话里，用来测拉人进群、发起单聊 |
| IT0031 | 刘洋 | 31 | 信息技术部 | 首次登录必须改密：登录返回 `must_change_password: true`，其余接口和 WebSocket 的 `auth` 返回 `password_change_required`；改密后正常 |
| IT0035 | 陈静 | 35 | 信息技术部 | 已停用（离职） |
| BG0041 | 周敏 | 41 | 综合办公室 | 部门主任 |
| BW0051 | 吴刚 | 51 | 保卫处 | 普通用户，信息技术部以外的人，用来测部门管理员的管理范围 |
| IT0040 | 吴涛 | — | — | 注册申请被退回：登录返回 `registration_rejected`，`details.reason` 为退回原因 |
| IT0041 | 孙悦 | — | — | 注册申请审核中：登录返回 `registration_pending` |
| BW0052 | 孙丽 | — | — | 注册申请审核中（申请保卫处），在李娜的管理范围外：登录返回 `registration_pending` |

## 示例部门

| 部门 ID | 名称 | 上级 | 说明 |
| --- | --- | --- | --- |
| 1 | 本单位 | — | 根部门 |
| 4 | 综合办公室 | 1 | |
| 3 | 信息技术部 | 1 | 部门领导赵磊、李娜；部门群 1024 |
| 7 | 保卫处 | 1 | |
| 32 | 运维组 | 3 | |
| 33 | 网络与安全组 | 3 | |

## 示例文件

文件内容是接口桩生成的：图片是真图片，PDF 是只有一页的真 PDF；Office 文件和压缩包只是占位字节，下载能拿到，但用 Office 打不开。

| 文件 ID | 文件名 | 用途 | 所在 |
| --- | --- | --- | --- |
| 5121 | 元旦值班表模板.xlsx | 公告附件 | 公告 88 |
| 5200 | V1 技术设计.docx | 聊天文件 | 会话 1024 |
| 5201 | 网络拓扑.pdf | 聊天文件 | 会话 1024 |
| 5202 | 机房照片.png | 聊天文件 | 会话 2048 |
| 5203 | 巡检记录.txt | 聊天文件 | 会话 2048 |
| 5204 | 现场照片.zip | 聊天文件 | 会话 1101 |
| 5300 | 收到.gif | 表情 | 王强的收藏表情 |

接口桩新建的对象（会话、文件、公告等）ID 从 100001 起，与示例数据不重。

## 示例会话

| 会话 ID | 类型 | 成员 | 消息数 | 说明 |
| --- | --- | --- | --- | --- |
| 1024 | 部门群“信息技术部”，没有群主 | 王强、李娜（群管理员）、张伟、刘洋 | 356 | 有群公告。王强已读到 353，未读 3；第 340 条 @ 了王强（`mention_seq` 为 340）。第 351 条已被李娜撤回。第 356 条与 [http/convs.md](http/convs.md#会话对象) 的示例相同。超过一页（200 条），可测 `has_more` |
| 1101 | 群聊“项目周会”，群主王强 | 王强、李娜（群管理员）、张伟 | 12 | 王强置顶了它 |
| 1102 | 群聊“降级模式评审”，群主李娜，开了全员禁言 | 李娜、王强、张伟 | 5 | 王强和张伟是普通成员，`readonly_reason` 为 `conv_muted`，发消息返回 `conv_muted`。王强对它开了免打扰 |
| 2048 | 单聊 | 王强、张伟 | 88 | 王强全部已读 |
| 2049 | 单聊 | 李娜、王强 | 3 | 王强未读 1 |
| 2050 | 单聊 | 刘洋、张伟 | 0 | 还没有消息，不出现在 `sync.convs` 里 |

- 以王强登录时，`sync.convs` 的顺序是 1101（置顶）、1024、2049、2048、1102。
- 示例消息都是文字。
  - 消息 ID 为 `0193f2c4-<会话 ID 的 4 位十六进制>-7000-8000-<序号的 12 位十六进制>`。例如 1024 的第 1 条是 `0193f2c4-0400-7000-8000-000000000001`。
  - 时间从接口桩启动时往前推，每分钟一条。

## 登录与 WebSocket 的行为

其他接口的行为见后面各模块的小节。

| 接口 | 接口桩的行为 |
| --- | --- |
| `POST /api/v1/auth/login` | 校验工号和密码。<br>连续输错 5 次锁定 15 分钟：前 4 次返回 `wrong_password` 和剩余次数，第 5 次起返回 `account_locked`。工号不存在时同样计数，结果相同。<br>每类终端（`windows`、`web`、`mobile`）上限 1 个：同类新登录挤掉旧的，旧终端收到 `kicked`（`same_platform_login`）后以 4003 断开。<br>`device.id` 属于同一账号、同一终端类型时沿用。<br>停用的账号先校验密码，再返回 `account_disabled`；`device.id`、`device.other_ids` 里有已被远程擦除的，返回 `device_wiped`（停用的账号也一样），这台终端所属的账号登录时进度才改为 `delivered`；登录的账号自己在这些设备 ID 上的登录一起失效。<br>浏览器端的刷新令牌放在 Cookie `im_rt` 里，不在响应体里 |
| `POST /api/v1/auth/refresh` | 刷新令牌一次性使用，换发新的，有效期从本次刷新起算 30 天。<br>刷新后旧的访问令牌也立即失效。<br>已换发过的旧刷新令牌再次出现时，吊销该终端的整个会话，并以 4001 断开它的连接。<br>令牌是这台终端的，而它已被远程擦除时返回 `device_wiped`；`other_device_ids` 里有的也一样，但要令牌还有效（真实服务已经失效的也说），这时会话一起吊销，并以 4001 断开它的连接 |
| `POST /api/v1/auth/logout` | 吊销本终端的令牌，以关闭码 1000 断开本终端的 WebSocket，清除 `im_rt`；总是返回 204 |
| `GET /api/v1/auth/me` | 返回当前用户和角色；必须先改密的账号也能调 |
| `POST /api/v1/auth/password` | 按默认规则校验新密码：8 位以上、含大小写字母、含数字、不能与工号相同（不区分大小写）。<br>当前密码输错计入登录的失败次数。<br>成功后清除 `must_change_password`；本账号的其他终端收到 `kicked`（`password_changed`）后以 4003 断开 |
| `GET /api/v1/auth/password-policy` | 固定返回默认规则：`{"min_length": 8, "rules": ["upper_lower", "digit", "not_username"]}` |
| `/ws` 连接 | `auth` 必须是第一帧，10 秒内不到、或先发了别的帧，以 4001 断开。<br>令牌无效或与 `device_id` 不符时回 `unauthorized` 后以 4001 断开；`client_version` 必填。<br>60 秒没收到任何帧以 4008 断开；帧超过 1 MB 以 1009 断开；不是 JSON 或缺少 `t` 以 4000 断开。<br>令牌是这台终端的，而它在离线时被远程擦除的，回 `device_wiped` 后以 4003 断开。<br>同一设备建立新连接时，旧连接以 4009 断开 |
| `ping` | 回 `pong` |
| `msg.send` | 校验 `id`（UUIDv7）、`kind` 和内容：<br>- 文字不能为空，最多 5000 字；<br>- @ 的人必须在会话里；<br>- @所有人只能在群聊里用，普通成员用返回 `forbidden`；<br>- 引用的消息必须在本会话、本人看得到。<br>文字消息的引用由服务端补全 `seq`、发送者、类型和摘要。<br>图片、文件、表情的检查和补全、退群后发消息、AI 对话见「会话与群管理、消息」。<br>同一发送者在同一会话重复发同一 `id`，返回第一次的结果，不再推送；别人或别的会话用过的 `id` 返回 `conflict`。<br>全员禁言的群里普通成员返回 `conv_muted` |
| `msg.push` | 推给会话成员的全部在线终端，不推给发出这条消息的连接。<br>单聊对方不在线时，接口桩过 1 秒以对方身份回一条“（接口桩自动回复）收到：……”，只开一个客户端也能收到 `msg.push` |
| `sync.convs` | 返回本人的会话，按置顶优先、最后一条消息时间倒序。<br>`unread`、`mention_seq`、`readonly_reason`、`status` 按当前数据计算；已退出、被移出、群已解散的会话见「会话与群管理、消息」 |
| `sync.msgs` | 按 `after_seq` 和 `limit`（默认 200，最大 200）返回，带 `has_more`；撤回的消息不带 `content`，带 `recalled`。不按字节截断，也不限频（历史消息和按 ID 取也是） |
| `read.mark` | 只增不减，超过最大序号按最大序号记；有变化时用 `read.push`（`self`）通知本人的其他终端 |
| 其他帧类型 | 回 `invalid_request` |

## 不模拟的部分

下面这些在接口桩里不会出现，客户端先按文档写，等真实实现合并后再联调（各模块不模拟的部分见各自的小节）：

- 登录与令牌：
  - 频率限制 `rate_limited`；
  - 不允许的网段 `ip_not_allowed`（后台的登录设置只保存，不生效）；
  - 管理员设为“拒绝新登录”时的 `device_limit_reached`；
  - 浏览器端登录聊天时同时建立的单点登录会话（不下发 `im_sso`）。
- 连接：最低版本检查 `client_upgrade_required`（关闭码 4010）。
- 操作日志：只有示例日志和后台、操作日志接口自己的操作记录，其他模块的操作不写日志。

## 待确认

接口桩先按最保守的方式做，以下由 A 在「账号、组织与登录 · 账号、登录与终端」「即时通讯 · 网关、会话与消息写入」实现时确认，定了同步写进 http/auth.md 和 ws.md。1–4 在 `server/internal/auth` 里与接口桩做法相同，仍待负责人确认（[http/auth.md](http/auth.md#待确认) 待确认 7）：

1. 刷新令牌后，旧的访问令牌是立即失效，还是到期前仍可用。接口桩：立即失效。
2. 连续输错达到次数的那一次，返回 `account_locked`，还是先返回 `wrong_password`（剩余 0 次）。接口桩：直接返回 `account_locked`。
3. 本人退出登录时断开本终端连接用哪个关闭码；[ws.md](ws.md)「关闭码」没有列。接口桩：用 1000，客户端不重连。
4. 发现刷新令牌被盗用、吊销会话时，已建立的 WebSocket 连接怎么处理。接口桩：以 4001 断开，不推 `kicked`。
5. 时间格式：协议结构用 Go 的 `time.Time`，输出时会省略末尾的 0（例如 `.340Z` 输出为 `.34Z`，整秒时没有小数部分），与 [README.md](README.md)「数据类型」的“服务端输出带毫秒”不完全一致。
   - 客户端本来就要能解析任意位数的小数秒，联调不受影响。
   - 要不要改成固定 3 位毫秒的时间类型，涉及全部协议结构，属于协议变更。

## 账号与组织

按 [http/auth.md](http/auth.md)（本人终端、自助注册）、[http/org.md](http/org.md)、[http/client.md](http/client.md) 响应，代码在 `auth_devices.go`、`auth_register.go`、`org.go`、`org_presence.go`、`client.go`。

### 示例数据

示例注册申请（密码都是 `Test1234`）：

| 工号 | 姓名 | 申请的部门 | 状态 | 说明 |
| --- | --- | --- | --- | --- |
| IT0040 | 吴涛 | 信息技术部（3） | 已退回 | 王强审核；登录返回 `registration_rejected`；可用 `PUT /api/v1/auth/register` 修改后重新提交 |
| IT0041 | 孙悦 | 网络与安全组（33） | 审核中 | 登录返回 `registration_pending` |
| IT0019 | 吴昊 | 网络与安全组（33） | 已通过 | 李娜审核，账号已开通；查询进度返回 `approved`，修改申请返回 `already_approved` |
| BW0052 | 孙丽 | 保卫处（7） | 审核中 | 在李娜的管理范围外，用来测部门管理员只看到本范围的申请 |

- 王强有头像：256×256 的 PNG，`avatar_ver` 为 1；其他人没有头像。
- 发布清单（固定的示例版本，发布时间 2026-12-01T08:00:00Z）：

| 终端 | 最新版本 | 最低版本 | 安装包 |
| --- | --- | --- | --- |
| windows | 1.0.4 | 1.0.2 | `im-desktop_1.0.4_x64.msi` |
| web | 1.0.4 | 1.0.2 | — |
| android | 1.0.1 | 1.0.0 | `im-android-1.0.1.apk` |
| harmony | 1.0.0 | 1.0.0 | —（安装方式待定） |

接入文档：`open-guide-1.0.4.pdf`（一页的 PDF）、`openapi-1.0.4.yaml`（最小的 YAML）。

### 各接口的行为

| 接口 | 接口桩的行为 |
| --- | --- |
| `POST /api/v1/auth/login`（补充） | 工号超过 32 字时返回 `invalid_request`（`too_long`），不计入失败次数；查询、修改注册申请也一样。先校验密码。停用账号（陈静）密码正确时返回 `account_disabled`，密码错误时与普通账号相同。申请已通过的工号不再按申请拦截；还不能登录的申请用申请时设置的密码校验 |
| `GET /api/v1/auth/devices` | 列出本人未吊销、刷新令牌未过期的终端，本终端在最前，其余按登录时间从新到旧。<br>`name`、`ip` 取登录时的值；`online` 看有没有 WebSocket 连接；在线时 `last_seen_at` 为现在，不在线时为 null；没有 `client_version`。<br>`limits` 固定每类 1 个，`on_exceed` 固定 `kick_oldest` |
| `POST /api/v1/auth/devices/{device_id}/logout` | 吊销该终端的令牌；它在线时推 `kicked`（`self_logout`）后以 4003 断开。<br>传本终端返回 `invalid_request`（`fields.device_id` 为 `current`）；不存在、别人的、已下线的返回 `not_found` |
| `POST /api/v1/auth/logout-others` | 对本人其他全部终端做同样处理；没有其他终端时也返回 204 |
| `GET /api/v1/auth/register/departments` | 返回全部部门，先上级后下级，同级按排序 |
| `POST /api/v1/auth/register` | 先校验字段：姓名、职务最多 32 字，说明最多 200 字，工号按格式检查，手机号 11 位数字，部门必须存在，`platform` 必须合法。<br>再查工号：已有账号或申请时返回 `username_taken`。最后按默认密码规则校验。<br>成功后进入审核中，返回 201 和进度对象；之后用申请时设置的密码登录，返回 `registration_pending` |
| `POST /api/v1/auth/register/status` | 用申请时设置的密码校验，输错计入登录的失败次数。<br>没有自助注册申请的工号，包括已有账号的人（如王强），结果与密码错误相同 |
| `PUT /api/v1/auth/register` | 审核中可以改，提交时间不变。<br>已退回的改后回到审核中，提交时间更新，退回原因和审核记录清空。<br>可以改工号，新工号已被占用时返回 `username_taken`；`application.password` 不填时沿用原密码；已通过返回 `already_approved` |
| `GET /api/v1/org/contacts/sync` | `version` 是本次结果的摘要，以 `o_` 开头。<br>`since` 等于当前版本时返回空增量；`since` 是接口桩记得的旧版本时返回增量（有变化的部门和人员，以及不再出现的 ID）。<br>不带 `since`、版本不认识，或者本人的所属部门、任何人的不公开字段有变化时，返回全量。<br>只有本人是部门群成员时，部门才带 `group_conv_id` |
| `GET /api/v1/org/depts` | 返回本人所在部门及其上级，以及本部门或下级部门里有人的部门，先上级后下级；`member_count` 不计已停用的人 |
| `GET /api/v1/org/depts/{dept_id}/members` | 默认含下级部门，每人只出现一次：放在主部门；主部门不在范围内时，放在范围内排最前的部门。<br>按部门的先后、部门内排序、拼音排列；不列已停用的人；分页同通用约定 |
| `GET /api/v1/org/users/{user_id}` | 不公开的字段去掉值并列进 `restricted`（系统管理员也一样）；已停用的人只有工号、姓名、拼音和部门；不存在返回 `not_found` |
| `GET /api/v1/org/me` | 本人的全部字段，不带 `restricted` |
| `PATCH /api/v1/org/me` | 签名最多 30 字；分机最多 16 个字符，只能是数字和连字符；空字符串表示清空。有变化时给全部在线终端推 `org_changed` |
| `PUT /api/v1/org/me/avatar` | 请求体就是图片，`Content-Type` 为 `image/png` 或 `image/jpeg`。<br>超过 512 KB 返回 413 `payload_too_large`；类型不对、内容解不出、不是正方形、边长不在 64–512 像素之间返回 `invalid_request`。<br>成功后版本加 1（删除后再上传也不重复用旧版本号），并推 `org_changed` |
| `DELETE /api/v1/org/me/avatar` | 返回 `{"avatar_ver": 0}`；原来有头像时推 `org_changed` |
| `GET /api/v1/org/users/{user_id}/avatar` | 返回上传的图片，`Content-Type` 与上传时相同，带 `Cache-Control: private, max-age=31536000` 和 `X-Content-Type-Options: nosniff`。<br>没有头像、账号已停用或人员不存在时返回 404；不检查 `v` |
| `GET /api/v1/org/presence` | `user_ids` 逗号分隔，必填，都是正整数，去重后最多 500 个；不存在的 ID 不在结果里。<br>没有 WebSocket 连接为 `offline`；有连接时手动状态优先，其次全部在线终端都上报空闲为 `away`，否则为 `online`；查本人时带 `manual` |
| `PUT /api/v1/org/presence/me` | `status` 只能是 `busy`、`away`、`online`（`online` 清除手动状态并忽略 `note`）；`note` 最多 20 字；返回本人的状态 |
| `PUT /api/v1/org/presence/idle` | `idle` 必填，记在本终端当前的 WebSocket 连接上，断开重连后就不算空闲；没有连接时不记录；返回 204 |
| `GET /api/v1/client/tauri/{target}/{arch}/{current_version}` | 只有 `windows/x86_64` 且版本低于 1.0.4 时返回 200（`url` 按请求的 Host 拼出，`signature` 是占位内容），否则返回 204。版本号不是三段数字时返回 `invalid_request` |
| `GET /api/v1/client/latest` | 按发布清单返回；传了 `version` 才计算 `update_available`、`upgrade_required`；浏览器端和鸿蒙的 `package` 为 null |
| `GET /api/v1/client/downloads` | `packages` 为 Windows、安卓；`root_ca` 的地址按请求的主机名拼出（不带端口），指纹是占位值；`docs` 两项 |
| `GET /api/v1/client/files/{file_name}` | 只提供清单里的 4 个文件，其他文件名返回 `not_found`。<br>安装包是 64 KB 的占位字节，大小和 `sha256` 与清单一致，但不能安装；支持 `Range` 和 `ETag` |

### 不模拟的部分

- 全部接口的频率限制 `rate_limited`。
- 可见性：
  - 没有部门隔离和人员隐藏，人人互相可见，所以不会出现 `limited`，也不会出现“看不到的人返回 `not_found`”。
  - 字段可见范围只有“不公开”一种，没有“仅本部门”。
  - 注册页的部门列表不排除隔离的部门。
- `org_changed` 不合并，每次变化都推。
- 通讯录同步：`since` 超过 7 天回全量不模拟。接口桩最多记 256 个版本，超过后清空，之后再同步回全量。
- 终端列表的 `client_version`、建连时的 IP、断开后的 `last_seen_at`。
- 管理员设置的终端数上限和“拒绝新登录”。
- 头像不建文件记录；只读图片头，不完整解码。
- 注册申请的来源 IP 只记录、不返回。
- WebSocket `auth` 的最低版本检查（`client_upgrade_required`、关闭码 4010）。
- 安装包和 Tauri 的签名校验，`release.json` 和启动时的文件校验。

### 待确认

1. 停用账号登录：先校验密码还是先提示停用？auth.md 没写。接口桩先校验密码，密码正确才返回 `account_disabled`，不向不知道密码的人透露账号状态。
2. 有账号但没有自助注册申请的工号（如王强）查询进度或修改申请：接口桩与工号不存在相同，返回 `wrong_password` 并计入失败次数，即使密码正确也一样。
3. 修改审核中的申请是否更新 `submitted_at`：接口桩不更新（后台按提交时间排审核队列）；只有退回后重新提交才更新。
4. 改了工号、又没填新密码时：接口桩仍按新工号校验沿用的旧密码，不符合规则时返回 `weak_password`。
5. 工号的格式和长度：已定，接口桩和真实实现一样检查（[http/auth.md](http/auth.md#待确认) 待确认 9）。
6. 注册时同时有 `username_taken` 和 `weak_password`：接口桩先返回 `username_taken`。
7. 本人没有任何终端在线时查本人状态、或设置手动状态：接口桩保存手动状态，返回 `offline`；有手动状态时 `manual` 为 true，不带 `note`。
8. 已停用的人算不算“部门里有人”：接口桩 `member_count` 不计（与成员列表一致）；判断部门是否可见时计（他们在同步结果里，他们的部门要能找到）。
9. 部门成员含下级部门时的排序：文档只写“按部门内排序、再按拼音”。接口桩先按部门在树里的先后，一人多部门时放在主部门。
10. 删除头像后再上传的版本号：文档写“头像版本加 1”。接口桩从用过的最大版本继续加，不从 1 重新开始，避免客户端用到旧缓存。

## 运行监控、告警与后台任务

按 [http/monitor.md](http/monitor.md) 响应，代码在 `monitor.go`、`monitor_seed.go`。`/api/v1/admin/*` 只有系统管理员（王强）能调，部门管理员（李娜）和普通用户返回 `forbidden`。`/api/v1/ops/*` 只经宿主机 Unix 套接字访问，接口桩不挂，访问返回 404 `not_found`（与 443 上的行为一致）。示例数据的时间从接口桩启动时往前推；计划时间和“今天”按服务器本地时间 UTC+8 计算。

### 示例数据

| 示例数据 | 内容 |
| --- | --- |
| 集群 | VIP 10.10.1.100。server-a（10.10.1.11）是主机，运行中，7/7 个容器。server-b（10.10.1.12）是备机，运行中，最近一次在 06:12 因系统更新重启，25 分钟后解锁。仲裁机 qdevice（10.10.1.13）可达。DRBD 为 Connected，两边 UpToDate；有冗余，可以做计划内切换 |
| 备份策略 | 每天 02:00，保留 7 份，备份主机 10.10.1.50，剩余约 3 TB |
| 备份 78～88 | 最近 10 天每天 02:00 的自动备份，88 是最新一次。3 天前那次失败（备份目标空间不足）。6 天前 20:30 有一次升级前备份，随后记了“升级 1.0.2 → 1.0.3” |
| 死信 | 301、302：`im.search.index`，待处理。303：`im.file.preview`，待处理。304：`im.ai.kb_index`，王强已放弃。305：`im.search.index`，王强已重新投递 |
| 告警 41～48 | 正在告警 2 条，都是 `dead_letters`（`im.search.index`、`im.file.preview`）。已恢复 6 条：`redundancy_lost`（server-b 重启）、`backup_failed`、`cpu_high`（9 天前）、`search_lag`（4 天前），以及 304、305 各一次 `dead_letters` |
| 定时任务运行记录（ID 从 1001 起） | 最近 14 天每天的 `blob_gc`（03:30）、`search_reconcile`（04:00）、`audit_verify`（04:30）。5 天前的 `blob_gc` 失败。2 天前的对账补写 12 条、删除 3 条，最近一次补写 3 条。2 天前 15:20 王强手动校验过一次哈希链。20 天前用 imctl 重建过一个月的索引 |
| 搜索索引 | 最近 12 个月的 `im-msg-YYYY.MM`（别名 `im-msg`），都是 green；重建过的那个月，名字带 `-r1` |
| 证书 | `https`（CN=im.corp.local，343 天后到期）、`root_ca`、`device_ca`，都不在 30 天内到期 |

### 各接口的行为

| 接口 | 接口桩的行为 |
| --- | --- |
| `GET /readyz` | 不要求登录，总是返回 200 `{"status": "ready"}` |
| `GET /api/v1/admin/monitor/overview` | 每次实时计算，不缓存。<br>`online` 按当前 WebSocket 连接实算；`peak_users_today` 取今天逐小时曲线的最大值。<br>`accounts` 按示例人员实算：示例人员都算 `import`，运行中新建的算 `manual`；`not_activated` 是必须改密、又从没登录过的人（刘洋）。<br>`messages` 是示例曲线加上接口桩里实际写入的消息，发一条消息 `today` 加 1。<br>`todos` 里待审核注册、锁定账号（按登录失败计数）、待处理死信都实算，`outdated_devices` 总是 0。<br>`queues[].dead`、`alerts`、`last_backup` 随死信处理变化；主机、MySQL、Redis、outbox 是固定示例值 |
| `GET /api/v1/admin/monitor/online-history` | `hours` 取 1～168，默认 24。在线人数和终端数是约 200 人单位的示例曲线（按本地钟点和是否周末取值），当前小时不低于实际在线数；消息数是示例曲线加实际消息 |
| `GET /api/v1/admin/monitor/events` | `days` 取 1～30（默认 7），`limit` 取 1～200（默认 50），新的在前。来源包括告警开始和恢复、备份结束、集群事件、定时任务结束、运维操作；处理死信使告警恢复时新增一条 |
| `GET /api/v1/admin/alerts` | 按 `status`、`kind` 筛选，取值不对返回 `invalid_request`；正在告警的在前，然后按开始时间从新到旧，游标分页。正在告警的 `last_seen_at` 取最近一个 30 秒整点 |
| `GET /api/v1/admin/alert-rules` | 固定的 14 条规则，`condition` 照抄文档；`disk_usage`、`cert_expiring`、`search_not_green` 的 `tone` 为 `warn`，带 `bad_condition`；`recipients` 是账号正常的系统管理员（实算） |
| `GET /api/v1/admin/dead-tasks` | `status` 默认 `pending`，可按 `queue` 筛选，游标分页；`pending_by_queue` 按队列名排序 |
| `POST /api/v1/admin/dead-tasks/requeue`、`discard` | `ids`（最多 500 个）和 `queue` 二选一，否则返回 `invalid_request`。把待处理的死信改为 `requeued` 或 `discarded`，记下处理人和时间；不是待处理的、不存在的 ID 计入 `skipped`。某个队列的死信只处理了一部分时，告警标题里的个数跟着变；全部处理完时，它的 `dead_letters` 告警立即恢复，并记一条最近事件 |
| `GET /api/v1/admin/jobs` | 按 `kind`（不校验取值）和 `status` 筛选，新的在前，游标分页 |
| `GET /api/v1/admin/jobs/schedules` | 本模块的 5 个任务。`retention` 总是未开启，`next_run_at`、`last_run` 为 null；`search_reindex` 为开启，`next_run_at` 为 null；其余三个的 `next_run_at` 是下一个本地计划时间 |
| `GET /api/v1/admin/search/status` | `search` 由各索引汇总；`reconcile_items` 与最近一次对账的 `stats` 一致 |
| `GET /api/v1/admin/cluster` | 按示例上报计算 `redundant`、`issues`、`switchover_ready`。当作 imctl 每分钟都有上报：`collected_at` 是当前整分钟，`stale` 总是 false；`commands` 固定 3 条 |
| `GET /api/v1/admin/backups` | `limit` 默认 20、最大 100，新的在前，不含 `log_tail`。`policy` 是示例策略，`next_run_at` 是下一个本地 02:00；`restore_guide` 和 4 条 `commands` 固定 |
| `GET /api/v1/admin/backups/{backup_id}` | 带示例的 imctl 日志；不存在返回 `not_found` |
| `/api/v1/ops/*` | 不挂，返回 404 `not_found` |

### 不模拟的部分

- 依赖服务和资源用量：
  - `/readyz` 总是返回 ready；
  - 主机 CPU、内存、磁盘，MySQL、Redis、Elasticsearch、outbox、队列积压都是不变的示例值；
  - 所以 `disk_usage`、`cert_expiring`、`health_check_failed`、`queue_backlog`、`search_lag`、`search_not_green`、`cpu_high` 和 AI 三项告警不会新出现。
- 概览不缓存；真实实现每 30 秒刷新一次。
- imctl 和运维接口：集群状态固定正常，看不到失去冗余和上报过期的样子；没有进行中的备份，备份记录不会新增。
- 告警通知：不经“系统通知”发卡片消息；告警在处理死信后立即恢复，不等 30 秒一次的检查。
- 重新投递的死信不会真的再执行，也不会再进死信。
- 保留期清理：不读管理后台的保留期设置，不运行清理，不推 `retention`。
- 其他模块登记的定时任务，以及操作日志“立即校验”产生的运行记录，不出现在定时任务的两个接口里。
- `todos.outdated_devices` 总是 0：接口桩不记录客户端版本。

### 待确认

1. 重新投递、放弃时 `ids` 里不存在的 ID：接口桩计入 `skipped`，不报错。`queue` 是不存在的队列时，返回 `{"done": 0, "skipped": 0}`。
2. `ids`、`queue` 校验失败时的 `details.fields`：文档没写。接口桩：两项都给时，两个字段都标 `exclusive`；都没给时，两个字段都标 `required`；`ids` 超过 500 个为 `too_many`，有非正数为 `invalid`。
3. `search_reindex` 不定时运行，在 `jobs/schedules` 里 `enabled` 该填什么：接口桩填 true，`next_run_at` 为 null。
4. `hours` 的最小值：文档没写。接口桩取 1～168，0 和负数返回 `invalid_request`。
5. 队列名和索引名：文档只写了 `im.search.index` 和 `im-msg-YYYY.MM`。接口桩另外自拟了 `im.file.preview`、`im.ai.kb_index` 两个队列；文件和公告的索引不列出。

## 公告与搜索

按 [http/notices.md](http/notices.md)、[http/search.md](http/search.md) 响应，代码在 `notices.go`、`notices_html.go`、`search.go`。

### 示例数据

能发布公告的是王强（系统管理员，可以发全员）和李娜（部门管理员，范围是信息技术部、运维组、网络与安全组）。其他账号调发布页、草稿、发布、我发布的接口都返回 `forbidden`。

| 公告 ID | 标题 | 发布人 / 发布部门 | 范围与接收人 | 阅读状态 | 说明 |
| --- | --- | --- | --- | --- | --- |
| 88 | 元旦假期安排及值班要求（重要） | 王强 / 综合办公室 | 全员，8 人（陈静已停用，不算） | 已读并点了“已阅”：李娜、周敏、吴昊<br>已读没点“已阅”：赵磊<br>未读：王强、张伟、刘洋、吴刚 | 2 天前发布；附件 5121，来源“综合办公室空间 / 值班安排”。<br>王强登录后 `filter=unacked` 能拿到它，可测重要公告弹窗 |
| 87 | 新聊天工作台试点说明 | 李娜 / 信息技术部 | 信息技术部（含下级），6 人 | 李娜、王强、赵磊已读 | 3 天前发布 |
| 86 | 机房断电演练通知 | 李娜 / 信息技术部 | 指定人员：张伟、吴昊 | 张伟已读 | 5 天前发布，15 分钟后撤回。接收人看不到；李娜在“我发布的”里能看到 |

| 草稿 ID | 起草人 | 内容 |
| --- | --- | --- |
| 15 | 王强 | “春节假期安排及值班要求”：重要，全员，发布部门综合办公室，没有附件 |

- 以王强登录时，`GET /api/v1/notices` 返回 88、87，`unread_count` 为 1，`unacked_count` 为 1。
- 内置应用“公告助手”的应用 ID 是 2。它给每个接收人的应用会话（`type: app`）在第一次发卡片时新建。示例公告没有发卡片，所以示例会话列表不变。

### 各接口的行为

| 接口 | 接口桩的行为 |
| --- | --- |
| `GET /api/v1/notices/compose-options` | 按角色返回。系统管理员：`can_publish_all: true`，默认发布部门是本人的主部门。部门管理员：返回被任命的部门和管理范围（含下级）。`all_user_count` 不含已停用账号和系统内置管理员（示例为 8） |
| `POST /api/v1/notices/scope-count` | 展开规则同发布：部门含下级，一人只算一次，已停用的和系统内置管理员不算。<br>部门管理员超出范围返回 `notice_scope_not_allowed`，`details.dept_ids`、`user_ids` 列出超出的部门和人员。部门或人员不存在返回 `not_found` |
| `GET /api/v1/notices/drafts` | 本人的草稿，按最后保存时间倒序 |
| `POST /api/v1/notices/drafts` | 字段都可选，请求体为空也行。检查：标题 ≤60 字，正文净化后 ≤100000 字，附件 ≤10 个；填了范围或发布部门时按发布的规则检查。每人最多 20 份，超过返回 `conflict`（`details.limit`） |
| `GET`、`PUT /api/v1/notices/drafts/{draft_id}` | 只有起草人能看和改，别人返回 `not_found`。PUT 整体替换 |
| `DELETE /api/v1/notices/drafts/{draft_id}` | 总是 204；不是本人的草稿不会被删 |
| `POST /api/v1/notices` | 检查：标题 1–60 字，净化后要有文字，范围必填，附件 ≤10 个。<br>附件只接受本人上传的 `purpose=notice` 文件，别的文件返回 `invalid_request`（`not_allowed`）。`draft_id` 不存在返回 `not_found`；发布成功后删除这份草稿。<br>同一 `request_id` 重复提交，始终返回第一次发布的公告。每人每分钟最多 5 条，超过返回 `rate_limited` 和 `Retry-After`。<br>范围展开后没有接收人时返回 `invalid_request`（`fields.scope` 为 `no_recipients`）。<br>成功后推 `notice_new` 给接收人的全部在线终端，再由公告助手给每人发一张卡片（`msg.push`）。卡片状态：普通公告为“公告/info”，重要公告为“重要公告/warn”；“查看全文”指向 `<请求的 Host>/notices/{id}` |
| `GET /api/v1/notices` | 本人收到的、没撤回的公告，按发布时间倒序；`filter` 支持 `all`、`unread`、`unacked`；分页同通用约定 |
| `GET /api/v1/notices/published` | 本人发布的公告，含已撤回的，带接收、已读、已阅人数 |
| `GET /api/v1/notices/{notice_id}` | 发布人看到 `scope` 和 `recalled_at`。接收人：公告已撤回时返回 `notice_recalled`（410）。其他人返回 `not_found` |
| `POST /api/v1/notices/{notice_id}/read`、`/ack` | 重复调用保留第一次的时间；ack 时还没读的同时记为已读。状态有变化时推 `notice_state` 给本人的其他终端。对普通公告调 ack 返回 `invalid_request`（`notice_id: not_important`） |
| `GET /api/v1/notices/{notice_id}/stats` | 只有发布人能调。`unread_by_dept` 按主部门汇总，人数多的在前，人数相同按部门 ID；每个部门最多列 6 人，按姓名拼音排。撤回后 `updated_at` 停在撤回时刻 |
| `GET /api/v1/notices/{notice_id}/recipients` | 只有发布人能调；`status` 必填。`read` 按阅读时间排，`unread`、`unacked` 按主部门、姓名拼音排；`dept_id` 按主部门筛选，`dept_id=0` 是没有主部门的人（示例人员都有主部门，所以是空列表） |
| `POST /api/v1/notices/{notice_id}/remind` | 只发给此刻未读的人：公告助手给每人发一张“提醒/warn”卡片。1 小时内再提醒返回 `rate_limited`，带 `details.last_reminded_at` 和 `Retry-After`。已撤回返回 `notice_recalled` |
| `POST /api/v1/notices/{notice_id}/recall` | 卡片和提醒卡片一并撤回：标记 `recalled.by_kind=app`，并在应用会话里追加 `system` 撤回事件（`actor_kind=app`）；然后推 `notice_recalled` 给接收人。重复撤回返回 `notice_recalled` |
| `GET /api/v1/search/messages` | 在本人所在会话里、序号大于 `joined_seq` 的消息中匹配，不区分大小写，空格分开的词都要出现。不返回已撤回的消息和 `system` 消息。<br>结果里除文字外只带摘要（同会话的 `last_msg`）。<br>检索文本：文字正文；文件、图片的文件名；Markdown 的标题和正文；链接的标题和描述；卡片标题；聊天记录的标题和其中的文字。片段最长 100 字，围绕第一个命中。<br>`conv_id` 不是本人所在的会话返回 `not_member`。<br>示例：王强搜“评审”命中 1024 第 356 条；搜“示例消息”共 461 条，可测翻页 |
| `GET /api/v1/search/files` | `scope` 必填，参数与 `scope` 不匹配返回 `invalid_request`。<br>`scope=chat`：搜本人看得到的文件、图片消息里的聊天文件，匹配文件名，纯文本文件（`text/*`）还匹配内容，最多 2 个片段。示例文件 5200–5204 没有对应的消息，按文件所在会话、上传人、上传时间返回，不带 `msg_id`、`seq`。<br>`scope=space`：按文件库模块的权限搜本人能访问的文件（含共享给本人的文件夹里的），只搜当前版本、不含回收站里的；匹配规则同上；带 `space_id`、`entry_id`、`path`（如“技术方案/2026”）、`modified_by`、`modified_at`。`space_id` 是看不到的空间时返回 `not_found` |
| `GET /api/v1/search/notices` | 搜本人收到或发布的、没撤回的公告，匹配标题和纯文本正文。`title_highlight` 是带标记的整个标题；正文最多 2 个片段 |
| 搜索的翻页 | `sort` 支持 `time`、`relevance`；相关度就是命中次数，标题和文件名的命中算两次。`limit` 默认 50、最大 50。游标里记着上一页最后一条的排序值和查询条件的摘要，换了条件再用旧游标返回 `invalid_request`（`cursor`） |

### 不模拟的部分

- 公告：
  - 正文净化用接口桩自己的简化实现（不是 bluemonday），只按白名单保留标签和属性，不修正标签的嵌套和配对；
  - 从文件库选附件：`purpose=space` 的文件返回 `invalid_request`（`not_allowed`），也不新建公告用的文件记录、不填 `source`；
  - 会话通知不经 outbox 和 RabbitMQ，在发布请求里同步发出；
  - 示例公告没有会话通知卡片；
  - `payload_too_large` 只看请求体是否超过 1 MB。
- 搜索：
  - Elasticsearch：没有 IK 分词、ngram 和真正的相关度打分，是子串匹配；新消息立即可搜（文档说约 5 秒）；
  - `search_too_broad`、`unavailable`，会话内搜索退回 MySQL（`degraded`、`scanned`）；
  - 每人每秒 5 次的 `rate_limited`；
  - 保留期；
  - 文件正文抽取：Office、PDF 只按文件名匹配；
  - `total` 达到 10000：示例数据触发不了。

### 待确认

1. 发布范围展开后没有接收人（例如只选了已停用的人）：文档没写。接口桩返回 `invalid_request`（`fields.scope: no_recipients`），不发布。
2. 部门管理员选的发布部门超出范围时，`notice_scope_not_allowed` 的 details 怎么写：文档没写。接口桩把这个部门放进 `dept_ids`。
3. 没有未读的人时调提醒，算不算一次提醒（影响 1 小时的限制）：接口桩不算，不更新 `last_reminded_at`。
4. `recipients?status=unacked` 用在普通公告上：文档没写。接口桩返回空列表。
5. 提醒卡片的标题和字段：文档只规定了状态标签“提醒”。接口桩与通知卡片相同，只换状态标签。
6. 同一个附件能不能用在多条公告里：文档没写。接口桩允许，只要是本人上传的 `purpose=notice` 文件。

## AI 助手

按 [http/ai.md](http/ai.md) 响应，代码在 `ai.go`、`ai_task.go`、`ai_gen.go`、`ai_admin.go`。不调用任何模型，回答、总结、写作和知识库结果都是模板文字（文中注明是接口桩）。

### 示例数据

| 数据 | 内容 |
| --- | --- |
| AI 助手应用 | 应用 ID 1（`GET /api/v1/ai/status` 的 `app_id`） |
| 模型提供方 | 1 单位大模型平台（intranet，`http://llm.intranet.local/v1`，模型 qwen2.5-72b-instruct、qwen2.5-7b-instruct，并发 16，状态 ok）；2 单位大模型平台（备用）（intranet，模型 qwen2.5-14b-instruct，并发 8，状态 down，最近错误“连接超时：30 秒内没有收到首个片段”）；3 DeepSeek（public，`https://api.deepseek.com/v1`，模型 deepseek-chat，并发 8，已启用；总开关关闭时状态为 `public_off`）。密钥只返回末 4 位，例如 `••••3f9a` |
| 能力路由 | 4 项能力的首选都是 `1:qwen2.5-72b-instruct`，备选都是 `1:qwen2.5-7b-instruct`。chat：用户可选 `1:qwen2.5-7b-instruct`、`3:deepseek-chat`，`allow_public` 为 true，对信息技术部（3，含 32、33）开放公网。writing：用户可选 `2:qwen2.5-14b-instruct`（down，列出但 `available` 为 false）。summary、kb：没有可选模型，不允许公网 |
| 设置 | 每人每天 200000 token，超并发时 `queue`，上下文 20 轮，没有出网代理；公网总开关关闭；内置敏感词“绝密”“机密”“涉密”，补充词为空 |
| 用量 | 用户 9、21、12、17、19、41、51 过去 29 天每天都有调用记录。今天：王强 24000（12%）；吴昊 200000（已用完，计 1 次 `quota_hits`）；张伟 3000；今天共 8 次请求 |
| 知识库空间 | 部门空间的 ID 就是部门 ID：本单位 1、信息技术部 3、综合办公室 4、保卫处 7、运维组 32、网络与安全组 33。群空间 12（项目周会，会话 1101）。个人空间 ID = 用户 ID + 31（王强的是 40）。王强能检索 1、3、12、40 共 4 个空间 |
| 知识库文件（用途 `space`，可以下载和预览） | 5601 差旅费管理办法.pdf（空间 1，done）、5602 值班管理规定.docx（1，done）、5603 信息系统账号与密码管理规定.docx（3，done）、5604 机房管理制度.pdf（3，done）、5605 试点发布方案.docx（12，done）、5606 网络拓扑说明.pdf（3，pending）、5607 旧版报销单.xlsx（4，failed）、5608 机房照片.zip（3，skipped unsupported）、5609 会议纪要扫描件.pdf（4，skipped no_text）、5610 供应商报价.xlsx（4，skipped encrypted）、5611 个人备忘.txt（40，done） |
| AI 对话 | 不预置，避免改变 `sync.convs` 的示例结果。用 `POST /api/v1/ai/chats` 新建 |

### 各接口的行为

| 接口 | 接口桩的行为 |
| --- | --- |
| `GET /api/v1/ai/status` | 按路由、提供方状态、公网开关和本人部门算出每项能力是否可用、默认模型和 `may_use_public`；额度用完时整体和各项都返回 `quota_exceeded`；`context_rounds` 取当前设置；`kb_space_count` 是本人能检索的空间数 |
| `GET /api/v1/ai/models` | 只列本人可选的模型：首选排第一，`default` 为 true；down 的列出但 `available` 为 false；停用的不列；公网模型只在总开关开、`allow_public` 为 true、本人在开放范围内时列出。`feature` 不合法返回 `invalid_request` |
| `GET`、`POST /api/v1/ai/chats` | 列表：只列本人有消息、没删除（或删除后又有新消息）的 AI 对话，按最后一条消息倒序分页。新建：已有空对话时直接返回它（200），否则新建 `type=app` 的会话（201），每分钟最多 20 次 |
| `PATCH /api/v1/ai/chats/{conv_id}` | 标题去掉首尾空白后须 1 到 30 字；不是本人的 AI 对话返回 `not_found`；推 `ai_chat_updated` 给本人全部终端；重命名过的不再自动取标题 |
| `DELETE /api/v1/ai/chats/{conv_id}` | 记 `hidden_seq` 为当前最大序号，停止本人在该对话里未结束的任务（不写回答），推 `conv_settings`，返回 204；重复删除也是 204。还没有消息的对话只去掉重命名的标题（推 `ai_chat_updated`，`title` 为空），下次新建时仍返回它 |
| 在 AI 对话里提问（`msg.send`）、群里 @AI 助手 | 发前检查不通过时不写入提问；第一个提问自动取前 20 字作标题，换行和连续的空格先合并成一个空格；群里带入最近发出的 20 条消息（按发出的先后排）、提醒提问人；不能回答时只给提问人的终端推一帧 `error`。提问撤回了就停止、不写回答。AI 对话里只能发文字，否则 `invalid_request`（`fields.kind` 为 `ai_text_only`） |
| `POST /api/v1/ai/chat/regenerate` | 提问须是本人 AI 对话里本人发的、未撤回的文字，否则 `not_found`；可按 chat 或 kb 模式回答；新回答追加为新消息，`ai.reply_to` 指向原提问 |
| `POST /api/v1/ai/summary` | 不是会话成员，或已经离开的，返回 `not_member`。`unread` 指本人已读位置之后、别人发的、本人能看到的消息；`today` 从北京时间当天 0 点起算，降级期间发的按当时发出的时间算，也按它排。没有消息返回 `ai_no_content`。最多取最近 2000 条。结果只推给发起终端，是模板文字：条数、参与人和最后 3 条消息 |
| `POST /api/v1/ai/writing` | 校验 `scene` 与 `action` 的搭配，以及 `text`、`instruction`、`target_lang`。`notice` 场景须系统管理员或部门管理员，否则 `forbidden`。`reply` 取会话最近发出的 10 条，按发出的先后排，降级期间发的、后来才补传的也一样，没有时 `ai_no_content`。结果按动作套模板，只推给发起终端 |
| `POST /api/v1/ai/kb/ask` | 对话模式：写入提问（重发同一 `msg_id` 返回同一个任务），自动取标题，回答写入对话。文件模式：结果只推给发起终端。<br>检索用关键词（汉字按两字一组，英文和数字按词）匹配示例段落，最多取 8 段，引用最相关的 3 段并给出处（文件、空间、页码、片段）。没有匹配时回答“文件库里没有找到相关内容”，`no_answer` 为 true，不计用量。<br>不是本人能检索的文件或空间返回 `not_found`；文件状态不是 done 返回 409 `ai_kb_not_indexed`（带 `status`、`skip_reason`） |
| `GET /api/v1/ai/tasks/{task_id}`、`.../stop` | 只有发起人能查、能停；群里的任务，能看到提问的成员也能查。任务结束 1 小时后返回 `not_found`。停止排队中的任务直接结束；生成中的按已生成的部分结束；已结束的返回当前状态。提问或回答撤回以后没有 `text` 和 `ai`。在 AI 对话里问文件库的带 `space_ids`，没有指定时是 `[]` |
| `POST /api/v1/ai/forward` | `task_id` 和 `msg_id` 二选一：`task_id` 须是已结束的总结；`msg_id` 须是本人能看到的、带 `ai` 字段的消息。目标 1 到 9 个，会话和消息 ID 都不能重复；逐个检查是否在会话中、全员禁言、对方停用、是否应用会话、消息 ID 冲突。以本人身份写入，`ai.forwarded` 为 true；重发同一 `msg_id` 不重复写入；每分钟最多 20 次 |
| `ai.delta` | 开始帧 `chunk_no` 为 0，带 `model`（写入会话的任务还带 `msg_id`）；正文每 30 字一帧，间隔 100 毫秒；结束帧带 `quota_used_pct`，不写入会话的任务还带 `result`。排队时推 `queued` 帧，位置变化时再推。写入会话的任务推给本人全部终端（群里推给在会话中的在线成员，群解散了不写回答），其余只推给发起终端 |
| 路由、额度和频率 | 按文档「路由与切换」选模型：候选依次是所选模型、首选、备选；去掉停用的、down 的、不满足公网条件的、命中敏感词的公网模型（不区分大小写、全角半角，零宽字符不算）。全部被去掉时按 `ai_sensitive_blocked`、`provider_down`、`not_allowed`、`not_configured` 的顺序报错。<br>每个提供方按 `max_concurrency` 运行，超出时按 `on_overload` 排队或切到下一个候选；每个提供方最多排 100 个，满了返回 `ai_queue_full`（`retry_after` 30）。<br>额度按今天的调用记录算，用完返回 429 `ai_quota_exceeded`。每人同时最多 3 个未结束的任务、每分钟最多发起 20 次，超出返回 429 `rate_limited`，带 `Retry-After`。token 按提示词和回答的字数估算 |
| 后台 · 提供方 | 只有系统管理员能调后台接口，其他人 `forbidden`。<br>校验名称（1 到 32 字、不重名，重名返回 `conflict`）、`kind`、`base_url`（公网须 https；内网平台直接写公网 IP 返回 `public_address`）、`api_key`（不足 12 个字符时掩码只有 `••••`）、`models`、`max_concurrency`（1 到 256）、`timeout_s`（5 到 120，默认 30）、`use_proxy`（只用于公网，且要先填出网代理）。PATCH 只改出现的字段，`api_key` 传空字符串表示清除；地址的协议、主机名或端口变了而没带 `api_key` 时，返回 `fields.api_key` 为 `required`。<br>去掉被路由引用的模型、删除被引用的提供方都返回 `ai_provider_in_use`（带 `features`）。测试连接：公网总开关关闭时测公网提供方返回 `ai_public_disabled`；down 的返回 `ok` 为 false |
| 后台 · 路由 | 固定返回 4 项。PUT 时首选必填且模型须存在；备选不能和首选相同；用户可选最多 10 个、不能重复，可以和首选相同，照样保存；部门须存在，已经选了的部门后来被删除的保存时去掉；`allow_public` 必须出现。新开放公网（`allow_public` 由关变开、范围改成全员、增加部门）但没带 `confirm_public` 时返回 `ai_public_confirm_required`（带 `allow_public`、`scope_all`、`added_dept_ids`）。改动立即影响用户侧的 status、models 和路由 |
| 后台 · 设置、总开关、敏感词 | PUT settings 立即影响额度和上下文轮数，`proxy_url` 必须出现（空字符串表示不用代理）、只写协议、主机名和端口；清空出网代理时所有提供方的 `use_proxy` 改为 false。开启总开关缺批准文号、`acknowledged` 或敏感词表全空时返回 `ai_public_confirm_required`（带 `missing`）；已开启时不做任何事。关闭总开关时进行中的公网任务按出错结束，已生成的部分保留，还没有写出文字的只记请求次数、不记 token；排队的重新选模型，自己选了公网模型的返回 `ai_model_not_allowed`。补充敏感词 `custom` 必须出现，空数组表示清空（公网开着又没有内置词时不能清空）；去掉首尾空白后去重，最多 1000 个，每个 1 到 32 字 |
| 后台 · 用量 | `from`、`to` 必填，格式 YYYY-MM-DD，`to` 不早于 `from`，相隔不超过 366 天；`/usage` 和 export 的 `group_by` 必填。按人、部门（当前主部门）、能力、模型汇总，按 token 从多到少排序；没有请求的日子也列出。没有部门的归到“未分配部门”，删掉的提供方写成“已删除的提供方（ID）”。export 生成只有一张表的 xlsx，文件名和列同真服务 |
| 后台 · 知识库、指标 | stats 和 jobs 按示例文件统计；jobs 可按 `status`、`space_id` 筛选，按 `updated_at` 倒序分页，个人空间、群空间里的文件不给文件名。retry 把失败文件改为 pending，5 秒后改为 done。rebuild 期间再调返回 409 `conflict`，5 秒后结束。metrics 里排队数、进行中数是真实值，首字延迟和失败率是示例值，`kb_backlog` 和 `public_requests_today` 按实际数据算 |

### 不模拟的部分

- 不调用任何模型；token 按字数估算。
- 不做脱敏、公网留存，也不走出网代理；敏感词只影响路由，不拦截聊天。写的时候命中了的 `ai.sensitive` 为 true，但以后带上它不影响选模型；`ai.from_kb` 不出现。内置词表固定有三个词，所以触发不了“敏感词表全空”（开启公网时 `missing` 里的 `sensitive_words`、清空词表时的 `public_enabled`）。
- 不检测提供方故障（down 只来自示例数据）；不做“失败后自动改用下一个候选”；不做首个片段超时和 5 分钟生成上限。
- 排队位置帧不按 1 秒节流；一次总结不分段。
- 上下文轮数只体现在 status 里；更早的对话不做摘要。
- 知识库：用关键词匹配代替 Elasticsearch BM25；不切分、不建索引；文件上传或删除不触发索引；出处不再复核权限；全量重建只改状态。
- 任务状态只在内存里，重启就丢失。
- 提供方测试连接不发请求，延迟是固定值（内网 420 毫秒，公网 860 毫秒），也不记调用记录。

### 待确认

1. `kb/ask` 既不带 `conv_id` 也不带 `file_id`：文档只写了两种用法。接口桩返回 `invalid_request`（`fields.file_id` 为 `required`）。
2. 同时带 `conv_id` 和 `file_id`：接口桩返回 `invalid_request`（`file_id` 为 `not_with_conv_id`）。
3. 几种原因同时去掉全部候选时报哪个：接口桩按敏感词、`provider_down`、`not_allowed`、`not_configured` 的顺序；停用的提供方算 `provider_down`。
4. “新开放公网”是否按字面判断：接口桩按字面，`allow_public` 为 false 时把范围从部门改为全员，也要求确认。
5. 部门空间谁能检索：接口桩按 spaces.md，本部门及下级部门的人，加上管这个部门的部门管理员。
6. 转发还没结束的总结：接口桩返回 `invalid_request`（`task_id` 为 `not_finished_summary`）。转发到应用会话：返回 `invalid_request`（`targets[i].conv_id` 为 `app_conv`）。
7. 已删除的 AI 对话能否重命名：接口桩允许。
8. 关闭总开关后批准文号还显示吗：接口桩保留 `approval_no`。
9. 测试连接的调用记录：文档一处说“记一条调用记录（使用人是操作的管理员）”，又说“不计入额度”，而调用记录和额度是同一份数据。接口桩不记。
10. 按能力或模型分组时的 `quota_hits`：触达上限没法归到某个能力或模型，接口桩给 0。

## 会话与群管理、消息

按 [http/convs.md](http/convs.md)、[ws.md](ws.md) 的 `msg.recall`、`conv.watch` 和会话相关的 `event.push`、[messages.md](messages.md) 响应，代码在 `convs.go`、`ws.go`。

没有新增示例会话和消息。示例文件 5200–5204、5300 都没被消息引用，所以只有上传人能拿来发消息；被引用以后，能看到那条消息的会话成员也能用。

自带应用的会话（`type: app`）由会话模块统一新建：AI 助手（应用 ID 1）可以有多个对话，公告助手（2）、系统通知（3）每人一个。

### 各接口的行为

| 接口 | 接口桩的行为 |
| --- | --- |
| `POST /api/v1/convs/direct` | 已有单聊返回 200，新建返回 201；新建的单聊没有消息，也没有 system 事件。`user_id` 缺失或是自己返回 400；对方不存在或已停用返回 404 |
| `POST /api/v1/convs/self` | 第一次新建返回 201，之后返回 200 |
| `POST /api/v1/convs/groups` | 重复的 ID 和建群人自己会被忽略；名字不填时用“建群人、前两位成员”，截到 30 字。人数（含建群人）超过 500 返回 409 `group_full`，details 带 `max_members`、`member_count`；有人不存在或已停用返回 404，`details.user_ids` 列出这些人。成功时生成 `group_created`，推给全部成员（含建群人自己的终端） |
| `GET`、`PATCH /api/v1/convs/{conv_id}` | 已退出、被移出、群已解散的也能取，带 `status` 和 `readonly_reason`。PATCH 依次生成 `group_renamed`、`group_notice`、`group_mute_all`，值没变的不生成；空字符串的公告表示清空；普通成员返回 403，部门群改群名返回 403，不是群聊返回 400 |
| `GET`、`POST /api/v1/convs/{conv_id}/members` | 列表顺序是群主、群管理员、普通成员，同一角色按入群先后；停用的人 `disabled` 为 true。在群里的成员都能拉人，部门群返回 403；只把实际新加入的人写进 `members_added`。重新加入的人 `joined_seq` 是这条事件的 seq 减 1，之前的历史看不到 |
| `DELETE …/members/{user_id}`、`PUT`/`DELETE …/admins/{user_id}`、`transfer-owner`、`leave`、`dissolve` | 按 convs.md 的权限表和错误码执行。被移出、退群、解散时，先推 system 事件（离开的人也会收到），再把本人状态改为 `removed`、`left` 或 `dissolved`，并记 `left_seq`。群主退群返回 409 `owner_must_transfer` |
| `PATCH …/settings` | `pinned`、`muted`、`hidden` 都能改，`hidden` 为 true 时 `hidden_seq` 记为本人能看到的最大序号。改完后向本人全部在线终端推 `conv_settings` |
| `GET …/messages` | 按 `before_seq` 和 `limit` 向上翻页（默认 50 条，最多 200 条），只返回本人可见范围内的消息；也可以用 `msg_ids` 按 ID 取（最多 50 个，不能和 `before_seq`、`limit` 一起用；接口桩不截断，`has_more` 总是 false）。翻到 `joined_seq` 时 `has_more` 为 false |
| `POST …/messages/{msg_id}/remind` | 只能提醒自己发的、3 天内的消息（按 HLC 算），超过返回 403 `remind_expired`，`details.limit_seconds` 为 259200。同一条消息 30 分钟内再提醒返回 429 `rate_limited`，带 `details.retry_after` 和 `Retry-After` 头；没有需要提醒的人时不计入这 30 分钟。只给在线的人推 `msg_remind`；`online_count` 是有在线终端的人数 |
| `POST …/forward` | 有逐条转发（`each`）和合并转发（`merged`）两种模式，同一个请求 `id` 24 小时内只执行一次，内容不同返回 409。有不能转发的消息返回 400，`details.msg_ids` 列出它们；内容太多返回 400（`fields.msg_ids` 为 `too_large`）；消息不在本会话或看不到返回 404。<br>每个目标单独检查，失败原因放在这个目标的 `err` 里（`not_member`、`conv_muted`、`peer_disabled`，应用会话返回 `forbidden`）。<br>图片、文件、表情为目标会话新建文件记录；类型照旧（AI 回答是 markdown，转发来的会话总结是 text），`ai.forwarded` 为 true；合并转发生成一条 `chat_record`，标题按 messages.md。每人每分钟 20 次，超过返回 429 |
| `GET …/reads`、`GET …/files`、`GET /api/v1/convs/common-groups` | reads 返回在会话中成员的已读位置；files 返回 file 消息，按时间倒序，用通用的 cursor 分页；common-groups 只算双方都在群里的群聊 |
| `msg.send`（补充） | 先统一检查能不能发：已退出、被移出、群已解散的返回 `not_member`，普通应用的会话返回 `forbidden`。<br>文字消息的 @ 和引用只认在会话中的成员；`mention_apps` 只能在群里 @AI 助手（应用 ID 1），否则 `invalid_request`。<br>`image`、`file`、`sticker` 要求文件存在、本人有权引用，图片按扩展名判断是不是 JPG、PNG、GIF、WebP、BMP，表情不超过 1 MB；入库时补全文件名、大小和类型。本会话里还没被消息引用的聊天文件直接用，其他情况为本会话新建文件记录（表情总是新建）。<br>AI 对话只能发文字（`fields.kind` 为 `ai_text_only`），写入后开始回答，见「AI 助手」 |
| `msg.recall` | 本人在撤回时限内（默认 2 分钟，后台可以改）可以撤回自己的消息，超时返回 `recall_expired`，`details.limit_seconds` 为当前时限；群主、群管理员随时能撤回本群任何人的消息。已撤回的再撤回，返回原来的撤回信息。撤回后生成 `recall` 事件，推给在会话中的成员，撤回人自己的终端在响应之后收到；`content` 和 `ai` 都不再返回，消息里的文件不能再引用 |
| `conv.watch` | `conv_id` 必填，缺少时返回 `invalid_request`。每个连接只记一个会话，0 表示不再看。打开了这个会话的连接，在别人 `read.mark` 时立即收到 `read.push` 的 `members` |
| 推送顺序 | 处理一个请求期间推给本连接的帧，在这个请求的 `res` 之后发出 |

### 不模拟的部分

- 通讯录可见性：除停用的人外都算看得到；单聊双方互相看不到时返回 `forbidden` 这条也不模拟。
- 群人数上限（500）用默认值，不读后台设置。撤回时限读后台设置，改了以后推 `msg_settings`。
- `read.push` 的 `members` 不按 2 秒合并，变了就推。
- 部门群的自动建群、加人移人、跟着部门改名由后台模块在调整组织时做，见「管理后台与操作日志」；新建部门时建的部门群没有 `group_created`，部门改名时部门群跟着改名，但不生成 `group_renamed`。
- 存档。
- 聊天记录里，自带应用以外的应用名称显示为“应用”，机器人显示为“机器人”。
- 共同群组按群名的 Unicode 码点排序，不按拼音。

### 待确认

1. 收藏表情、公告附件、文件库的文件能不能被别人引用：接口桩只允许上传人引用；头像和开放平台的文件不能引用。
2. 普通成员移出一个已经不在群里的人：接口桩先查权限，返回 403，而不是 204。
3. 转发的频率怎么计次：同一个 `id` 的重试、字段错误、来源会话不存在的请求不计，其余都计。
4. 群名默认值超过 30 字：接口桩截断到 30 字。
5. 重新入群的人：`read_seq` 取原值和新 `joined_seq` 中较大的一个，置顶、免打扰保留。

## 降级模式

按 [offline.md](offline.md) 响应，代码在 `offline.go`。根 CA（10 年）和设备 CA（5 年）在启动时用 ECDSA P-256 生成，只放在内存里，每次启动都不一样；启动时没有已签发的设备证书。

### 各接口的行为

| 接口 | 接口桩的行为 |
| --- | --- |
| `GET /api/v1/ca/certs`、`/ca`、`/ca/root.crt`、`/ca/root.pem` | 不要求登录，返回真实的根证书和设备 CA 证书。`/ca` 是一个占位页，只有根证书的 SHA-256 指纹和两个下载链接 |
| `POST /api/v1/ca/device-cert` | 只给 Windows 终端用，其他平台返回 403 `p2p_not_allowed`，`details.platform` 为终端类型。证书请求解析失败、公钥不是 P-256、或自签名无效，返回 400 `invalid_csr`。<br>用设备 CA 签发真实证书：CN=<user_id>/<device_id>，SAN 是 `urn:im:user:…`、`urn:im:device:…`，有效期 7 天，`not_before` 提前 5 分钟，`renew_after` 为 24 小时后，序列号是 32 位十六进制。每个终端每小时 10 次，超过返回 429。签发后用 `p2p.peers` 增量推给其他参与的终端 |
| `GET /api/v1/ca/crl`、`ca_crl` | 列表只含没过期（含 3 天宽限）的已吊销证书，只给序列号。每次有新吊销，`crl_number` 加 1，向在线的参与终端推 `ca_crl`，并用 `p2p.peers` 的 `removed` 删掉这个终端 |
| `p2p.peers`、`ca_renew` | Windows 终端都算参与：认证后先推 `ca_crl`，再推全量地址表（不含自己这台，每帧最多 500 个）；这次没有上报能用的 `lan_addrs` 时不出现在别人的地址表里（地址的取舍和真实服务相同）；地址有变化时给其他终端推增量；本机证书 24 小时内到期时推 `ca_renew`（`expiring`）。地址表的范围是所有人的终端，端口默认 47100 |
| `sync.offline` | 按 offline.md 的步骤逐条判断，结果有 `bad_format`、`exists`（缺文件时顺便补上）、`cert_unknown`、`bad_signature`（真的用 ECDSA 验签）、`cert_expired`、`cert_revoked`、`conv_not_found`、`not_member`、`submitter_not_member`、`invalid_content`、`file_mismatch`、`id_conflict`。入库时保留发送端的 HLC，`origin` 记为 `p2p`，按正常流程推送；引用的消息找不到，或者不是签名里 `quote.sender_id` 发的，去掉引用 |

### 不模拟的部分

- 登录模块不通知本模块。在签发证书、取吊销列表、认证、补传之前，接口桩补查一遍：申请证书时的登录已经结束的证书按 `logged_out` 吊销，账号已停用的按 `account_disabled` 吊销。所以被挤下线、改密后被下线也记成 `logged_out`，不是 `kicked`。
- `device_removed`、`device_wiped` 的吊销。
- 保留期（`retention_expired`）不检查；帧级的 `rate_limited`（上一批没处理完就发下一批、补传得太快）不会出现。
- 原始字节串和签名不保存；安全日志、运行监控的计数不做。
- 地址表不按可见性和同群关系限定范围，也不把 5 秒内的变化合并成一帧。
- 设备 CA 不更换，所以不会推 `ca_renew` 的 `ca_rotated`；也没有服务 CA；端口 80 上的其他请求跳转到 HTTPS 不模拟。

### 待确认

1. 单聊对方已停用，补传降级期间发给他的消息：offline.md 步骤 7 没列这一条，接口桩照常入库。
2. 补传时发送者已退群、群开着全员禁言：按发送者当前的角色判断，所以会被拒（`invalid_content`）。
3. 补传消息的 HLC 晚于服务端当前时间换算的 HLC：接口桩改用服务端分配的下一个 HLC；不晚时保留原值。
4. 申请设备证书的频率怎么计次：`csr` 为空的请求不计，返回 `invalid_csr` 的也计。

## 开放平台、群机器人、统一认证、工作台

按 [http/apps.md](http/apps.md)、[open.md](open.md)、[hooks.md](hooks.md)、[sso.md](sso.md)、[http/workbench.md](http/workbench.md) 响应，代码在 `apps.go`、`open.go`、`hooks.go`、`sso.go`、`workbench.go`。

### 示例数据

示例应用（登记人都是王强）：

| id | app_id | 名称 | app_secret | 权限范围 | 可见范围 | 其他 |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | — | AI 助手 | — | 本系统自带 | — | 只在 lookup 里出现，`builtin: true` |
| 2 | — | 公告助手 | — | 本系统自带 | — | 同上 |
| 5 | `sso-test` | 单点登录测试系统 | `sk_stub-sso-test-secret` | `sso:login`（OIDC） | 信息技术部（含下级部门） | 回跳 `https://sso-test.unit.local/oidc/callback`；退出地址 `https://sso-test.unit.local/oidc/backchannel-logout`；首页 `https://sso-test.unit.local/`；有图标 |
| 6 | `cas-test` | CAS 测试客户端 | `sk_stub-cas-test-secret` | `sso:login`（CAS） | 信息技术部 | 回跳 `https://cas-test.unit.local/login/cas`；退出地址 `https://cas-test.unit.local/logout/cas`；首页 `https://cas-test.unit.local/` |
| 7 | `app7c2e91d4b03a` | 巡检脚本 | `sk_stub-inspect-secret` | `msg:send`、`file:upload` | 信息技术部 | 可发消息的群：1101 项目周会；有图标 |
| 8 | `contacts-sync` | 人员信息同步 | `sk_stub-contacts-secret` | `contact:read` | 信息技术部 + 周敏 | — |
| 9 | `old-attendance` | 旧考勤系统 | `sk_stub-disabled-secret` | `msg:send` | 全部人员 | 已停用，换令牌返回 `app_disabled` |

- 应用 7、8、9 的 IP 白名单是 `127.0.0.1`、`::1`、`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`，本机和局域网都能调。
- 新登记的应用分到的 secret 是 `sk_` 加 32 字节随机数（base64url）。

示例群机器人：

| id | 群 | 名称（说明） | 格式 | Webhook 地址 | 签名密钥 | 添加人 |
| --- | --- | --- | --- | --- | --- | --- |
| 12 | 1101 项目周会 | 告警机器人（巡检脚本） | `wecom` | `/hooks/robot/stub-alarm-robot-key-0000000000000000000000` | `SECa1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4` | 王强 |
| 13 | 1024 信息技术部 | 构建通知（CI 构建结果） | `native` | `/hooks/robot/stub-build-robot-key-0000000000000000000000` | 没开签名 | 李娜 |

- 机器人全局设置：开启，所有群可用。
- 调用记录 7001–7006：都在最近 24 小时内，6 条里 2 条未成功。7006 是失败的单点退出通知（CAS 测试客户端，已尝试 5 次），可以“立即重发”。7004 是被拒绝的 `app_disabled`。
- 最近登录 7101–7105：4 次登录（其中 2 次被拒绝：吴刚不在范围、工号 IT9999 密码错误），1 条失败的退出通知。
- 统一认证设置：会话 28800 秒，空闲 7200 秒，单点退出开，从工作台免密打开开。
- 签名密钥：kid 为 `k-<30 天前的日期>-01`，RSA 2048，进程里第一次用到时生成。

### 各接口的行为

| 接口 | 接口桩的行为 |
| --- | --- |
| `GET /api/v1/admin/apps` | 只有系统管理员能调，其他人 `forbidden`（应用、机器人、统一认证的后台接口都一样）。返回第三方应用（不含自带应用），按登记时间倒序。`groups`、可见范围的 `depts`/`users`、`kinds`、`secret_last4`、`icon_url`（`?v=` 版本号）都由服务端算出 |
| `POST /api/v1/admin/apps` | 按 apps.md「校验」逐项检查，出错时 `invalid_request` 带 `details.fields`。同名（不分大小写，含自带应用）返回 `conflict`；自定义 `app_id` 已被使用返回 `app_id_taken`；没传 `app_id` 时生成 `app`+12 位十六进制。返回 201，`app_secret` 只出现这一次 |
| `GET`、`PATCH /api/v1/admin/apps/{id}` | 不存在或是自带应用时 `not_found`。PATCH 只改出现的字段，改后整体重新校验；错误码同登记 |
| `POST /api/v1/admin/apps/{id}/disable`、`enable` | disable：状态改为 disabled，写 `disabled_at`；已签发的令牌保留，调用时返回 `app_disabled`；单点登录和工作台入口随即失效。enable：恢复启用，之前签发的开放接口令牌全部作废 |
| `POST /api/v1/admin/apps/{id}/rotate-secret` | 生成新 secret。旧 secret 24 小时内仍可换令牌、做 OIDC 客户端认证；只保留一个旧 secret |
| `PUT`、`DELETE /api/v1/admin/apps/{id}/icon` | 只接受 `image/png`、`image/jpeg`，超过 256 KB 返回 `payload_too_large`，解码失败返回 `invalid_request`。从中间裁成正方形，缩到 128×128 存成 PNG，版本号加 1。DELETE 返回 204 |
| `GET /api/v1/admin/apps/group-options` | `q` 为 1–32 字，按群名包含匹配（不区分大小写）；`limit` 默认 20、最大 50 |
| `GET /api/v1/admin/apps/calls` | 默认最近 24 小时，最早 90 天前（更早的截断，不报错）。可按 `app_id`、`result` 筛选，按时间倒序，游标分页，带 `total` 和 `failed`。开放接口和单点登录的每次调用都会追加记录 |
| `POST /api/v1/admin/apps/calls/{call_id}/retry` | 只有失败的单点退出通知能重发：改为 `retrying`，`attempts` 加 1，之后停在这个状态。其他记录返回 `conflict`，不存在返回 `not_found` |
| `GET`、`PUT /api/v1/admin/robots/settings` | `scope` 只能是 `all` 或 `depts`；`depts` 时 `dept_ids` 必填且部门要存在，`all` 时 `dept_ids` 存空数组。每次推送、添加、修改都按新设置检查 |
| `GET /api/v1/admin/robots` | 全部未删除的机器人（含 `ip_allowlist`），新添加的在前，不含已解散的群，可按 `conv_id`、`status` 筛选，游标分页；`today_count` 按服务器时区的自然日统计 |
| `POST /api/v1/admin/robots/{robot_id}/disable`、`enable` | disable 停用并标 `disabled_by_admin`；enable 恢复并清掉这个标记；群已解散时 `not_found` |
| `GET /api/v1/admin/sso` | issuer、发现地址、CAS 地址都按请求的 Host 拼。返回设置、当前密钥和保留期内的旧密钥、今日登录和被拒数，以及开了 `sso:login` 的应用，新登记的在前 |
| `PUT /api/v1/admin/sso/settings` | 有效期只能取 14400/28800/43200，空闲超时只能取 1800/3600/7200/14400，空闲超时不能大于有效期，两个开关没给或者为 null 时 `invalid_request`。关闭免密打开时，已签发未使用的登录码一并作废 |
| `POST /api/v1/admin/sso/keys/rotate` | 生成新的 RSA 2048 密钥，kid 为 `k-<今天>-<当天序号>`。旧密钥在 JWKS 里留 24 小时，只保留一个旧密钥 |
| `GET /api/v1/admin/sso/logins` | 规则同调用记录；带 `total` 和 `rejected` |
| `GET /api/v1/convs/{conv_id}/robots` | 群成员能看；只有群主和群管理员看得到 `ip_allowlist`。带 `can_manage`、`blocked_reason`、`max_robots`（10）。不是群成员返回 `not_member`，不是群聊或群已解散返回 `not_found` |
| `POST /api/v1/convs/{conv_id}/robots` | 只有群主和群管理员能加。检查顺序：字段 → 全局开关与部门 → 上限 10 个（`robot_limit_reached`）。返回 201，带 Webhook 地址；开了签名时还带 `SEC`+64 位十六进制的签名密钥 |
| `PATCH …/robots/{robot_id}` | 只改出现的字段。签名从关改成开时生成新密钥，在 `credentials.sign_secret` 返回；关掉签名时作废旧密钥 |
| `POST …/robots/{robot_id}/disable`、`enable`、`reset-key`、`reset-sign-secret`，`DELETE …/robots/{robot_id}` | 群主或群管理员操作；系统管理员停用的，enable 返回 `robot_disabled_by_admin`。reset-key 旧地址立即失效；没开签名时 reset-sign-secret 返回 `invalid_request`。DELETE 返回 204，地址失效，lookup 里状态为 `deleted` |
| `GET /api/v1/apps/lookup` | `app_ids`、`robot_ids` 为重复参数，各最多 100 个，都不传返回 `invalid_request`。第三方应用的 `can_do` 按权限范围生成，`cannot_do` 是固定两句；自带应用的两项为空数组。机器人只返回本人当前所在群里的 |
| `GET /api/v1/apps/{id}/icon` | 不需要登录。返回 PNG，带 `Cache-Control: public, max-age=86400`；没有图标或是自带应用时 `not_found` |
| `POST /open/v1/auth/token` | 每次签发新的 `oat_` 令牌（2 小时）；本应用之前的令牌最多再用 5 分钟。检查顺序：凭证 → 停用 → IP 白名单 → 至少一项服务端权限 → 每秒 50 次 |
| `POST /open/v1/messages` | 失败统一为平铺的 `{code, msg, request_id}`，每个响应都带 `X-Request-Id`；JSON 请求体最大 64 KB。`request_id` 24 小时内幂等：重复请求返回 200 和 `duplicate: true`。<br>发给个人时，消息进这个人和这个应用的应用会话（第一次时新建）。发给群时群必须在 `group_ids` 里，否则 `receiver_not_allowed`；同一接收方每分钟最多 20 条（`receiver_rate_limited` 带 `Retry-After`）。<br>消息以 `sender_kind: app` 写进会话并推 `msg.push`。引用的文件必须是本应用上传的，否则 `not_found`；每条消息各建一条文件记录，消息里的 `file.id` 与 `file_id` 不同 |
| `POST /open/v1/messages/{message_id}/recall` | 只能撤回本应用发的消息，撤回时限内有效（默认 2 分钟），超时 `recall_expired`。消息标记为 `recalled{by_kind: app}`、内容清空，同时追加撤回的系统事件（`actor_kind: app`）并推 `msg.push`；重复撤回返回同样的结果 |
| `PUT /open/v1/cards/{message_id}`、`card_updated` | 不限时间，整体替换卡片内容。不是卡片返回 `invalid_request`，已撤回返回 `message_recalled`。成功后给会话全部成员的在线终端推 `card_updated` |
| `GET /open/v1/contacts/departments`、`users`、`users/{user_id}`，`POST /open/v1/contacts/users/resolve` | 只返回可见范围内、启用状态的部门和人员；`dept_id` 不在范围内、人员不存在、已停用或不在范围内都返回 `not_found`；支持 `recursive` 和游标分页。resolve 支持工号、手机号（去掉空格、`-`、开头的 `+86`）和邮箱（按后台录入的，不分大小写），不在范围内的为 null |
| `POST /open/v1/files` | multipart 的 `file` 字段，可用 `name` 覆盖文件名，最大 100 MB（`file_too_large`），文件为空、文件名不符合规则（[http/files.md](http/files.md)）时 `invalid_request`。按 `purpose: open` 存进文件表，返回 201 |
| `POST /hooks/robot/{key}` | 检查顺序：地址（群已解散也算不存在）→ 停用 → 全局开关与部门 → IP → 签名（钉钉算法，5 分钟窗口）→ 每分钟 20 条 → 请求体。分三种格式解析：格式对不上返回 `robot_format_mismatch`，不支持的类型返回 `robot_msgtype_unsupported`。@ 按手机号和工号找群里启用状态的成员，最多 20 人，`@all` 和 `isAtAll` 忽略。消息以 `sender_kind: robot` 写进群并推 `msg.push`。响应 `{errcode, errmsg, code?, message_id?}`，`errcode` 等于 HTTP 状态；429 带 `Retry-After`。其他方法返回 405 |
| `GET /.well-known/openid-configuration`、`/oauth2/jwks` | issuer 等于请求的 `scheme://Host`；JWKS 是当前密钥加上保留期内的旧密钥，带 `Cache-Control: max-age=300` |
| `GET`、`POST /oauth2/authorize` | 按 sso.md 的「处理结果」表实现：`client_id`、`redirect_uri` 不对时跳 `/login?sso_error=…`；其他参数错误跳回 `redirect_uri?error=…&state=…`；支持 `prompt`（none/login）、`max_age`、`login_hint`、PKCE（只支持 S256）；参数的长度、`code_challenge` 的长度照文档检查，带 `request`、`request_uri` 时报不支持。有会话且在范围内时直接签发 5 分钟的授权码；否则暂存登录请求（10 分钟），跳 `/login?sso_req=sr_…` |
| `POST /oauth2/token` | 和发现文档、JWKS、userinfo 一样，给“没有后端”的应用登记的来源返回跨源响应头，也响应预检。支持 `client_secret_basic`、`client_secret_post`，`oidc_public_client` 为 true 时用 none。授权码只能用一次，第二次使用返回 `invalid_grant`，并吊销第一次换出的令牌；签发它的会话已经结束，或者申请时没带 `code_challenge` 却带了 `code_verifier` 的，也是 `invalid_grant`。用 Basic 认证失败时带 `WWW-Authenticate: Basic`。返回 `sat_` 访问令牌（10 分钟）和 RS256 真签名的 id_token（含 `at_hash`、`sid`、`auth_time`），带 `Cache-Control: no-store` |
| `GET`、`POST /oauth2/userinfo` | 按 scope 给声明，只有 openid 时只给 `sub`。令牌无效、应用或用户已停用时返回 401，带 `WWW-Authenticate: Bearer error="invalid_token"` |
| `GET /cas/login`、`/cas/serviceValidate`、`/cas/p3/serviceValidate` | `service` 去掉查询参数后与回跳地址比较，几个应用登记了同一个地址时用其中能用 CAS 登录的，超过 4096 字节按没有登记处理；支持 `renew`、`gateway`；票据 `ST-…` 5 分钟有效，只能校验一次，签发它的会话结束后作废。校验返回 XML，`format=JSON` 时返回 JSON，HTTP 200；应用停用或来源 IP 不在白名单返回 `INVALID_SERVICE`。p3 另返回 user_id、name、employee_no、dept 等属性 |
| `GET /cas/logout` | 结束浏览器的会话，开着单点退出时给登录过的系统各记一条“发送成功”的退出通知。清除 Cookie；`service` 在回跳白名单里就跳过去，退出记录里写上是哪个系统，否则跳 `/login` |
| `GET /api/v1/sso/requests/{req_id}` | 返回 `login_required`；浏览器的会话账号不在范围内时返回 `access_denied` 并带 `user`。过期、不存在，或者暂存以后回跳地址已从应用的登记里去掉时 `sso_request_not_found` |
| `POST /api/v1/sso/login` | 登录请求找不到的情况同上一行。密码校验、失败计数和锁定与聊天登录共用。拒绝情况：注册申请审核中、被退回，账号停用，须先改密码，不在范围（`sso_access_denied`，`details.app_name`），应用已停用。成功时建立会话并下发 `im_sso`；浏览器已有同一账号的会话就沿用，另一个账号的先单点退出。返回 `redirect_url` |
| `GET /sso/workbench` | 按 sso.md 的六步实现：应用无效时跳 `/login?sso_error=app_unavailable`；开关关闭，或登录码无效、过期、`app_id` 不符、IP 不符时，不建会话直接跳 `home_url`。通过后建立会话再跳 `home_url`；带 `Referrer-Policy: no-referrer` |
| `GET /api/v1/workbench/apps` | 先是公告、文件库、AI 助手三项自带功能，再按登记先后列出当前用户有权登录、有首页地址的启用 SSO 应用；带 `passwordless_enabled` |
| `POST /api/v1/workbench/apps/{app_id}/login-code` | 检查顺序：开关（`feature_disabled`）→ 每人每分钟 10 次（`rate_limited`）→ 应用和范围（`not_found`）。返回 `wl_` 登录码（60 秒，绑定用户、应用、设备和来源 IP）；`open_url` 为 `<scheme://Host>/sso/workbench?code=…&app_id=…` |

### 不模拟的部分

- 单点退出通知不真的发出：不连接 `logout_url`，不生成 logout_token 或 SAML LogoutRequest，按发送成功记一条记录，协议写应用现在的。“立即重发”只改记录状态。
- secret、签名密钥以明文存在内存，不用主密钥加密；签名密钥不持久化，重启后 kid 和公钥都会变。
- issuer、Webhook 地址、`open_url` 按请求的 Host 拼；没有 TLS 时是 `http://`。
- 频率限制只在内存里计数；凭证不对、令牌无效的开放接口请求不计入每秒 50 次；因应用停用、来源 IP 不对、缺权限被拒绝的开放接口请求，和没通过检查的群机器人推送，不像真实服务那样另计每秒 50 次，一直返回原来的错误码。统一登录页没有单独的频率限制，只有共用的密码锁定；登录 IP 段限制不检查。
- 管理员的文件类型和单文件上限不检查；撤回时限和后台设置一致；`purpose: open` 文件的过期清理不做。
- “人员隐藏”可见性规则不检查。
- 浏览器端登录聊天不建立 `im_sso` 会话；退出聊天、终端被下线、改密、停用账号都不结束单点登录会话。只有统一登录页和 `/sso/workbench` 会建立会话。
- `/oauth2/authorize` 不认 `id_token_hint`，所以不会因为换了别人登录而跳回 `login_required`；没有打开授权入口的频率限制。
- 工作台公告的角标（`badge`）不给；AI 助手的 `available` 总是 true。
- lookup 只按“当前是群成员”返回机器人，不记录“曾经在群里”。

### 待确认

1. 没有 `sso:login` 却传了非空的 `sso_protocol`：接口桩返回 `invalid_request`（`fields.sso_protocol` 为 `not_allowed`）。
2. 修改机器人在全局关闭或部门不允许时是否也拒绝：文档写“错误同添加”，接口桩返回 `feature_disabled` 或 `robot_dept_not_allowed`；停用、启用、重置、删除不检查。
3. 机器人 Webhook 每分钟 20 条怎么计数：接口桩只对通过签名检查的请求计数，之后请求体不合法的也计入。
4. `/sso/workbench` 的登录码无效、过期或 IP 不符时是否写“最近登录”：接口桩不写（结果取值里没有对应项）；用户已停用、不在范围时分别记 `account_disabled`、`out_of_scope`。
5. 换取登录码的检查顺序：接口桩是开关 → 频率（失败的请求也计数）→ 应用与范围。
6. `/oauth2/token` 第一次用授权码时，即使随后 PKCE 校验失败或 `redirect_uri` 不符，授权码也已作废。
7. CAS 的 `service` 正好是某个 OIDC 应用的回跳地址、又没有能用 CAS 登录的应用登记它时：接口桩跳 `app_unavailable` 页，而不是 `invalid_redirect_uri`。
8. 系统管理员不是某群成员时调这个群的机器人接口：接口桩返回 `not_member`，后台用 `/api/v1/admin/robots`。
9. 调用记录和最近登录只传了 `to` 时，“最近 24 小时”按 `to` 往前算。

## 文件、收藏表情、文件库

按 [http/files.md](http/files.md)、[http/stickers.md](http/stickers.md)、[http/spaces.md](http/spaces.md) 响应，代码在 `files.go`、`stickers.go`、`spaces.go`。

### 示例数据

上传策略（模块里的默认值，后台“消息与文件设置”不联动）：

| 项 | 值 |
| --- | --- |
| 单文件上限 | 4294967296（4 GB）；收藏表情 1 MB |
| 类型规则 | `blacklist`，`extensions` 为 `[]`；表情只收 gif、png、jpg、jpeg、webp，宽、高不超过 2048；GIF 第一帧比画布大的接口桩看不出来 |
| 分块 | 8388608 字节（8 MB），并发 3 |
| 上传会话 | 7 天过期 |
| 下载票据 | 一次性，5 分钟 |

收藏表情：王强有 1 个，501 → 文件 5300“收到.gif”（120×120）。其他人为空。

空间：

| 空间 ID | 名称 | 成员和权限 |
| --- | --- | --- |
| 1 | 本单位空间 | 全部在职人员 readwrite |
| 3 | 信息技术部空间 | 李娜 admin（部门管理员）；吴昊 readonly；信息技术部、运维组、网络与安全组的其他在职人员 readwrite |
| 4 | 综合办公室空间 | 李娜、周敏 readwrite |
| 7 | 保卫处空间 | 吴刚 readwrite |
| 32 | 运维组空间 | 李娜 admin；张伟 readwrite |
| 33 | 网络与安全组空间 | 李娜 admin；吴昊 readwrite |
| 12 | 项目周会群空间（会话 1101） | 王强 admin（群主）；李娜、张伟 readwrite |
| 40 | 王强的个人空间 | 王强 |
| 52 | 李娜的个人空间 | 李娜 |
| 66 | 陈静的个人空间 | 主人已停用（owner_disabled），没有人能访问，供系统管理员测试删除 |

其他人的个人空间在第一次调 `GET /api/v1/spaces` 时建立，ID = 用户 ID + 31（如张伟 48）。部门空间 ID = 部门 ID，新部门在第一次访问时补建。

目录和文件（括号里是文件 ID；.docx、.xlsx 的内容是占位文本，预览返回固定的一页 PDF）：

| 空间 | 内容 |
| --- | --- |
| 3 | 880 目录“技术方案”→ 901 V1 技术设计.docx（3 个版本：v1 6004“技术设计初稿.docx”李娜、v2 6003 张伟、v3 6001 张伟，当前）、881 目录“2026”→ 906 机房巡检表.xlsx（6005）；884 目录“规章制度”（空）；902 产品需求文档.docx（6002）；905 网络拓扑.pdf（6010）；回收站：907 旧版拓扑.png（6011，李娜 2 天前删除） |
| 12 | 950 目录“会议纪要”→ 951 第 1 次周会纪要.txt（6020）；953 现场照片.png（6021，800×600） |
| 40 | 1201 目录“我的文档”→ 1202 工作笔记.md（6030）；1204 截图 1215.png（6031）；1205 目录“交接资料”（共享给张伟，view）→ 1206 交接清单.txt（6032） |
| 52 | 1203 目录“试点资料”（共享给王强，edit）→ 1207 试点名单.xlsx（6040）、1208 目录“反馈” |
| 66 | 1209 离职交接.docx（6041） |

其他模块示例数据里放进空间的文件（purpose 为 space、ID ≤ 100000，如 AI 知识库的 5601～5611）出现在对应空间的根目录，目录项 ID 等于文件 ID。

### 各接口的行为

文件访问权限：
- 聊天文件：还没出现在消息里的只有上传人能访问；出现后，在会话中的成员能访问，且消息在他的可见范围内（入群以后）。合并转发的聊天记录里各条目的文件也算出现在这条聊天记录消息里。退群、被移出后不能访问；群解散后，解散时的成员仍能访问解散前消息里的文件。示例聊天文件当作在第 1 条消息里。所在消息已撤回时，原本能访问的人得到 410 file_gone（reason recalled）。
- 文件库文件：按空间权限和共享判断，含历史版本；还没登记到目录的只有上传人；在回收站里（含上级目录在回收站）的谁都不能访问。
- 公告附件：没存进草稿、也没随公告发布的只有上传人能访问；之后按公告模块的规则（见「公告与搜索」）。
- 表情文件：只有收藏它的人能访问。
- 头像、开放接口的文件：一律 404。

| 接口 | 接口桩的行为 |
| --- | --- |
| `GET /api/v1/files/policy` | 返回上面的默认值 |
| `POST /api/v1/files/uploads` | 依次校验 name（1～255 字，不含 `/ \ : * ? " < > \|`、控制字符和改变文字方向的字符）、size ≥ 1、sha256（64 位小写十六进制）、purpose（只收 chat、space、notice、sticker，其他返回 invalid_request）及各用途的必填项。再查大小（413 file_too_large）、类型（400 file_type_not_allowed，details 有 ext、type_rule）和目标：chat 时会话不存在 404、不是成员 403 not_member；space 时目录不存在 404、只读 403 space_readonly、容量不足 409 space_quota_exceeded；notice 只允许系统管理员和部门管理员，否则 403 forbidden。同一人、同一内容、同一用途和目标的未完成会话直接取回（200，文件名改为本次的）。已有相同 sha256 和大小的文件时进入 `challenge`，否则 `uploading`，201 |
| `GET /api/v1/files/uploads/{upload_id}` | 返回会话，`received` 是 Base64 位图（高位在前）。别人的或不存在 404，过期 410 file_upload_expired |
| `POST /api/v1/files/uploads/{upload_id}/proof` | 真实校验 SHA-256(nonce ‖ 内容[offset, offset+length))。答对后按当前策略和目标再查一次，建文件记录并 completed。答错 400 file_upload_proof_failed，转为 uploading。不在 challenge 状态 409 conflict（details.status） |
| `PUT /api/v1/files/uploads/{upload_id}/chunks/{index}` | 请求体是二进制。校验 index 范围、`X-Chunk-SHA256`、长度（超过分块大小 413 payload_too_large；长度不对 400，fields.body 为 wrong_length）、哈希（400 chunk_hash_mismatch）。已收到的块不覆盖。在 challenge 状态上传分块会取消挑战。会话已完成 409 conflict |
| `POST /api/v1/files/uploads/{upload_id}/complete` | 缺块 409 file_upload_incomplete（details.missing_count）。整文件 SHA-256 不符 422 file_hash_mismatch，并删除会话。按当前策略和目标再查一次后建文件记录。重复调用返回同一结果 |
| `DELETE /api/v1/files/uploads/{upload_id}` | 204；不存在或别人的会话也 204；已完成 409 conflict |
| `GET /api/v1/files/{file_id}` | 按访问权限返回文件信息；preview 当场按扩展名和大小计算 |
| `GET /api/v1/files/{file_id}/download` | 带 `ticket` 时按票据判断（无效、过期、不是这个文件、已用过都返回 403 download_ticket_invalid），否则要 Bearer（需改密 403 password_change_required）。支持单段 Range：206；超出范围 416，带 `Content-Range: bytes */size`；If-Range 不符时返回整个文件；多段 Range 忽略。响应头有 Content-Disposition（ASCII 回退 + filename*）、nosniff、no-store、ETag `"sha256"` |
| `POST /api/v1/files/{file_id}/download-ticket` | 有权访问才签发，返回 `dt_` 开头的票据和相对 URL；签发时的那次登录结束后票据作废 |
| `GET /api/v1/files/{file_id}/thumbnail` | 缩放到最长边 400、白底 JPEG，小图不放大。webp、bmp 直接返回原图。不是图片 409 preview_unavailable（type_unsupported）；解码失败 409（convert_failed） |
| `GET /api/v1/files/{file_id}/preview` | 图片、PDF、文本、Office 一律 ready，不排队。Office 超过 100 MB 为 unsupported（too_large）。压缩包、音视频等为 unsupported（type_unsupported）。文本超过 1 MB 标 truncated |
| `GET /api/v1/files/{file_id}/preview/content` | Office 返回固定的一页 PDF。PDF、图片返回原文件。文本返回前 1 MB（按 UTF-8 在整字处截断，`text/plain; charset=utf-8`）。不可预览 409 preview_unavailable |
| `GET /api/v1/stickers` | 本人的列表，按本人排好的顺序 |
| `POST /api/v1/stickers` | file_id 必填。看不到的文件 404；不是图片 400（fields.file_id 为 not_image）；超过 1 MB 413 file_too_large；内容相同的已在列表里时 200 返回已有的；满 300 个 409 sticker_full。本人上传的 sticker 文件直接用，其他图片为本人新建一条 sticker 文件记录。新表情排在最前，推 stickers_changed，201 |
| `PUT /api/v1/stickers/order` | ids 必须恰好是当前全部，否则 400 invalid_request（fields.ids 为 required 或 mismatch，details.expected 是当前顺序）。成功 204 并推送 |
| `DELETE /api/v1/stickers/{sticker_id}` | 自己的：删除并推送，204；已经删除的再删也 204。别人的或不存在 404 |
| `GET /api/v1/spaces` | 个人空间在最前（没有就当场建），然后部门空间、群空间，各组按名称的拼音排序。支持 kind、dept_id、conv_id 筛选（部门群返回部门空间）。kind 不对 400 |
| `POST /api/v1/spaces` | conv_id 必填。不是成员或会话不存在 403 not_member；不是群聊 400（not_group）；部门群 409 conflict（details.space_id 是部门空间）；已开过 409 conflict（space_id）；不是群主 403 forbidden。成功 201，推 space_updated 给群成员 |
| `GET /api/v1/spaces/recent` | 能访问的文件（含共享文件夹里的，不含回收站里的）按修改时间倒序。limit 默认 10，范围 1～50，超出 400 |
| `GET /api/v1/spaces/shared-with-me` | 按共享时间倒序。主人已停用的空间和回收站里的文件夹不列 |
| `GET /api/v1/spaces/quotas` | 只有系统管理员，否则 403。全部空间（没有 my_perm），按已用比例从高到低。支持 kind、state、keyword 筛选并分页 |
| `GET /api/v1/spaces/{space_id}` | 有空间权限才能看；只被共享了文件夹的人、无权限的人、不是 active 的空间（原群主除外）都是 404 |
| `DELETE /api/v1/spaces/{space_id}` | 只有系统管理员。active 的空间 409 conflict（details.state）。删除全部目录项和文件记录，推 space_updated 给原群主，204 |
| `PUT /api/v1/spaces/{space_id}/quota` | 只有系统管理员。quota_bytes 必填且 ≥ 0，可以小于已用。推 space_updated 给成员 |
| `GET /api/v1/spaces/{space_id}/entries` | 目录在前，各自按 sort、order 排序（默认按修改时间倒序，按名称默认升序；名称按拼音，次序和真实实现一样），分页。path 到当前目录；被共享的人从共享文件夹开始，进不了根目录（404）。附 dir_count、file_count、my_perm |
| `GET /api/v1/spaces/{space_id}/entries/{entry_id}` | path 到上级目录，附 my_perm 和 link（按请求的 Host 生成 http 或 https 地址）。share_count 只给主人看 |
| `PATCH /api/v1/spaces/{space_id}/entries/{entry_id}` | 名称规则：1～128 字，不能是 . 或 ..。同目录同名（不区分大小写）409 space_name_exists，带 suggested_name。只读 403 space_readonly；被共享的人改共享文件夹本身 403 forbidden。同步改当前版本文件记录的名称 |
| `DELETE /api/v1/spaces/{space_id}/entries/{entry_id}` | 移进回收站，记下原路径。共享一并删除，失去共享的人收到 space_updated。权限规则同改名，204 |
| `POST /api/v1/spaces/{space_id}/entries/{entry_id}/move` | 移到自己或下级 400（inside_self）；超过 20 层 400（too_deep）；目标同名 409；目标在别的空间 404；已在目标目录时 200 不变 |
| `GET /api/v1/spaces/{space_id}/entries/{entry_id}/versions` | 新的在前，标出 current。目录 400（not_file） |
| `POST /api/v1/spaces/{space_id}/entries/{entry_id}/versions/{version}/restore` | 用同一份内容新建一个版本：名称用目录项当前的名称，restored_from 记原版本号，占用容量（不够时 409 带 need_bytes）。已是当前版本 409 conflict；版本不存在 404；只读 403 |
| `GET /api/v1/spaces/{space_id}/entries/{entry_id}/shares` | 只有个人空间的主人能看，否则 404。文件 400（not_dir）。按共享时间先后 |
| `PUT /api/v1/spaces/{space_id}/entries/{entry_id}/shares` | 整体替换，`items: []` 取消全部共享。最多 100 项；perm 只能是 view 或 edit；自己、停用、不存在的人或重复项 400（details.user_ids）；不是个人空间 400（not_personal）。改权限不改共享时间。新增、取消、改了权限的人收到 space_updated |
| `POST /api/v1/spaces/{space_id}/dirs` | 名称规则同上，最多 20 层，只读 403，同名 409。201，推 space_entries_changed |
| `POST /api/v1/spaces/{space_id}/files` | 本人上传到本空间、还没登记的文件直接登记；能下载的聊天文件或其他空间的文件复制一条记录（表情、公告附件 404）。容量不足 409（带 need_bytes）。同名文件成为新版本（200）；同名目录 409；否则新建（201）。最多保留 20 个版本，超出时删除最早版本的文件记录 |
| `GET /api/v1/spaces/{space_id}/trash` | 只读成员 403 space_readonly，被共享的人和无权限的人 404。按删除时间倒序，purge_at = 删除时间 + 30 天 |
| `DELETE /api/v1/spaces/{space_id}/trash` | 只有空间管理员，否则 403。返回 purged_count、freed_bytes |
| `POST /api/v1/spaces/{space_id}/trash/{entry_id}/restore` | 请求体可为空，可带 name 改名。原目录不在了或也在回收站里时恢复到根目录。同名 409 |
| `DELETE /api/v1/spaces/{space_id}/trash/{entry_id}` | 只有空间管理员，否则 403。删除下级和全部版本的文件记录，204 |
| `GET /api/v1/spaces/{space_id}/members` | 只有空间管理员，否则 403；个人空间 400。顺序是 admin、readonly、readwrite，再按拼音。keyword 匹配姓名、拼音、首字母、工号；perm 可筛选 |
| `PATCH /api/v1/spaces/{space_id}/members/{user_id}` | perm 只能是 readonly 或 readwrite。不能改空间管理员（403）；不是成员 404。改完推 space_updated 给本人 |
| event.push | stickers_changed 推给本人；space_entries_changed 推给能访问相关目录的人（含被共享的人），不合并；space_updated 推给相关的人 |

### 不模拟的部分

- 加密存储、病毒扫描；文件内容只存在内存里，4 GB 上限只校验声明的大小。
- 真实的 Office 转换（返回固定的一页 PDF）、转换和缩略图排队（直接 ready）、webp 和 bmp 缩略图（返回原图）、GB18030 等非 UTF-8 文本的识别（无效字节换成 U+FFFD）。
- 文件保留期到期（file_gone 的 expired）、未引用文件清理、过期上传会话清理（只在访问时报 410）。
- 回收站 30 天后自动彻底删除（purge_at 只是算出来的时间）。
- 同一空间 2 秒内的变化合并推送：桩每次变化都立即推一条。
- AI 知识库状态 kb_status：不返回。
- 共享对象的通讯录可见性：在职的人都算看得到。
- 限流、操作日志。
- 后台“消息与文件设置”（单文件上限、类型规则、各类空间默认容量、回收站保留天数）不联动。
- 分块请求体在全局锁里读取，多人同时上传大文件时会串行。

### 待确认

1. 示例聊天文件没有对应的消息：当作在第 1 条消息里，当前成员都能访问。
2. 一个聊天文件被多条消息引用：只认第一条（入群位置和撤回都按它判断）。
3. 秒传：任何已有文件都算“已有相同内容”（含别人的私有文件、头像、表情）。因为要先证明持有内容，桩不限定范围。
4. 上传会话取回：要求同一人、同一 sha256、大小、用途和目标；文件名不同也取回，并改为本次的文件名。
5. 部门空间的管理员只认部门管理员角色（含上级部门的）。部门负责人（如赵磊）不算；系统管理员在空间里没有额外权限。
6. 已开群空间时，非群主再开返回 409 conflict（不是 403），让成员知道已经开过。
7. 被共享的人对共享文件夹本身改名、移动、删除时返回 403 forbidden。
8. 嵌套共享取较大的权限；“共享给我”里每个被直接共享的文件夹各占一条。
9. 删除共享过的文件夹时共享一并删除，从回收站恢复后不恢复。
10. 下载票据在下载时按签发人当时的权限判断。
11. 其他模块 seed 里的空间文件登记到根目录，同名时改名，会改那条文件记录的名称。

## 管理后台与操作日志

接口按 [http/admin.md](http/admin.md)、[http/audit.md](http/audit.md) 响应。后台接口要求系统管理员；部门管理员只能调文档允许的接口，而且只在管理范围内（所管部门及全部下级）。普通用户一律返回 403 `forbidden`，同时写一条 `admin.denied` 或 `audit.denied`（同一人同一路径 1 分钟内只写一条）。人员和部门直接改公共示例数据，其他模块的接口随之看到变化。代码在 `admin*.go`、`audit.go`。

### 示例数据

| 数据 | 内容 |
| --- | --- |
| 人员的后台资料 | 王强：导入，wangqiang@corp.local，入职 2015-07-01，1 小时前登录。李娜：导入，lina@corp.local，2012-03-01，2 小时前。赵磊：导入，2008-09-01，1 天前。张伟：导入，zhangwei@corp.local，2016-09-01，3 小时前。吴昊：自助注册，5 天前。刘洋：后台新建，入职 2026-12-14，从未登录（待激活）。陈静：导入，2019-04-01，已禁用，原因“离职”，10 天前禁用。周敏：导入，2010-05-01，1 天前。吴刚：后台新建，7 天前。接口桩里登录过的终端会刷新最近登录时间 |
| 部门编号 | 本单位 D-01、综合办公室 D-0101、信息技术部 D-0102、保卫处 D-0103、运维组 D-010201、网络与安全组 D-010202 |
| 注册申请 | 与「账号与组织」的示例注册申请是同一份（姓名、部门、手机号、提交时间、来源 IP 都取那里的）。7000 IT0019 吴昊：网络与安全组，约 30 天前由李娜通过，账号 19。7001 IT0040 吴涛：信息技术部，约 25 小时前由王强退回。7002 IT0041 孙悦：网络与安全组，1 小时前提交，待审核。7003 BW0052 孙丽：保卫处，保安员，4 小时前提交，待审核，不在李娜的管理范围内 |
| 可见性规则 | 501：人员隐藏，隐藏赵磊，信息技术部（含下级）和周敏能看到，已启用 |
| 资料字段可见范围 | 手机号、分机、办公室都是全员可见；单独设置：赵磊、李娜的手机号不公开（与公共示例的 hidden 一致） |
| 系统设置 | 登录与密码设置、消息与文件设置都是文档里的默认值 |
| 操作日志 | 11 条，ID 1–11，从旧到新：①约 30 天前李娜通过注册申请 7000；②10 天前王强禁用陈静；③9 天前系统清理单点登录会话 37 个；④7 天前吴昊（IT0019）登录失败；⑤约 25 小时前王强退回注册申请 7001；⑥1 天前王强修改消息设置；⑦20 小时前王强强制下线张伟的浏览器终端；⑧6 小时前系统每日校验哈希链：完整；⑨3 小时前王强在浏览器登录；⑩2 小时前王强查看张伟；⑪1 小时前张伟下载文件 5201。另有一条每日校验记录 9001（定时触发，范围 1–7，结果完整）和一个锚点（日志 7） |
| 终端、导入记录 | 没有预置：终端来自接口桩里的登录，导入记录来自上传 |

### 各接口的行为

测试可调的参数：`adminDB().importDelay`（确认导入后模拟的写入耗时，默认 1 秒）、`auditDB().verifyDelay`（手动校验的耗时，默认 1 秒）。

| 接口 | 接口桩的行为 |
| --- | --- |
| GET /admin/users | 筛选、页码分页；部门管理员只看到至少有一个所属部门在管理范围内的人；第一页写 `admin.user.query` |
| GET /admin/users/{user_id} | 人员对象；管理范围外返回 404；写 `admin.user.view` |
| POST /admin/users | 校验；部门管理员把人建在范围外返回 403（`fields: ["depts"]`）；工号已有账号或待审核申请返回 `username_taken`；手机号或邮箱重复返回 409 `conflict`（带 `field`，看得到对方时再带 `user_id`）。生成 12 位初始密码（只在这次响应里给）；加入部门群；推 `org_changed` |
| PATCH /admin/users/{user_id} | 只改给出的字段；部门管理员越权时返回 403，`fields` 列出越权的字段；内置管理员改工号或部门返回 `builtin_account`；调出某部门时撤销该部门的管理员角色，部门群成员同步调整 |
| POST /admin/users/{user_id}/disable | 依次检查：权限 → 内置 → 已禁用（409）→ 最后一名系统管理员 → 本人。通过后吊销全部终端（在线的推 `kicked`，原因 `account_disabled`，再断开），之后登录返回 `account_disabled`；按会话模块的规则转让群主（生成 `owner_transferred`）；撤销角色；移出部门群（生成 `member_removed`） |
| POST /admin/users/{user_id}/enable | 恢复并重新加入部门群；不是禁用状态返回 409 |
| POST /admin/users/{user_id}/reset-password | 生成新密码，清除输错计数，下线全部终端（`kicked` 原因 `admin`）；已禁用返回 409；内置管理员返回 `builtin_account`；部门管理员重置还管理范围外部门的人返回 `forbidden` |
| POST /admin/users/{user_id}/unlock | 解除锁定，204；本来没锁定时不写日志 |
| POST /admin/users/batch | 逐人执行，结果放在 `items[].ok`/`err`；`move_dept` 时部门不在范围内，整个请求返回 403 |
| POST /admin/users/export | 真的 xlsx（文件名“人员-YYYYMMDD.xlsx”）；超过 5000 人返回 400 |
| GET /admin/locked-users | 根据登录接口的输错计数生成列表 |
| GET /admin/user-search | 关键词最多 100 字。按姓名、拼音、首字母、工号、部门名匹配，按相关度排序，默认 20 条，最多 50 条 |
| GET /admin/roles | 系统管理员在前，部门管理员在后 |
| PUT /admin/users/{user_id}/roles | 整体替换；校验 `invalid_role`、`dept_required`、`dept_not_found`、`not_direct_member`、`account_disabled`；撤销系统管理员角色时依次检查内置、最后一名、本人；部门群里的群管理员身份随之调整 |
| GET /admin/depts | 平铺返回；部门管理员拿到范围内的部门，所管部门的上级只给 id、parent_id、name、sort |
| POST /admin/depts | 同一上级下重名，或编号重复，返回 409（带 `field`）；排在同级最后；自动建一个空的部门群 |
| PATCH /admin/depts/{dept_id} | 改名时部门群随之改名；移动时排到新上级的最后，并重算各级部门群成员；移到自己或下级下面返回 `cycle` |
| POST /admin/depts/sort | 列表必须正好是全部直属部门，否则返回 400 并带 `expected` |
| DELETE /admin/depts/{dept_id} | 人员、下级部门、待审核申请、可见性规则任一不为 0 时返回 `dept_not_empty`；根部门返回 400 |
| PUT /admin/depts/{dept_id}/admins | 只能设直属、账号正常的成员；同步更新角色和部门群的群管理员 |
| GET /admin/import/template | 真的 xlsx，有“人员”“部门”两张表 |
| POST /admin/import | 扩展名不是 .xlsx、文件头不是 zip、超过 10 MB 时返回 `import_bad_file`；不解析文件内容，用一份固定的 18 行模拟名单按当前数据校验：16 行可导入，第 9 行工号 IT0012 已存在（错误），第 16 行部门“后勤处”不存在（需确认） |
| GET /admin/import/{import_id} | 导入对象；30 分钟没确认变为 `expired` |
| GET /admin/import/{import_id}/issues | 问题行的 xlsx，末尾加“问题”“处理”两列 |
| POST /admin/import/{import_id}/confirm | 返回 202 `importing`，`importDelay` 后建出 16 个账号（来源“导入”、待激活、首次登录须改密）；上传以后才被占用了工号的行跳过，列在 `result.late_issues`。已确认或已过期返回 410 `import_expired`；另一次导入正在写入返回 409 `conflict` |
| GET /admin/import/{import_id}/passwords | 完成后 30 分钟内只能下载一次，之后返回 410 `passwords_unavailable` |
| GET /admin/registrations | 待审核的在前（按提交时间从早到晚），已处理的在后（只列最近 `days` 天，默认 30）；部门管理员只看到申请部门在范围内的 |
| POST /admin/registrations/{reg_id}/approve | 开通账号（密码是申请时设置的，示例申请都是 `Test1234`；来源“自助注册”，不要求改密），可以立即登录，申请进度里记下审核人；重复处理、`version` 对不上返回 `registration_reviewed`；工号已被占用返回 `username_taken` |
| POST /admin/registrations/{reg_id}/reject | 原因最多 200 字；之后登录返回 `registration_rejected`，带这个原因，申请进度里记下审核人 |
| GET/POST/PATCH/DELETE /admin/visibility/rules | 规则存在本模块里；两个部门相同的隔离规则重复时返回 409 |
| GET /admin/visibility/preview | 按启用中的规则计算看不到的人（与“不能主动单聊”的名单相同）和命中的规则 |
| GET/PUT /admin/visibility/fields | 保存后把每人不是“全员可见”的字段写进公共数据的 `hidden` |
| GET /admin/devices | 终端来自登录有效的会话，IP、登录时间取登录接口记下的，名称取登录、建连时上报的；加上已下达擦除的终端（只在 status=all 时列出）；status=logged_out 时换成登录已经失效的桌面端和手机端，包括已下达、还没送达擦除的，不记最近在线时间，按登录时间排；按 WebSocket 连接判断是否在线；第一页写日志 |
| POST /admin/devices/{device_id}/kick | 吊销会话，推 `kicked`（原因 `device_removed`）后以 4003 断开；不能操作自己正在用的终端（`self_operation`） |
| POST /admin/devices/{device_id}/wipe | 浏览器端返回 `wipe_not_supported`；在线时推 `device_wipe` 后以 4003 断开，进度为 `delivered`；离线时为 `pending`，该终端下次 WebSocket `auth`、刷新令牌、所属账号带这个设备 ID 登录时返回 `device_wiped`，进度变为 `delivered`；设备 ID 作废，不能再沿用；重复下达返回当前进度 |
| GET/PUT /admin/settings/login | 整体替换；保存后当前 IP 不在允许范围内时返回 `self_ip_excluded` |
| GET/PUT /admin/settings/messages | 整体替换；按文档的范围校验 |
| GET /admin/retention/preview | 下次清理时间是 01:00（服务器时区）；条数按内存里的消息和用途为 chat、open 的文件计算 |
| GET /audit/logs | 游标分页，从新到旧；支持文档列出的全部筛选条件；只给 `q` 时只查最近 30 天；参数不合法的处理和 `q` 不分大小写同真实接口；第一页写 `audit.log.query`（在查询之后写，所以本条不出现在这次结果里） |
| GET /audit/actions | 返回 audit.md 已登记的全部动作，按动作名排列 |
| GET /audit/chain | 状态、最新一条日志、最近的锚点、正在进行的校验、最近 30 次校验 |
| POST /audit/chain/verify | 返回 202 `running`；`verifyDelay` 后用真的 SHA-256 逐条校验（依次查 hash_mismatch → id_gap → prev_mismatch → anchor_mismatch），发起时写一条 `audit.chain.verify`（`sysadmin`），完成后再写一条结果（`system`）；已有校验在进行时返回 `verify_running` |
| event.push `device_wipe` | 远程擦除在线终端时推送，随后以 4003 断开 |

### 不模拟的部分

- 不解析上传的 Excel：校验报告固定是上面那份模拟名单；`bad_header`、`too_many_rows`、“部门”表（`dept_rows`、`new_depts` 恒为 0）和 `failed` 状态都不会出现。
- 系统设置除撤回时限外只存不用：登录、上传、建群等其他模块不读它。只影响本模块的初始密码长度和是否要求改密。
- 强制下线：不结束单点登录会话；降级证书不按 `device_removed` 吊销（降级模块补查时记为 `logged_out`）。
- 终端的客户端版本为空，`outdated` 恒为 false；`last_seen_at` 在线时为当前时间，离线时为 null。
- 锁定账号列表里的 `ip` 为空。
- 人员隐藏、部门隔离只影响本模块的预览，不影响通讯录等接口；只有资料字段的可见范围同步到了公共数据。
- 删除部门时不检查部门空间里的文件（`space_entries` 恒为 0；部门空间由文件库模块按部门当场算出，新部门第一次访问时补建、跟着部门改名）；部门群不标记为已解散（此时群里已没有成员）。
- 新建部门时建的部门群没有 `group_created`，部门改名时部门群跟着改名，但不生成 `group_renamed`。
- 新建、导入、通过审核的人员没有拼音和首字母。
- 操作日志：列表直接从后面的页查起时不补写查看日志；批量操作里有人越权时不写 `admin.denied`；其他模块运行时的操作不写日志，只有示例日志里有登录、单点登录和文件下载的记录。不按保留期清理（`pruned_before_id` 恒为 0）；不跑每天 04:30 的校验和锚定；不触发 `audit_chain_broken` 告警；校验不会出现 `failed`。
- 禁用账号不删文件夹共享：`admin.user.disable_cleanup` 的 `removed_shares` 恒为 0；名下没有群时不写这一条。
- 频率限制（操作日志每人每分钟 60 次）。
- 保留期清理只做预估，不真的删除数据。

### 待确认

1. 系统内置管理员：示例数据里没有，`builtin_account` 用示例数据触发不了；测试里把赵磊临时标成内置。要不要在公共示例人员里加一个 `admin`？
2. 禁用账号、撤销系统管理员角色时，几个检查的先后：桩按“内置 → 最后一名系统管理员 → 本人”。所以王强禁用自己时，只有他一名系统管理员就返回 `last_sysadmin`，有第二名时才返回 `self_operation`。“账号正常”按“未禁用”算，锁定中也算正常。
3. 管理员新建或修改出的工号，如果已有被退回的注册申请：桩删掉那份申请，否则这个账号登录会一直返回 `registration_rejected`。待审核的申请仍按 `username_taken` 处理。
4. 资料字段的“仅本部门”：公共数据的 `hidden` 不区分查看的人，桩按“不公开”同步。
5. `PUT /settings/login` 的 `device_limits` 要求 windows、web、mobile 正好各一项。
6. 终端列表 status=all 时会列出已下达擦除的终端，用来显示擦除进度，尽管它们的登录已失效。
7. 导入：确认时以管理员身份写一条 `admin.import.confirm`（带可导入行数），写入完成时再以同一管理员写一条，带新建人数和跳过行数。
8. 批量调整部门时，本来就不在 `from_dept` 的人返回 `ok: true`，不改动，也不写日志。
9. 初始密码长度取 12 和密码策略的最短长度中较大的那个，含大小写字母、数字和符号。
10. 导入问题里“工号已存在”的括号写此人的主部门，如“运维组 · 张伟”；文档例子写的是“信息技术部”。
11. 人员所属部门的 `sort` 为负数时：接口桩当作没给，排到该部门最后（文档只规定了不填或填 0）。
12. 新建部门时给了 `leader_ids`，返回 400 `not_direct_member`。移动部门后，排到新上级下的最后。
13. 操作日志按 `actor_id` 查而不给 `actor_role` 时，只匹配系统管理员、部门管理员和用户三种身份。
14. 被拒绝请求的日志里，`actor_role`：部门管理员记 `dept_admin`，普通用户记 `user`。
15. “文件库操作”“应用管理”这类笼统写法的动作，中文名是接口桩按各模块文档拟的。
16. `org_changed` 推给所有在线用户。
