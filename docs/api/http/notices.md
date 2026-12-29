# 公告接口（/api/v1/notices）

**状态**：全部接口和 `notice_new`、`notice_recalled`、`notice_state` 推送已实现（`server/internal/notice`），“公告助手”的卡片由 im-worker 发，见「实现说明」。桩里的行为见 [stub.md](../stub.md)。提供方 A 的「公告与文件库 · 公告、文件库与 Office 预览」，使用方 C 的「公告与文件库 · 公告、文件库与预览界面」「工作台 · 工作台页」、B 的「公告与文件库 · 公告与文件库」「工作台 · 工作台页」。

- 依据：技术设计「数据模型」（announcements、announcement\_recipients）「页面安全」「权限」「全文搜索」，需求「公告通知」「角色与权限」，原型 NoticeCompose、NoticeDetail、Workbench、MobileWorkbench。
- 结构定义在 `server/internal/protocol/notice.go`。
- 相关接口：附件的上传、预览和下载见 [files.md](files.md)；AI 起草和润色公告见 [ai.md](ai.md)；公告搜索见 [search.md](search.md)；会话通知用的卡片消息见 [../messages.md](../messages.md)。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 写操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/notices/compose-options` | 发布页可选的范围和发布部门 | 系统管理员、部门管理员 | 否 |
| `POST /api/v1/notices/scope-count` | 计算发布范围的人数 | 系统管理员、部门管理员 | 否 |
| `GET /api/v1/notices/drafts` | 我的公告草稿 | 系统管理员、部门管理员 | 否 |
| `POST /api/v1/notices/drafts` | 新建草稿（“存草稿”） | 系统管理员、部门管理员 | 是，`notice.draft_save` |
| `GET /api/v1/notices/drafts/{draft_id}` | 草稿内容 | 起草人 | 否 |
| `PUT /api/v1/notices/drafts/{draft_id}` | 保存草稿 | 起草人 | 是，`notice.draft_save` |
| `DELETE /api/v1/notices/drafts/{draft_id}` | 删除草稿 | 起草人 | 是，`notice.draft_delete` |
| `POST /api/v1/notices` | 发布公告（可以从草稿发布） | 系统管理员、部门管理员 | 是，`notice.publish` |
| `GET /api/v1/notices` | 我收到的公告 | 已登录用户 | 否 |
| `GET /api/v1/notices/published` | 我发布的公告 | 系统管理员、部门管理员 | 否 |
| `GET /api/v1/notices/{notice_id}` | 公告详情 | 接收人、发布人 | 否 |
| `POST /api/v1/notices/{notice_id}/read` | 标记已读 | 接收人 | 否 |
| `POST /api/v1/notices/{notice_id}/ack` | 重要公告点“已阅” | 接收人 | 否 |
| `GET /api/v1/notices/{notice_id}/stats` | 阅读统计 | 发布人 | 否 |
| `GET /api/v1/notices/{notice_id}/recipients` | 已读、未读名单 | 发布人 | 否 |
| `POST /api/v1/notices/{notice_id}/remind` | 一键提醒未读的人 | 发布人 | 是，`notice.remind` |
| `POST /api/v1/notices/{notice_id}/recall` | 撤回公告 | 发布人 | 是，`notice.recall` |

- 读和“已阅”不写操作日志，记录在 announcement\_recipients 里，撤回后也保留。
- 降级模式下公告不可用（服务端不可达）。

## 谁能发布、能发给谁

| 角色 | 可选的发布范围 | 可署名的发布部门 |
| --- | --- | --- |
| 系统管理员 | 全员；任意部门；任意人员 | 任一部门，默认本人的主部门 |
| 部门管理员 | 管理范围内的部门（被任命的部门及其下级部门）；这些部门里的人员 | 管理范围内的部门，默认第一个被任命的部门 |
| 普通用户 | 不能发布，返回 `forbidden` | — |

- 同时是系统管理员和部门管理员的，按系统管理员处理。
- 部门管理员的管理范围含下级部门，以 [admin.md](admin.md) 对部门管理员的定义为准。
- 发布范围三选一（原型 NoticeCompose 的“全员 / 按部门 / 指定人员”）：

| `scope.kind` | 含义 | 必填 |
| --- | --- | --- |
| `all` | 全员，只有系统管理员能选；不含系统内置管理员 | — |
| `depts` | 按部门，含下级部门 | `dept_ids`，1–100 个 |
| `users` | 指定人员，可跨部门 | `user_ids`，1–500 个 |

- 发布时把范围展开成接收人名单，写入 announcement\_recipients：
  - 一人在多个部门时只算一次；
  - 已停用的账号不算；
  - 系统内置管理员（`admin`）不算：它不对应具体的人，通讯录里也没有。三种范围都一样；被授予系统管理员角色的员工照常接收；
  - 发布人本人在范围内时也是接收人；
  - 发布后才加入部门的人收不到，发布后离开部门的人仍能看到。
- 范围外的人收不到、看不到、搜不到：列表不返回，详情返回 `not_found`，搜索按接收人过滤（[search.md](search.md)）。

## 正文

正文是 HTML。服务端用 bluemonday 按下面的白名单净化后保存（发布和存草稿都净化），客户端显示前再用 DOMPurify 按同一白名单净化一次（技术设计「页面安全」）。是否允许图片、是否保留表格见「待确认」1。

| 标签 | 允许的属性 | 说明 |
| --- | --- | --- |
| `p`、`br`、`hr` | — | 段落、换行、分隔线 |
| `strong`、`b`、`em`、`i`、`u`、`s` | — | 粗体、斜体、下划线、删除线 |
| `h2`、`h3`、`h4` | — | 小标题 |
| `ul`、`ol`、`li` | `ol` 的 `start` | 列表 |
| `blockquote` | — | 引用 |
| `a` | `href`，只允许 `http`、`https` | 服务端统一加上 `rel="noopener noreferrer"` 和 `target="_blank"` |
| `table`、`thead`、`tbody`、`tr`、`th`、`td` | `th`、`td` 的 `colspan`、`rowspan` | 表格，例如从 Word 粘贴的值班表 |

- 白名单以外的标签去掉、保留其中的文字；`script`、`style` 连同内容一起去掉。
- 所有 `style`、`class`、`id`、`on*` 属性都去掉；`javascript:`、`data:` 等链接去掉。
- 不允许图片（`img`）：图片作为附件上传（待确认 1）。
- 一张表格算上跨列、跨行后最多 100 列（待确认 2），超过时去掉这张表全部的 `colspan`、`rowspan`，格子和文字都留着。列数按 HTML 的占位规则逐行算，每个 `thead`、`tbody` 各是一组，跨行只算到本组的最后一行；嵌套的表格各算各的。客户端用同一个规则，粘贴时就能看到结果。
- 从 Word 粘贴的内容按同一规则净化，字体、颜色、对齐等格式会丢失。
- 响应里的 `body_html` 是净化后的结果；发布人看到的就是接收人看到的。
- 浏览器端和桌面端把正文放进普通容器显示，链接用系统浏览器打开；手机端按同一白名单再过滤一次后显示，显示时关闭 JavaScript。
- 服务端另外生成纯文本摘要 `summary`：去掉标签、合并空白后取前 100 字，用于列表、弹窗和会话通知。

| 项目 | 上限 |
| --- | --- |
| 标题 | 1–60 字（原型“11 / 60”） |
| 正文 | 净化后 100000 字符；请求体不超过 1 MB，超过返回 `payload_too_large` |
| 附件 | 10 个；单个附件的大小上限同文件上传，见 [files.md](files.md) |

## 送达方式

需求要求“工作台公告栏和会话通知同时送达”。会话通知由本系统内置的应用“公告助手”发卡片：

| 渠道 | 做法 |
| --- | --- |
| 工作台公告栏 | 接收人用 `GET /api/v1/notices` 拉取；在线终端同时收到 `event.push` 的 `notice_new` |
| 会话通知 | 内置应用“公告助手”在每个接收人与它的会话（会话类型 `app`，见 [convs.md](convs.md)）里发一条卡片消息；走开放平台服务端内部的“以应用身份发消息”服务，和其他消息一样分配序号、进入同步 |
| 重要公告弹窗 | 客户端每次启动和重连后调用 `GET /api/v1/notices?filter=unacked`，对每条还没点“已阅”的重要公告弹窗；在线时收到 `important` 为 true 的 `notice_new` 也立即弹窗；点“我已阅读”调用 ack 后才关闭 |

会话通知的卡片（`kind` 为 `card`，结构见 [../messages.md](../messages.md#card)）：

```json
{
  "title": "元旦假期安排及值班要求",
  "status": {"text": "重要公告", "tone": "warn"},
  "fields": [
    {"label": "发布部门", "value": "综合办公室"},
    {"label": "发布人", "value": "王强"},
    {"label": "摘要", "value": "各部门、各位同事：元旦假期为 1 月 1 日至 1 月 3 日，共 3 天。为做好假期值班和安全工作，现将有关要求通知如下：……"}
  ],
  "buttons": [{"text": "查看全文", "url": "https://im.local/notices/88"}]
}
```

- 普通公告的状态标签为 `{"text": "公告", "tone": "info"}`。
- 按钮地址是本服务器的 `/notices/{notice_id}`：客户端识别到是本服务器的这个路径时，在应用内打开公告详情，不交给系统浏览器（规则见 [../messages.md](../messages.md#card)，由 C、B 的「开放平台与统一认证 · 应用消息与卡片显示」实现）。在浏览器里直接打开这个地址时进入浏览器端，登录后打开公告详情。
- 公告的会话通知批量发送，经 outbox 和 RabbitMQ 交给 im-worker，不在发布请求里同步完成；发布接口返回时，会话通知可能还在发送中。
- 撤回公告时，这些卡片消息按应用撤回本应用消息的方式一并撤回（[../messages.md](../messages.md#撤回后的消息)）。
- 一键提醒也由“公告助手”发卡片，状态标签为 `{"text": "提醒", "tone": "warn"}`，只发给未读的人。

## GET /api/v1/notices/compose-options

发布页打开时调用，决定“全员”是否可选、可选哪些部门和人员、发布部门默认是谁。普通用户返回 `forbidden`，客户端据此隐藏“发布公告”和草稿入口。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `can_publish_all` | boolean | 能否选“全员”；为 true 时部门和人员也不受限制，`scope_depts`、`publish_depts` 为空数组 |
| `scope_depts` | DeptRef[] | 部门管理员被任命的部门（各自含下级部门，也可以只选其中的下级部门）；指定人员时也只能选这些部门（含下级）里的人 |
| `publish_depts` | DeptRef[] | 部门管理员可署名的发布部门：管理范围内的全部部门（被任命的部门和它们的下级部门） |
| `default_publish_dept` | DeptRef \| null | 默认的发布部门；系统管理员没有主部门时为 null |
| `all_user_count` | number | 全员人数（不含已停用账号和系统内置管理员），用于显示“全单位 186 人” |

```json
{"can_publish_all": true, "scope_depts": [], "publish_depts": [], "default_publish_dept": {"id": 3, "name": "信息技术部"}, "all_user_count": 186}
```

## POST /api/v1/notices/scope-count

按发布范围计算接收人数，用于发布页显示“共 37 人，含下级部门”和发布前核对。规则与发布时展开名单完全相同。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `scope` | object | 是 | 发布范围，见「谁能发布、能发给谁」 |

响应 200：`{"recipient_count": 37}`

错误：同发布接口的 `notice_scope_not_allowed`、`invalid_request`、`forbidden`，以及 `not_found`（范围里的部门或人员不存在）。

## POST /api/v1/notices

发布公告。发布后立即送达，不能修改；需要更正时撤回后再发一条（原型 NoticeDetail 的提示）。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | string | 是 | 标题，1–60 字 |
| `body_html` | string | 是 | 正文 HTML，按「正文」净化；净化后没有文字时返回 `invalid_request` |
| `important` | boolean | 否 | 重要公告，默认 false |
| `scope` | object | 是 | 发布范围：`kind`、`dept_ids`、`user_ids` |
| `publish_dept_id` | number | 否 | 发布部门（署名），不填取 `default_publish_dept`；部门管理员只能填 `publish_depts` 里的部门 |
| `attachment_file_ids` | number[] | 否 | 附件的文件 ID，最多 10 个，见下 |
| `draft_id` | number | 否 | 从草稿发布时带上草稿 ID；发布成功后草稿删除。草稿不存在（例如已在另一台电脑上发布或删除）时返回 `not_found`，不发布 |
| `request_id` | string | 否 | 客户端生成的 UUID；同一发布人用同一 `request_id` 重复提交，不论隔多久都返回第一次发布的公告，始终只发布一次；每次新发布要用新的 UUID |

- 从草稿发布时，客户端仍提交编辑框里的完整内容，服务端以请求为准，不读草稿里的内容。

附件的来源：

| 来源 | 怎样得到文件 ID | 处理 |
| --- | --- | --- |
| 本机上传（“添加附件”） | 用 `purpose: notice` 上传，完成后得到文件 ID，见 [files.md](files.md) | 发布时绑定到这条公告；上传后既没存进草稿、也没有发布的文件按无人引用的文件清理（7 天） |
| 文件库（“从文件库选择”） | 文件库目录项的 `file.id`，见 [spaces.md](spaces.md) | 发布人必须能访问该文件（部门空间、群空间、个人空间或共享给本人的文件夹）；服务端为公告新建一条文件记录（同一份文件实体，不重复存储），并把位置记在 `source`，如“综合办公室空间 / 值班安排” |
| 草稿里的附件 | 草稿的 `attachments[].file.id` | 已经是本人的公告附件（从文件库选的在存草稿时已新建记录），直接绑定 |

- 其他文件（别人上传的、聊天里的）返回 `invalid_request`（`details.fields.attachment_file_ids` 为 `not_allowed`）。
- 附件的下载权限跟随公告：发布人和接收人可以下载和预览；撤回后只有发布人可以。

响应 201：公告详情，同 `GET /api/v1/notices/{notice_id}`。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `forbidden` | 403 | 普通用户不能发布 | — |
| `notice_scope_not_allowed` | 403 | 部门管理员选了“全员”，或选了管理范围以外的部门、人员，或发布部门不在 `publish_depts` 里 | `dept_ids`、`user_ids`：超出范围的部门和人员 |
| `invalid_request` | 400 | 标题、正文为空或超长；范围为空，或范围里没有能接收的人（`scope` 为 `no_recipients`，例如只选了已停用的人）；附件超过 10 个或来源不对 | `fields` |
| `not_found` | 404 | 范围里的部门、人员或附件不存在；`draft_id` 指向的草稿不存在 | — |
| `payload_too_large` | 413 | 请求体超过 1 MB | — |
| `rate_limited` | 429 | 发布过于频繁 | — |

示例：

```json
{
  "title": "元旦假期安排及值班要求",
  "body_html": "<p>各部门、各位同事：</p><p>元旦假期为 1 月 1 日至 1 月 3 日，共 3 天。为做好假期值班和安全工作，现将有关要求通知如下：</p><ol><li>请各部门于 12 月 28 日前将值班表上传至文件库“综合办公室空间 / 值班安排”。</li><li>值班人员须保持电话畅通，遇突发情况第一时间报告部门负责人。</li><li>离开办公室前请关闭电源和门窗，做好防火防盗检查。</li></ol><p>特此通知。</p>",
  "important": true,
  "scope": {"kind": "all"},
  "publish_dept_id": 4,
  "attachment_file_ids": [5121],
  "draft_id": 15,
  "request_id": "0193f2d0-4c1a-7e55-8a10-6b2f3c4d5e6f"
}
```

## 草稿

发布页的“存草稿”（原型 NoticeCompose）。草稿存在服务端，只有起草人能看到和继续编辑，可以换一台电脑接着写；发布后草稿消失。

- 草稿接口和发布接口一样，只对能发布公告的人开放；失去发布权限后返回 `forbidden`，草稿保留，恢复权限后可以继续用。
- 只有起草人能看到自己的草稿，系统管理员也看不到别人的草稿。
- 每人最多 20 份草稿，不自动过期；从草稿发布成功（`POST /api/v1/notices` 带 `draft_id`）或起草人删除时删除。
- 保存时检查：标题不超过 60 字，正文净化后不超过 100000 字符，附件不超过 10 个，这几项都可以为空；填了发布范围、发布部门时按发布的规则检查。发布时再完整检查一次。
- 正文保存前按「正文」的白名单净化。
- 附件的来源同发布。从文件库选的文件在存草稿时就为公告新建文件记录，响应里的 `attachments` 带新的文件 ID，客户端之后用这些 ID。
- 草稿里的附件算已用掉，不按 7 天无人引用清理（[files.md](files.md)）；草稿删除后，没发布的附件再按无人引用清理。
- 两台电脑同时编辑同一份草稿时，后保存的覆盖先保存的；客户端打开草稿时以服务端内容为准。
- 草稿不进搜索，不送达任何人，不随保留期清理。

### 草稿对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 草稿 ID |
| `title` | string | 标题，可为空字符串 |
| `body_html` | string | 净化后的正文，可为空字符串 |
| `important` | boolean | 是否重要公告 |
| `scope` | object \| null | 发布范围，带名称：`kind`，以及 `depts`（DeptRef[]）或 `users`（UserRef[]），同公告详情的 `scope`；还没选时为 null |
| `publish_dept` | DeptRef \| null | 选定的发布部门；没选时为 null，发布时取默认发布部门 |
| `attachments` | object[] | 附件，同公告详情的 `attachments`；没有时为空数组 |
| `created_at` | string | 创建时间 |
| `updated_at` | string | 最后保存时间 |

```json
{
  "id": 15, "title": "元旦假期安排及值班要求",
  "body_html": "<p>各部门、各位同事：</p><p>元旦假期为 1 月 1 日至 1 月 3 日，共 3 天。……</p>",
  "important": true, "scope": {"kind": "all"}, "publish_dept": {"id": 4, "name": "综合办公室"},
  "attachments": [{"file": {"id": 5121, "name": "元旦值班表模板.xlsx", "size": 32768, "mime": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"}, "source": "综合办公室空间 / 值班安排"}],
  "created_at": "2026-12-14T07:52:10.000Z", "updated_at": "2026-12-14T08:15:33.000Z"
}
```

### GET /api/v1/notices/drafts

我的草稿，按最后保存时间倒序。不分页（每人最多 20 份）。

响应 200：`{"items": [...]}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 草稿 ID |
| `title` | string | 标题，可为空字符串 |
| `summary` | string | 正文的纯文本摘要，前 100 字 |
| `important` | boolean | 是否重要公告 |
| `scope_kind` | string | 范围类型；还没选范围时缺省 |
| `attachment_count` | number | 附件数 |
| `updated_at` | string | 最后保存时间 |

错误：`forbidden`（不能发布公告）。

### POST /api/v1/notices/drafts

新建草稿（第一次点“存草稿”）。

请求（字段都可选）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `title` | string | 否 | 标题，0–60 字 |
| `body_html` | string | 否 | 正文 HTML |
| `important` | boolean | 否 | 重要公告，默认 false |
| `scope` | object \| null | 否 | 发布范围：`kind`、`dept_ids`、`user_ids`，同发布 |
| `publish_dept_id` | number | 否 | 发布部门 |
| `attachment_file_ids` | number[] | 否 | 附件的文件 ID，最多 10 个，来源同发布 |

响应 201：草稿对象。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `forbidden` | 403 | 不能发布公告 | — |
| `notice_scope_not_allowed` | 403 | 范围或发布部门超出本人可发布的范围 | `dept_ids`、`user_ids` |
| `invalid_request` | 400 | 超长、附件超过 10 个或来源不对 | `fields` |
| `not_found` | 404 | 范围里的部门、人员或附件不存在 | — |
| `conflict` | 409 | 已经有 20 份草稿 | `limit` |
| `payload_too_large` | 413 | 请求体超过 1 MB | — |

### GET /api/v1/notices/drafts/{draft_id}

草稿内容，用于继续编辑。

响应 200：草稿对象。

错误：`not_found`（不存在或不是我的草稿）、`forbidden`（不能发布公告）。

### PUT /api/v1/notices/drafts/{draft_id}

保存草稿，整体替换：请求同新建，没给的字段清空。

响应 200：草稿对象。

错误：同新建（没有 `conflict`）；草稿不存在（例如已在另一台电脑上发布或删除）返回 `not_found`。

### DELETE /api/v1/notices/drafts/{draft_id}

删除草稿。响应 204；草稿不存在或不是我的时也返回 204。

## GET /api/v1/notices

我收到的公告，按发布时间倒序；已撤回的不返回。工作台公告栏、公告列表、手机端工作台都用它。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `filter` | string | 否 | `all`（默认）、`unread`（未读）、`unacked`（重要公告中还没点“已阅”的） |
| `limit`、`cursor` | — | 否 | 分页，见 [../README.md](../README.md#分页) |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 公告摘要，见下表 |
| `next_cursor` | string | 下一页游标，没有更多时缺省 |
| `unread_count` | number | 我未读的公告数（不受 `filter` 影响），用于工作台的角标 |
| `unacked_count` | number | 我还没点“已阅”的重要公告数 |

公告摘要（也用于 `notice_new` 推送）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 公告 ID |
| `title` | string | 标题 |
| `summary` | string | 纯文本摘要，前 100 字 |
| `important` | boolean | 是否重要公告 |
| `scope_kind` | string | `all`、`depts`、`users`；客户端据此显示“全员”“部门”等标签 |
| `publish_dept` | DeptRef | 发布部门 |
| `publisher` | UserRef | 发布人 |
| `published_at` | string | 发布时间 |
| `attachment_count` | number | 附件数 |
| `read_at` | string \| null | 我读的时间，未读为 null |
| `acked_at` | string \| null | 我点“已阅”的时间，没点或不是重要公告为 null |

```json
{
  "items": [
    {"id": 88, "title": "元旦假期安排及值班要求", "summary": "各部门、各位同事：元旦假期为 1 月 1 日至 1 月 3 日，共 3 天。……",
     "important": true, "scope_kind": "all", "publish_dept": {"id": 4, "name": "综合办公室"}, "publisher": {"id": 9, "display_name": "王强"},
     "published_at": "2026-12-14T08:20:00.000Z", "attachment_count": 1, "read_at": null, "acked_at": null},
    {"id": 87, "title": "新聊天工作台试点说明", "summary": "12 月 21 日起信息技术部试点新聊天工作台……",
     "important": false, "scope_kind": "depts", "publish_dept": {"id": 3, "name": "信息技术部"}, "publisher": {"id": 21, "display_name": "李娜"},
     "published_at": "2026-12-13T01:10:00.000Z", "attachment_count": 0, "read_at": "2026-12-13T01:30:12.000Z", "acked_at": null}
  ],
  "unread_count": 1,
  "unacked_count": 1
}
```

## GET /api/v1/notices/published

我发布的公告，按发布时间倒序，含已撤回的。只返回本人发布的；同部门的其他部门管理员、系统管理员不能管理别人发的公告。草稿不在这里，见「草稿」。

查询参数：`limit`、`cursor`。

响应 200：`{"items": [...], "next_cursor": "..."}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id`、`title`、`important`、`scope_kind`、`publish_dept`、`published_at` | — | 同公告摘要 |
| `recalled_at` | string \| null | 撤回时间，未撤回为 null |
| `recipient_count` | number | 接收人数 |
| `read_count` | number | 已读人数；撤回后停在撤回时刻 |
| `acked_count` | number | 已点“已阅”的人数，只对重要公告有意义 |

## GET /api/v1/notices/{notice_id}

公告详情。打开详情不会自动标记已读，客户端打开后另调 read。

| 调用人 | 结果 |
| --- | --- |
| 接收人 | 返回详情；公告已撤回时返回 `notice_recalled` |
| 发布人 | 返回详情（含已撤回的），并带完整的发布范围 `scope` |
| 其他人 | `not_found` |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id`、`title`、`summary`、`important`、`scope_kind`、`publish_dept`、`publisher`、`published_at` | — | 同公告摘要 |
| `body_html` | string | 净化后的正文 |
| `recipient_count` | number | 接收人数，用于显示“发布范围 全单位 186 人” |
| `attachments` | object[] | 附件：`file` 文件引用（`id`、`name`、`size`、`mime`，见 [../messages.md](../messages.md#文件引用)）；`source` 从文件库选择时的位置，可缺省 |
| `recalled_at` | string \| null | 撤回时间；接收人看到的总是 null |
| `is_recipient` | boolean | 我是否接收人 |
| `read_at`、`acked_at` | string \| null | 我的阅读状态；不是接收人时为 null |
| `published_by_me` | boolean | 是否我发布的；为 true 时客户端显示阅读统计、提醒未读和撤回 |
| `scope` | object | 只有发布人能看到：`kind`，以及 `depts`（DeptRef[]）或 `users`（UserRef[]） |

- 接收人只看到范围类型和人数，看不到范围里的部门和人员名单。
- 附件的预览和下载按文件 ID 走 [files.md](files.md)。

```json
{
  "id": 88, "title": "元旦假期安排及值班要求",
  "summary": "各部门、各位同事：元旦假期为 1 月 1 日至 1 月 3 日，共 3 天。……",
  "body_html": "<p>各部门、各位同事：</p><p>元旦假期为 1 月 1 日至 1 月 3 日，共 3 天。……</p><p>特此通知。</p>",
  "important": true, "scope_kind": "all", "recipient_count": 186,
  "publish_dept": {"id": 4, "name": "综合办公室"}, "publisher": {"id": 9, "display_name": "王强"},
  "published_at": "2026-12-14T08:20:00.000Z", "recalled_at": null,
  "attachments": [{"file": {"id": 5121, "name": "元旦值班表模板.xlsx", "size": 32768, "mime": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"}, "source": "综合办公室空间 / 值班安排"}],
  "is_recipient": true, "read_at": "2026-12-14T08:21:05.000Z", "acked_at": null,
  "published_by_me": true,
  "scope": {"kind": "all"}
}
```

## POST /api/v1/notices/{notice_id}/read

标记已读。客户端在打开公告详情时调用。

- 无请求体。重复调用保留第一次的阅读时间。
- 本人其他在线终端收到 `notice_state`。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `read_at` | string | 阅读时间 |
| `acked_at` | string \| null | 点“已阅”的时间 |

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 公告不存在或我不是接收人 |
| `notice_recalled` | 410 | 公告已撤回；客户端关闭详情和弹窗，从列表里去掉 |

## POST /api/v1/notices/{notice_id}/ack

重要公告点“我已阅读”。同时标记已读（还没读时）。

- 无请求体，重复调用保留第一次的时间。
- 没点“已阅”的重要公告，客户端每次启动和重连后都会再弹出。
- 本人其他在线终端收到 `notice_state`，关闭同一公告的弹窗。

响应 200：同 read，`acked_at` 不为 null。

错误：同 read；另外，不是重要公告时返回 `invalid_request`（`details.fields.notice_id` 为 `not_important`）。

## GET /api/v1/notices/{notice_id}/stats

阅读统计（原型 NoticeDetail 的“阅读统计”）。只有发布人能调，其他人返回 `not_found`。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `notice_id` | number | 公告 ID |
| `recipient_count` | number | 接收人数 |
| `read_count`、`unread_count` | number | 已读、未读人数 |
| `acked_count` | number | 已点“已阅”的人数，只对重要公告有意义 |
| `unread_by_dept` | object[] | 未读的人按主部门汇总，人数多的在前：`dept` 部门（没有主部门的归到 `{"id": 0, "name": "未分配部门"}`）、`count` 人数、`users` 前 6 人（UserRef[]） |
| `last_reminded_at` | string \| null | 最近一次提醒的时间 |
| `recalled_at` | string \| null | 撤回时间；撤回后统计停在撤回时刻 |
| `updated_at` | string | 统计时间（“更新于 10:30”） |

```json
{
  "notice_id": 88, "recipient_count": 186, "read_count": 152, "unread_count": 34, "acked_count": 140,
  "unread_by_dept": [
    {"dept": {"id": 7, "name": "保卫处"}, "count": 14, "users": [{"id": 51, "display_name": "吴刚"}, {"id": 52, "display_name": "郑凯"}, {"id": 53, "display_name": "冯敏"}, {"id": 54, "display_name": "何涛"}, {"id": 55, "display_name": "许静"}, {"id": 56, "display_name": "韩冰"}]},
    {"dept": {"id": 3, "name": "信息技术部"}, "count": 3, "users": [{"id": 12, "display_name": "赵磊"}, {"id": 31, "display_name": "刘洋"}, {"id": 35, "display_name": "周婷"}]}
  ],
  "last_reminded_at": "2026-12-15T02:32:00.000Z", "recalled_at": null, "updated_at": "2026-12-15T02:30:00.000Z"
}
```

## GET /api/v1/notices/{notice_id}/recipients

已读、未读名单。只有发布人能调，其他人返回 `not_found`。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `status` | string | 是 | `read`（已读，按阅读时间先后）、`unread`（未读，按部门、姓名）、`unacked`（重要公告中没点“已阅”的，按部门、姓名） |
| `dept_id` | number | 否 | 只看主部门是它的人，用于展开“按部门汇总”的一行；传 `0` 只看没有主部门的人（汇总里的“未分配部门”）；不传表示全部 |
| `limit`、`cursor` | — | 否 | 分页 |

响应 200：`{"items": [...], "next_cursor": "..."}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user` | UserRef | 接收人 |
| `dept` | DeptRef \| null | 主部门 |
| `read_at` | string \| null | 阅读时间 |
| `acked_at` | string \| null | 点“已阅”的时间 |

```json
{"items": [
  {"user": {"id": 23, "display_name": "孙悦"}, "dept": {"id": 3, "name": "信息技术部"}, "read_at": "2026-12-14T08:22:00.000Z", "acked_at": "2026-12-14T08:22:30.000Z"},
  {"user": {"id": 21, "display_name": "李娜"}, "dept": {"id": 3, "name": "信息技术部"}, "read_at": "2026-12-14T08:25:00.000Z", "acked_at": "2026-12-14T08:25:10.000Z"}
], "next_cursor": "c_…"}
```

## POST /api/v1/notices/{notice_id}/remind

一键提醒未读的人：由“公告助手”给每个未读的接收人发一条提醒卡片（见「送达方式」）。

- 无请求体；只发给此刻 `read_at` 为 null 的人。
- 同一条公告 1 小时内只能提醒一次，超过返回 `rate_limited`，`details.last_reminded_at` 给出上次提醒时间。
- 重要公告“已读但没点已阅”的人不在提醒范围内。
- 没有未读的人时返回 200，`reminded_count` 为 0。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `reminded_count` | number | 本次提醒的人数 |
| `reminded_at` | string | 提醒时间（“已向 34 人发送提醒 · 10:32”） |

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `not_found` | 404 | 公告不存在或不是我发布的 | — |
| `notice_recalled` | 410 | 公告已撤回 | — |
| `rate_limited` | 429 | 1 小时内已经提醒过 | `last_reminded_at` |

## POST /api/v1/notices/{notice_id}/recall

撤回公告。无请求体，没有时限。

撤回后：

- 接收人的工作台不再显示这条公告，详情返回 `notice_recalled`，附件不能再下载和预览，搜索不到；
- 接收人的在线终端收到 `notice_recalled`，关闭正在显示的详情和弹窗；
- 会话通知里的卡片消息和提醒卡片一并撤回；
- 发布人仍能在“我发布的”里看到这条公告，统计停在撤回时刻；
- 已读记录（announcement\_recipients）保留；
- 撤回不能收回已经看到的内容，需要更正时再发一条更正公告（原型提示）。

响应 200：公告详情，`recalled_at` 不为 null。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `not_found` | 404 | 公告不存在或不是我发布的 |
| `notice_recalled` | 410 | 已经撤回过 |

## event.push

服务端 → 客户端，`d` 的结构如下。推送可能丢失，客户端在启动和重连后以 `GET /api/v1/notices` 为准。

### notice\_new

新公告送达接收人的在线终端。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"notice_new"` |
| `notice` | object | 公告摘要，同 `GET /api/v1/notices` 的一项 |

- 客户端把它加到工作台公告栏；`important` 为 true 时弹窗。

### notice\_recalled

公告被撤回，发给接收人的在线终端。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"notice_recalled"` |
| `notice_id` | number | 被撤回的公告 |

### notice\_state

本人在一个终端上读了公告或点了“已阅”，发给本人的其他在线终端，用于同步未读数和关闭弹窗。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"notice_state"` |
| `notice_id` | number | 公告 ID |
| `read_at` | string \| null | 阅读时间 |
| `acked_at` | string \| null | 点“已阅”的时间 |

```json
{"t": "event.push", "d": {"kind": "notice_new", "notice": {"id": 88, "title": "元旦假期安排及值班要求", "summary": "各部门、各位同事：……", "important": true, "scope_kind": "all", "publish_dept": {"id": 4, "name": "综合办公室"}, "publisher": {"id": 9, "display_name": "王强"}, "published_at": "2026-12-14T08:20:00.000Z", "attachment_count": 1, "read_at": null, "acked_at": null}}}
{"t": "event.push", "d": {"kind": "notice_state", "notice_id": 88, "read_at": "2026-12-14T08:21:05.000Z", "acked_at": "2026-12-14T08:21:09.000Z"}}
```

## 规则

### 权限

- 所有接口在业务层逐一校验权限，不依赖客户端隐藏按钮。
- 系统管理员只是在“发布”上比部门管理员多“全员”和不限部门；查看别人发布的公告、统计、名单和别人的草稿，与普通用户一样不行。
- 发布部门（署名）可以选：系统管理员任选，部门管理员选管理范围内的部门（原型 NoticeDetail“发布部门 综合办公室 发布人 王强”）。

### 频率限制

| 接口 | 限额 |
| --- | --- |
| 发布 | 每人每分钟 5 条 |
| 提醒未读 | 同一公告每小时 1 次 |
| 发布、提醒未读、撤回、标为已读、确认收到，新建、修改、删除草稿 | 每人同时最多 6 个请求，合计；超过时返回 429 `rate_limited`，`details.retry_after` 为秒 |
| 其他 | 没有单独的限额 |

### 操作日志

| action | 记录内容 |
| --- | --- |
| `notice.draft_save` | 草稿 ID、标题、是否新建；同一草稿 10 分钟内的多次保存只记一条 |
| `notice.draft_delete` | 草稿 ID、标题 |
| `notice.publish` | 公告 ID、标题、是否重要、范围类型、接收人数、发布部门；从草稿发布时记草稿 ID |
| `notice.remind` | 公告 ID、提醒人数 |
| `notice.recall` | 公告 ID、撤回时已读人数 |

- action 命名以 [audit.md](audit.md) 为准。对象 `target` 是 `notice:<id>`，草稿是 `notice_draft:<id>`；对象说明是标题。
- 正文不写进操作日志。

### 保留

- 公告、草稿和附件不随消息、文件保留期清理（文件保留期只清理聊天文件，见 [files.md](files.md#保留期与清理)）。

### 搜索

- 公告的标题和正文进 Elasticsearch 公告索引，发布和撤回经 outbox 异步更新索引，查询按接收人过滤，接口见 [search.md](search.md)。
- 已撤回的公告接收人搜不到；草稿不进索引。

## 实现说明

- 接收人按发布时的组织数据展开：“含下级”按部门树算；一个人的主部门在范围外、另一个所属部门在范围内时也算在内。全员是所有没停用的账号，包括没有部门的人，不含系统内置管理员。
- 系统内置管理员按账号来源（`source` 为 `builtin`）认，不看角色。指定人员里有它时不报错，展开时去掉，和停用的账号一样；去掉以后没有人了，发布返回 `invalid_request`（`fields.scope` 为 `no_recipients`）。它自己仍能发布和管理公告。改这条规则（2026-12-23）以前发布的公告不回改，接收人里可能还有它。
- 部门管理员选了管理范围外的发布部门时，返回 `notice_scope_not_allowed`，这个部门列在 `details.dept_ids` 里。
- 被任命的部门都已删除的部门管理员没有可管理的部门，按不能发布处理，返回 `forbidden`。
- 标题前后的空白去掉；正文长度按净化后的 HTML（含标签）算字符数。
- 附件：从文件库选的，以及已经用在别的草稿或公告里的，新建文件记录（同一份内容不重复存储），所以响应里的文件 ID 可能与提交的不同，以响应为准。`source` 从本人看得到的一级文件夹开始，共享给本人的文件夹不带出它的上级目录。
- 草稿：去掉的附件、随草稿删除的附件，没发布的改回“没用掉”，之后按无人引用清理。草稿里选的部门、人员后来被删除的，草稿照常打开，再保存时返回 `not_found`。
- 发布：先写公告和附件，再分批写接收人（每批 500 人，单独提交），全部写完才对接收人和发布人可见，并推送 `notice_new`。`published_at` 是收到发布请求的时间。
- 同一 `request_id` 不论隔多久都只发布一次，重试不重新检查内容，也不计入频率限制；服务在发布途中重启时，用同一 `request_id` 重试会接着做完。没有带 `request_id` 的，重试会成为新的一条。
- 会话通知：发布、提醒的事务里按每批 200 人投递任务，im-worker 逐个写进接收人与“公告助手”的会话，写好后最多晚 1 秒推给在线终端。消息 ID 由公告、发布或提醒的时间、接收人和投递任务时生成的随机串算出：任务重试不会重复发，别人也算不出来、不能抢先用掉。
- 会话通知按钮里的服务器地址取发布人（提醒时是点提醒的人）当时连的地址；不在服务器证书里的地址不用，换成证书里的第一个。
- 撤回公告后，已经发的卡片（含提醒的）由 im-worker 逐条撤回，会话里各追加一条撤回事件；还没发的不再发。过了消息保留期被清理的卡片没有可撤的。
- 上线这一功能以前发布的公告没有会话通知，不补发；提醒未读照常发卡片。
- 阅读统计和名单里的主部门按现在的组织数据，不是发布时的；主部门已删除的归到“未分配部门”。名单的“按部门、姓名”是部门树的顺序和姓名拼音，没有主部门的在最后；统计里人数相同的部门也按部门树的顺序。
- 普通公告的 `status=unacked` 名单是空的。
- 提醒未读：没有未读的人时返回 `reminded_count: 0`，不算提醒过；出错的也不算，不占 1 小时一次的名额。
- 撤回后，接收人访问附件返回 `not_found`；已经转发到会话里的、已经下载的附件不受影响。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **普通用户不能发布**：只有系统管理员和部门管理员能发布（需求只写了这两种角色）。
- **范围展开的时机**：发布时展开成接收人名单，之后入职或调入部门的人收不到，调出的人仍能看到（接收人名单在发布时就确定，统计才稳定）。
- **接收人看不到范围名单**：接收人只看范围类型和人数。
- **只有发布人能管理已发布的公告**：统计、名单、提醒和撤回只对发布人开放。
- **上限**：标题 60 字（原型“11 / 60”）、正文 100000 字符、附件 10 个；发布每人每分钟 5 条；同一公告每小时提醒 1 次。
- **只提醒未读**：重要公告“已读但没点已阅”的人不在提醒范围内。
- **公告的保留期**：公告、草稿和附件不随保留期清理（需求的数据保留只说了消息和文件）。
- **附件来源**：只允许本机上传和从文件库选择，不允许直接引用聊天里的文件。
- **草稿数量**：每人最多 20 份，不自动过期。
- **草稿保存的日志合并**：同一草稿 10 分钟内的多次保存只记一条操作日志。

## 待确认

1. **正文白名单**：表格、标题、列表等按草案放开；不允许图片。是否允许图片（需要另定图片的存放和权限）、表格是否保留，由 C 的「公告与文件库 · 公告、文件库与预览界面」做编辑器时确认。
2. **表格的列数**：一张表格算上跨列、跨行后先按最多 100 列，超过时去掉全部跨列、跨行。正常的值班表远到不了，要不要调整。
