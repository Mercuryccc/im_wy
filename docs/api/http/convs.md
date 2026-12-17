# 会话与群管理接口（/api/v1/convs）

**状态**：草案。提供方 A 的「即时通讯 · 网关、会话与消息写入」（单聊、建群、会话详情）和「即时通讯 · 同步、已读、撤回与群管理」（其余接口），使用方 C 的「即时通讯 · 主界面、通讯录、会话列表与文本聊天」「即时通讯 · 同步引擎、发送队列与消息状态」、B 的「即时通讯 · 聊天、同步与本地库」；「管理后台与审计 · 管理后台接口」停用账号时触发本文的群主自动转让。

- 依据：技术设计「数据模型」（conversations、conversation\_members）「数据模型 · 关键设计」「消息同步」「通信协议 · REST 接口分组」，需求「即时通讯」「通讯录可见性规则」「组织架构」「性能与容量」，原型 GroupCreate、GroupSettings、ChatActions、Main、Contacts、AppMessages、MobileChats、MobileChat。
- 结构定义在 `server/internal/protocol/conv.go`。实时部分（发消息、推送、同步、已读、撤回、置顶与免打扰的多端同步）在 [../ws.md](../ws.md)；消息结构和 system 事件在 [../messages.md](../messages.md)。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

| 方法与路径 | 用途 | 谁能调 |
| --- | --- | --- |
| `POST /api/v1/convs/direct` | 获取或创建与某人的单聊 | 普通用户 |
| `POST /api/v1/convs/groups` | 建群 | 普通用户 |
| `GET /api/v1/convs/{conv_id}` | 会话详情 | 会话成员，含已退出、被移出的 |
| `PATCH /api/v1/convs/{conv_id}` | 改群名、群公告 | 群主、群管理员 |
| `GET /api/v1/convs/{conv_id}/members` | 成员列表（含角色） | 在会话中的成员 |
| `POST /api/v1/convs/{conv_id}/members` | 加人 | 群主、群管理员 |
| `DELETE /api/v1/convs/{conv_id}/members/{user_id}` | 移出成员 | 群主；群管理员只能移出普通成员 |
| `PUT /api/v1/convs/{conv_id}/admins/{user_id}` | 设为群管理员 | 群主 |
| `DELETE /api/v1/convs/{conv_id}/admins/{user_id}` | 取消群管理员 | 群主 |
| `POST /api/v1/convs/{conv_id}/transfer-owner` | 转让群主 | 群主 |
| `POST /api/v1/convs/{conv_id}/leave` | 退出群聊 | 群管理员、普通成员；群主要先转让 |
| `POST /api/v1/convs/{conv_id}/dissolve` | 解散群聊（待确认） | 群主 |
| `PATCH /api/v1/convs/{conv_id}/settings` | 个人设置：置顶、免打扰 | 会话成员，含已退出、被移出的 |
| `GET /api/v1/convs/{conv_id}/messages` | 历史消息，向上翻页；也可按消息 ID 取 | 会话成员，限本人可见范围 |
| `GET /api/v1/convs/{conv_id}/reads` | 全部成员的已读位置 | 在会话中的成员 |
| `GET /api/v1/convs/{conv_id}/files` | 会话里的文件（群文件） | 会话成员，限本人可见范围 |
| `GET /api/v1/convs/common-groups` | 与某人的共同群组 | 普通用户 |

- 所有接口都要登录（`Authorization: Bearer <访问令牌>`）。系统管理员、审计员在客户端里也是普通用户，按普通用户的规则使用本组接口；本组接口都不写操作日志，见「操作日志」。
- 下文“会话成员”指在 conversation\_members 里有记录的人，含已退出、被移出、群已解散的；“在会话中的成员”只指状态为 `active` 的人。
- 从没加入过的会话，一律返回 404 `not_found`，不暴露会话是否存在。
- 相关接口在别的文件：
  - AI 助手会话的获取或创建、群里 @AI 助手：[ai.md](ai.md)；
  - 群机器人的添加、停用和 Webhook 地址：[apps.md](apps.md)；应用会话里的应用名称、图标和说明也在 [apps.md](apps.md)；
  - 开启群空间、群空间的文件：[spaces.md](spaces.md)；
  - 会话内搜索、按文件正文搜索：[search.md](search.md)；
  - 文件上传、下载、缩略图：[files.md](files.md)；
  - 成员的在线状态、职务等资料：[org.md](org.md)。

## 会话类型

| type | 含义 | 成员 | 能否发消息 |
| --- | --- | --- | --- |
| `direct` | 单聊，两个用户之间，同一对人只有一个 | 2 人 | 能；对方账号停用后不能 |
| `group` | 群聊 | 2 至 500 人，含群主 | 在群里的成员能 |
| `app` | 某用户与某个应用之间的会话：应用发给个人的通知、内置的“AI 助手”都在这里，带 `peer_app_id` | 1 人（本人） | 普通应用的会话不能回复（原型 AppMessages“这是应用通知会话，不能直接回复”）；AI 助手的会话可以发，规则见 [ai.md](ai.md) |

- 技术设计的 conversations.type 只有 `direct`、`group`，`app` 是本文新增（待确认）。
- 应用会话由服务端在应用第一次给该用户发消息时创建（[../open.md](../open.md)）；AI 助手的会话见 [ai.md](ai.md)。客户端不调本文接口创建应用会话。
- 应用发到群里的消息、群机器人的消息在群聊里，不产生应用会话。

## 会话对象

`sync.convs`、会话详情、单聊、建群、加人、改群资料都返回这个对象。前半是会话本身的资料，后半是当前用户在这个会话里的状态。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 会话 ID |
| `type` | string | `direct`、`group`、`app` |
| `name` | string | 群名；单聊、应用会话不出现，客户端显示对方姓名或应用名称 |
| `peer_user` | object | 单聊的对方（`UserRef`：`id`、`display_name`）；其他类型不出现。姓名不受通讯录可见性限制 |
| `peer_app_id` | number | 应用会话的应用 ID，与消息 `sender_id` 里的应用 ID 相同；其他类型不出现 |
| `owner_id` | number | 群主的用户 ID；非群聊不出现 |
| `member_count` | number | 当前成员数：群聊为在群里的人数，单聊为 2，应用会话为 1 |
| `notice` | object | 群公告；没有公告或不是群聊时不出现。`text` 正文，`updated_by` 最后修改人（`UserRef`），`updated_at` 修改时间 |
| `created_at` | string | 创建时间 |
| `max_seq` | number | 本人能看到的最大序号：在会话中时是会话的最大序号；已退出、被移出、群已解散时是 `left_seq` |
| `last_msg` | object | 本人能看到的最后一条消息（[消息对象](../messages.md#消息对象)，seq 等于 `max_seq`），供会话列表显示摘要；消息都已过保留期时不出现 |
| `role` | string | 本人角色：`owner` 群主、`admin` 群管理员、`member` 普通成员；单聊和应用会话里都是 `member` |
| `status` | string | 本人状态：`active` 在会话中、`left` 已退出、`removed` 被移出、`dissolved` 群已解散 |
| `joined_seq` | number | 本人加入时的序号，只能看到 seq 大于它的消息；建群时的初始成员、单聊、应用会话为 0 |
| `left_seq` | number | 退出、被移出、群解散时那条 system 消息的序号，只能看到不大于它的消息；`active` 时不出现 |
| `read_seq` | number | 本人已读到的序号 |
| `unread` | number | 未读数：`read_seq` 之后、`max_seq` 以内，不是本人发的、不是 `system`、没有撤回的消息条数 |
| `mention_seq` | number | 最近一条 @本人或 @所有人的消息序号；大于 `read_seq` 时会话列表显示“[有人@我]”；没有时不出现 |
| `pinned` | boolean | 本人置顶了这个会话 |
| `muted` | boolean | 本人开了免打扰：不弹通知、不响铃，@本人、@所有人和群公告仍提醒 |
| `readonly_reason` | string | 本人不能在这个会话发消息的原因；能发时不出现。见下表 |

| readonly\_reason | 含义 | 界面提示（草拟，原型有的照原型） |
| --- | --- | --- |
| `app_notice` | 普通应用的通知会话 | 这是应用通知会话，不能直接回复。点卡片上的按钮即可处理。 |
| `peer_disabled` | 单聊对方账号已停用 | 对方账号已停用，不能再发消息 |
| `left` | 本人已退出群聊 | 你已退出该群聊 |
| `removed` | 本人被移出群聊 | 你已被移出该群聊 |
| `dissolved` | 群已解散 | 该群聊已解散 |

示例（王强是群主的“信息技术部”）：

```json
{
  "id": 1024,
  "type": "group",
  "name": "信息技术部",
  "owner_id": 9,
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
  "role": "owner",
  "status": "active",
  "joined_seq": 0,
  "read_seq": 353,
  "unread": 3,
  "mention_seq": 340,
  "pinned": false,
  "muted": false
}
```

单聊和应用会话：

```json
{"id": 2048, "type": "direct", "peer_user": {"id": 17, "display_name": "张伟"}, "member_count": 2, "created_at": "2026-12-02T03:00:00.000Z",
 "max_seq": 88, "role": "member", "status": "active", "joined_seq": 0, "read_seq": 88, "unread": 0, "pinned": false, "muted": false}
{"id": 3001, "type": "app", "peer_app_id": 5, "member_count": 1, "created_at": "2026-12-20T01:00:00.000Z",
 "max_seq": 12, "role": "member", "status": "active", "joined_seq": 0, "read_seq": 11, "unread": 1, "pinned": false, "muted": true,
 "readonly_reason": "app_notice"}
```

## 角色与权限

| 操作 | 群主 | 群管理员 | 普通成员 |
| --- | --- | --- | --- |
| 发消息、@某人、引用回复 | 能 | 能 | 能 |
| @所有人 | 能 | 能 | 不能 |
| 改群名、群公告 | 能 | 能 | 不能（待确认） |
| 加人 | 能 | 能 | 不能（待确认） |
| 移出普通成员 | 能 | 能 | 不能 |
| 移出群管理员 | 能 | 不能 | 不能 |
| 设、取消群管理员 | 能 | 不能 | 不能 |
| 转让群主、解散群 | 能 | 不能 | 不能 |
| 撤回自己的消息 | 随时 | 随时 | 时限内（默认 2 分钟） |
| 撤回别人的消息 | 随时 | 随时 | 不能 |
| 退出群聊 | 先转让群主 | 能 | 能 |
| 添加、停用群机器人 | 能 | 能 | 不能（[apps.md](apps.md)） |
| 开启群空间 | 能 | 不能 | 不能（[spaces.md](spaces.md)） |

- 权限在服务端逐个接口校验，不依赖客户端隐藏按钮。
- 撤回见 [../ws.md](../ws.md#msgrecall)；@所有人、@成员的校验见 [../ws.md](../ws.md#msgsend)。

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
| 转让群主 | `owner_transferred` | `actor_id` 原群主；`user_ids` 新群主 | 在群里的成员 |
| 账号停用时自动转让 | `owner_transferred` | 没有 `actor_id`（为 0）；`user_ids` 新群主 | 在群里的成员 |
| 设群管理员 | `admins_added` | `actor_id`；`user_ids` | 在群里的成员 |
| 取消群管理员 | `admins_removed` | `actor_id`；`user_ids` | 在群里的成员 |
| 解散群聊 | `group_dissolved` | `actor_id` 群主 | 全部成员 |
| 撤回（`msg.recall`） | `recall` | 见 [../ws.md](../ws.md#msgrecall) | 在会话中的成员 |
| 单聊的获取或创建、个人设置、已读 | 不生成 | — | — |

- 一个请求只改一项时只生成一条事件；`PATCH` 同时改群名和公告时依次生成 `group_renamed`、`group_notice` 两条。
- 请求没有改变任何状态时（例如把已是群管理员的人再设一次），不生成事件，照常返回成功。
- 操作人调用 REST 接口的终端也会收到这条 system 消息的 `msg.push`。
- 客户端收到这些事件时更新本地会话资料（群名、公告、群主、角色、人数、本人状态）。字段不够用时（例如加人后需要新成员的姓名），重新调「会话详情」或「成员列表」。

## 可见范围

- 新成员只能看到 seq 大于 `joined_seq` 的消息。`joined_seq` 取加入事件（`group_created` 或 `members_added`）的 seq 减 1，所以新成员能看到“某某邀请你加入了群聊”这一条；建群时的初始成员为 0。
- 退出、被移出时记下 `left_seq`，等于 `member_left` 或 `member_removed` 那条消息的 seq；之后只能看 `joined_seq` 之后、`left_seq` 以内的消息，不能发消息，会话仍留在本人的会话列表里（待确认）。
- 群解散时，每个在群里的成员的 `left_seq` 都是 `group_dissolved` 那条消息的 seq，`status` 改为 `dissolved`。
- 被重新拉回群时，`joined_seq` 改为新加入事件的 seq 减 1，`left_seq` 清空；上一段成员期间的历史不能再从服务端拉取（本机已缓存的保留）。
- 这个范围同样用于 `sync.msgs`、历史分页、会话文件、文件下载（[files.md](files.md)）、搜索（[search.md](search.md)）和 AI 总结（[ai.md](ai.md)）。
- 技术设计的 conversation\_members 只有 `left_at`，本文需要按序号划界，`left_seq` 要加一列或由 `left_at` 换算（待确认）。

## 通讯录可见性

- **发起单聊**：发起人必须能在通讯录里看到对方（需求「通讯录可见性规则」：部门隔离、人员隐藏时“不能发起单聊”）；看不到返回 `not_found`。两人之间已有单聊时直接返回，不再判断。
- **单聊发消息**：双方任一方能在通讯录里看到另一方即可发送，这样被隐藏的人主动发起的单聊，对方可以回复；双方互相都看不到（例如两个部门后来被设为互相隔离）时返回 `forbidden`（待确认）。
- **建群、加人**：只能选操作人在通讯录里看得到的人；看不到、不存在或已停用的人返回 `not_found`，`details.user_ids` 列出这些 ID。
- **同群成员**：在群里收发消息、看成员列表、看已读名单不受可见性限制；群成员的姓名以「成员列表」为准，通讯录里取不到也能显示。从群成员发起单聊仍按上面“发起单聊”的规则判断。

## POST /api/v1/convs/direct

获取或创建与某人的单聊。通讯录“发消息”、资料卡、从群成员发起单聊都调它。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user_id` | number | 是 | 对方的用户 ID，不能是自己 |

响应：已有单聊时 200，新建时 201，响应体都是会话对象。

- 新建的单聊没有消息（`max_seq` 为 0），不生成 system 事件；对方在收到第一条消息的 `msg.push` 时才知道这个会话。
- 还没有消息的单聊不出现在 `sync.convs` 里。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 缺少 `user_id`，或是自己 | `fields` |
| `not_found` | 404 | 用户不存在、已停用，或你在通讯录里看不到他 | — |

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
| `group_full` | 409 | 人数（含建群人）超过 500 | `max_members`：500；`member_count`：本次的人数 |

示例：

```http
POST /api/v1/convs/groups
Content-Type: application/json

{"name": "降级模式评审", "user_ids": [12, 21, 17, 23]}
```

## GET /api/v1/convs/{conv_id}

会话详情。收到不认识的 `conv_id` 的 `msg.push`、收到群资料变化的 system 消息、打开群设置时调用。

- 响应 200：会话对象。
- 已退出、被移出、群已解散的会话也能取，`status` 和 `readonly_reason` 说明原因。

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 会话不存在，或你从没加入过 |

## PATCH /api/v1/convs/{conv_id}

改群名、群公告，只改请求里出现的字段。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 否 | 新群名，1 至 30 字 |
| `notice` | string | 否 | 新群公告，最多 1000 字，按纯文本显示；空字符串表示清空 |

响应 200：修改后的会话对象。

- 改群名生成 `group_renamed`，改公告生成 `group_notice`；值没变的字段不生成事件。
- 原型群公告旁写着“修改后通知全体成员”：`group_notice` 推送给全体在群成员，客户端按 @所有人 的方式提醒，开了免打扰也提醒（待确认）；不另外发通知。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 两个字段都没给；长度不对；不是群聊 | `fields` |
| `forbidden` | 403 | 你不是群主或群管理员 | — |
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

- 不分页，一次返回全部在群成员（最多 500 人，约 30 KB）。
- 顺序：群主，群管理员，普通成员；同一角色内按入群先后。客户端可以自己再排序（原型通讯录有“按职务”“按姓名拼音”）。
- 单聊返回双方，应用会话只返回本人。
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

加人。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user_ids` | number[] | 是 | 要加入的用户；已在群里的跳过 |

响应 200：修改后的会话对象。

- 实际加入了人时生成一条 `members_added`，`user_ids` 只含实际加入的人；全部已在群里时不生成事件。
- 新成员的 `joined_seq` 是这条事件的 seq 减 1，见「可见范围」。
- 以前退出或被移出、现在重新加入的人，按新成员处理。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | `user_ids` 为空；不是群聊 | `fields` |
| `forbidden` | 403 | 你不是群主或群管理员（待确认） | — |
| `not_member` | 403 | 你已退出、被移出，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在；或有要加的人不存在、已停用、你在通讯录里看不到 | `user_ids`：这些人的 ID（只在后一种情况） |
| `group_full` | 409 | 加入后超过 500 人 | `max_members`、`member_count`：当前人数 |

## DELETE /api/v1/convs/{conv_id}/members/{user_id}

移出一名成员。

- 群主可以移出群管理员和普通成员；群管理员只能移出普通成员。
- 不能移出自己（用「退出群聊」），不能移出群主。
- 响应 204。生成 `member_removed`，被移出的人也会收到这条消息，并据此把会话标为 `removed`。
- 对方已经不在群里时返回 204，不生成事件。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 移出的是自己；不是群聊 | — |
| `forbidden` | 403 | 你没有权限：不是群主或群管理员，群管理员移出群管理员，或要移出群主 | — |
| `not_member` | 403 | 你已退出、被移出，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## PUT /api/v1/convs/{conv_id}/admins/{user_id}

把一名成员设为群管理员。只有群主能调；群管理员的人数不限。

- 响应 204，生成 `admins_added`。对方已经是群管理员时返回 204，不生成事件。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 对方是群主、不在群里，或账号已停用；不是群聊 | — |
| `forbidden` | 403 | 你不是群主 | — |
| `not_member` | 403 | 你已不在群里，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## DELETE /api/v1/convs/{conv_id}/admins/{user_id}

取消一名成员的群管理员。只有群主能调。

- 响应 204，生成 `admins_removed`。对方不是群管理员时返回 204，不生成事件。
- 错误同「设为群管理员」。

## POST /api/v1/convs/{conv_id}/transfer-owner

把群主转让给一名在群成员。只有群主能调。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `user_id` | number | 是 | 新群主：在群里、账号没有停用、不是自己 |

- 响应 204，生成 `owner_transferred`（`actor_id` 原群主，`user_ids` 新群主）。
- 转让后原群主成为普通成员；新群主如果原来是群管理员，不再算群管理员。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 对方是自己、不在群里或账号已停用；不是群聊 | `fields` |
| `forbidden` | 403 | 你不是群主 | — |
| `not_member` | 403 | 你已不在群里，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## POST /api/v1/convs/{conv_id}/leave

退出群聊。

- 响应 204，生成 `member_left`；本人状态变为 `left`，会话留在列表里，只读。
- 群主要先转让群主才能退出（原型 GroupSettings“群主要先转让群主才能退出”）。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 不是群聊 | — |
| `owner_must_transfer` | 409 | 你是群主，要先转让群主 | — |
| `not_member` | 403 | 你已经不在群里，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## POST /api/v1/convs/{conv_id}/dissolve

解散群聊。只有群主能调。需求没有写解散，原型 GroupSettings 有“解散群聊”，先按原型做（待确认）。

- 响应 204，生成 `group_dissolved`，推送给全部在群成员。
- 解散后：所有人状态变为 `dissolved`，不能再发消息，也不能再改群资料和成员；成员仍能看到解散前的历史（原型“解散后聊天记录仍按保留期限存档”）；消息、文件照常进入审计，按保留期清理。
- 群里的机器人随群停用（[apps.md](apps.md)）；群空间的处理见 [spaces.md](spaces.md)。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 不是群聊 | — |
| `forbidden` | 403 | 你不是群主 | — |
| `not_member` | 403 | 你已不在群里，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## PATCH /api/v1/convs/{conv_id}/settings

本人对会话的设置：置顶、免打扰。只改请求里出现的字段，这样两个终端同时改不同的开关不会互相覆盖。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `pinned` | boolean | 否 | 置顶 |
| `muted` | boolean | 否 | 免打扰 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `pinned` | boolean | 修改后的置顶状态 |
| `muted` | boolean | 修改后的免打扰状态 |

- 修改后服务端向本人全部在线终端推送 `event.push`（`kind` 为 `conv_settings`，见 [../ws.md](../ws.md#conv_settings)），含发起修改的终端；离线终端在下次 `sync.convs` 时拿到。
- 免打扰只影响提醒（不弹窗、不响铃），消息照常接收、计入未读；@本人、@所有人、群公告仍提醒（原型 GroupSettings、Settings）。
- 置顶的会话数不限（待确认）。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 两个字段都没给 | — |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## GET /api/v1/convs/{conv_id}/messages

历史消息，向上翻页。浏览器端打开会话时取最近 50 条、向上滚动时再取更早的；手机端也可以用。按序号补齐新消息用 [`sync.msgs`](../ws.md#syncmsgs)。

也可以按消息 ID 取：客户端打开会话时，用它重新取屏幕上卡片消息的最新内容，弥补丢失的 `card_updated` 推送（[../open.md](../open.md)）。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `before_seq` | number | 否 | 返回 seq 小于它的消息；不传表示从本人可见的最新一条开始 |
| `limit` | number | 否 | 本页最多条数，默认 50，最大 200 |
| `msg_ids` | string | 否 | 按消息 ID 取，逗号分隔，最多 50 个；传了它就不能再传 `before_seq`、`limit` |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | Message[] | 翻页时是 `before_seq` 之前最近的若干条；按 ID 取时是找到的那些，不在本会话或不在本人可见范围的 ID 直接略过。都按 seq 升序 |
| `has_more` | boolean | 为 true 表示更早还有消息，用 `items[0].seq` 作 `before_seq` 继续翻；按 ID 取时总是 false |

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
- 群聊：显示“N 人已读”，点开显示已读、未读名单（原型 ChatActions）。名单的姓名取自「成员列表」，在线状态取自 [org.md](org.md)。
- 已退出的人不在 `items` 里，不计入已读或未读。
- 500 人的群约 20 KB。只给 `active` 的成员调。

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `not_member` | 403 | 你已退出、被移出，或群已解散 | `status` |
| `not_found` | 404 | 会话不存在，或你从没加入过 | — |

## GET /api/v1/convs/{conv_id}/files

会话里发过的文件（`kind` 为 `file` 的消息），按时间倒序。用于群信息里的“群文件”（原型 Main）。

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

- 只列本人可见范围内、没有撤回的文件消息；图片不列（待确认）。
- 下载、预览见 [files.md](files.md)；群空间的文件见 [spaces.md](spaces.md)。

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 会话不存在，或你从没加入过 |

## GET /api/v1/convs/common-groups

与某人的共同群组，用于通讯录资料卡（原型 Contacts“共同群组”）。

查询参数：`user_id`（必填）。

响应 200：本人和对方都在其中（都是 `active`）的群，按群名排序。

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

- 范围：被停用的人当前担任群主的、没有解散的群。
- 新群主的人选：
  1. 该群的群管理员里，入群最早（`joined_seq` 最小，相同时取用户 ID 小的）、账号没有停用的一位；
  2. 没有群管理员时，转给入群最早、账号没有停用的普通成员（待确认）；
  3. 群里没有别的可用成员时不转让，群保持原样。
- 每个群生成一条 `owner_transferred`：没有 `actor_id`（为 0），`user_ids` 为新群主。客户端显示“原群主账号已停用，群主已转给李娜”（显示规则由 [../messages.md](../messages.md#system) 补充）。
- 被停用的人留在群里，成为普通成员，成员列表里 `disabled` 为 true（待确认）；他发过的消息保留，供审计。
- 与被停用的人的单聊：对方那一侧的 `readonly_reason` 为 `peer_disabled`，发消息返回 `peer_disabled`；历史照常可看。
- 操作日志由停用账号操作写一条，转让了哪些群写在该日志的详情里（[admin.md](admin.md)）；不为每个群另写日志。

## 规则

### 数量与长度

| 项目 | 限制 |
| --- | --- |
| 群成员 | 最多 500 人，含群主（需求「性能与容量」）；V1 不做后台设置（待确认） |
| 群名 | 1 至 30 字（待确认） |
| 群公告 | 最多 1000 字，纯文本（待确认） |
| 群管理员 | 不限人数 |

### 操作日志

- 本组接口都是用户在客户端的聊天操作，不写操作日志：群资料和成员的变化已作为 system 消息保存在会话里，审计员通过审计接口可以查到（[audit.md](audit.md)）。
- 系统管理员、审计员以普通用户身份在客户端做这些操作时也不写（待确认）。
- 账号停用引起的群主转让，记在停用账号的操作日志里，见上一节。

### 频率限制

本组接口没有单独的限额；发消息的限额见 [../ws.md](../ws.md#频率限制)。

### 降级模式

降级模式下服务端不可达，本组接口都不可用：建群、改群成员和群资料、撤回都不能做（技术设计「直连收发」）。客户端在降级状态下隐藏这些入口或显示“服务器连接中断，暂不能操作”。

## 待确认

1. **会话类型 `app`**：技术设计的 conversations.type 只有 `direct`、`group`。应用发给个人的通知和 AI 助手的问答需要一个“用户与应用之间”的会话，本文加了 `app`，带 `peer_app_id`；普通应用的会话不能回复，AI 助手的可以。需技术负责人确认后改技术设计。
2. **`left_seq`**：技术设计的 conversation\_members 只有 `left_at`。本文按序号划定退出后的可见范围，需要加一列 `left_seq`（或由 `left_at` 换算）。
3. **退出、被移出、群解散后会话留在列表**：本文保留，只读，能看到之前的历史；不提供“删除会话”（需求和原型都没有）。如果要让用户从列表里删掉，再加接口。
4. **改群名、群公告、加人的权限**：需求只规定了群主设管理员、转让群主，群主和群管理员能 @所有人和撤回任何人的消息；原型里这几个入口都在群主视角下。本文按最保守的做法，只允许群主和群管理员，普通成员不能改名、改公告、拉人。
5. **解散群聊**：需求没写，原型 GroupSettings 有“解散群聊”。本文按原型做，只有群主能解散；解散后成员还能看解散前的历史，记录按保留期存档。
6. **账号停用后的群主人选**：需求只说转给“群内其他管理员”。本文取入群最早的群管理员；没有群管理员时转给入群最早的普通成员，群里没有别的可用成员时不转。被停用的人是否自动移出所有群，需求没写，本文不移出。
7. **单聊发消息的可见性**：需求说部门隔离、人员隐藏后“不能发起单聊”，没说已有的单聊怎么办。本文：发起时按发起人能否看到对方判断；发消息时双方任一方能看到对方即可，互相都看不到就拒绝。
8. **停用账号的单聊**：本文不允许再给已停用的账号发消息（`peer_disabled`）。
9. **群公告“修改后通知全体成员”**：本文按 @所有人 的方式提醒（开了免打扰也提醒），不另发通知。
10. **长度**：群名 30 字、群公告 1000 字为草拟；不填群名时用建群人和前两位成员的姓名（原型“前三位成员”）。
11. **群成员上限**：需求定 500 人；需求又说数量参数均可由管理员调整，但后台“消息与文件设置”的原型里没有这一项，本文 V1 固定 500。
12. **已读名单的顺序**：原型写“按阅读先后排列 · 最早 10:45，最晚 10:52”，这需要每人每条消息的阅读时间；技术设计用已读指针，做不到。本文不提供阅读时间，名单按成员列表顺序排列。
13. **“单独提醒未读的人”**：原型已读名单里有，需求没写。本文不做。
14. **部门群**：原型有“23 人 · 部门群”“进入部门群”“部门群自动使用信息技术部空间”，需求没写部门群（自动按部门建群、随人员调动增减成员）。本文不做，部门群就是普通群；群空间按 [spaces.md](spaces.md)。
15. **文件传输助手**：原型会话列表里有“文件传输助手”，需求没写。本文不做；不能和自己建单聊。
16. **只有管理员可发言的群**：原型通讯录里有“通知群 · 只有管理员可发言”，需求没写。本文不做全员禁言。
17. **`mention_seq`**：会话列表的“[有人@我]”需要知道未读消息里有没有 @本人；浏览器端不保存消息，只能由服务端给。本文在 conversation\_members 加一列，发消息时给被 @ 的人（@所有人时给全体成员）记下该消息的序号；技术设计没有这一列。
18. **未读数的口径**：本文不计本人发的、system 消息和已撤回的消息；发消息不会自动推进本人的 `read_seq`。
19. **群文件只列文件**：原型“群文件”里只有文档，本文不列图片。
20. **系统管理员、审计员的聊天操作**：技术设计说两者的每个操作都写操作日志，本文理解为后台操作；他们在客户端里的群操作按普通用户处理、不写操作日志。
21. **置顶数量**：需求和原型都没限制，本文不限。
