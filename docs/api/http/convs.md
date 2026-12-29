# 会话与群管理接口（/api/v1/convs）

**状态**：全部接口已实现（`server/internal/im`，见「实现说明」），部门群由服务端自动建立和调整。接口桩（`IM_STUBS=on`）仍保留，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「即时通讯 · 网关、会话与消息写入」（单聊、建群、会话详情）、「即时通讯 · 同步、已读、撤回与群管理」（其余接口，含文件传输助手、全员禁言、解散、从列表移除、提醒未读、转发）和「账号、组织与登录 · 组织、通讯录与可见性」（部门群的建立和自动调整），使用方 C 的「即时通讯 · 主界面、通讯录、会话列表与文本聊天」「即时通讯 · 同步引擎、发送队列与消息状态」、B 的「即时通讯 · 聊天、同步与本地库」；「管理后台与审计 · 管理后台接口」停用账号时触发本文的群主自动转让。

- 依据：技术设计「数据模型」（conversations、conversation\_members）「数据模型 · 关键设计」「消息同步」「通信协议 · REST 接口分组」，需求「即时通讯」「通讯录可见性规则」「组织架构」「性能与容量」，原型 GroupCreate、GroupSettings、ChatActions、Main、Contacts、AppMessages、MobileChats、MobileChat。
- 结构定义在 `server/internal/protocol/conv.go`。实时部分（发消息、推送、同步、已读、撤回、会话设置的多端同步、提醒未读的推送）在 [../ws.md](../ws.md)；消息结构和 system 事件在 [../messages.md](../messages.md)。
- 本文的规则已经确认；可调的默认值见文末。

## 接口一览

| 方法与路径 | 用途 | 谁能调 |
| --- | --- | --- |
| `POST /api/v1/convs/direct` | 获取或创建与某人的单聊 | 普通用户 |
| `POST /api/v1/convs/self` | 获取或创建本人的文件传输助手 | 普通用户 |
| `POST /api/v1/convs/groups` | 建群 | 普通用户 |
| `GET /api/v1/convs/{conv_id}` | 会话详情 | 会话成员，含已退出、被移出的 |
| `PATCH /api/v1/convs/{conv_id}` | 改群名、群公告，开关全员禁言 | 群主、群管理员 |
| `GET /api/v1/convs/{conv_id}/members` | 成员列表（含角色） | 在会话中的成员 |
| `POST /api/v1/convs/{conv_id}/members` | 加人 | 在群里的成员；部门群不能 |
| `DELETE /api/v1/convs/{conv_id}/members/{user_id}` | 移出成员 | 群主；群管理员只能移出普通成员；部门群不能 |
| `PUT /api/v1/convs/{conv_id}/admins/{user_id}` | 设为群管理员 | 群主；部门群不能 |
| `DELETE /api/v1/convs/{conv_id}/admins/{user_id}` | 取消群管理员 | 群主；部门群不能 |
| `POST /api/v1/convs/{conv_id}/transfer-owner` | 转让群主 | 群主；部门群没有群主 |
| `POST /api/v1/convs/{conv_id}/leave` | 退出群聊 | 群管理员、普通成员；群主要先转让；部门群不能 |
| `POST /api/v1/convs/{conv_id}/dissolve` | 解散群聊 | 群主；部门群不能 |
| `PATCH /api/v1/convs/{conv_id}/settings` | 个人设置：置顶、免打扰、从列表移除 | 会话成员，含已退出、被移出的 |
| `GET /api/v1/convs/{conv_id}/messages` | 历史消息，向上翻页；也可按消息 ID 取 | 会话成员，限本人可见范围 |
| `POST /api/v1/convs/{conv_id}/messages/{msg_id}/remind` | 单独提醒还没读这条消息的人 | 这条消息的发送者 |
| `POST /api/v1/convs/{conv_id}/forward` | 转发本会话的消息：逐条转发或合并成一条聊天记录 | 会话成员，限本人可见范围 |
| `GET /api/v1/convs/{conv_id}/reads` | 全部成员的已读位置 | 在会话中的成员 |
| `GET /api/v1/convs/{conv_id}/files` | 会话里的文件（群文件） | 会话成员，限本人可见范围 |
| `GET /api/v1/convs/common-groups` | 与某人的共同群组 | 普通用户 |

- 所有接口都要登录（`Authorization: Bearer <访问令牌>`）。系统管理员、部门管理员在客户端里也是普通用户，按普通用户的规则使用本组接口；本组接口都不写操作日志，见「操作日志」。
- 下文“会话成员”指在 conversation\_members 里有记录的人，含已退出、被移出、群已解散的；“在会话中的成员”只指状态为 `active` 的人。
- 从没加入过的会话，一律返回 404 `not_found`，不暴露会话是否存在。
- 相关接口在别的文件：
  - AI 对话的列表、新建、重命名、删除，群里 @AI 助手：[ai.md](ai.md)；
  - 群机器人的添加、停用和 Webhook 地址：[apps.md](apps.md)；应用会话里的应用名称、图标和说明也在 [apps.md](apps.md)；
  - 开启群空间、群空间的文件、部门群的“群文件”（就是该部门的部门空间）：[spaces.md](spaces.md)；
  - 会话内搜索、按文件正文搜索：[search.md](search.md)；
  - 文件上传、下载、缩略图：[files.md](files.md)；
  - 收藏表情：[stickers.md](stickers.md)；
  - 成员的在线状态、职务等资料，部门对应的部门群（`group_conv_id`）：[org.md](org.md)；
  - 群人数上限的设置 `group_max_members`：[admin.md](admin.md#消息与文件设置)。

## 会话类型

| type | 含义 | 成员 | 能否发消息 |
| --- | --- | --- | --- |
| `direct` | 单聊，两个用户之间，同一对人只有一个 | 2 人 | 能；对方账号停用后不能 |
| `group` | 群聊；部门群也是 `group`，带 `dept_id`，见「部门群」 | 建群时至少 2 人，上限是系统设置 `group_max_members`（默认 500），含群主 | 在群里的成员能；开启全员禁言后只有群主和群管理员能 |
| `app` | 某用户与某个应用之间的会话：应用发给个人的通知、内置的“AI 助手”都在这里，带 `peer_app_id` | 1 人（本人） | 普通应用的会话不能回复（原型 AppMessages“这是应用通知会话，不能直接回复”）；AI 助手的会话可以发，规则见 [ai.md](ai.md) |
| `self` | 文件传输助手：本人和自己的会话，用来在自己的电脑、手机之间传消息和文件 | 1 人（本人） | 能 |

- 应用会话每人与每个应用一个，由服务端在应用第一次给该用户发消息时创建（[../open.md](../open.md)）。AI 助手例外：一人可以有多个 AI 助手会话，每个是一个“AI 对话”，带 `title`，各自带上下文，用 [ai.md](ai.md) 的 `/api/v1/ai/chats` 新建、重命名、删除。客户端不调本文接口创建应用会话。
- 主会话列表里 AI 对话不逐个显示，只显示一个“AI 助手”入口（客户端做法，见 [ai.md](ai.md)）。
- 应用发到群里的消息、群机器人的消息在群聊里，不产生应用会话。
- 文件传输助手见 [POST /api/v1/convs/self](#post-apiv1convsself)。

## 会话对象

`sync.convs`、会话详情、单聊、文件传输助手、建群、加人、改群资料都返回这个对象。前半是会话本身的资料，后半是当前用户在这个会话里的状态。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 会话 ID |
| `type` | string | `direct`、`group`、`app`、`self` |
| `name` | string | 群名，部门群的群名跟随部门名称；已退出、被移出、群已解散的是离开时的群名；单聊、应用会话、文件传输助手不出现，客户端显示对方姓名、应用名称或“文件传输助手” |
| `title` | string | AI 对话的标题：自动取第一个问题的前 20 个字，可重命名（[ai.md](ai.md)）；其他会话不出现 |
| `peer_user` | object | 单聊的对方（`UserRef`：`id`、`display_name`）；其他类型不出现。姓名不受通讯录可见性限制 |
| `peer_app_id` | number | 应用会话的应用 ID，与消息 `sender_id` 里的应用 ID 相同；其他类型不出现 |
| `owner_id` | number | 群主的用户 ID；非群聊、部门群（没有群主）和 `status` 不是 `active` 时不出现 |
| `dept_id` | number | 部门群对应的部门 ID；其他会话不出现 |
| `member_count` | number | 当前成员数：群聊为在群里的人数，单聊为 2，应用会话和文件传输助手为 1；群聊的 `status` 不是 `active` 时为 0，界面不要显示成“0 人” |
| `notice` | object | 群公告；没有公告、不是群聊或 `status` 不是 `active` 时不出现。`text` 正文，`updated_by` 最后修改人（`UserRef`），`updated_at` 修改时间 |
| `mute_all` | boolean | 群开启了全员禁言，只有群主和群管理员能发言；没开、不是群聊或 `status` 不是 `active` 时不出现 |
| `created_at` | string | 创建时间 |
| `max_seq` | number | 本人能看到的最大序号：在会话中时是会话的最大序号；已退出、被移出、群已解散时是 `left_seq` |
| `last_msg` | object | 本人能看到的最后一条消息（[消息对象](../messages.md#消息对象)，seq 等于 `max_seq`），供会话列表显示摘要；消息都已过保留期时不出现。**不是完整的消息**，见表后 |
| `role` | string | 本人角色：`owner` 群主、`admin` 群管理员、`member` 普通成员；单聊、应用会话和文件传输助手里都是 `member` |
| `status` | string | 本人状态：`active` 在会话中、`left` 已退出、`removed` 被移出、`dissolved` 群已解散 |
| `joined_seq` | number | 本人加入时的序号，只能看到 seq 大于它的消息；建群时的初始成员、单聊、应用会话、文件传输助手为 0 |
| `left_seq` | number | 退出、被移出、群解散时那条 system 消息的序号，只能看到不大于它的消息；`active` 时不出现 |
| `read_seq` | number | 本人已读到的序号 |
| `unread` | number | 未读数：`read_seq` 之后、`max_seq` 以内，不是本人发的、不是 `system`、没有撤回的消息条数 |
| `mention_seq` | number | 最近一条 @本人或 @所有人的消息序号；大于 `read_seq` 时会话列表显示“[有人@我]”；没有时不出现，所指的消息已过保留期被删除、也没有别的未读时同样不出现 |
| `pinned` | boolean | 本人置顶了这个会话 |
| `muted` | boolean | 本人开了免打扰：不弹通知、不响铃，@本人、@所有人、群公告和提醒未读仍提醒 |
| `hidden_seq` | number | 本人“从列表移除”时记下的序号；`max_seq` 不大于它时会话不出现在列表里，见「从列表移除」；没有移除过时不出现 |
| `readonly_reason` | string | 本人不能在这个会话发消息的原因；能发时不出现。见下表 |

`last_msg` 只带显示摘要要用的，不能当作消息存下来，也不能显示在会话里；要完整的用 `sync.msgs` 或历史接口取。和完整的消息比：

- `text`、`markdown` 的 `text` 只有前 200 字，没有 `mentions`、`mention_all`、`mention_apps`、`quote`；`chat_record`、`card`、`link` 的 `content` 只有 `title`；`image`、`file` 没有 `quote`；`system` 里 `group_notice` 没有 `text`（公告全文在会话对象的 `notice` 里），别的事件照原样。`sticker` 照原样。
- `ai` 的 `sources` 只有第一个，其余字段照原样。

| readonly\_reason | 含义 | 界面提示（草拟，原型有的照原型） |
| --- | --- | --- |
| `app_notice` | 普通应用的通知会话 | 这是应用通知会话，不能直接回复。点卡片上的按钮即可处理。 |
| `peer_disabled` | 单聊对方账号已停用 | 对方账号已停用，不能再发消息 |
| `left` | 本人已退出群聊 | 你已退出该群聊 |
| `removed` | 本人被移出群聊 | 你已被移出该群聊 |
| `dissolved` | 群已解散 | 该群聊已解散 |
| `conv_muted` | 群开启了全员禁言，本人是普通成员 | 全员禁言中，只有群主和群管理员可以发言 |

示例（王强看信息技术部的部门群，李娜是部门管理员、也就是群管理员）：

```json
{
  "id": 1024,
  "type": "group",
  "name": "信息技术部",
  "dept_id": 3,
  "member_count": 23,
  "notice": {
    "text": "12 月 21 日起本部门试点新聊天工作台，使用中有问题直接在本群反馈。",
    "updated_by": {"id": 21, "display_name": "李娜"},
    "updated_at": "2026-12-15T02:00:00.000Z"
  },
  "created_at": "2026-12-01T01:00:00.000Z",
  "max_seq": 356,
  "last_msg": {"conv_id": 1024, "seq": 356, "id": "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60", "sender_kind": "user", "sender_id": 21, "kind": "text",
               "content": {"text": "明天上午十点评审，地点三楼 301，记得带电脑。"}, "hlc": "117942505439232002", "created_at": "2027-01-11T02:42:12.345Z", "origin": "online"},
  "role": "member",
  "status": "active",
  "joined_seq": 0,
  "read_seq": 353,
  "unread": 3,
  "mention_seq": 340,
  "pinned": false,
  "muted": false
}
```

单聊、文件传输助手、应用会话和 AI 对话：

```json
{"id": 2048, "type": "direct", "peer_user": {"id": 17, "display_name": "张伟"}, "member_count": 2, "created_at": "2026-12-02T03:00:00.000Z",
 "max_seq": 88, "role": "member", "status": "active", "joined_seq": 0, "read_seq": 88, "unread": 0, "pinned": false, "muted": false}
{"id": 2101, "type": "self", "member_count": 1, "created_at": "2026-12-08T01:20:00.000Z",
 "max_seq": 6, "role": "member", "status": "active", "joined_seq": 0, "read_seq": 6, "unread": 0, "pinned": false, "muted": false}
{"id": 3001, "type": "app", "peer_app_id": 5, "member_count": 1, "created_at": "2026-12-20T01:00:00.000Z",
 "max_seq": 12, "role": "member", "status": "active", "joined_seq": 0, "read_seq": 11, "unread": 1, "pinned": false, "muted": true,
 "readonly_reason": "app_notice"}
{"id": 3120, "type": "app", "peer_app_id": 1, "title": "差旅住宿费按什么标准报销", "member_count": 1, "created_at": "2027-01-11T02:10:00.000Z",
 "max_seq": 2, "role": "member", "status": "active", "joined_seq": 0, "read_seq": 2, "unread": 0, "pinned": false, "muted": false}
```

## 角色与权限

| 操作 | 群主 | 群管理员 | 普通成员 |
| --- | --- | --- | --- |
| 发消息、@某人、引用回复 | 能 | 能 | 能；开启全员禁言后不能 |
| @所有人 | 能 | 能 | 不能 |
| 改群名、群公告 | 能 | 能 | 不能 |
| 开关全员禁言 | 能 | 能 | 不能 |
| 加人 | 能 | 能 | 能，不需审批 |
| 移出普通成员 | 能 | 能 | 不能 |
| 移出群管理员 | 能 | 不能 | 不能 |
| 设、取消群管理员 | 能 | 不能 | 不能 |
| 转让群主、解散群 | 能 | 不能 | 不能 |
| 撤回自己的消息 | 随时 | 随时 | 时限内（默认 2 分钟） |
| 撤回别人的消息 | 随时 | 随时 | 不能 |
| 提醒未读的人 | 自己发的、3 天内的消息 | 同左 | 同左 |
| 退出群聊 | 先转让群主 | 能 | 能 |
| 添加、停用群机器人 | 能 | 能 | 不能（[apps.md](apps.md)） |
| 开启群空间 | 能 | 不能 | 不能（[spaces.md](spaces.md#post-apiv1spaces)） |
| 置顶、免打扰、从列表移除 | 能 | 能 | 能 |

- 部门群没有群主，群管理员是该部门的部门管理员，成员由组织架构决定；能做的事见「部门群」。
- 群空间只有普通群能开；单聊、应用会话、文件传输助手不能开，部门群用部门空间（[spaces.md](spaces.md#post-apiv1spaces)）。
- 群里没有设头像的接口，客户端按群名显示默认头像。
- 权限在服务端逐个接口校验，不依赖客户端隐藏按钮。
- 撤回见 [../ws.md](../ws.md#msgrecall)；@所有人、@成员、全员禁言的校验见 [../ws.md](../ws.md#msgsend)。

## 写操作与 system 事件

群资料和成员的每次变化，都在会话里追加一条 `system` 消息（字段和显示见 [../messages.md](../messages.md#system)）。它和普通消息一样占序号，经 `msg.push` 推送，离线终端用 `sync.msgs` 补齐；客户端据此更新本地的会话资料，不另发 `event.push`。

| 接口 | system 事件 | 字段 | 推送给 |
| --- | --- | --- | --- |
| 建群 | `group_created` | `actor_id` 建群人；`user_ids` 其他初始成员（不含建群人） | 全部初始成员 |
| 加人 | `members_added` | `actor_id` 操作人；`user_ids` 实际新加入的人（已在群里的不算） | 原成员和新成员 |
| 移出成员 | `member_removed` | `actor_id` 操作人；`user_ids` 被移出的人 | 原成员，含被移出的人 |
| 退出群聊 | `member_left` | `actor_id` 退群的人 | 原成员，含退群人自己的全部终端 |
| 改群名 | `group_renamed` | `actor_id`；`name` 新群名 | 在群里的成员 |
| 改群公告 | `group_notice` | `actor_id`；`text` 新公告（清空时为空） | 在群里的成员 |
| 开关全员禁言 | `group_mute_all` | `actor_id`；`mute_all` 开启时为 true | 在群里的成员 |
| 转让群主 | `owner_transferred` | `actor_id` 原群主；`user_ids` 新群主 | 在群里的成员 |
| 账号停用时自动转让 | `owner_transferred` | 没有 `actor_id`（为 0）；`user_ids` 新群主 | 在群里的成员 |
| 设群管理员 | `admins_added` | `actor_id`；`user_ids` | 在群里的成员 |
| 取消群管理员 | `admins_removed` | `actor_id`；`user_ids` | 在群里的成员 |
| 解散群聊 | `group_dissolved` | `actor_id` 群主 | 全部成员 |
| 部门群的自动调整 | `group_created`、`members_added`、`member_removed`、`group_renamed`、`admins_added`、`admins_removed`、`group_dissolved` | 没有 `actor_id`（为 0），其余同上 | 同上 |
| 撤回（`msg.recall`） | `recall` | 见 [../ws.md](../ws.md#msgrecall) | 在会话中的成员 |
| 单聊、文件传输助手的获取或创建，个人设置，已读，提醒未读，转发 | 不生成 | — | — |

- 一个请求只改一项时只生成一条事件；`PATCH` 同时改几项时按群名、群公告、全员禁言的顺序依次生成。
- 请求没有改变任何状态时（例如把已是群管理员的人再设一次），不生成事件，照常返回成功。
- 操作人调用 REST 接口的终端也会收到这条 system 消息的 `msg.push`。
- 客户端收到这些事件时更新本地会话资料（群名、公告、全员禁言、群主、角色、人数、本人状态）。字段不够用时（例如加人后需要新成员的姓名），重新调「会话详情」或「成员列表」。

## 可见范围

- 新成员只能看到 seq 大于 `joined_seq` 的消息。`joined_seq` 取加入事件（`group_created` 或 `members_added`）的 seq 减 1，所以新成员能看到“某某邀请你加入了群聊”这一条；建群时的初始成员为 0。
- 退出、被移出时记下 `left_seq`，等于 `member_left` 或 `member_removed` 那条消息的 seq；之后只能看 `joined_seq` 之后、`left_seq` 以内的消息，不能发消息。会话仍留在本人的会话列表里，只读，能看之前的历史；本人可以「从列表移除」。离开以后群改名、换群主、增减成员、开关禁言、改公告都看不到，会话对象里的 `name` 是离开时的群名。
- 群解散时，每个在群里的成员的 `left_seq` 都是 `group_dissolved` 那条消息的 seq，`status` 改为 `dissolved`。
- 被重新拉回群时，`joined_seq` 改为新加入事件的 seq 减 1，`left_seq` 清空；上一段成员期间的历史不能再从服务端拉取（本机已缓存的保留）。
- `joined_seq`、`left_seq` 记在本人的成员记录里，按序号划定可见范围，不按时间换算。
- 这个范围同样用于 `sync.msgs`、历史分页、会话文件、转发、文件下载（[files.md](files.md)）、搜索（[search.md](search.md)）和 AI 总结（[ai.md](ai.md)）。

## 通讯录可见性

- **发起单聊**：发起人必须能在通讯录里看到对方（需求「通讯录可见性规则」：部门隔离、人员隐藏时“不能发起单聊”）；看不到返回 `not_found`。两人之间已有单聊时直接返回，不再判断。
- **单聊发消息**：双方任一方能在通讯录里看到另一方即可发送，这样被隐藏的人主动发起的单聊，对方可以回复；双方互相都看不到（例如两个部门后来被设为互相隔离）时返回 `forbidden`。
- **建群、加人**：只能选操作人在通讯录里看得到的人，普通成员拉人也一样；看不到、不存在或已停用的人返回 `not_found`，`details.user_ids` 列出这些 ID。
- **同群成员**：在群里收发消息、看成员列表、看已读名单不受可见性限制；群成员的姓名以「成员列表」为准，通讯录里取不到也能显示。从群成员发起单聊仍按上面“发起单聊”的规则判断。
- **部门群**：成员由组织架构决定，不受可见性规则影响。

## 从列表移除

任何会话（单聊、群聊、部门群、应用会话、文件传输助手）都能从本人的会话列表里移除，只影响本人。

- 做法：`PATCH /api/v1/convs/{conv_id}/settings` 传 `"hidden": true`，服务端把本人的 `hidden_seq` 记为本人当前能看到的最大序号（`max_seq`）。
- 列表：会话的 `max_seq` 不大于 `hidden_seq` 时，`sync.convs` 不返回它，客户端也不显示。
- 重新出现：会话有了新消息（含 system 消息），`max_seq` 超过 `hidden_seq`，就照常出现在列表里；客户端收到这个会话的 `msg.push` 时按 [../ws.md](../ws.md#msgpush) 的“本地没有这个会话”处理。已退出、被移出、已解散的会话不会再有本人能看到的新消息，移除后不再出现，重新被拉进群时除外。
- 多端：修改后向本人全部在线终端推 `event.push` 的 `conv_settings`（带 `hidden_seq`），各终端把它从列表里去掉；离线终端在下次 `sync.convs` 时同步。
- 不影响别的：服务端不删消息，成员身份、已读位置、置顶和免打扰都不变；桌面端本地缓存的消息保留，会话重新出现时照常显示。本人仍能在通讯录、搜索里找到它，打开后能看历史、发消息；移除的群从 [common-groups](#get-apiv1convscommon-groups) 取。
- 计算总未读数（托盘、图标角标）时，客户端不计已移除的会话。
- 想放回列表可以传 `"hidden": false`（`hidden_seq` 清零）。
- AI 对话的“删除”就是对它从列表移除（[ai.md](ai.md)），服务端按保留期保存。

## 部门群

每个部门自动有一个部门群（原型 Contacts“进入部门群”、GroupSettings“部门群”）。部门群是 `type` 为 `group`、带 `dept_id` 的群；部门对象的 `group_conv_id` 指向它（[org.md](org.md)）。

| 项目 | 规则 |
| --- | --- |
| 建立 | 新建部门时自动建立，根部门（本单位）也有；上线时为已有的部门各建一个。生成 `group_created`，`actor_id` 为 0 |
| 成员 | 该部门及全部下级部门里账号正常的人（人数同 [admin.md](admin.md) 部门对象的 `total_count`），一人多部门时在每个所属部门及其各级上级部门的群里都有 |
| 成员变化 | 新建人员、人员调入调出部门、部门移到别的上级下面、账号停用（退出全部部门群）和恢复（重新加入）时，由服务端自动加减成员，生成 `members_added`、`member_removed`（`actor_id` 为 0）；同一次后台操作引起的变化合并成一条事件。被移出的人状态为 `removed`，能看之前的历史 |
| 人数 | 不受 `group_max_members` 限制，根部门的部门群就是全单位；「即时通讯 · 同步、已读、撤回与群管理」按全单位的人数压测推送和已读 |
| 群名 | 跟随部门名称，部门改名时自动改并生成 `group_renamed`（`actor_id` 为 0）；不能手动改 |
| 群主 | 没有群主，`owner_id` 不出现；不能转让群主 |
| 群管理员 | 该部门的部门管理员（任命在该部门的；部门管理员都是该部门的直属成员，不再是直属成员时角色自动撤销，见 [admin.md](admin.md)），任命变化时自动调整并生成 `admins_added`、`admins_removed`（`actor_id` 为 0）；上级部门的部门管理员不自动成为下级部门群的群管理员；不能手动设、取消。没有部门管理员时就没有群管理员，见「待确认」3 |
| 成员不能做的 | 退出、拉人、移人 |
| 群管理员能做的 | 改群公告、开关全员禁言、@所有人、撤回任何人的消息、添加群机器人，和普通群的群管理员一样 |
| 解散 | 不能手动解散；部门删除后按“已解散”处理：生成 `group_dissolved`（`actor_id` 为 0），全部成员的状态改为 `dissolved`。部门要先移走全部人员才能删，所以删除时群里通常已经没有人，这时不再生成 `group_dissolved`（没有人看得到），以前的成员状态是 `removed` |
| 群文件 | 就是该部门的部门空间，不另开群空间：对部门群调 `POST /api/v1/spaces` 返回 409 `conflict`，`details.space_id` 为部门空间的 ID，客户端据此打开部门空间（[spaces.md](spaces.md#post-apiv1spaces)） |
| 本人设置 | 置顶、免打扰、从列表移除照常可用 |

- 部门群由「账号、组织与登录 · 组织、通讯录与可见性」维护：组织变化（含「管理后台与审计 · 管理后台接口」的人员、部门操作）提交后，异步调整部门群的成员、群名和群管理员，一般几秒内生效；建群、加减成员和生成 system 事件用本模块的内部服务（见「实现说明」）。
- 部门群的自动调整不另写操作日志，记在引起它的后台操作的日志里（[admin.md](admin.md)）。

## POST /api/v1/convs/direct

获取或创建与某人的单聊。通讯录“发消息”、资料卡、从群成员发起单聊都调它。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user_id` | number | 是 | 对方的用户 ID，不能是自己（和自己的会话用文件传输助手） |

响应：已有单聊时 200，新建时 201，响应体都是会话对象。

- 新建的单聊没有消息（`max_seq` 为 0），不生成 system 事件；对方在收到第一条消息的 `msg.push` 时才知道这个会话。
- 还没有消息的单聊不出现在 `sync.convs` 里。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 缺少 `user_id`，或是自己 | `fields` |
| `not_found` | 404 | 用户不存在、已停用，或你在通讯录里看不到他 | — |

## POST /api/v1/convs/self

获取或创建本人的文件传输助手（原型 Main 会话列表里的“文件传输助手”）。每人一个，第一次使用时建立；客户端从会话列表搜索、通讯录里点开“文件传输助手”时调用。请求没有请求体。

响应：已有时 200，新建时 201，响应体都是会话对象（`type` 为 `self`）。

- 用来在本人的电脑、手机、浏览器之间传消息和文件：能发 `text`、`image`、`file`、`sticker`，能做转发的目标，规则同单聊。
- 消息都是本人发的，不计未读；本人的其他终端照常收到 `msg.push`。没有已读名单和提醒未读。
- 新建时没有消息，不生成 system 事件，也不出现在 `sync.convs` 里，有了第一条消息后才出现；会话列表显示为“文件传输助手”。
- 可以置顶、免打扰、从列表移除，不能删除。

错误：只有通用错误码。

## POST /api/v1/convs/groups

建群。任何人都能建，建群人自动成为群主。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 否 | 群名，最多 30 字。不填时用建群人和 `user_ids` 前两位的姓名，以“、”连接，如“王强、赵磊、李娜”（原型“不填就用前三位成员的名字”） |
| `user_ids` | number[] | 是 | 除建群人以外的初始成员，至少 1 人；重复的 ID 和建群人自己会被忽略 |

响应 201：会话对象。同时生成 `group_created`，推送给全部初始成员。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | `user_ids` 为空，群名超长 | `fields` |
| `not_found` | 404 | 有成员不存在、已停用，或你在通讯录里看不到 | `user_ids`：这些人的 ID |
| `group_full` | 409 | 人数（含建群人）超过群人数上限 | `max_members`：当前的上限（`group_max_members`）；`member_count`：本次的人数 |
| `rate_limited` | 429 | 超过每人每分钟 20 次 | `retry_after`：秒 |

示例：

```http
POST /api/v1/convs/groups
Content-Type: application/json

{"name": "降级模式评审", "user_ids": [12, 21, 17, 23]}
```

## GET /api/v1/convs/{conv_id}

会话详情。收到不认识的 `conv_id` 的 `msg.push`、收到群资料变化的 system 消息、打开群设置时调用。

- 响应 200：会话对象。
- 已退出、被移出、群已解散的会话也能取，`status` 和 `readonly_reason` 说明原因；从列表移除的会话也能取，带 `hidden_seq`。

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 会话不存在，或你从没加入过 |

## PATCH /api/v1/convs/{conv_id}

改群名、群公告，开关全员禁言，只改请求里出现的字段。只有群主和群管理员能调。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 否 | 新群名，1 至 30 字；部门群不能改 |
| `notice` | string | 否 | 新群公告，最多 1000 字，按纯文本显示；空字符串表示清空 |
| `mute_all` | boolean | 否 | 全员禁言：开启后只有群主和群管理员能发言 |

响应 200：修改后的会话对象。

- 改群名生成 `group_renamed`，改公告生成 `group_notice`，开关全员禁言生成 `group_mute_all`；值没变的字段不生成事件。
- 原型群公告旁写着“修改后通知全体成员”：`group_notice` 推送给全体在群成员，客户端按 @所有人 的方式提醒，开了免打扰也提醒；不另外发通知。
- **全员禁言**（原型 Contacts“通知群 · 只有管理员可发言”）：开启后普通成员发消息返回 `conv_muted`，会话对象的 `readonly_reason` 为 `conv_muted`；群主、群管理员照常发言，应用、群机器人、群里 @AI 助手后 AI 的回答照常发出；撤回、已读、提醒未读不受影响。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 三个字段都没给；长度不对；不是群聊 | `fields` |
| `forbidden` | 403 | 你不是群主或群管理员；在部门群里改群名 | — |
| `not_member` | 403 | 你已退出、被移出，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## GET /api/v1/convs/{conv_id}/members

成员列表，含角色。用于群设置的成员管理、@ 成员选择、已读名单里显示姓名。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items[].user` | object | 成员（`UserRef`）；姓名不受通讯录可见性限制 |
| `items[].role` | string | `owner`、`admin`、`member` |
| `items[].disabled` | boolean | 账号已停用时为 true，否则不出现 |

- 不分页，一次返回全部在群成员（500 人约 30 KB）。
- 顺序：群主，群管理员，普通成员；同一角色内按入群先后。客户端可以自己再排序（原型通讯录有“按职务”“按姓名拼音”）。
- 单聊返回双方，应用会话和文件传输助手只返回本人。
- 职务、部门、在线状态不在这里，按用户 ID 从 [org.md](org.md) 取；取不到（通讯录里看不到的人）时只显示姓名。

```json
{"items": [
  {"user": {"id": 9, "display_name": "王强"}, "role": "owner"},
  {"user": {"id": 21, "display_name": "李娜"}, "role": "admin"},
  {"user": {"id": 17, "display_name": "张伟"}, "role": "admin"},
  {"user": {"id": 12, "display_name": "赵磊"}, "role": "member"}
]}
```

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `not_member` | 403 | 你已退出、被移出，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## POST /api/v1/convs/{conv_id}/members

加人。在群里的成员都能拉人，不需要审批。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user_ids` | number[] | 是 | 要加入的用户；已在群里的跳过 |

响应 200：修改后的会话对象。

- 实际加入了人时生成一条 `members_added`，`actor_id` 是操作人，`user_ids` 只含实际加入的人；全部已在群里时不生成事件。
- 新成员的 `joined_seq` 是这条事件的 seq 减 1，见「可见范围」。
- 以前退出或被移出、现在重新加入的人，按新成员处理。
- 部门群的成员由组织架构决定，不能手动加人。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | `user_ids` 为空；不是群聊 | `fields` |
| `forbidden` | 403 | 这是部门群 | — |
| `not_member` | 403 | 你已退出、被移出，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在；或有要加的人不存在、已停用、你在通讯录里看不到 | `user_ids`：这些人的 ID（只在后一种情况） |
| `group_full` | 409 | 加入后超过群人数上限 | `max_members`：当前的上限；`member_count`：当前人数 |

## DELETE /api/v1/convs/{conv_id}/members/{user_id}

移出一名成员。

- 群主可以移出群管理员和普通成员；群管理员只能移出普通成员；普通成员不能移人。
- 不能移出自己（用「退出群聊」），不能移出群主；部门群不能手动移人。
- 响应 204。生成 `member_removed`，被移出的人也会收到这条消息，并据此把会话标为 `removed`。
- 对方已经不在群里时返回 204，不生成事件。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 移出的是自己；不是群聊 | — |
| `forbidden` | 403 | 你没有权限：不是群主或群管理员，群管理员移出群管理员，要移出群主，或这是部门群 | — |
| `not_member` | 403 | 你已退出、被移出，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## PUT /api/v1/convs/{conv_id}/admins/{user_id}

把一名成员设为群管理员。只有群主能调；群管理员的人数不限。部门群的群管理员随部门管理员的任命自动变化，不能手动设。

- 响应 204，生成 `admins_added`。对方已经是群管理员时返回 204，不生成事件。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 对方是群主、不在群里，或账号已停用；不是群聊 | — |
| `forbidden` | 403 | 你不是群主；这是部门群 | — |
| `not_member` | 403 | 你已不在群里，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## DELETE /api/v1/convs/{conv_id}/admins/{user_id}

取消一名成员的群管理员。只有群主能调；部门群不能。

- 响应 204，生成 `admins_removed`。对方不是群管理员时返回 204，不生成事件。
- 错误同「设为群管理员」。

## POST /api/v1/convs/{conv_id}/transfer-owner

把群主转让给一名在群成员。只有群主能调；部门群没有群主。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user_id` | number | 是 | 新群主：在群里、账号没有停用、不是自己 |

- 响应 204，生成 `owner_transferred`（`actor_id` 原群主，`user_ids` 新群主）。
- 转让后原群主成为普通成员；新群主如果原来是群管理员，不再算群管理员。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 对方是自己、不在群里或账号已停用；不是群聊 | `fields` |
| `forbidden` | 403 | 你不是群主；这是部门群 | — |
| `not_member` | 403 | 你已不在群里，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## POST /api/v1/convs/{conv_id}/leave

退出群聊。

- 响应 204，生成 `member_left`；本人状态变为 `left`，会话留在列表里，只读。
- 群主要先转让群主才能退出（原型 GroupSettings“群主要先转让群主才能退出”）。
- 部门群不能退出：离开部门后自动移出。不想看到它可以「从列表移除」或开免打扰。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 不是群聊 | — |
| `forbidden` | 403 | 这是部门群 | — |
| `owner_must_transfer` | 409 | 你是群主，要先转让群主 | — |
| `not_member` | 403 | 你已经不在群里，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## POST /api/v1/convs/{conv_id}/dissolve

解散群聊（原型 GroupSettings“解散群聊”）。只有群主能调；部门群不能手动解散。

- 响应 204，生成 `group_dissolved`，推送给全部在群成员。
- 解散后：所有人状态变为 `dissolved`，不能再发消息，也不能再改群资料和成员；成员仍能看解散前的历史，只读（原型“解散后聊天记录仍按保留期限存档”）；消息、文件照常存档，按保留期清理。
- 群里的机器人随群停用（[apps.md](apps.md)）；开过群空间的，空间状态变为 `group_dissolved`，原群主保留只读，其他成员不能再访问，系统管理员可以在后台删除整个空间（[spaces.md](spaces.md#空间状态)）。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 不是群聊 | — |
| `forbidden` | 403 | 你不是群主；这是部门群 | — |
| `not_member` | 403 | 你已不在群里，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## PATCH /api/v1/convs/{conv_id}/settings

本人对会话的设置：置顶、免打扰、从列表移除。只改请求里出现的字段，这样两个终端同时改不同的开关不会互相覆盖。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `pinned` | boolean | 否 | 置顶 |
| `muted` | boolean | 否 | 免打扰 |
| `hidden` | boolean | 否 | `true` 从列表移除：`hidden_seq` 记为本人当前能看到的最大序号；`false` 放回列表：`hidden_seq` 清零 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `pinned` | boolean | 修改后的置顶状态 |
| `muted` | boolean | 修改后的免打扰状态 |
| `hidden_seq` | number | 修改后的“从列表移除”序号，0 表示没有移除 |

- 修改后服务端向本人全部在线终端推送 `event.push`（`kind` 为 `conv_settings`，见 [../ws.md](../ws.md#conv_settings)），含发起修改的终端；离线终端在下次 `sync.convs` 时拿到。
- 免打扰只影响提醒（不弹窗、不响铃），消息照常接收、计入未读；@本人、@所有人、群公告、提醒未读仍提醒（原型 GroupSettings、Settings）。
- 置顶的会话数不限。
- 从列表移除的规则见「从列表移除」。

```json
{"hidden": true}
```

```json
{"pinned": false, "muted": false, "hidden_seq": 356}
```

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 三个字段都没给 | — |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## GET /api/v1/convs/{conv_id}/messages

历史消息，向上翻页。浏览器端打开会话时取最近 50 条、向上滚动时再取更早的；手机端也可以用。按序号补齐新消息用 [`sync.msgs`](../ws.md#syncmsgs)。

也可以按消息 ID 取：客户端打开会话时，用它重新取屏幕上卡片消息的最新内容，弥补丢失的 `card_updated` 推送（[../open.md](../open.md)）。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `before_seq` | number | 否 | 返回 seq 小于它的消息；不传表示从本人可见的最新一条开始 |
| `limit` | number | 否 | 本页最多条数，默认 50，最大 200。一页编码后超过约 1 MB 时提前截断，至少有一条，还有没有以 `has_more` 为准 |
| `msg_ids` | string | 否 | 按消息 ID 取，逗号分隔，最多 50 个，也按约 1 MB 截断；传了它就不能再传 `before_seq`、`limit` |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | Message[] | 翻页时是 `before_seq` 之前最近的若干条；按 ID 取时是找到的那些，不在本会话或不在本人可见范围的 ID 直接略过。都按 seq 升序 |
| `has_more` | boolean | 为 true 表示更早还有消息，用 `items[0].seq` 作 `before_seq` 继续翻（从本机已有的消息往前翻时，用其中最小的 `seq`，不是显示在最前面那条的：补传的降级消息序号大、时间早）。按 ID 取时为 true 表示太大没有给全：去掉已经返回的，用剩下的 ID 接着取 |

- 只返回本人可见范围内的消息（见「可见范围」）；翻到 `joined_seq` 或保留期截止处时 `has_more` 为 false。
- 已撤回的消息照常返回，不带 `content`，带 `recalled`。
- 已退出、被移出、群已解散的会话也能翻，范围到 `left_seq` 为止。
- 这里不用通用的 `cursor` 分页，因为序号本身就是游标。

```
GET /api/v1/convs/1031/messages?msg_ids=0193f2d0-1b2c-7a8e-9c4d-5e6f7a8b9c0d,0193f2d4-6a7b-7c8d-9e0f-1a2b3c4d5e6f
```

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 参数不是正整数，`limit` 超过 200；`msg_ids` 超过 50 个、不是 UUID，或和 `before_seq`、`limit` 一起传 |
| `not_found` | 404 | 会话不存在，或你从没加入过 |
| `rate_limited` | 429 | 超过每人每分钟 600 次，`details.retry_after` 为秒 |

## POST /api/v1/convs/{conv_id}/messages/{msg_id}/remind

单独提醒还没读这条消息的人（原型 ChatActions 已读名单里的“单独提醒未读的人”）。发送者在已读名单里对未读的成员一键提醒，可以提醒全部，也可以只选几个。

谁能调：这条消息的发送者，限群聊（已读名单只在群聊里有），本人在群中。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user_ids` | number[] | 否 | 要提醒的人；不填或为空表示全部未读的人。只提醒其中在会话中、还没读这条消息的成员，其余忽略 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user_ids` | number[] | 实际提醒的人 |
| `online_count` | number | 其中当时有在线终端、已经推送到的人数 |

```json
{"user_ids": [12, 30, 45, 51], "online_count": 3}
```

规则：

- 只能提醒自己发的、3 天内的消息（按消息的 HLC 时间算）；已撤回的消息、`system` 消息不能提醒。
- “未读的人”按已读指针算：`joined_seq` 小于这条消息的 seq、`read_seq` 小于它、不是发送者的在会话中成员；账号已停用的人跳过。
- 同一条消息 30 分钟内只能提醒一次，不论这次提醒了谁。没有需要提醒的人时返回 200、`user_ids` 为空，不计入这 30 分钟。
- 只推给被提醒的人当时在线的终端：`event.push` 的 `msg_remind`（[../ws.md](../ws.md#msg_remind)），客户端弹强提醒，开了免打扰也提醒。不在线的不补发。
- 不产生聊天消息，不生成 system 事件，不写操作日志。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 不是群聊；消息是 `system` 消息或已撤回 | `fields`：不是群聊时 `conv_id` 为 `not_group`；`msg_id` 为 `system` 或 `recalled` |
| `forbidden` | 403 | 这条消息不是你发的 | — |
| `remind_expired` | 403 | 消息发出超过 3 天 | `limit_seconds`：时限，秒 |
| `not_member` | 403 | 你已退出、被移出，或群已解散 | `status` |
| `not_found` | 404 | 会话或消息不存在，或不在你的可见范围内 | — |
| `rate_limited` | 429 | 这条消息 30 分钟内已经提醒过 | `retry_after`：秒 |

## POST /api/v1/convs/{conv_id}/forward

转发本会话里的消息（原型 ChatActions 的“转发”“多选”）。服务端按消息 ID 从本会话取原内容写入目标会话，防止伪造他人发言。

- **逐条转发**（`mode` 为 `each`）：每条消息在每个目标会话里成为一条新消息，发送者是转发人。
- **合并转发**（`mode` 为 `merged`）：所选消息打包成一条 `chat_record` 消息（[../messages.md](../messages.md#chat_record)），每个目标会话一条。

谁能调：本会话的会话成员（含已退出、被移出、群已解散的），只能转发本人可见范围内的消息。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `id` | string | 是 | 请求 ID：客户端生成的 UUIDv7；重试时用同一个，服务端 24 小时内对同一个人的同一 `id` 只执行一次，返回第一次的结果 |
| `msg_ids` | string[] | 是 | 要转发的消息，1 到 100 条，都在本会话里；顺序不限，服务端按原来的显示顺序处理 |
| `mode` | string | 是 | `each` 逐条转发，`merged` 合并转发 |
| `target_conv_ids` | number[] | 是 | 目标会话，1 到 9 个，不能重复；可以是本会话 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items[].conv_id` | number | 目标会话，顺序同 `target_conv_ids` |
| `items[].msg_ids` | string[] | 写入的新消息 ID，按写入顺序；失败时不出现 |
| `items[].err` | object | 这个目标失败的原因（`code`、`msg`、`details`），错误码同 `msg.send`；成功时不出现 |

```json
{"id": "0193f2f0-2a3b-7c4d-8e5f-6a7b8c9d0e1f", "msg_ids": ["0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60", "0193f2c3-5d6e-7f80-9a1b-2c3d4e5f6a7b"], "mode": "merged", "target_conv_ids": [2048, 1101]}
```

```json
{"items": [
  {"conv_id": 2048, "msg_ids": ["0193f2f0-3b4c-7d5e-8f60-7a8b9c0d1e2f"]},
  {"conv_id": 1101, "err": {"code": "conv_muted", "msg": "全员禁言中，只有群主和群管理员可以发言"}}
]}
```

能转发哪些消息：

| 原消息 | 逐条转发 | 合并转发 |
| --- | --- | --- |
| `text` | 成为新的 `text`，只保留正文；@ 和引用回复去掉 | 能 |
| `image`、`file`、`sticker` | 成为同类型的新消息；文件由服务端为目标会话新建文件记录（[files.md](files.md#在消息里使用文件)）；引用回复去掉 | 能 |
| AI 助手的回答（带 `ai`） | 成为 `markdown`，`ai` 复制原内容，`forwarded` 为 true、去掉 `reply_to`，与 [ai.md](ai.md) 的转发 AI 内容相同；知识库回答保留出处，收到的人没有该文件权限时点不开 | 能，条目的 `ai` 同左 |
| `chat_record` | 成为新的 `chat_record`，内容照原样，其中的文件为目标会话新建文件记录 | 能，条目只保留标题 |
| 其他 `markdown`、`link`、`card` | 不能（发送者是应用或机器人，换成转发人发出会丢掉来源）；请用合并转发 | 能 |
| `system`、已撤回的、文件还没补传的降级消息 | 不能 | 不能 |

规则：

- 所选消息里有不在本会话、不在本人可见范围的，返回 `not_found`；有不能转发的，返回 `invalid_request`，`details.msg_ids` 列出这些 ID，一条都不转发。
- 内容太多时也返回 `invalid_request`，`details.fields.msg_ids` 为 `too_large`，一条都不转发：合并成的一条消息编码后不能超过 256 KB，逐条转发到一个会话的合计不能超过 1 MB。客户端提示“内容太多，请分几次转发”。
- 每个目标单独校验和写入，互不影响：转发人必须能在目标会话发消息，规则和错误码同 `msg.send`（不在会话中 `not_member`、全员禁言 `conv_muted`、单聊对方停用 `peer_disabled`、应用会话 `forbidden`，[../ws.md](../ws.md#msgsend)）。目标不能是应用会话（含 AI 对话）。
- 写入的消息 ID 由服务端生成，`sender_kind` 为 `user`、`sender_id` 是转发人，`origin` 为 `online`；逐条转发时按原来的显示顺序依次写入。新消息照常推送给目标会话的成员，含转发人自己的全部终端（发起请求的终端也收到 `msg.push`）。
- 转发出去的消息不再提醒原来被 @ 的人，也不触发 @AI 助手。
- 只转发一条消息时，客户端也可以不调本接口，直接用 `msg.send` 把原内容作为新消息发出（文件填原文件 ID，服务端为目标会话新建文件记录）；这种方式走发送队列，只能发 `msg.send` 允许的类型，适合单条转发文字、图片、文件、表情。多选、合并转发和转发 AI 回答必须用本接口。
- 会话总结（不是消息）的转发用 [ai.md](ai.md) 的转发接口。

错误（整个请求失败时）：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 字段缺失或格式不对；`msg_ids` 为空或超过 100 条；目标为空、超过 9 个或重复；`mode` 不对；有不能转发的消息；内容太多 | `fields`；`msg_ids`：不能转发的消息 |
| `not_found` | 404 | 本会话不存在或你从没加入过；有消息不在本会话或不在你的可见范围内 | `msg_ids`（只在后一种情况） |
| `conflict` | 409 | 这个 `id` 已被你用于另一次内容不同的转发 | — |
| `rate_limited` | 429 | 超过每人每分钟 20 次，或每分钟 10 MB，或逐条转发的文件、图片太多（见「频率限制」） | `retry_after`：秒 |

## GET /api/v1/convs/{conv_id}/reads

全部在会话中的成员的已读位置。打开会话时调一次，客户端自己算每条消息的已读人数和已读、未读名单；之后的变化由 `read.push` 推送（先发 `conv.watch` 再调本接口，见 [../ws.md](../ws.md#convwatch)）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items[].user_id` | number | 成员 |
| `items[].read_seq` | number | 该成员已读到的序号 |
| `items[].joined_seq` | number | 该成员加入时的序号 |

```json
{"items": [
  {"user_id": 9, "read_seq": 356, "joined_seq": 0},
  {"user_id": 21, "read_seq": 356, "joined_seq": 0},
  {"user_id": 12, "read_seq": 340, "joined_seq": 0},
  {"user_id": 30, "read_seq": 350, "joined_seq": 344}
]}
```

客户端计算（技术设计「已读用指针而非回执表」「已读回执」）：

- 对 seq 为 s 的一条消息，**应读的人**是 `joined_seq < s`、且不是该消息发送者的成员；其中 `read_seq ≥ s` 的是**已读**，其余是**未读**。
- 单聊：对方 `read_seq ≥ s` 显示“已读”，否则“未读”。
- 群聊：显示“N 人已读”，点开显示已读、未读名单（原型 ChatActions）。名单的姓名取自「成员列表」，在线状态取自 [org.md](org.md)；名单按成员列表的顺序排列，不显示阅读时间。
- 自己发的消息，未读名单下方有“单独提醒未读的人”，调「提醒未读」接口。
- 已退出的人不在 `items` 里，不计入已读或未读。
- 500 人的群约 20 KB。只给 `active` 的成员调。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `not_member` | 403 | 你已退出、被移出，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## GET /api/v1/convs/{conv_id}/files

会话里发过的文件（`kind` 为 `file` 的消息），按时间倒序。用于群信息里的“群文件”（原型 Main）。部门群的群信息里另有“打开部门空间”（[spaces.md](spaces.md)）。

查询参数：`limit`（默认 50，最大 200）、`cursor`（首页不传）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items[].msg_id` | string | 这条文件消息的 ID |
| `items[].seq` | number | 这条消息的序号，点击后跳到消息 |
| `items[].sender_kind`、`items[].sender_id` | string、number | 发送者，含义同消息对象 |
| `items[].file` | object | 文件引用（`id`、`name`、`size`、`mime`），见 [../messages.md](../messages.md#文件引用) |
| `items[].created_at` | string | 消息写库时间 |
| `next_cursor` | string | 下一页游标；为空或不出现表示没有更多 |

- 只列本人可见范围内、没有撤回的文件消息；图片、表情和聊天记录里的文件不列。
- 下载、预览见 [files.md](files.md)；群空间的文件见 [spaces.md](spaces.md)。

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 会话不存在，或你从没加入过 |

## GET /api/v1/convs/common-groups

与某人的共同群组，用于通讯录资料卡（原型 Contacts“共同群组”）。`user_id` 传本人的 ID 时，返回本人在的全部群，包括从列表移除的（`sync.convs` 不返回它们），“我的群组”、搜群名和建群选人时用。

查询参数：`user_id`（必填）。

响应 200：本人和对方都在其中（都是 `active`）的群，含部门群，按群名排序。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items[].id` | number | 会话 ID |
| `items[].name` | string | 群名 |
| `items[].member_count` | number | 当前成员数 |

```json
{"items": [{"id": 1024, "name": "信息技术部", "member_count": 23}, {"id": 1101, "name": "项目周会", "member_count": 12}]}
```

| code | HTTP | 含义 |
| --- | --- | --- |
| `invalid_request` | 400 | 缺少 `user_id` |

## 账号停用时的群主转让

需求「组织架构」：人员离职时禁用账号，“其建立的群自动转交给群内其他管理员”。由「管理后台与审计 · 管理后台接口」的停用账号操作（[admin.md](admin.md)）在同一事务里触发，本模块提供内部服务，不对客户端开放接口。

- 范围：被停用的人当前担任群主的、没有解散的群。部门群没有群主，不涉及；被停用的人按「部门群」的规则自动移出部门群。
- 新群主的人选：
  1. 该群的群管理员里，入群最早（`joined_seq` 最小，相同时取用户 ID 小的）、账号没有停用的一位；
  2. 没有群管理员时，转给入群最早、账号没有停用的普通成员；
  3. 群里没有别的可用成员时不转让，群保持原样。
- 每个群生成一条 `owner_transferred`：没有 `actor_id`（为 0），`user_ids` 为新群主。客户端显示“原群主账号已停用，群主已转给李娜”（[../messages.md](../messages.md#system)）。
- 被停用的人留在普通群里，成为普通成员，成员列表里 `disabled` 为 true，不自动移出；他发过的消息照常保留。
- 与被停用的人的单聊：对方那一侧的 `readonly_reason` 为 `peer_disabled`，发消息返回 `peer_disabled`；历史照常可看。
- 操作日志由停用账号操作写一条 `admin.user.disable_cleanup`，转让了哪些群写在详情里（[admin.md](admin.md)）；不为每个群另写日志。

## 规则

### 数量与长度

| 项目 | 限制 |
| --- | --- |
| 群成员 | 系统设置 `group_max_members`，默认 500，含群主，范围 50–1000；系统管理员在后台「消息与文件设置」里调（[admin.md](admin.md#消息与文件设置)）。调小后已超出的群不受影响，只是人数降到上限以下之前不能再加人。部门群不受这个限制 |
| 群名 | 1 至 30 字 |
| 群公告 | 最多 1000 字，纯文本 |
| 群管理员 | 不限人数 |
| 转发 | 一次最多 100 条消息、9 个目标 |

### 操作日志

- 本组接口都是用户在客户端的聊天操作，不写操作日志：群资料和成员的变化已作为 system 消息保存在会话里。
- 系统管理员、部门管理员在客户端里做这些操作时也按普通用户处理，不写；操作日志只记后台的管理操作（[audit.md](audit.md)）。
- 账号停用引起的群主转让、组织变化引起的部门群调整，记在引起它的后台操作的日志里，见上文。

### 频率限制

| 对象 | 限额 | 超出时 |
| --- | --- | --- |
| 建群 | 每人每分钟 20 次 | 429 `rate_limited` |
| 转发 | 每人每分钟 20 次；内容合计每分钟 10 MB；逐条转发的文件和图片每分钟 300 个，没用完的最多攒到 900 个（`msg.send`、`sync.offline` 用已经发过的文件、图片也算在这 300 个里，刚上传第一次用的不算，见 [../ws.md](../ws.md#频率限制)）。后两项发到几个会话就算几份 | 429 `rate_limited`，`retry_after` 为还要等的秒数 |
| 历史消息（翻页和按 ID 取合计） | 每人每分钟 600 次 | 429 `rate_limited` |
| 建群、改群资料、加人、移人、设或取消群管理员、转让群主、退群、解散、转发、提醒未读、改本人的会话设置，以及 [ai.md](ai.md) 的转发、新建、重命名、删除 AI 对话 | 每人同时进行 6 个，合计 | 429 `rate_limited` |
| 提醒未读 | 同一条消息 30 分钟 1 次 | 429 `rate_limited`，`retry_after` 为还要等的秒数 |

其他接口没有单独的限额；发消息的限额见 [../ws.md](../ws.md#频率限制)。

### 降级模式

降级模式下服务端不可达，本组接口都不可用：建群、改群成员和群资料、撤回、转发、提醒未读、从列表移除都不能做（技术设计「直连收发」）。客户端在降级状态下隐藏这些入口或显示“服务器连接中断，暂不能操作”。

降级期间直连收发和恢复后的补传只限单聊、群聊和文件传输助手；应用会话（含 AI 对话）和已解散的群不能补传，全员禁言、成员身份按补传时的规则判断，见 [../offline.md](../offline.md)。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **停用账号的单聊**：不能再给已停用的账号发消息，返回 `peer_disabled`（对方已离职，消息没人看）。
- **群公告的提醒方式**：按 @所有人 的方式提醒，开了免打扰也提醒，不另发通知（对应原型“修改后通知全体成员”）。
- **群名和群公告的长度**：群名 1–30 字，群公告 1000 字；不填群名时用建群人和前两位成员的姓名（原型“前三位成员”）。
- **已读名单的顺序**：按成员列表的顺序，不提供阅读时间（已读用指针，没有每人每条消息的阅读时间）。
- **未读数的口径**：不计本人发的、system 消息和已撤回的消息；发消息不推进本人的 `read_seq`（与客户端“未读”的直觉一致）。
- **群文件只列文件**：不列图片和表情（原型“群文件”里只有文档）。
- **置顶数量**：不限（需求和原型都没限制）。
- **提醒未读的时限和间隔**：只能提醒 3 天内的消息，同一条消息 30 分钟内只能提醒一次（避免反复打扰）。
- **转发的数量**：一次最多 100 条消息、9 个目标，每人每分钟 20 次（与 AI 转发的目标数一致）。
- **转发的幂等时间**：同一 `id` 24 小时内只执行一次（覆盖客户端重试）。

## 实现说明

- 数据存放（`server/internal/im`，`imserver migrate` 建表）：conversations、conversation\_members、messages，按技术设计「数据模型」建，另有几处技术设计没写的：
  - conversation\_members 补 `status` 列（`active`、`left`、`removed`、`dissolved`），退出、被移出、解散后成员行保留，可见范围是 (`joined_seq`, `left_seq`]；`left_name` 列在离开时记下群名，重新加入时清空，加这一列以前离开的仍用现在的群名；
  - 文件传输助手每人一个，借 `direct_key` 唯一（值为“本人 ID:本人 ID”）；
  - conversations 补 `created_at`、`updated_at`；群公告的列由「即时通讯 · 同步、已读、撤回与群管理」加；
  - messages 先建好撤回的三列（`recalled_at`、`recalled_by`、`recalled_by_kind`），降级补传的 `p2p_sig` 由「降级模式」加。
- `POST /api/v1/convs/direct`：
  - 只在新建时判断对方是否存在、停用、看得到；已有的单聊直接返回 200，对方停用时靠 `readonly_reason` 说明（和接口桩一致，见待确认 1）。
  - 两人同时发起时只建一个，后到的拿到先建的那个（200）。
- `POST /api/v1/convs/groups`：
  - 群名去掉首尾空白后再判断长度，空白的群名按没填处理。
  - 按 `invalid_request`、`rate_limited`、`group_full`、`not_found` 的顺序检查；`not_found` 的 `details.user_ids` 按请求里的顺序。
  - 群人数上限取后台消息与文件设置的 `group_max_members`（默认 500），改了从下一次建群、拉人起生效。
  - 建群、加成员、写 `group_created`（seq 1）在一个事务里，提交后把这条 system 消息推给全部初始成员的在线终端（含建群人的全部终端）；`group_created` 的 `user_ids` 按请求里的顺序，去掉重复和建群人。
- 「通讯录可见性」：看不到的人，同在某个群里（已离开的不算），或对方在和你的单聊里发过消息时，资料卡只显示姓名（[org.md](org.md) 的 `limited`）。
- `GET /api/v1/convs/{conv_id}`：`conv_id` 不是正整数时也回 `not_found`。会话对象各字段的取法同 [ws.md](../ws.md#实现说明) 的 `sync.convs`。
- `GET /api/v1/convs/{conv_id}/messages`：
  - `before_seq` 大于本人可见的最大序号时，按从最新一条开始处理；
  - 每批从库里取 50 条，内容合计够 1 MB 就不再取，`sync.msgs` 一样；
  - `msg_ids` 为空、超过 50 个或有不是 UUIDv7 的回 `invalid_request`（`fields.msg_ids` 为 `invalid`），和 `before_seq`、`limit` 一起传时 `fields.msg_ids` 为 `conflict`。
- `GET /api/v1/convs/{conv_id}/reads`：`items` 按用户 ID 排序。发消息不会推进发送者本人的 `read_seq`，客户端算已读时本来就不把发送者算作应读的人。
- `PATCH /api/v1/convs/{conv_id}/settings`：
  - 三个字段都没给时回 `invalid_request`，不带 `details`；
  - 已退出、被移出、已解散的会话也能改，`hidden` 为 true 时记 `left_seq`；
  - 已移除的再传 `hidden: true`，`hidden_seq` 更新为当时的最大序号；
  - 值没有变化也推 `conv_settings`，响应和推送的是修改后从库里读出的值（含别的终端并发改的）。
- `PATCH /api/v1/convs/{conv_id}`：
  - 群名、群公告去掉首尾空白后再判断长度；群名为空时 `fields.name` 为 `required`，超长为 `too_long`；三个字段都没给时 `fields.body` 为 `empty`；不是群聊时 `fields.conv_id` 为 `not_group`；
  - 依次检查：参数 → 在会话中 → 是群聊 → 群主或群管理员 → 部门群不能改群名（传了 `name` 就回 `forbidden`，不管值变没变）；
  - 锁住会话行后再比较新旧值，并发修改不会重复生成事件；
  - 群公告存在会话行上（正文、最后修改人、修改时间）；已离开的人的会话对象不带 `notice`。
- `GET /api/v1/convs/{conv_id}/members`：同一角色内按入群时的序号、再按用户 ID 排；通讯录里查不到的人 `display_name` 为空、`disabled` 为 true。
- `POST /api/v1/convs/{conv_id}/members`：
  - `user_ids` 去重；已在群里的人先排除，不论操作人在通讯录里看不看得到；剩下的人有不能加的就整个请求回 `not_found`，一个也不加；
  - 不是群聊时 `fields.conv_id` 为 `not_group`；
  - 锁住会话行后按最新的成员再排除一次、再判断人数上限，并发加人不会超员；人数上限取消息与文件设置的 `group_max_members`；
  - 新成员（含重新加入的）`read_seq` 记为 `joined_seq`，上一段成员期间留下的“@我”不再显示。
- `DELETE /api/v1/convs/{conv_id}/members/{user_id}`：`user_id` 不是正整数时回 `invalid_request`（`fields.user_id` 为 `invalid`），是自己时为 `self`；权限在锁住会话行后按最新的角色再判断一次。
- `PUT`/`DELETE …/admins/{user_id}`：`user_id` 不是正整数时 `fields.user_id` 为 `invalid`；设群管理员时对方已停用为 `disabled`、不在群里为 `not_member`、是群主为 `owner`；取消时对方不是群管理员（含不在群里、是群主）一律返回 204，不生成事件。
- `POST …/transfer-owner`：`fields.user_id` 依次为 `required`（缺少或不是正整数）、`self`、`disabled`（不存在或已停用）、`not_member`。
- `POST …/leave`：并发退群、被移出后再退，返回 204，不再生成事件。
- `POST …/dissolve`：群机器人每次推送时看群的当前状态，解散后立即返回 `not_found`；群空间的状态按群的当前状态算，解散后立即生效（[spaces.md](spaces.md#实现说明)）。
- 「部门群」（`server/internal/im/deptgroups.go`）：
  - 在 im-server 里对账：拿现在的组织数据（部门、账号状态、所属部门、部门管理员）和全部部门群比，有差别的群各用一个事务改好。启动时和每分钟各对一次，补上漏掉的通知、出错没有做完的，和 `imctl` 建的部门。
  - 已有的库升级以后，第一次启动时给全部部门补建，不用执行命令；中途停下来，下次启动接着建没建的。有的群出错时继续做其他群，过一会儿再试出错的，错误写在服务日志里。
  - 每个群的事务先锁会话行，再核对组织变更序号，和算的时候不一样就放弃，重新读组织数据再算。事务里不锁人员和部门的行，后台可以同时修改。
  - 几种变化一起发生时，事件依次是改名、移出、加入、取消群管理员、设群管理员。刚离开的人收不到后面几条，刚加入的人收不到前面几条。
  - `group_created`、`members_added`、`member_removed` 的 `user_ids` 列出全部人，全单位的群会很长（3000 人约 20 KB），客户端显示姓名时自己截短；新部门还没有人时也建群，这时 `group_created` 没有 `user_ids`。
- 账号停用时的群主转让：内部服务 `im.Service.TransferOwnedGroups`，返回转让了的群和新群主，供停用操作写日志；每个群各用一个事务，在停用账号提交之后调用（见「待确认」2）。
- `POST …/messages/{msg_id}/remind`：
  - 请求体可以不带；`msg_id` 不是 UUIDv7 时回 `not_found`；
  - 依次检查：在会话中 → 是群聊 → 消息在本会话、在本人可见范围内 → 不是 `system` → 没撤回 → 是本人发的 → 3 天内 → 算未读的人 → 30 分钟；
  - 30 分钟的限制按消息计数放 Redis（令牌桶，每条消息 1 次、30 分钟补满），Redis 不可用时放行；`retry_after` 和 `Retry-After` 至少 1 秒；
  - `online_count` 是本进程上有连接的人数（网关单活）。
- `GET …/files`：
  - `next_cursor` 是上一页最后一条的序号，客户端当作不透明字符串原样传回；`cursor` 不是正整数时 `fields.cursor` 为 `invalid`，`limit` 不在 0 到 200 之间时 `fields.limit` 为 `invalid`；
  - 已退出、被移出、已解散的人也能列自己可见范围内的文件；
  - 迁移 000019 给 messages 加 (conv_id, kind, seq) 索引，按类型倒序翻页时不用扫别的消息；
  - 用户发文件消息要等「文件与截图 · 文件上传、加密存储与下载」接上 `msg.send`，在那之前列表是空的。
- `POST …/forward`：
  - 用户、应用（“公告助手”和第三方应用）、AI 助手和群机器人发的消息都已按上表接上。用户转发来的 AI 内容（`ai.forwarded` 为 true）可以再转发，规则和 AI 助手的回答相同；会话总结仍是 `text`。
  - 带文件的消息（含链接的配图；逐条转发的聊天记录看各条目）：转发人对其中每个文件都要有访问权限（[files.md](files.md#访问权限)），否则这条按“不能转发”处理，例如已退群的人转发群里的文件、文件还没补传的降级消息。写入每个目标时，在同一事务里为目标会话新建文件记录（上传人记为转发人），写回新的 `file.id`。
  - 检查顺序：字段 → 来源会话的成员资格 → 请求 ID 是否已执行过 → 每分钟 20 次 → 消息是否在可见范围内（`not_found`）→ 能不能转发（`invalid_request`）→ 大小（`invalid_request`）→ 文件和图片的个数 → 每分钟 10 MB → 逐个目标。逐条转发时，选中的聊天记录存在库里的内容合计超过 2 MB 的，在取消息以前就按 `too_large` 返回，所以可能比 `not_found` 先。重试返回第一次的结果，不计入频率限制。
  - `fields` 的原因：`id` 为 `required`、`invalid`；`msg_ids` 为 `required`、`too_many`、`invalid`、`duplicate`；`mode` 为 `required`、`invalid`；`target_conv_ids` 为 `required`、`too_many`、`invalid`（不是正整数）、`duplicate`。内容太多时 `msg_ids` 为 `too_large`。
  - 判断“内容不同”时，`msg_ids` 不计顺序，`target_conv_ids` 计顺序。
  - 每个目标的消息在一个事务里写完；新消息的 ID 由转发人、请求 ID、目标会话和序号算出（时间部分取请求 ID 的）。写库出错时整个请求返回 500、不记结果，客户端用同一个 `id` 重试，已写好的目标不会再写、不再推送。
  - 记录在表 `forward_requests`（迁移 000020），这个人下一次转发时删掉超过 24 小时的。
  - 聊天记录的标题按来源会话取：群聊用群名，单聊用两人的姓名，文件传输助手用本人的姓名；应用会话用应用名称。`content_text` 是标题和各条目的文字，每行一条，供搜索使用；最多 60000 字节，超出的部分搜不到，消息内容不受影响。
- `POST /api/v1/convs/self`：两个终端同时第一次调用时只建一个，后到的返回 200。
- `GET /api/v1/convs/common-groups`：`user_id` 缺少或不是正整数时回 `invalid_request`（`fields.user_id` 为 `required`）；对方不存在时返回空列表；群名相同的按会话 ID 排。
- 序号：发消息时在同一事务里 `UPDATE conversations SET max_seq = LAST_INSERT_ID(max_seq + 1)`，会话行锁让同一会话的写入串行，序号连续无空洞；消息 ID 重复（含并发重发）时整个事务回滚、分配的序号作废，返回已有的那条。

## 待确认

1. **已有单聊的 `POST /api/v1/convs/direct`**：「错误」表没说已有单聊时是否也判断对方停用、看不到。现在和接口桩一样直接返回已有的单聊，让用户从资料卡也能打开和已离职同事的聊天记录（只读）；也可以改为一律按表回 `not_found`，那样只能从会话列表打开。
2. **账号停用和群主转让是否同一事务**：「账号停用时的群主转让」写的是在停用账号的同一事务里触发。现在的内部服务在停用提交之后逐个群转让，每个群一个事务，和加人、移人一样锁住会话行；某个群失败时已转让的不回退，再停用一次会接着转让仍由该账号担任群主的群（[admin.md](admin.md#post-apiv1adminusersuser_iddisable)）。手动转让时锁住对方的账号状态，对方正在被停用的，等停用结束后拒绝，不会把群主转给停用的人。如果必须同一事务，需要「管理后台与审计 · 管理后台接口」把事务交给本模块。
3. **全单位的部门群没有人管**：根部门没有任命部门管理员时，全单位的部门群就没有群管理员，谁都能发言，也没有人能开全员禁言、撤回别人的消息、改群公告。现在按上面的规则照做；想有人管，给根部门任命部门管理员即可（要是直属根部门的人）。也可以改为新建时就开全员禁言。
   - 任何一级部门都可能碰到的另一种情况：部门群开着全员禁言，最后一名群管理员停用、调走或被撤销。现在禁言保持不变，除了应用和机器人谁都不能发言，也没有人能关；给该部门任命一名部门管理员（要是直属成员），几秒后由他关闭。也可以改为没有群管理员时自动关闭，但全单位群可能长期开着禁言当通知用，管理员一离职就放开未必合适。由用户定。
4. **转发的大小、历史接口和建群的次数**：需求没有规定。现在按一条消息 256 KB、逐条转发合计 1 MB、转发每人每分钟 10 MB（发到几个会话就算几份）、逐条转发的文件和图片每人每分钟 300 个（最多攒到 900 个，也是发到几个会话就算几份；反复发送、补传同一个已经发过的文件合用这一份，表情不算）、历史消息每人每分钟 600 次、建群每人每分钟 20 次。选中的 100 条都是几千字的长文时要分几次转发；1 MB 的内容发到 9 个会话以后，要等将近一分钟才能再发这么多；100 个文件发到 9 个会话以后，要等 3 分钟才能再发这么多。普通的转发、翻历史和建群正常用不到这些次数。
