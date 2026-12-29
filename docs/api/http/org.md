# 通讯录、个人资料与在线状态接口（/api/v1/org）

**状态**：全部接口已实现（`server/internal/org`，见「实现说明」）。接口桩（`IM_STUBS=on`）仍保留，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「账号、组织与登录 · 组织、通讯录与可见性」；在线状态由「即时通讯 · 网关、会话与消息写入」写入 Redis，本文的三个在线状态接口也由它提供。使用方 C 的「即时通讯 · 主界面、通讯录、会话列表与文本聊天」「即时通讯 · 同步引擎、发送队列与消息状态」（已读名单里的在线状态）「即时通讯 · 本地加密库、登录态与本地搜索」（联系人缓存）「即时通讯 · 搜索界面」（联系人本地检索）「降级模式 · 直连插件、降级状态机与恢复合并」（组织快照），B 的「账号、组织与登录 · 登录、会话列表、通讯录与“我的”」「即时通讯 · 聊天、同步与本地库」。

- 依据：技术设计「数据模型」（users、departments、user\_departments、visibility\_rules）「服务端模块」（org、gateway）「全文搜索 · 检索分工」「降级模式 · 在线时的准备」，需求「组织架构」「通讯录可见性规则」「角色与权限」，原型 Contacts、Settings（个人资料）、MobileContacts、MobileMe、ChatActions（已读名单里的在线状态）、AdminVisibility（资料字段可见范围）、AdminUsers（人员字段、部门负责人）。
- Go 协议结构见 `server/internal/protocol/org.go`；实现见 `server/internal/org`，表结构见 `server/migrations`（departments、user\_departments、visibility\_rules、org\_state，以及 users 的资料列）。
- 本文的规则已经确认；可调的默认值见文末。实现时遇到的文档没写的情况列在文末「待确认」。
- 不在本文：
  - 后台维护人员、部门、可见性规则：[admin.md](admin.md)；
  - “我的群组”：WebSocket 的 `sync.convs`（[ws.md](../ws.md)），加上 [convs.md](convs.md#get-apiv1convscommon-groups) 的 `GET /api/v1/convs/common-groups`（`user_id` 传本人），后者有从列表移除的群；资料卡上的“共同群组”也由 [convs.md](convs.md) 提供；
  - 部门群的成员、设置和消息：[convs.md](convs.md)（本文只在部门对象上给出部门群的会话 ID）；
  - 通讯录里的“AI 助手”等内置应用入口：[ai.md](ai.md)；
  - 管理后台（含操作日志页面）按人筛选用的服务端人员检索：[search.md](search.md)、[admin.md](admin.md)、[audit.md](audit.md)；
  - 个人设置里只影响本机的部分：原型 Settings 的外观（原型写明“只影响本台电脑”）、消息通知（弹窗、提示音、免打扰时段、@我和重要公告始终提醒）、快捷键、开机启动、保存位置、本地缓存，都按本机保存，不在各终端之间同步，没有接口。会话的置顶和免打扰是服务端同步的，见 [convs.md](convs.md)。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/org/contacts/sync` | 全部可见部门和人员的全量或增量同步，客户端据此缓存通讯录 | 已登录用户 | 不写 |
| `GET /api/v1/org/depts` | 可见部门的平铺列表（含人数），客户端按 `parent_id` 组成树 | 已登录用户 | 不写 |
| `GET /api/v1/org/depts/{dept_id}/members` | 部门成员 | 已登录用户 | 不写 |
| `GET /api/v1/org/users/{user_id}` | 人员资料 | 已登录用户 | 不写 |
| `GET /api/v1/org/me` | 本人资料 | 已登录用户 | 不写 |
| `PATCH /api/v1/org/me` | 改本人的个性签名、分机 | 已登录用户 | 不写 |
| `PUT /api/v1/org/me/avatar` | 上传头像 | 已登录用户 | 不写 |
| `DELETE /api/v1/org/me/avatar` | 删除头像，恢复姓氏首字头像 | 已登录用户 | 不写 |
| `GET /api/v1/org/users/{user_id}/avatar` | 取头像图片 | 已登录用户 | 不写 |
| `GET /api/v1/org/presence` | 查询一批用户的在线状态 | 已登录用户 | 不写 |
| `PUT /api/v1/org/presence/me` | 设置本人状态：忙碌、离开，或恢复自动 | 已登录用户 | 不写 |
| `PUT /api/v1/org/presence/idle` | 本终端上报是否空闲，用于自动“离开” | 已登录用户 | 不写 |

推送：`event.push` 的 `org_changed`，见「event.push · org\_changed」。

- 全部结果都已按「可见性规则」过滤；系统管理员、部门管理员在这些接口里也一样受规则约束，后台查看全部人员用 [admin.md](admin.md)。
- 只读接口不写操作日志；本人改签名、分机、头像是普通用户改自己的资料，也不写。

## 数据对象

### 部门

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 部门 ID |
| `parent_id` | number \| null | 上级部门；null 表示顶级（原型里的“本单位”） |
| `name` | string | 部门名称 |
| `sort` | number | 同级部门的排序，小的在前 |
| `leader_ids` | number[] | 部门领导的用户 ID，按显示顺序，第一个是部门负责人（原型 Contacts 的“部门领导”“部门主任”、AdminUsers 的“部门负责人”），由后台维护（[admin.md](admin.md#部门)）；没有维护时缺省，客户端不显示“部门领导”分组 |
| `group_conv_id` | number | 本部门的部门群的会话 ID，通讯录“进入部门群”据此打开会话（[convs.md](convs.md)）。每个部门自动有一个部门群，成员是本部门及其全部下级部门里账号正常的人；只在你是这个部门群的成员时返回，否则缺省 |
| `member_count` | number | 本部门及下级部门里对你可见的人数（一人多部门只算一次）；只在 `GET /api/v1/org/depts` 返回，缺省为 0 |

### 人员

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 用户 ID |
| `username` | string | 工号，即登录账号 |
| `display_name` | string | 姓名 |
| `pinyin` | string | 姓名全拼，小写、无空格、无声调，例如 `wangqiang` |
| `pinyin_initials` | string | 拼音首字母，例如 `wq` |
| `depts` | object[] | 所属部门，见下表；一人可属于多个部门，其中一个是主部门 |
| `phone` | string | 手机号 |
| `extension` | string | 分机 |
| `office` | string | 办公室 |
| `signature` | string | 个性签名，显示在名片和通讯录里 |
| `avatar_ver` | number | 头像版本；缺省或 0 表示没有上传头像，客户端显示姓氏首字 |
| `restricted` | string[] | 按可见性规则对你不公开的字段：`phone`、`extension`、`office` |
| `disabled` | boolean | 为 true 表示账号已停用（离职），见「已停用的人员」 |
| `limited` | boolean | 为 true 表示对方不在你的可见范围内、但和你同在某个会话里，只返回 `id` 和 `display_name` |

`depts` 的字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `dept_id` | number | 部门 ID |
| `title` | string | 在该部门的职务，可能缺省 |
| `primary` | boolean | 是否主部门；主部门决定通讯录里的默认位置 |
| `sort` | number | 在该部门成员里的排序，从 1 开始，小的在前（原型“按职务排序”） |

- 拼音由服务端用 go-pinyin 预先生成、随通讯录下发，客户端不自己转换。多音字按 go-pinyin 的默认读音取一个。
- 客户端检索联系人按姓名、全拼、首字母、工号匹配（技术设计「检索分工」）。
- 字段为空有两种情况，客户端要分开显示：
  - 字段名在 `restricted` 里：显示“按单位规定不公开”；
  - 不在 `restricted` 里、只是没有值：显示“—”。
- 手机号在可见范围内返回完整号码，范围外不返回，不做部分脱敏（原型 Contacts 的“手机号按单位规定脱敏显示”按此实现）。
- 邮箱、入职日期、账号来源和状态只在后台显示（原型 AdminUsers），通讯录不返回。
- 资料字段存在 users 表：手机号、分机、办公室、个性签名、头像（文件记录）和头像版本；邮箱、入职日期也在 users 表，只给后台用。

### 已停用的人员

- 账号停用（离职）后仍按可见性规则出现在同步结果里，`disabled` 为 true，只返回 `id`、`username`、`display_name`、`pinyin`、`pinyin_initials`、`depts`，不返回联系方式、签名和头像。
- 用途：历史消息、已读名单里按 ID 显示姓名。客户端不在部门成员列表和联系人搜索里显示他们，也不能向他们发起单聊。
- 停用的人自动退出所在的部门群（[convs.md](convs.md)）。

### 在线状态

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user_id` | number | 用户 ID |
| `status` | string | `online`（在线）、`away`（离开）、`busy`（忙碌）、`offline`（离线） |
| `note` | string | 本人设置状态时填的说明，例如“会议中”；只在 `away`、`busy` 时可能出现，客户端显示为“忙碌 · 会议中” |
| `manual` | boolean | 状态是否本人手动设置；只在查询本人时返回 |

## 可见性规则

服务端按下面的规则计算“谁能看到谁”（「账号、组织与登录 · 组织、通讯录与可见性」），本文全部接口、WebSocket 的地址表 `p2p.peers`（[offline.md](../offline.md)）、发起单聊（[convs.md](convs.md)）、开放接口的通讯录查询（[open.md](../open.md)）都用同一套结果。规则由系统管理员在后台维护（[admin.md](admin.md#通讯录可见性)）。

| 规则 | 效果 |
| --- | --- |
| 默认 | 全员可见，任何人可搜索并发起单聊 |
| 部门隔离 | 指定的两个部门的人互相看不到、搜不到，不能发起单聊；子部门一并生效。一人属于多个部门时，只要有一个部门与对方隔离就看不到。对方的部门名称也看不到，见「部门本身的可见」 |
| 人员隐藏 | 被隐藏的人只对指定范围（部门或人员）可见；范围外的人看不到，也不能主动发起单聊。被隐藏的人自己仍能看到、联系任何人 |
| 字段可见范围 | 手机号、分机、办公室可分别设为全员、仅本部门、不公开，也可对个别人单独设（原型 AdminVisibility：“单位领导的手机号对所有人不公开”）；范围外的人拿不到值，字段名出现在 `restricted` 里 |
| 本人 | 本人总能看到自己的全部资料 |
| 同群成员 | 群消息不受可见性限制；群成员名单由 [convs.md](convs.md) 返回姓名，被隐藏的人也一样，全单位的部门群里人人看得到。从群成员发起单聊仍按规则判断。直连的地址表算上同在普通群的人，不算只同在部门群的（[offline.md](../offline.md#地址表-p2ppeers)） |

- “仅本部门”：查看者与对方至少有一个相同的所属部门，不含上下级部门（同一大部门下的不同小组不算本部门）。这与部门管理员的管理范围（含下级部门，[admin.md](admin.md#角色与管理范围)）是两回事。
- 看不到的人在部门成员、搜索、同步结果里都不出现；按 ID 直接查时返回 `not_found`，除非和你同在某个会话里（见 `GET /api/v1/org/users/{user_id}`）。
- 规则变化后，服务端推送 `org_changed`，各终端在 1 分钟内更新（原型 AdminVisibility“修改后 1 分钟内在各终端生效”）。

### 部门本身的可见

下列部门对你不可见：部门树、同步结果里都没有它（名称也不返回），`GET /api/v1/org/depts/{dept_id}/members` 返回 `not_found`。

- 与你隔离的部门及其全部下级部门：启用中的部门隔离规则的一方是你的某个所属部门或其上级部门时，规则的另一方；
- 本部门及下级部门里没有你能看到的人，且不是你所在部门或其上级的部门。

你所在部门和它的各级上级总是可见。被排除的部门的下级部门也一并排除，所以返回的部门树没有断开的枝。自助注册页的部门列表另有规则：凡是设了部门隔离的部门都不列出（[auth.md](auth.md#get-apiv1authregisterdepartments)）。

## GET /api/v1/org/contacts/sync

同步“全部可见联系人”：客户端把结果缓存下来，用于通讯录显示、联系人本地检索（技术设计「检索分工」）和降级模式下的组织快照（技术设计「在线时的准备」）。

- 桌面端存本地加密库，手机端存本地库，浏览器端放内存（不落盘）。
- 何时调用：
  - WebSocket `auth` 成功后（首次登录和每次重连），带上次的 `version`；
  - 收到 `event.push` 的 `org_changed` 后，等待 0–10 秒的随机时间再调用，避免全员同时请求；
  - 本地没有缓存时不带 `since`，取全量。

请求（查询参数）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `since` | string | 否 | 上次同步返回的 `version`；不传表示要全量 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `mode` | string | `full`（全量：用结果整体替换本地缓存）或 `delta`（增量：按 `id` 覆盖变化的对象，删除 `removed_*` 里的对象） |
| `version` | string | 本次结果对应的版本，不透明字符串，客户端不解析，下次作为 `since` 传回 |
| `depts` | object[] | 全量时为全部可见部门；增量时为有变化的部门。不含 `member_count`，人数由客户端按人员计算 |
| `users` | object[] | 全量时为全部可见人员（含本人和已停用的人员）；增量时为有变化的人员 |
| `removed_dept_ids` | number[] | 增量时要删除的部门（已删除或不再可见）；全量时为 `[]` |
| `removed_user_ids` | number[] | 增量时要删除的人员（不再可见）；全量时为 `[]` |

服务端在以下情况返回全量，客户端两种结果都要能处理：

- 不带 `since`，或 `since` 无法识别；
- `since` 太旧（超过 7 天）；
- 可见性规则（含字段可见范围）有变化；
- 本人的所属部门有变化（会影响本人能看到谁）；
- 本人所在的部门群有变化（哪些部门带 `group_conv_id`）。

其余情况返回增量；没有变化时返回 `mode` 为 `delta`、各列表为空、`version` 不变。接口桩和早期实现可以一律返回全量，客户端行为不变。

增量的实现（不影响接口）：服务端维护一个全局的组织变更序号，users、departments、user\_departments 每次变更时递增，并在变更的行上记下序号（各表加一列 `org_seq`）；部门删除不删行，只记删除时间（departments 加 `deleted_at`）。增量 = 序号大于 `since` 的行，再按查看者的可见性过滤，变得不可见的放进 `removed_*`。

### 大小估算（500 人）

| 项目 | 估算 |
| --- | --- |
| 每个人员 | 约 300 字节（工号、姓名、拼音、1–2 个部门和职务、手机号、分机、办公室、签名） |
| 全量 | 500 人约 150 KB，加约 60 个部门约 5 KB；开启 gzip 后约 40 KB |
| 增量 | 一次后台修改通常只涉及几个人，小于 1 KB |
| 服务端开销 | 早上 500 人集中登录时全部取全量，合计约 75 MB（gzip 后约 20 MB），每次请求的可见性计算是 500 × 500 次比较，可忽略 |

- 服务端对本接口的响应启用 gzip（客户端带 `Accept-Encoding: gzip` 时）。

全量示例（节选）：

```json
{
  "mode": "full",
  "version": "o_12873_5f2a",
  "depts": [
    {"id": 1, "parent_id": null, "name": "本单位", "sort": 0, "group_conv_id": 3001},
    {"id": 3, "parent_id": 1, "name": "信息技术部", "sort": 2, "leader_ids": [12, 21], "group_conv_id": 3003},
    {"id": 32, "parent_id": 3, "name": "运维组", "sort": 2, "group_conv_id": 3032}
  ],
  "users": [
    {"id": 9, "username": "IT0021", "display_name": "王强", "pinyin": "wangqiang", "pinyin_initials": "wq",
     "depts": [{"dept_id": 32, "title": "系统管理员", "primary": true, "sort": 1}],
     "phone": "13800001024", "extension": "8021", "office": "三楼 306", "signature": "值班电话 8021", "avatar_ver": 2},
    {"id": 21, "username": "IT0002", "display_name": "李娜", "pinyin": "lina", "pinyin_initials": "ln",
     "depts": [{"dept_id": 3, "title": "部门副主任", "primary": true, "sort": 2}, {"dept_id": 4, "title": "部门副主任", "sort": 5}],
     "extension": "8002", "office": "三楼 309", "restricted": ["phone"]},
    {"id": 19, "username": "IT0019", "display_name": "吴昊", "pinyin": "wuhao", "pinyin_initials": "wh",
     "depts": [{"dept_id": 32, "title": "运维工程师", "primary": true, "sort": 9}], "disabled": true}
  ],
  "removed_dept_ids": [],
  "removed_user_ids": []
}
```

增量示例：

```json
{
  "mode": "delta",
  "version": "o_12880_5f2a",
  "depts": [],
  "users": [
    {"id": 31, "username": "IT0031", "display_name": "刘洋", "pinyin": "liuyang", "pinyin_initials": "ly",
     "depts": [{"dept_id": 33, "title": "开发工程师", "primary": true, "sort": 1}], "extension": "8031", "office": "三楼 307"}
  ],
  "removed_dept_ids": [],
  "removed_user_ids": [39]
}
```

错误：`unauthorized`（401）、`rate_limited`（429）。

## event.push · org\_changed

服务端 → 客户端。组织数据（人员、部门、所属关系、本人资料）或可见性规则有变化时，推送给全部在线终端；10 秒内的多次变化合并成一次。

`d`：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"org_changed"` |

- 不带具体内容：每个人能看到的不同，客户端收到后自己调同步接口。
- 离线的终端下次建连后照常同步，不补发这个事件。
- 这个事件满足原型 AdminVisibility 的“1 分钟内在各终端生效”；它已列在 [ws.md](../ws.md) 的 event.push 类型总表里。

```json
{"t": "event.push", "d": {"kind": "org_changed"}}
```

## GET /api/v1/org/depts

可见部门的平铺列表，带人数（原型 Contacts 的“信息技术部 23”）。缓存了通讯录的客户端可以不调本接口，直接用同步结果。

响应 200：`{"items": [部门...]}`，每个部门带 `member_count`。

```json
{"items": [
  {"id": 1, "parent_id": null, "name": "本单位", "sort": 0, "group_conv_id": 3001, "member_count": 186},
  {"id": 3, "parent_id": 1, "name": "信息技术部", "sort": 2, "leader_ids": [12, 21], "group_conv_id": 3003, "member_count": 23},
  {"id": 31, "parent_id": 3, "name": "网络与安全组", "sort": 1, "member_count": 7}
]}
```

## GET /api/v1/org/depts/{dept_id}/members

部门成员，按部门内排序（`depts[].sort`）、再按拼音排列。

请求（查询参数）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `direct_only` | boolean | 否 | 为 true 时只列直属成员；默认连同下级部门的成员一起列出（一人多部门只出现一次） |
| `limit` | number | 否 | 每页条数，默认 50，最大 200 |
| `cursor` | string | 否 | 上一页返回的 `next_cursor` |

响应 200：`{"items": [人员...], "next_cursor": "..."}`。

- 已停用的人员不列出。
- “按姓名拼音”“在线的排前面”由客户端排序（在线状态见 `GET /api/v1/org/presence`）。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 部门不存在或对你不可见 |

## GET /api/v1/org/users/{user_id}

一个人的资料，用于打开资料卡时取最新值（原型 Contacts、MobileContacts 的成员资料）。

响应 200：人员对象。按你和对方的关系返回不同的内容：

| 关系 | 返回 |
| --- | --- |
| 对方对你可见 | 完整资料，按字段可见范围去掉不公开的字段并列进 `restricted` |
| 对方对你不可见，但和你现在同在某个会话里（同群，或对方主动和你单聊过） | 只有 `id`、`display_name`，`limited` 为 true；客户端不显示“发消息” |
| 其他 | 404 `not_found` |

- “同在某个会话里”只算你们现在都还在的会话；已退出的群不算。历史消息里已退群又对你不可见的人，客户端显示“某同事”。
- 资料卡上的“共同群组”用 [convs.md](convs.md) 的 `GET /api/v1/convs/common-groups`；在线状态用 `GET /api/v1/org/presence`。
- 资料卡上的“账号 本系统账号”是固定文字，不需要字段。

示例：

```json
{"id": 31, "username": "IT0031", "display_name": "刘洋", "pinyin": "liuyang", "pinyin_initials": "ly",
 "depts": [{"dept_id": 33, "title": "开发工程师", "primary": true, "sort": 1}],
 "extension": "8031", "office": "三楼 307", "restricted": ["phone"]}
```

错误：`not_found`（404）。

## GET /api/v1/org/me

本人资料（原型 Settings “个人资料”、MobileMe 顶部）。字段同人员对象，不做字段可见范围的过滤，`restricted` 总是缺省。

- 姓名、部门与职务、手机号、办公室由管理员维护，本人只能改个性签名和分机（下一个接口）和头像。

## PATCH /api/v1/org/me

改本人的个性签名、分机。只改请求里出现的字段。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `signature` | string | 否 | 个性签名，最多 30 字；空字符串表示清空 |
| `extension` | string | 否 | 分机，最多 16 个字符，只能是数字和连字符；空字符串表示清空 |

响应 200：修改后的本人资料（同 `GET /api/v1/org/me`）。

- 修改后按「event.push · org\_changed」通知各终端。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 超长或分机格式不对 | `fields` |

## PUT /api/v1/org/me/avatar

上传本人头像（原型 Settings “更换头像”）。

- 请求体是图片本身，`Content-Type` 为 `image/png` 或 `image/jpeg`，最大 512 KB。
- 客户端先裁成正方形并缩放到 256 × 256 像素再上传；服务端只校验格式和尺寸（边长 64–512 像素的正方形），不重新编码。
- JPEG 只留主图：存之前把附加的图（例如 HDR 增益图）的标记去掉，长度不变，EXIF 等都在。所以取回的内容和上传的可能差几个字节。
- 服务端像普通文件一样加密存储：新建一条用途为 `avatar` 的文件记录（[files.md](files.md)），记到 users 表上，头像版本加 1；旧头像的文件记录随之删除。头像文件不受文件保留期清理（[admin.md](admin.md#消息与文件设置)）。

响应 200：`{"avatar_ver": 4}`，并按「event.push · org\_changed」通知各终端。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 格式不对、不是正方形或尺寸超出范围 |
| `payload_too_large` | 413 | 超过 512 KB |

## DELETE /api/v1/org/me/avatar

删除本人头像，恢复姓氏首字头像。响应 200：`{"avatar_ver": 0}`，并按「event.push · org\_changed」通知各终端。

## GET /api/v1/org/users/{user_id}/avatar

取头像图片。

请求（查询参数）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `v` | number | 否 | 头像版本，取自人员对象的 `avatar_ver`，只用来让缓存在换头像后失效 |

- 响应 200：图片本身，`Content-Type` 为上传时的类型，带 `Cache-Control: private, max-age=31536000` 和 `X-Content-Type-Options: nosniff`。
- 可见性同 `GET /api/v1/org/users/{user_id}`：可见或同在某个会话里才返回；没有头像或看不到时返回 404 `not_found`，客户端显示姓氏首字。
- 需要 `Authorization` 头，令牌不放进 URL；浏览器端用 `fetch` 取回后转成 `blob:` 地址显示，不能直接写在 `<img src>` 里。

## GET /api/v1/org/presence

查询一批用户的在线状态，用于通讯录、资料卡、已读名单（原型 Contacts、MobileContacts、ChatActions）和“我的”页里的本人状态（原型 MobileMe）。

请求（查询参数）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user_ids` | number[] | 是 | 用户 ID，在查询串里用逗号分隔（`user_ids=12,21,15`），最多 500 个（一个 500 人群） |

响应 200：`{"items": [在线状态...]}`。

- 只返回对你可见的人和你自己；看不到的人（包括同群但对你隐藏的人，例如已读名单里被隐藏的领导）不在结果里，客户端不显示状态。
- 状态怎么算：

| 情况 | `status` |
| --- | --- |
| 没有任何终端连着 | `offline` |
| 有终端在线，且本人手动设了忙碌或离开 | `busy` 或 `away`，带本人填的 `note` |
| 有终端在线，没有手动状态，且全部在线终端都上报了空闲 | `away` |
| 其他 | `online` |

- 在线状态放在 Redis（技术设计「服务端模块」gateway），丢了随客户端重连重建；手动状态丢了就回到自动。
- 状态变化不主动推送，没有 `presence_*` 事件：客户端在打开通讯录、资料卡、已读名单时查询一次，界面开着时每 60 秒刷新一次。

示例：

```http
GET /api/v1/org/presence?user_ids=12,21,15,31
```

```json
{"items": [
  {"user_id": 12, "status": "offline"},
  {"user_id": 21, "status": "online"},
  {"user_id": 15, "status": "away"},
  {"user_id": 31, "status": "busy", "note": "会议中"}
]}
```

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 缺少 `user_ids`、格式不对或超过 500 个 | `fields` |
| `rate_limited` | 429 | 请求过于频繁 | — |

## PUT /api/v1/org/presence/me

设置本人状态。对本人所有终端生效。设置状态的入口原型没有画，C、B 按界面规则补。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `status` | string | 是 | `busy`（忙碌）、`away`（离开），或 `online`（清除手动状态、恢复自动） |
| `note` | string | 否 | 状态说明，最多 20 字，只在 `busy`、`away` 时有效，例如“会议中” |

响应 200：本人的在线状态对象（带 `manual`）。

- 手动状态一直保留到本人改回（Redis 里 7 天过期）；本人全部终端离线期间别人看到的是 `offline`。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | `status` 不合法（不能设为 `offline`）或说明超长 | `fields` |

## PUT /api/v1/org/presence/idle

本终端上报是否空闲，用于自动显示“离开”。终端由访问令牌确定。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `idle` | boolean | 是 | true：本终端已空闲；false：恢复使用 |

响应 204。

- 什么算空闲由客户端判断：
  - 桌面端：10 分钟没有键盘鼠标操作，或锁屏；
  - 浏览器端：页面不可见或 10 分钟没有操作；
  - 手机端：App 切到后台或锁屏。
- 只在状态变化时上报；终端断开后空闲标记随连接一起清除，重连后默认不空闲。

## 频率限制

超过返回 429 `rate_limited`，带 `Retry-After`。

| 接口 | 按什么计数 | 限额 |
| --- | --- | --- |
| `GET /org/contacts/sync` | 用户 | 每分钟 30 次 |
| `GET /org/depts`、`GET /org/depts/{dept_id}/members`、`GET /org/users/{user_id}`、`GET /org/me` | 用户 | 每分钟 120 次 |
| `GET /org/users/{user_id}/avatar` | 用户 | 每分钟 300 次 |
| `GET /org/presence` | 用户 | 每分钟 60 次 |
| `PATCH /org/me`、`PUT /org/presence/me` | 用户 | 每分钟 10 次 |
| `PUT /org/presence/idle` | 设备 | 每分钟 10 次 |
| `PUT /org/me/avatar`、`DELETE /org/me/avatar` | 用户 | 每小时 10 次 |

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **一人多部门时的部门隔离**：只要有一个所属部门与对方隔离就看不到（最保守，不会漏挡）。
- **已停用的人员**：留在同步结果里、只给姓名和部门，不在成员列表和搜索里出现，不能发起单聊（历史消息仍要显示发送者姓名）。
- **多音字**：拼音按 go-pinyin 的默认读音取一个（姓氏多音字如曾、单可能搜不到，实测问题多时再改为返回多个读音）。
- **全量同步的阈值**：`since` 超过 7 天返回全量（变更序号的记录不必无限保留）。
- **自动离开**：桌面端和浏览器端 10 分钟没有操作、手机端切到后台或锁屏算空闲；手动状态在 Redis 里保留 7 天（原型只画了“离开”，没画怎么设置）。
- **在线状态的刷新**：不推送，界面开着时每 60 秒查一次（500 人时推送的代价比定时查询大）。
- **看不到的人的在线状态**：不返回，包括同群但对你隐藏的人（不借在线状态暴露被隐藏的人）。
- **“同在一个会话里”**：只算现在都还在的会话，已退出的群不算（最保守）。
- **字段长度**：个性签名 30 字、分机 16 个字符、状态说明 20 字（够用且便于排版）。
- **头像**：PNG 或 JPEG，最大 512 KB，边长 64–512 像素的正方形，客户端缩放到 256 × 256 上传（头像只在列表和资料卡里小尺寸显示）。
- **频率限制**：见「频率限制」表（按正常使用量的数倍定）。
- **只在本机保存的个人设置**：外观、消息通知、快捷键、开机启动、保存位置、本地缓存不跨终端同步（原型写明外观“只影响本台电脑”；如要同步通知设置再加接口）。

## 实现说明

- `group_conv_id` 按本人现在所在的部门群给出。部门群在组织数据改完以后才调整（一般几秒，[convs.md](convs.md#实现说明)），所以同步的版本里带着本人所在部门群的摘要，调整好了下一次同步就是全量；有人进出部门群时服务端再推一次 `org_changed`。
- 资料字段的可见范围取后台保存的系统参数（[admin.md](admin.md#get-apiv1adminvisibilityfields)），没保存过的对全员可见。
- 频率限制按「频率限制」一节的表实现（`server/internal/ratelimit`，计数放 Redis），都按用户计数，同一行的几个接口共用一个计数；Redis 不可用时放行（就绪检查此时已失败），记服务日志。在线状态的存取在 `server/internal/kv` 的 `Presences`（按本文「GET /api/v1/org/presence」的规则计算）。
- 在线状态的三个接口由「即时通讯 · 网关、会话与消息写入」接上（`server/internal/org/presence.go`）：终端连上、心跳、断开由网关写 Redis；查询按通讯录可见性过滤，同在会话里但看不到的人也不返回，结果按 `user_ids` 的顺序、去掉重复；`PUT /presence/me` 设为 `online` 时忽略 `note`；`PUT /presence/idle` 在本终端没连着 WebSocket 时什么也不做（仍回 204），免得只调这个接口就显示在线。
- 增量同步按「增量的实现」做：全局变更序号存在 org\_state 表（技术设计之外补的一行表）。写人员、部门、所属关系的地方按 `server/internal/org/store.go` 注释里的规则取号；可见性规则变化和部门的移动、删除都按“可见性规则有变化”处理，返回全量。
- 同在某个会话里的人（`limited`）已由「即时通讯 · 网关、会话与消息写入」接上：同在某个群里（已退出、被移出、已解散的不算），或对方在和你的单聊里发过消息。
- `event.push` 的 `org_changed` 已由「即时通讯 · 网关、会话与消息写入」接上：第一次变化后 10 秒推给全部在线终端，这 10 秒内的变化合并成一次。
- visibility\_rules 的 `enabled`、`created_at`、`updated_at` 是技术设计之外补的列（后台规则对象有“是否生效”和修改时间）。
- 自助注册页的部门列表（[auth.md](auth.md#get-apiv1authregisterdepartments)）也由本模块给出，和通讯录读同一份部门数据和隔离规则。
- 头像的三个接口在「文件与截图 · 文件上传、加密存储与下载」之后补做（`server/internal/org/avatar.go`）：
  - 图片由文件模块加密存成用途为 `avatar` 的文件记录（同一内容不重复存储），users 表补 `avatar_file_id`、`avatar_ver` 两列（迁移 000025）；换头像取新的组织变更序号并推 `org_changed`，换下来的文件记录随即删除。
  - 版本只增不减：删除头像后对外为 0，再上传接着往上加，客户端按版本缓存的旧图不会被误用。本来就没有头像时删除不改数据、不推送。
  - `PUT` 先看 `Content-Length`，超过 512 KB 不读请求体直接回 `payload_too_large`；再按 `Content-Type`（`fields.content_type` 为 `invalid`）、大小、能否读出图片头（`fields.body` 为 `invalid_image`）、是否正方形（`not_square`）、边长（`size_out_of_range`）的顺序检查。
  - `GET`：账号已停用的人员对象不带 `avatar_ver`，取头像也回 `not_found`；只给姓名的人（`limited`）对象里不带 `avatar_ver`，但按本文规则仍能取到头像。
- 拼音由服务端从姓名生成：汉字按 go-pinyin 的默认读音，连续的英文字母和数字转小写后算一个词（`Tom 王` 是 `tomwang`、`tw`），其他字符忽略。

## 待确认

以下按最保守的方式实现，等负责人确认后改写进正文。

1. **系统内置管理员是否进通讯录**：文档没写。实现：不进别人的通讯录（同步、部门成员里都没有，按 ID 查返回 `not_found`），本人看自己照常。
2. **同一个人被几条人员隐藏规则隐藏**：文档没写。实现：要在每条规则的范围内才看得到（取交集）。
3. **可见性计算结果缓存在哪里**：技术设计「服务端模块」写缓存在 Redis，开发计划写进程内缓存、规则变化时失效。实现：缓存在进程内存，每次请求先读组织变更序号，变了才重新读库；im-server 和 im-worker 各自缓存，都从数据库读序号，能发现对方或管理后台的修改。
4. **不认识的字段可见范围**：系统设置里出现 `all`、`same_dept`、`nobody` 以外的值时，按 `nobody`（不公开）处理。
