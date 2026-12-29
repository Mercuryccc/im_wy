# 收藏表情接口（/api/v1/stickers）

**状态**：已实现（`server/internal/file`，见「实现说明」）；接口桩仍保留，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「文件与截图 · 文件上传、加密存储与下载」，使用方 C 的「文件与截图 · 文件与图片消息」、B 的「文件与截图 · 文件、图片与拍照」。

- 依据：需求「即时通讯」（头像与表情包、自定义表情包：把本地图片或收到的表情加入自己的表情，可删除、调整顺序，各端同步）。
- 结构定义在 `server/internal/protocol/sticker.go`；表情消息 `sticker` 的内容在 [../messages.md](../messages.md#sticker)，文件上传在 [files.md](files.md)。
- 本文的规则已经确认；可调的默认值见文末。

## 接口一览

| 方法与路径 | 用途 | 谁能调 |
| --- | --- | --- |
| `GET /api/v1/stickers` | 本人的收藏表情列表 | 登录用户 |
| `POST /api/v1/stickers` | 把一张图片加进收藏表情 | 登录用户 |
| `DELETE /api/v1/stickers/{sticker_id}` | 删除一个收藏表情 | 登录用户，只能删自己的 |
| `PUT /api/v1/stickers/order` | 调整收藏表情的顺序 | 登录用户 |

- 每人一个收藏表情列表，只有本人能看到和修改；不分享给别人，也没有单位统一的表情包。
- 系统管理员、部门管理员也只能管自己的列表。本组接口都不写操作日志。
- 修改后向本人全部在线终端推送 `event.push` 的 `stickers_changed`（见「stickers\_changed」），各终端重新取列表。

## 收藏表情对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 收藏表情的 ID，删除和排序时用 |
| `file` | object | 表情图片（[文件引用](../messages.md#文件引用)：`id`、`name`、`size`、`mime`），是用途为 `sticker` 的文件记录；发表情消息时填它的 `id` |
| `width`、`height` | number | 图片像素尺寸，由服务端读取图片得到 |
| `created_at` | string | 添加时间 |

```json
{"id": 501, "file": {"id": 90211, "name": "收到.gif", "size": 48213, "mime": "image/gif"}, "width": 240, "height": 240, "created_at": "2027-01-11T02:20:00.000Z"}
```

- 表情图片按文件 ID 下载、取缩略图，见 [files.md](files.md)；客户端在表情面板里显示缩略图，发出后按原图显示（动图照常播放）。
- 表情图片是本人的文件，不是聊天文件，不随文件保留期清理；发到会话里的表情消息另有一条聊天文件记录，按聊天文件的规则处理（[../messages.md](../messages.md#sticker)）。

## GET /api/v1/stickers

本人的全部收藏表情，按本人排好的顺序（新添加的在最前）。不分页。

响应 200：`{"items": [收藏表情对象, ...]}`。

## POST /api/v1/stickers

把一张图片加进收藏表情。两种来源：

| 来源 | 做法 |
| --- | --- |
| 从本机图片添加 | 先按 [files.md](files.md) 上传，用途 `purpose` 为 `sticker`，再用得到的 `file.id` 调本接口 |
| 从收到的表情或图片添加 | 直接用那条 `sticker`、`image` 消息里的 `file.id`；本人须能下载这个文件（在会话中、在可见范围内、消息没有撤回） |

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `file_id` | number | 是 | 图片的文件 ID |

响应：新加入时 201，内容相同的表情已在列表里时 200 返回已有的那个（不重复添加，也不改顺序）。响应体是收藏表情对象。

- 图片必须是 GIF、PNG、JPG 或 WebP，不超过 1 MB；服务端读取图片头得到宽高，读不出来时按格式不对处理。
- 从消息添加时，服务端为本人新建一条用途为 `sticker` 的文件记录（同一份内容不重复存储），所以响应里的 `file.id` 和请求里的不同；本机上传的 `sticker` 文件直接使用。
- 新加入的排在最前。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 缺少 `file_id`；不是支持的图片格式 | `fields`，如 `{"file_id": "not_image"}` |
| `file_too_large` | 413 | 图片超过 1 MB | `max_size`：上限，字节 |
| `not_found` | 404 | 文件不存在，或你无权下载 | — |
| `sticker_full` | 409 | 收藏的表情已达上限 | `max_count`：上限 |
| `rate_limited` | 429 | 本人同时进行的添加、删除、排序超过 6 个 | `retry_after`：秒 |

## DELETE /api/v1/stickers/{sticker_id}

从收藏表情里删除一个。响应 204；已经删除的也返回 204。

- 只删收藏，不影响已经发出的表情消息。
- 删除后这条 `sticker` 文件记录不再被引用，按 [files.md](files.md) 的无引用清理规则处理。

错误：`not_found`（404）不是你的收藏表情；`rate_limited`（429）见「规则」。

## PUT /api/v1/stickers/order

整体调整顺序（例如在表情面板里拖动、“移到最前”）。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `ids` | number[] | 是 | 本人全部收藏表情的 ID，按新的顺序排列；必须恰好是当前的全部 |

响应 204。

错误：`invalid_request`（400）列表不完整、有重复或有不是你的 ID，`details.expected` 为当前全部 ID（按当前顺序）；`rate_limited`（429）见「规则」。

## stickers\_changed

服务端 → 客户端，`event.push` 的一种（总表见 [../ws.md](../ws.md#eventpush-类型总表)）。本人添加、删除、排序收藏表情后，推给本人的全部在线终端，含发起修改的终端。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"stickers_changed"` |

- 客户端收到后重新调 `GET /api/v1/stickers`；重复收到无害。
- 离线的终端在下次打开表情面板（或登录后）时取一次列表。

```json
{"t": "event.push", "d": {"kind": "stickers_changed"}}
```

## 规则

- **频率限制**：添加、删除、排序每人同时最多 6 个请求，超过时返回 429 `rate_limited`，`details.retry_after` 为要等的秒数；取列表不限。
- **降级模式**：服务端不可达时不能添加、删除、排序；桌面端可以用本地缓存的列表显示表情面板，但表情消息要等恢复连接后才能发（降级直连只发文字、图片、文件，见 [../offline.md](../offline.md)）。

## 实现说明

- 存放在表 `user_stickers`（迁移 000024）：每人每个 blob 一行，用来判断“内容相同的已在列表里”；顺序存在 `position` 列，新加的取当前最小值减 1，整体排序时改成 0、1、2……
- `POST`：
  - 按 `file_id` 必填 → 本人能访问（无权访问、已撤回都回 `not_found`）→ 扩展名是 GIF、PNG、JPG、WebP → 不超过 1 MB → 读得出宽高 → 已在列表里 → 数量上限的顺序检查。大小先于读图片检查，所以超过 1 MB 的坏图片回 `file_too_large`。
  - JPG、PNG、GIF 用 Go 标准库读图片头；WebP 从 RIFF 文件头的 VP8X、VP8、VP8L 块读宽高，不解码图片。
  - 加入、排序时锁住本人的全部收藏，同一个人同时加入不会超过上限。
- `DELETE`：删本人的；这个 ID 是别人的收藏时回 `not_found`，不存在时（含已删除的）回 204，因为已删除的分不出原来是谁的。删掉的收藏留下的 `sticker` 文件记录，由无引用清理删除（[files.md](files.md#保留期与清理)）。
- `PUT …/order`：`ids` 缺少时 `fields.ids` 为 `required`，不完整、重复或有别人的为 `mismatch`，都带 `details.expected`。
- `stickers_changed` 在事务提交后推；再加一次已有的不推。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **收藏数量**：每人最多 300 个（够日常使用，列表一次返回不用分页）。
- **单个表情大小**：最大 1 MB（表情图通常几十 KB，限制大图被当作表情反复转发）。
- **图片格式**：GIF、PNG、JPG、WebP（与图片消息的常见格式一致，BMP 太大不收）。
