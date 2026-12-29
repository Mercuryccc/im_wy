# 文件接口（/api/v1/files）

**状态**：已实现（`server/internal/file`，见「实现说明」），缩略图、Office 转换和正文抽取由 im-worker 做；接口桩（`IM_STUBS=on`）仍保留，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「文件与截图 · 文件上传、加密存储与下载」（Office 转换和文本预览是「公告与文件库 · 公告、文件库与 Office 预览」加上的），使用方 C 的「文件与截图 · 文件与图片消息」「文件与截图 · 截图、标注与桌面端文件集成」「公告与文件库 · 公告、文件库与预览界面」「工程与技术验证 · 验证：浏览器端大文件上传」，B 的「文件与截图 · 文件、图片与拍照」「公告与文件库 · 公告与文件库」。

- 依据：技术设计「文件服务与 Office 预览」（上传流程、加密存储、下载与权限、缩略图与预览、Office 转换、回收与容量）「数据模型」（blobs、files、upload\_sessions）「安全设计 · 页面安全」，需求「即时通讯」（大文件）「共享文件库」「性能与容量」「管理后台规则 · 文件管控」「数据保留」，原型 FileTransfer、Screenshot、FilePreview、Files。
- 结构定义在 `server/internal/protocol/file.go`。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/files/policy` | 文件策略：单文件上限、类型黑/白名单、分块参数，供上传前预检 | 登录用户 | 不写 |
| `POST /api/v1/files/uploads` | 创建上传；有未完成的同一上传时取回原会话 | 登录用户，按用途校验权限 | 不写 |
| `GET /api/v1/files/uploads/{upload_id}` | 续传查询：已收到的块位图 | 创建者本人 | 不写 |
| `POST /api/v1/files/uploads/{upload_id}/proof` | 秒传应答 | 创建者本人 | 不写 |
| `PUT /api/v1/files/uploads/{upload_id}/chunks/{index}` | 上传一个分块（二进制请求体） | 创建者本人 | 不写 |
| `POST /api/v1/files/uploads/{upload_id}/complete` | 完成上传：整文件校验后入库 | 创建者本人 | 不写 |
| `DELETE /api/v1/files/uploads/{upload_id}` | 取消上传 | 创建者本人 | 不写 |
| `GET /api/v1/files/{file_id}` | 文件信息 | 有权访问该文件的人 | 不写 |
| `GET /api/v1/files/{file_id}/download` | 下载，支持 Range | 有权访问的人，或持下载票据 | 写 |
| `POST /api/v1/files/{file_id}/download-ticket` | 申请一次性下载票据 | 有权访问的人 | 不写（用票据下载时写） |
| `GET /api/v1/files/{file_id}/thumbnail` | 图片缩略图 | 有权访问的人 | 不写 |
| `GET /api/v1/files/{file_id}/preview` | 预览状态 | 有权访问的人 | 不写 |
| `GET /api/v1/files/{file_id}/preview/content` | 预览内容：图片原图、PDF、转换后的 PDF、文本前 1 MB | 有权访问的人 | 写 |

- “有权访问”见「访问权限」。
- 返回文件字节的接口（下载、缩略图、预览内容）和分块上传不是 JSON；出错时仍返回 JSON 的 `{"err": {...}}`。

## 上传流程

1. **预检**：调 `GET /api/v1/files/policy`，先在本地检查大小和扩展名，不合规直接提示，不必创建上传。服务端仍会再查一次。
2. **算哈希**：计算整个文件的 SHA-256。桌面端由 Rust 计算，浏览器端在 Web Worker 里流式计算（4 GB 约 20–40 秒），界面显示进度。
3. **创建上传**：提交文件名、大小、SHA-256、用途和目标。服务端先查大小上限、类型黑/白名单和目标权限。
   - 服务器已有相同内容：返回 `status` 为 `challenge` 和一个挑战，转第 4 步。
   - 否则返回 `uploading`，转第 5 步。
4. **秒传**：按挑战计算指定区间的 SHA-256 并提交。答对即完成，不用上传；答错时会话转为 `uploading`，转第 5 步。
5. **分块上传**：按 8 MB 分块，3 路并发，每块在请求头带自己的 SHA-256。块可以任意顺序上传，一块失败只重传这一块。
6. **断点续传**：断网、休眠或重启后，用 `GET /api/v1/files/uploads/{upload_id}` 取回位图，只传缺的块。客户端丢了 `upload_id` 时，用相同参数再创建一次上传，会取回原会话。
7. **完成**：全部块到齐后调用完成接口。服务端顺序解密、计算整文件 SHA-256，与声明值一致才入库；不一致则删除会话和已收到的块，客户端从头重传。
8. **使用文件**：拿到 `file.id` 后按用途使用，见「用途」。

- 上传会话从创建起保留 7 天，到期删除会话和临时块。
- 速率：千兆网单文件 ≥ 50 MB/s 靠客户端 8 MB 分块、3 路并发上传；服务端收块时流式校验并加密写盘，下载时边解密边输出，都不把整个文件读进内存。
- 截图按图片上传（`purpose` 为 `chat`），完成后发 `image` 消息（[messages.md](../messages.md)）。
- 暂停和继续由客户端控制：暂停就是不再发新的块，服务端不需要通知。

### 用途

每条文件记录有一个用途（`purpose`），决定它绑定到哪里、谁能访问、按什么规则删除。创建上传时就要说明用途和目标。

| purpose | 目标字段 | 创建时校验 | 完成后怎么用 |
| --- | --- | --- | --- |
| `chat` | `conv_id` | 本人是该会话的成员（含文件传输助手，会话类型 `self`） | 发 `image`、`file` 消息时引用 `file.id`，见 [messages.md](../messages.md)「文件引用」和本文「在消息里使用文件」 |
| `space` | `space_id`、`parent_id` | 本人在目标目录有写权限（读写成员、空间管理员、个人空间的主人、被共享了 `edit` 的人）；目录存在；空间剩余容量 ≥ 文件大小 | 用文件库接口以 `file.id` 登记到目录，同名文件成为新版本，见 [spaces.md](spaces.md) |
| `notice` | 无 | 本人有发布公告的权限（系统管理员、部门管理员） | 存进公告草稿或发布公告时把 `file.id` 放进附件，见 [notices.md](notices.md) |
| `sticker` | 无 | 只接受图片：jpg、jpeg、png、gif、webp；大小不超过表情图片的上限（[stickers.md](stickers.md)） | 用收藏表情的接口以 `file.id` 添加，见 [stickers.md](stickers.md) |
| `avatar` | — | 不经本文创建：由上传头像的接口（[org.md](org.md)）在服务端直接建立文件记录，复用本文的加密存储；本文的接口传 `avatar` 返回 `invalid_request` | 只经 [org.md](org.md) 的取头像接口读取 |
| `open` | 无 | 只由开放接口创建；本文的 `/api/v1` 接口传 `open` 返回 `invalid_request` | 应用发消息时再绑定会话，地址和鉴权见 [../open.md](../open.md) |

- 文件用掉之前（聊天文件还没发出、文件库文件还没登记到目录、公告附件还没随公告发布、表情图片还没加进收藏、开放接口的文件还没发出），只有上传人能访问。
- 上传完成后 7 天内没被用掉的文件记录视为无人引用，由每日任务删除；存在公告草稿里的附件有人引用，不删除。

## GET /api/v1/files/policy

客户端上传前预检用的文件策略。谁能调：登录用户。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `max_file_size` | number | 单文件大小上限，字节；聊天和文件库共用，默认 4 GB（`4294967296`） |
| `type_rule` | string | 类型限制方式：`blacklist`（只禁止列出的扩展名）或 `whitelist`（只允许列出的扩展名） |
| `extensions` | string[] | 名单里的扩展名，小写，不带点，如 `["exe", "bat"]`；黑名单为空表示不限制 |
| `chunk_size` | number | 分块大小，字节，当前为 `8388608`（8 MB） |
| `upload_parallel` | number | 建议的并发块数，当前为 3 |

- 默认是空的黑名单，即不拦截（技术设计「待定技术问题」：文件类型黑名单默认值）。
- 由系统管理员在“消息与文件设置”里修改，接口见 [admin.md](admin.md)。创建上传和完成上传时都按当时的设置检查。
- 扩展名取文件名最后一个点之后的部分，转成小写。没有扩展名的文件：黑名单下允许，白名单下拒绝。

```json
{"max_file_size": 4294967296, "type_rule": "blacklist", "extensions": [], "chunk_size": 8388608, "upload_parallel": 3}
```

## POST /api/v1/files/uploads

创建上传。谁能调：登录用户，按「用途」校验目标权限。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 是 | 文件名，含扩展名，1–255 个字符；不能含 `/ \ : * ? " < > \|`、控制字符和改变文字方向的字符，不合规时拒绝而不是替换，见「文件名规则」 |
| `size` | number | 是 | 字节数，至少 1（空文件不能上传） |
| `sha256` | string | 是 | 整个文件的 SHA-256，64 位小写十六进制 |
| `purpose` | string | 是 | `chat`、`space`、`notice` 或 `sticker` |
| `conv_id` | number | `chat` 时必填 | 会话 ID |
| `space_id` | number | `space` 时必填 | 空间 ID |
| `parent_id` | number \| null | 否 | `space` 时的目标目录，即目录项 ID（见 [spaces.md](spaces.md)）；不传、null 或 0 为空间根目录 |

- MIME 类型由服务端按扩展名确定，不接受客户端提供的值。
- 同一个人用相同的 `sha256`、`size`、`purpose` 和目标再次创建，且有未过期、未完成（`challenge` 或 `uploading`）的会话时，返回原会话（200），文件名改为本次请求的值。已完成的会话不复用。

响应：新建 201，取回原会话 200。都返回上传会话对象：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `upload_id` | string | 上传会话 ID，`up_` 开头的不透明字符串 |
| `status` | string | `challenge`：服务器已有相同内容，等待秒传应答；`uploading`：分块上传中；`completed`：已完成 |
| `name`、`size`、`sha256`、`purpose`、`conv_id`、`space_id`、`parent_id` | — | 创建时的值 |
| `chunk_size` | number | 分块大小，字节 |
| `chunk_count` | number | 总块数，= ⌈size ÷ chunk\_size⌉ |
| `received` | string | 已收到的块位图，Base64，见下 |
| `received_count` | number | 已收到的块数 |
| `parallel` | number | 建议的并发块数 |
| `challenge` | object | 只在 `challenge` 状态出现：`offset` 区间起点（字节）、`length` 区间长度（字节）、`nonce` 随机数（Base64） |
| `file` | object | 只在 `completed` 状态出现：文件信息，见「GET /api/v1/files/{file\_id}」 |
| `created_at` | string | 创建时间 |
| `expires_at` | string | 到期时间，创建后 7 天 |

位图：

- 长度为 ⌈chunk\_count ÷ 8⌉ 字节，标准 Base64（RFC 4648，带填充）编码。
- 第 i 块（从 0 开始）对应第 ⌊i ÷ 8⌋ 个字节里从高位数起的第 (i mod 8) 位，1 表示已收到。
- 例：共 10 块，已收到第 0、1、2、5 块 → 字节 `0xE4 0x00` → `"5AA="`。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `file_too_large` | 413 | 超过单文件上限；`sticker` 超过表情图片的上限 | `max_size` |
| `file_type_not_allowed` | 400 | 扩展名被禁止；`sticker` 不是图片 | `ext`、`type_rule` |
| `not_member` | 403 | `chat`：不是该会话的成员 | — |
| `space_readonly` | 403 | `space`：本人在目标目录只有只读权限（只读成员、群解散后的原群主、共享权限为 `view`） | — |
| `forbidden` | 403 | `space`：没有该空间的上传权限；`notice`：没有发布公告的权限 | — |
| `not_found` | 404 | 会话、空间或目录不存在，或无权知道它是否存在 | — |
| `space_quota_exceeded` | 409 | 空间剩余容量不足 | `quota_bytes` 容量、`used_bytes` 已用、`need_bytes` 本次需要，字节（同 [spaces.md](spaces.md)） |
| `invalid_request` | 400 | 字段缺失或格式不对；`purpose` 为 `open` 或 `avatar` | `fields` |
| `rate_limited` | 429 | 创建过于频繁、本人未完成的上传太多，或本人同时进行的创建、取消请求超过 6 个 | `reason`：`too_frequent` 或 `too_many_uploads`，同时进行的超过时没有；`retry_after`：秒 |

示例（服务器已有相同文件，返回秒传挑战）：

```http
POST /api/v1/files/uploads
Content-Type: application/json

{"name": "V1 技术设计.docx", "size": 2516582, "sha256": "5f2b9c0e7a4d13a8c6e2f90b1d47a3e8c2b6f0d9e4a1c7b3f8d2e6a0c9b5f1e7", "purpose": "chat", "conv_id": 2048}
```

```json
{
  "upload_id": "up_01JH8Z3K9QX7R2M4V6T8W0Y1B3",
  "status": "challenge",
  "name": "V1 技术设计.docx", "size": 2516582,
  "sha256": "5f2b9c0e7a4d13a8c6e2f90b1d47a3e8c2b6f0d9e4a1c7b3f8d2e6a0c9b5f1e7",
  "purpose": "chat", "conv_id": 2048,
  "chunk_size": 8388608, "chunk_count": 1, "received": "AA==", "received_count": 0, "parallel": 3,
  "challenge": {"offset": 1180672, "length": 1048576, "nonce": "q3Jx0b7mT9GkW2cVhL5sPw=="},
  "created_at": "2027-01-11T01:41:02.120Z",
  "expires_at": "2027-01-18T01:41:02.120Z"
}
```

## POST /api/v1/files/uploads/{upload_id}/proof

秒传应答。谁能调：创建者本人。

挑战：

- 区间为文件的 [`offset`, `offset` + `length`) 字节；`length` 为 min(文件大小, 1 MB)，`offset` 随机。
- 应答值 = SHA-256(Base64 解码后的 `nonce` 字节 ‖ 区间内的文件字节)，64 位小写十六进制。
- 加 `nonce` 是为了让只知道哈希值、没有文件的人答不出来（小文件的区间就是整个文件）。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `sha256` | string | 是 | 应答值 |

响应 200：上传会话对象，`status` 为 `completed`，`file` 是新建的文件记录（同一 blob，不重复存储）。

- 每个会话只有一次应答机会。
- 在 `challenge` 状态下也可以不应答、直接上传分块：服务端取消挑战，按普通上传处理。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `upload_proof_failed` | 400 | 应答不对；挑战作废，会话已转为 `uploading`，客户端改为分块上传 | — |
| `conflict` | 409 | 会话不在 `challenge` 状态 | `status` |
| `upload_expired` | 410 | 会话已过期 | — |
| `not_found` | 404 | 会话不存在或不是本人的 | — |
| 同「完成」的权限类错误 | — | 应答期间失去了目标权限，见「完成」 | — |

## PUT /api/v1/files/uploads/{upload_id}/chunks/{index}

上传一个分块。谁能调：创建者本人。

请求：

- 路径参数 `index`：块序号，从 0 开始。第 i 块是文件的 [i × chunk\_size, min((i + 1) × chunk\_size, size)) 字节；除最后一块外，每块长度都等于 `chunk_size`。
- 请求头：

| 请求头 | 值 |
| --- | --- |
| `Authorization` | `Bearer <访问令牌>` |
| `Content-Type` | `application/octet-stream` |
| `Content-Length` | 本块的字节数 |
| `X-Chunk-SHA256` | 本块的 SHA-256，64 位小写十六进制 |

- 请求体：本块的原始字节，**不是 JSON，也不做 Base64**。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `index` | number | 本块序号 |
| `received_count` | number | 已收到的块数 |
| `chunk_count` | number | 总块数 |

- 服务端校验长度和 SHA-256，通过后立即加密写入临时目录，并在位图里记下；不通过不保存。
- 已收到的块再次上传时不再写入，直接返回 200。
- 建议 3 路并发；一块失败只重传这一块，按 1、2、4 秒退避重试。
- 一块传了 1 分钟以上连接还是断了，说明网络太慢：几块同时传会平分带宽，都赶不上服务端收请求体的时限（5 分钟）。从此全部上传合计一次只传一块，几个文件轮流；没有正在传的文件时（传完、都暂停或停下）恢复原来的并发。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `chunk_hash_mismatch` | 400 | 本块内容和 `X-Chunk-SHA256` 不符，重传这一块 | — |
| `invalid_request` | 400 | 序号越界、长度不对、缺少 `X-Chunk-SHA256` | `fields` |
| `payload_too_large` | 413 | 请求体超过 `chunk_size` | — |
| `conflict` | 409 | 会话已完成 | `status` |
| `upload_expired` | 410 | 会话已过期 | — |
| `not_found` | 404 | 会话不存在、已取消或不是本人的 | — |
| `rate_limited` | 429 | 本人同时进行的分块请求超过上限 | — |

```http
PUT /api/v1/files/uploads/up_01JH8Z…/chunks/93
Authorization: Bearer at_…
Content-Type: application/octet-stream
Content-Length: 8388608
X-Chunk-SHA256: 0c4e7d…（64 位）

<8388608 字节>
```

```json
{"index": 93, "received_count": 94, "chunk_count": 269}
```

## GET /api/v1/files/uploads/{upload_id}

续传查询。谁能调：创建者本人。

- 响应 200：上传会话对象，`received` 是当前位图。
- 错误：`upload_expired`（410）、`not_found`（404）。

## POST /api/v1/files/uploads/{upload_id}/complete

完成上传。谁能调：创建者本人。请求体为空。

服务端：

1. 检查全部块都已收到；
2. 再查一次用途对应的权限、大小上限、类型限制和空间配额；
3. 顺序解密并计算整文件 SHA-256，与 `sha256` 一致才移入正式存储、登记 blob 和文件记录；
4. 把缩略图、正文抽取、Office 转换交给 im-worker 异步处理（见「缩略图」「预览」）。

- 同步完成，4 GB 约需 5–10 秒，客户端超时至少设 120 秒。
- 重复调用返回同一结果，所以超时后可以放心重试。

响应 200：上传会话对象，`status` 为 `completed`，`file` 是文件信息。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `upload_incomplete` | 409 | 还有块没收到 | `missing_count` |
| `file_hash_mismatch` | 422 | 整文件 SHA-256 与声明值不符；会话和已收到的块已删除，需重新创建上传 | — |
| `file_too_large`、`file_type_not_allowed` | 413、400 | 上传期间管理员改了文件策略 | 同创建上传 |
| `not_member` | 403 | `chat`：已不是会话成员 | — |
| `space_readonly` | 403 | `space`：上传期间被设为只读，或共享权限改成了 `view` | — |
| `forbidden` | 403 | `space`、`notice`：已没有权限 | — |
| `space_quota_exceeded` | 409 | 空间剩余容量已不足；会话保留，腾出空间后可再完成 | `quota_bytes`、`used_bytes`、`need_bytes` |
| `upload_expired` | 410 | 会话已过期 | — |
| `not_found` | 404 | 会话不存在或不是本人的 | — |

## DELETE /api/v1/files/uploads/{upload_id}

取消上传，删除会话和已收到的块。谁能调：创建者本人。

- 响应 204；会话不存在也返回 204。
- 已完成的会话返回 409 `conflict`：文件已入库，用不到的文件按「用途」里的规则清理。
- 本人同时进行的创建、取消请求超过 6 个时返回 429 `rate_limited`。

## GET /api/v1/files/{file_id}

文件信息。谁能调：有权访问该文件的人。

响应 200（文件对象）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 文件 ID |
| `name` | string | 文件名 |
| `size` | number | 字节数 |
| `mime` | string | MIME 类型，服务端按扩展名确定 |
| `sha256` | string | 整个文件的 SHA-256，客户端可用来校验下载结果 |
| `purpose` | string | `chat`、`space`、`notice`、`sticker`、`open`（头像不经本文访问） |
| `conv_id` | number | `chat` 时出现 |
| `space_id` | number | `space` 时出现 |
| `uploader_kind` | string | `user` 或 `app` |
| `uploader_id` | number | 用户 ID 或应用 ID；转发、发到会话、存入文件库、恢复旧版本、收藏表情产生的副本记为操作人 |
| `created_at` | string | 文件记录的创建时间；聊天文件的保留期按它计算 |
| `thumb_status` | string | 缩略图：`none` 不是图片；`pending` 生成中；`ready` 可获取；`failed` 生成失败 |
| `preview` | object | 预览状态，见「GET /api/v1/files/{file\_id}/preview」 |

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `not_found` | 404 | 文件不存在，或无权访问 | — |
| `file_gone` | 410 | 有权访问，但所在消息已撤回或已过保留期 | `reason`：`recalled` 或 `expired` |

```json
{
  "id": 88213, "name": "V1 技术设计.docx", "size": 2516582,
  "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
  "sha256": "5f2b9c0e7a4d13a8c6e2f90b1d47a3e8c2b6f0d9e4a1c7b3f8d2e6a0c9b5f1e7",
  "purpose": "chat", "conv_id": 2048,
  "uploader_kind": "user", "uploader_id": 17,
  "created_at": "2027-01-11T01:41:03.004Z",
  "thumb_status": "none",
  "preview": {"kind": "office", "status": "ready", "content_type": "application/pdf"}
}
```

## 访问权限

文件信息、下载、缩略图、预览都按同一套规则校验，每次请求都重新校验（用票据下载时也一样）。

| 文件 | 谁能访问 |
| --- | --- |
| 聊天文件，还没被消息引用 | 只有上传人 |
| 聊天文件，已在消息里 | 当前是该会话的成员，并且该消息的序号大于本人的 `joined_seq`（入群前的消息看不到）；退群、被移出后不能访问；群解散后，解散时的成员仍能访问解散前消息里的文件（[convs.md](convs.md)） |
| 文件库文件，还没登记到目录 | 只有上传人 |
| 文件库文件（含历史版本） | 能访问这个目录项的人：部门空间、群空间的成员（含只读成员）和空间管理员；个人空间的主人和被共享了所在文件夹的人；群解散后的原群主（只读）；见 [spaces.md](spaces.md)。回收站里的文件不能下载和预览 |
| 公告附件，还没随公告发布（含存在草稿里的） | 只有上传人 |
| 公告附件 | 公告的接收人和发布人；公告撤回后只有发布人能访问，接收人和其他人一样得到 `not_found`；见 [notices.md](notices.md) |
| 收藏的表情图片 | 只有收藏它的人，见 [stickers.md](stickers.md)；发出去的表情按聊天文件处理，见「在消息里使用文件」 |
| 头像 | 不经本文的接口访问（返回 `not_found`），见 [org.md](org.md) |
| 开放接口上传、还没发出的文件 | 只有上传它的应用，经 [../open.md](../open.md) 使用 |

- 所在消息已撤回、聊天文件已过保留期：谁都不能访问，返回 410 `file_gone`（只对原本有权访问的人返回 410，其他人仍是 404）。
- 无权访问时返回 404 `not_found`，不暴露文件是否存在。
- 系统管理员、部门管理员在这里没有额外权限：管理员不能读消息内容，也不能下载聊天文件、浏览别人的文件库。本系统没有任何查询、导出他人聊天文件的接口。

## 在消息里使用文件

发送、转发文件和图片的服务端处理（由「即时通讯 · 网关、会话与消息写入」的 `msg.send` 调用 file 模块完成）：

- `image`、`file` 消息的 `content.file` 只填 `id`，服务端补全 `name`、`size`、`mime`（[messages.md](../messages.md)「文件引用」）。
- 服务端先校验发送者能访问这个文件（本文「访问权限」），否则返回 `not_found`。
- 这个文件是目标会话的聊天文件、且还没被别的消息引用：直接绑定到这条消息。
- 其他情况，服务端为目标会话**新建一条文件记录**（同一 blob，不重复存储，客户端不用重新上传），并把新 ID 写进消息内容：
  - 转发别的会话里的文件（逐条转发和合并转发都一样）；
  - 把文件库文件“发到会话”；
  - 在同一会话里再发一次已经发过的文件；
  - 发收藏的表情（`sticker` 消息，内容见 [messages.md](../messages.md)）；
  - 开放接口上传的文件（应用发消息时）。
- 合并转发的聊天记录（`chat_record`，[convs.md](convs.md)）里，每个条目的文件都由服务端为目标会话各新建一条文件记录，属于这条聊天记录消息；嵌套的聊天记录只显示标题，不带文件。
- 一条聊天文件记录只属于一条消息（一条聊天记录消息可以有多条），所以撤回和保留期按消息各自生效：撤回原消息不影响已经转发出去的副本。
- 客户端以 `msg.push` 或 `msg.send` 响应里的 `file.id` 为准，不要沿用转发前的 ID。
- 聊天文件“存入文件库”、收到的表情“添加到表情”同样是新建记录，见 [spaces.md](spaces.md)、[stickers.md](stickers.md)。

## GET /api/v1/files/{file_id}/download

下载文件。谁能调：有权访问的人；或持本文件的下载票据。写操作日志。

请求：

- 认证二选一：
  - 请求头 `Authorization: Bearer <访问令牌>`（桌面端、手机端常用）；
  - 查询参数 `ticket`：下载票据（浏览器端），这时不需要 `Authorization`。
- 可选请求头 `Range: bytes=<起>-<止>`（只支持单段）、`If-Range`。

响应 200（整个文件）或 206（Range）。响应头：

| 响应头 | 值 |
| --- | --- |
| `Content-Type` | `application/octet-stream` |
| `Content-Disposition` | `attachment; filename="<ASCII 回退名>"; filename*=UTF-8''<百分号编码的文件名>` |
| `X-Content-Type-Options` | `nosniff` |
| `Content-Length` | 本次返回的字节数 |
| `Accept-Ranges` | `bytes` |
| `Content-Range` | 206 时：`bytes <起>-<止>/<总大小>` |
| `ETag` | `"<sha256>"` |
| `Cache-Control` | `no-store` |

- 服务端边解密边输出；Range 请求只解密涉及的 1 MB 分段，可断点续下。
- 下载没有总时限。HTTP/2 连接上超过 1 分钟一个字节都收不了时（例如电脑休眠）断开，客户端按 `Range` 续传。
- 多段 Range 不支持：忽略 `Range`，返回整个文件（200）。
- 桌面端下载到用户选的位置；手机端也可以申请票据后交给系统下载器。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `unauthorized` | 401 | 没带令牌也没带票据，或令牌无效 | — |
| `download_ticket_invalid` | 403 | 票据无效、过期、已用过，不是这个文件的，或签发以后账号停用了、那次登录结束了 | — |
| `not_found` | 404 | 文件不存在，或无权访问 | — |
| `file_gone` | 410 | 所在消息已撤回或已过保留期 | `reason` |
| `range_not_satisfiable` | 416 | Range 超出文件大小；响应头带 `Content-Range: bytes */<总大小>` | `size` |

## POST /api/v1/files/{file_id}/download-ticket

申请一次性下载票据，供浏览器端交给浏览器原生下载（大文件不能先读进内存）。谁能调：有权访问的人。请求体为空。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `ticket` | string | 票据，`dt_` 开头的随机串 |
| `url` | string | 带票据的下载地址（相对路径），如 `/api/v1/files/88213/download?ticket=dt_…` |
| `expires_at` | string | 失效时间，签发后 5 分钟 |

规则：

- 5 分钟内有效，只能用一次：第一次下载请求到达时即作废（存 Redis，取用即删）。
- 只能下载签发时指定的文件；下载时按签发人的身份重新校验权限。
- 签发时的那次登录要还有效：账号停用，或那次登录退出、被强制下线、被远程擦除、过期以后，票据作废；同一台终端重新登录也不能再用以前的票据。
- 票据是 [README.md](../README.md)「认证」里“令牌不放进 URL”的唯一例外：服务端访问日志把 `ticket` 参数的值替换成 `***`，票据不写进任何日志。
- 浏览器端拿到 `url` 后用 `<a href download>` 交给浏览器下载。
- 浏览器原生下载中断后，浏览器自带的“继续”会因票据已用过而失败，需要重新点下载。

错误：`not_found`（404）、`file_gone`（410）、`rate_limited`（429）。

```json
{"ticket": "dt_7Hk2xQ9mR4tV8wZ1", "url": "/api/v1/files/88213/download?ticket=dt_7Hk2xQ9mR4tV8wZ1", "expires_at": "2027-01-11T01:47:10.000Z"}
```

## GET /api/v1/files/{file_id}/thumbnail

图片缩略图。谁能调：有权访问的人。

- 只有图片（JPG、PNG、GIF、WebP、BMP）有缩略图：上传完成后由 im-worker 异步生成，最长边 400 像素（小图不放大），同样加密存储；GIF 取第一帧。
- 格式为 JPEG（透明背景填白色），客户端按 `Content-Type` 处理，不要写死。
- 响应头同下载，只是 `Content-Type` 为图片类型。
- 浏览器端用 `fetch` 带 `Authorization` 取回后转成 blob 地址显示（`<img>` 不能带请求头）；原图同样，用 `/preview/content`。
- 同一内容的缩略图随 blob 共享，只生成一次。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `preview_not_ready` | 409 | 缩略图还在生成，客户端先显示占位，稍后再取 | `status`：`pending` |
| `preview_unavailable` | 409 | 不是图片，或缩略图生成失败 | `reason`：`type_unsupported` 或 `convert_failed` |
| `not_found`、`file_gone` | 404、410 | 同下载 | — |

## GET /api/v1/files/{file_id}/preview

预览状态。谁能调：有权访问的人。B 的「公告与文件库」、C 的预览界面按它显示生成中、失败、不支持的提示。

按文件类型决定预览方式（技术设计「缩略图与预览」）：

| 文件类型（扩展名） | kind | 处理 |
| --- | --- | --- |
| 图片：jpg、jpeg、png、gif、webp、bmp | `image` | 返回原图，客户端直接显示。JPEG 里可能附加了别的图（例如 HDR 增益图），显示时只用主图 |
| PDF：pdf | `pdf` | 返回原文件，客户端用 PDF.js 显示 |
| Word、Excel、PowerPoint、WPS 文字/表格/演示：doc、docx、xls、xlsx、ppt、pptx、wps、et、dps | `office` | im-worker 经 Gotenberg 转成 PDF 后用 PDF.js 显示；超过 100 MB 不转换 |
| 文本与代码：txt、log、md、csv、json、xml、yaml、yml、ini、conf、sql、sh、bat、ps1、py、go、java、js、ts、c、h、cpp、cs 等 | `text` | 返回前 1 MB，按纯文本显示 |
| HTML、SVG 等可执行内容：html、htm、xhtml、xht、shtml、svg、svgz、mht、mhtml | `none` | 不在线渲染，只能下载 |
| 视频、音频、压缩包和其他 | `none` | 显示文件图标，只能下载 |

响应 200（预览状态对象，文件对象里的 `preview` 也是它）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | `image`、`pdf`、`office`、`text`、`none` |
| `status` | string | `ready` 可以取预览内容；`queued` 排队等待转换；`converting` 转换中；`failed` 转换失败；`unsupported` 不支持预览 |
| `reason` | string | `failed`、`unsupported` 时的原因：`unsafe_type`（可执行内容）、`type_unsupported`（类型不支持）、`too_large`（Office 文件超过 100 MB）、`convert_failed`、`convert_timeout`（超过 120 秒） |
| `content_type` | string | `ready` 时预览内容的类型，如 `application/pdf`、`text/plain; charset=utf-8`、`image/png` |
| `truncated` | boolean | `text`：文件超过 1 MB，只返回前 1 MB |

- Office 文件上传完成后自动排队转换（≤ 100 MB、单个 120 秒超时、同时最多 2 个，技术设计「Office 转换」），结果作为新的加密 blob 保存；同一内容只转换一次，随 blob 共享。首次请求预览时如果还没有转换任务（例如功能上线前上传的文件），补排一次。
- 转换没有百分比进度，只有 `queued`、`converting` 两种状态；客户端每 3 秒查一次。
- Office 以外的文档格式（ODF、RTF 等）按只能下载处理，见「待确认」1。
- `failed`、`unsupported` 时客户端提示“暂不支持预览，请下载查看”。

```json
{"kind": "office", "status": "converting"}
```

```json
{"kind": "none", "status": "unsupported", "reason": "unsafe_type"}
```

## GET /api/v1/files/{file_id}/preview/content

预览内容。谁能调：有权访问的人。写操作日志。

| kind | 返回内容 | Content-Type |
| --- | --- | --- |
| `image` | 原图 | 图片类型，如 `image/png` |
| `pdf` | 原文件 | `application/pdf` |
| `office` | 转换后的 PDF（原文件不下载到本机，原型 FilePreview） | `application/pdf` |
| `text` | 前 1 MB 转成 UTF-8：先按 UTF-8 解码，不是合法 UTF-8 时按 GB18030 解码；截断在完整字符处 | `text/plain; charset=utf-8` |

- 支持单段 Range（PDF.js 按区间加载大文件）。
- 响应头同下载：`Content-Disposition: attachment`、`X-Content-Type-Options: nosniff`、`Cache-Control: no-store`；客户端用 `fetch` 取回后交给 PDF.js 或按纯文本显示，不在新窗口直接打开。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `preview_not_ready` | 409 | Office 文件还在转换 | `status`：`queued` 或 `converting` |
| `preview_unavailable` | 409 | 不支持预览或转换失败，只能下载 | `reason` |
| `not_found`、`file_gone`、`range_not_satisfiable` | 404、410、416 | 同下载 | — |

## 规则

### 操作日志

| 动作 | 何时写 | 记录内容 |
| --- | --- | --- |
| 下载文件 | 每次下载（带或不带票据）；同一终端对同一文件 10 分钟内的 Range 续传请求只记一条 | 用户、终端、IP、文件 ID、文件名、所属会话或空间、是否用票据 |
| 预览文件 | 取预览内容时；同一终端对同一文件 10 分钟内的后续请求（如 PDF.js 的区间请求）只记一条 | 同上 |

- 对象 `target` 是 `file:<id>`，对象说明是文件名。
- 不记文件内容、票据和令牌。
- 动作名和日志结构以 [audit.md](audit.md) 为准。

### 频率限制

| 项目 | 限额 |
| --- | --- |
| 创建上传 | 每人每分钟 60 次 |
| 未完成的上传会话 | 每人同时最多 20 个 |
| 创建、取消上传 | 每人同时最多 6 个请求，两种合计 |
| 分块上传 | 每人同时最多 6 个请求（够两个文件各 3 路并发） |
| 完成上传、秒传应答 | 每人同时最多 6 个请求 |
| 申请下载票据 | 每人每分钟 60 次 |

超过时返回 429 `rate_limited` 和 `Retry-After`。

### 保留期与清理

- 文件保留期**只清理用途为 `chat` 和 `open` 的文件**（聊天文件，含发出去的表情；应用经开放接口上传的文件）：按文件记录的创建时间计算（原型 AdminSystem：“按上传时间计算”）；到期的由每天 01:00 的清理删除，删除后返回 `file_gone`（`expired`）。设置和清理任务见 [admin.md](admin.md)、[monitor.md](monitor.md)。
- 文件库的文件（`space`，含历史版本）、公告附件（`notice`）、收藏的表情（`sticker`）、头像（`avatar`）不随保留期删除：文件库文件在回收站到期或被彻底删除、空间被删除时删除（[spaces.md](spaces.md)）；公告附件随公告保留（[notices.md](notices.md)）；表情图片移出收藏后不再被引用，按无人引用的文件清理（[stickers.md](stickers.md)）；头像由 [org.md](org.md) 的头像接口使用，更换或删除头像时删除。
- 上传后 7 天没被用掉的文件记录按无人引用删除，见「用途」。
- 没有任何文件记录引用的 blob，宽限 24 小时后删除（技术设计「回收与容量」）。
- 以上两项每天各运行一次，见「实现说明」。

### 安全

- 所有返回文件字节的接口都带 `attachment` 和 `nosniff`，防止上传的 HTML 被当作网页打开（技术设计「页面安全」）。
- 秒传挑战会让上传者知道“服务器上已有相同内容”，这是秒传的固有代价；挑战带随机数，只知道哈希值拿不到文件。
- 上传会话只有创建者能操作，其他人用 `upload_id` 一律得到 `not_found`。

## 完整示例：断点续传

1. 创建上传，服务器没有相同文件：

```json
{"upload_id": "up_01JH9A…", "status": "uploading", "name": "数据库备份-1213.tar.gz", "size": 2254857830,
 "sha256": "9a0c3e5b7d1f2a4c6e8b0d2f4a6c8e0b2d4f6a8c0e2b4d6f8a0c2e4b6d8f0a2c", "purpose": "chat", "conv_id": 2048,
 "chunk_size": 8388608, "chunk_count": 269, "received": "AAAA…", "received_count": 0, "parallel": 3,
 "created_at": "2027-01-11T01:20:00.000Z", "expires_at": "2027-01-18T01:20:00.000Z"}
```

2. 3 路并发上传分块；上传到 37% 时断网。
3. 网络恢复后查询会话，按 `received` 只传缺的块（原型 FileTransfer：“从断点 37% 继续”）。
4. 全部到齐后完成：

```json
{"upload_id": "up_01JH9A…", "status": "completed", "name": "数据库备份-1213.tar.gz", "size": 2254857830,
 "sha256": "9a0c3e5b7d1f2a4c6e8b0d2f4a6c8e0b2d4f6a8c0e2b4d6f8a0c2e4b6d8f0a2c", "purpose": "chat", "conv_id": 2048,
 "chunk_size": 8388608, "chunk_count": 269, "received": "//…", "received_count": 269, "parallel": 3,
 "file": {"id": 88240, "name": "数据库备份-1213.tar.gz", "size": 2254857830, "mime": "application/gzip",
          "sha256": "9a0c3e5b7d1f2a4c6e8b0d2f4a6c8e0b2d4f6a8c0e2b4d6f8a0c2e4b6d8f0a2c", "purpose": "chat", "conv_id": 2048,
          "uploader_kind": "user", "uploader_id": 9, "created_at": "2027-01-11T01:27:40.512Z",
          "thumb_status": "none", "preview": {"kind": "none", "status": "unsupported", "reason": "type_unsupported"}},
 "created_at": "2027-01-11T01:20:00.000Z", "expires_at": "2027-01-18T01:20:00.000Z"}
```

5. 发 `file` 消息：`{"file": {"id": 88240}}`。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **文件名规则**：1–255 个字符，不能含 `/ \ : * ? " < > |`、控制字符和改变文字方向的字符（U+061C、U+200E、U+200F、U+202A–U+202E、U+2066–U+2069），不合规时返回 `invalid_request`，拒绝而不是替换（下载到 Windows 时也能用）。
- **空文件**：不允许上传 0 字节文件（秒传挑战和分块都无从做起）。
- **秒传答错**：每个会话只给一次挑战，答错后转为普通分块上传（防止反复试探）。
- **无人引用的文件**：上传完成后 7 天没被用掉的文件记录删除（与上传会话的保留期一致）。
- **下载票据只能用一次**：浏览器原生下载中断后的“继续”会失败，需要重新点下载（如需支持，可改为 5 分钟内可多次用于同一文件的 Range 请求）。
- **操作日志的合并**：同一终端对同一文件 10 分钟内的 Range 请求、PDF.js 区间请求只记一条；缩略图不记（避免日志被区间请求刷屏）。
- **频率限制**：见「频率限制」一节，「文件上传、加密存储与下载」实现时按压测结果调整。
- **缩略图格式**：JPEG，透明背景填白色。
- **文本预览的编码**：先按 UTF-8、再按 GB18030 解码，统一转成 UTF-8 返回（兼容 Windows 上常见的 GBK 编码文本）。
- **Office 转换进度**：只给 `queued`、`converting`，客户端每 3 秒查一次（Gotenberg 不提供百分比）。
- **类型白名单下没有扩展名的文件**：拒绝。

## 实现说明

- 数据存放（`server/internal/file`，`imserver migrate` 建表）：blobs、files、upload\_sessions，按技术设计「数据模型」建，另有几处技术设计没写的：
  - upload\_sessions 补 `blob_id`、`dek_wrapped`：创建上传时就定好将来的 blob ID 和数据密钥，块一到就按它在 blob 里的位置加密写盘，完成时只需拼接、不再重新加密；补 `challenge_offset`、`challenge_length`、`challenge_nonce` 存秒传挑战，`chunk_size` 存创建时的分块大小；
  - `blobs.preview_status` 的值：空（没排过）、`queued`、`converting`、`ready`、`failed`、`timeout`；
  - blobs 补 `thumb_status`（见「缩略图任务」）、`text_status`（见「正文抽取任务」，迁移 000026）。
- 数据目录由环境变量 `IM_DATA_DIR` 指定（默认 `/data`），im-server 和 im-worker 共用：`keys/kek` 是主密钥，`tmp/` 放上传中的块，`blobs/` 放加密后的文件。
  - 主密钥是 base64 写的 32 字节，由 `imctl install` 生成。文件不存在时 im-server 拒绝启动，不会自己生成。
  - 每个 blob 有自己的 32 字节数据密钥，用主密钥以 AES-256-GCM 包装后存在 blobs 里。
  - 文件按 1 MB 分段，每段 AES-256-GCM 加密，存为 12 字节随机数、密文、16 字节校验标签。附加数据是 blob ID、段序号和是否最后一段，所以段被改动、调换、截断或挪到别的 blob，解密都会失败。
- 文件策略取后台的消息与文件设置（`max_file_size`、`type_rule`、`extensions`，默认 4 GB、黑名单、名单为空），创建上传、应答秒传挑战和完成上传时都按当时的设置检查：上传期间改了设置的，不合的在完成时返回 `file_too_large` 或 `file_type_not_allowed`。已经上传完成的文件不受后来的修改影响。
- `POST /api/v1/files/uploads`：
  - 按参数、频率、大小和类型、目标权限、取回原会话、未完成会话数的顺序检查。
  - 用途 `space` 按 [spaces.md](spaces.md#上传到空间) 检查写权限、目录和剩余容量；`notice` 要能发布公告（系统管理员，或管理着至少一个没删除的部门的部门管理员）。
  - 只有大小也相同时才出秒传挑战；区间在文件里随机取，长度是文件大小和 1 MB 中较小的那个。
- `POST …/proof`：
  - 答对后再查一次策略和目标权限；这时已没有权限的不建文件记录，挑战保留。
  - 已经不是 `challenge` 状态（答过、开始传块或已完成）的回 `conflict`。
- `PUT …/chunks/{index}`：
  - 边读边算 SHA-256、边加密写进临时文件，长度和哈希都对才记进位图，所以中途断开的块不算收到。
  - `Content-Length` 已超过分块大小时不读请求体，直接回 `payload_too_large`；长度不对回 `invalid_request`（`fields.body` 为 `wrong_length`），序号不是整数或越界时 `fields.index` 为 `out_of_range`。
  - 在 `challenge` 状态不应答、直接传块时，挑战作废，会话转为 `uploading`。
  - 每人同时 6 个请求的计数放在 Redis，一个请求最长占名额 5 分钟；Redis 不可用时不限制。
- `POST …/complete`：
  - 整个过程锁住会话：同一会话同时完成的请求排队，后到的直接拿到结果。要把整个文件解密、校验再写一遍，开发机上约 650 MB/s（4 GB 约 6 秒），实际取决于服务器磁盘，客户端请求超时要留够。
  - 期间别人传完了相同内容的，用已有的 blob，自己拼好的那份删掉。
  - 这时已没有权限或不合策略的，会话保留，块不删。
- 「访问权限」：
  - 聊天文件按 files 记录所在的消息判断：本人当前在会话中且消息序号大于 `joined_seq`；群解散时的成员能访问 (`joined_seq`, `left_seq`] 里的；退群、被移出的不能访问。
  - 文件库文件按所在目录项的权限判断，回收站里的和没有权限的一律 `not_found`；公告附件在「公告与文件库 · 公告、文件库与 Office 预览」接上之前一律 `not_found`（现在也建不出来）；收藏的表情只有上传它的人能访问。
  - 过了保留期、记录已删的，原来能访问的人得到 `file_gone`（`expired`），其他人仍是 `not_found`；所在消息也过期删除以后，都是 `not_found`。发消息、转发时用到这样的文件，和已撤回的一样返回 `not_found`。
  - `file_id` 不是正整数时也回 `not_found`。
- `GET …/download`：
  - 输出前先查 Range，再写操作日志；开始输出后磁盘上的文件解密失败时，响应体会比 `Content-Length` 短，客户端据此发现下载不完整，服务端记错误日志。
  - `Range` 语法不对（含没有 `-`、起点大于终点）时和多段一样忽略，返回整个文件；`bytes=-0` 回 416。
  - `If-Range` 只认 `ETag`，日期形式一律当作对不上，返回整个文件。
  - `Content-Disposition` 的 `filename` 把非 ASCII 字符、`"` 和 `\` 换成下划线。
  - 同时带了 `ticket` 和 `Authorization` 时按票据处理。
- `POST …/download-ticket`：票据记下签发人的用户、终端和会话，存在 Redis（键是票据的 SHA-256，不存原文）；Redis 不可用时回 500。
- 操作日志：10 分钟内的合并靠 Redis 记一个键；Redis 不可用时改在 im-server 的内存里合并，刚断开、刚恢复、im-server 重启时可能多记一条。
- 缩略图任务（im-worker 的队列 `file.thumbnail` 同时处理 2 个，`file.thumbnail_slow` 同时处理 1 个，每个最长 2 分钟）：
  - 建文件记录时（完成上传、秒传答对），名称是 JPG、PNG、GIF、WebP、BMP 的，blob 的 `thumb_status` 从 `none` 改为 `pending`，在同一事务里写任务；同一内容只生成一次，先以别的名称传过的内容，以图片名称再传时才安排。
  - 解密原图后先读图片头：原图超过 64 MB 或超过 64 × 2²⁰（约 6700 万）像素、读不出来的记为 `failed`，不重试。WebP 按里面每一帧自己写的宽高算，不只看画布的。有分量扫描了不止一次的普通 JPEG，扫描超过 100 次、或各次扫描的分量数合计 × 像素超过 20 × 64 × 2²⁰ 的渐进式 JPEG（5000 万像素的合计可以到 26，常见的彩色照片扫描 10 次，合计 14），20 秒还没解码完的图，有透明层、帧和画布大小不同的有损 WebP，解码库出错的图，同样记为 `failed`。GIF 取第一帧；JPEG 按 EXIF 的方向转正。WebP、BMP 用 `golang.org/x/image` 解码，它解不了动图 WebP，这类记为 `failed`（原图仍可用 `/preview/content` 显示）。
  - 占内存多的图一次只解一张，两条队列合起来算：解码前按格式和宽高估计要占的内存（渐进式 JPEG 每个像素每个分量 4 字节的系数，加上各分量的图和最后的图），超过 500 MB 的要轮到名额才解。快队列里轮不到的转到 `file.thumbnail_slow`，状态仍是 `pending`，不占着快队列的位置；慢队列里才等，等到任务的时限还没轮到就由任务框架重试，不记 `failed`；im-worker 要停时还在等的退回队列。
  - im-worker 的内存软上限由环境变量 `IM_WORKER_MEMORY_MB` 指定，单位 MB，默认 4096：接近它时多回收，不是硬限制。容器的内存上限要比它多留出抽 PDF 正文的子进程用的（最多同时两个，每个约 1.5 GB），默认值下是 8 GB。一张 8192 × 8192、4 个分量的渐进式 JPEG 约占 1.5 GB，另两张同时在解的各不超过 500 MB；这几个数是按八分之一像素的图实测后推算的，要在目标服务器上按原尺寸 3 张同时跑一次核对。
  - 每个缩略图像素取它覆盖的原图区域里最多 4 × 4 个点求平均，JPEG 质量 85，存成派生 blob（没有 `sha256`）。
  - 读写磁盘、数据库出错时由任务框架分级重试，仍失败进死信，这时 `thumb_status` 停在 `pending`，在后台重新投递后再生成。
- 快慢两条队列：缩略图、正文抽取、Office 转换各有两条，处理方法相同。同一个人 10 分钟里引起的抽取、转换任务合计超过 20 个（之后每 30 秒放出 1 个），超出的进慢队列 `file.text_slow`、`file.preview_slow`；缩略图另外算，超过 60 张（之后每 10 秒放出 1 张）的进 `file.thumbnail_slow`。Office 转换还按用掉的时间限：同一个人 20 分钟里转换用时合计超过 5 分钟以后（转没转成都算），新排的和快队列里还没转的都进 `file.preview_slow`，状态仍是 `queued`。别人新传的仍走快队列，不用等他的；Office 文件最多多等他正在转的那几个（合计 5 分钟多）和慢队列轮到的一个。
  - 算在谁头上：上传的人，把文件存进文件库、改名、恢复旧版本的人，第一次请求预览而补排的人；应用上传的按应用计。内容已经排过的不计。
  - 知识库给老文件补排的、补传时按签名里的文件名补排的一律进慢队列。慢队列里转好的 Office 文件，正文也在慢队列里抽取。
  - 计数和用掉的时间在 Redis，Redis 出错时都走快队列。
- 正文抽取任务（im-worker 的队列 `file.text`、`file.text_slow`，各同时处理 1 个，每个最长 2 分钟），给「服务端搜索」检索文件内容，客户端看不到：
  - 建文件记录时，名称是 PDF 或「预览」表里的文本与代码类型的，blob 的 `text_status` 从 `none` 改为 `pending`，在同一事务里写任务；同一内容只抽取一次。Office 文件在转成 PDF 时安排，从转换出来的 PDF 里抽取；没转成的不抽取，`text_status` 记为 `failed`，有密码的记为 `locked`。扩展名写错而 `failed` 的，改对以后（或用正确的名称再传一次）再抽取一次：以前当成 Office 文件没转成的，和以前当成 PDF、文本没抽出来、现在转成了 PDF 的。
  - 取前 1 MB 文字（UTF-8，截在完整字符处），加密存成派生 blob，记在 `text_blob_id`，`text_status` 为 `ready`；没有文字（如扫描件，只有空白也算）时也是 `ready`，`text_blob_id` 为空。PDF 每一页的文字后面有一个换页符（U+000C），AI 知识库按它算页码；搜索时当作换行。
  - 名称是文本、内容不是的：开头是 `%PDF-` 的按 PDF 抽取；开头是 ZIP 或 OLE 文件头的不当文本解，已经转成 PDF 的从那里抽取，否则记为 `failed`，以后转好了再抽取。
  - 纯文本：是合法 UTF-8 时照用，否则按 GB18030 解码（`golang.org/x/text`）。
  - PDF：用 `github.com/ledongthuc/pdf`（个人维护，锁定在 v0.0.0-20261209143936-5d80f2d4399e）解析。解析放在子进程里（`imserver extract-pdf`）：只处理 64 MB 以内的文件，子进程在用的堆内存超过 768 MB 时自己退出（切片扩容时新旧两份同时在，实际峰值会高一些，按每个 1.5 GB 留），10 秒没完成就杀掉；页树从头到尾只走一遍，页数多不会越走越慢。文件太大、格式不对、占用内存太多、子进程崩溃都记为 `failed`，不重试，不影响 im-worker；只是超时的，进慢队列再试一次，给 30 秒，还超时才记 `failed`。用部首编码写的字（如“⼯资”）换成样子一样的正常汉字再存，以前抽好的不重抽；加了密码（子进程的退出码是 3，含解析库不会解的 AES-256）记为 `locked`。子进程的错误输出不收，免得文件内容进日志。
- Office 转换任务（im-worker 的队列 `file.preview`、`file.preview_slow`，合起来一次只转 1 个，每个最长 6 分钟，含等另一条队列正在转的那一个；等的时候仍是 `queued`，im-worker 要停时还在等的退回队列），经 Gotenberg 的 `/forms/libreoffice/convert`（`server/internal/gotenberg`）：
  - Gotenberg 的地址由环境变量 `IM_GOTENBERG_URL` 指定，im-server 和 im-worker 要设成一样；不设时 Office 文件的预览状态是 `unsupported`（`type_unsupported`），也不排任务。
  - 建文件记录时，名称是 Office 文档、不超过 100 MB（104,857,600 字节）的，blob 的 `preview_status` 从空改为 `queued`，在同一事务里写任务；没排过的显示 `queued`，请求 `/preview` 或 `/preview/content` 时补排，只取文件信息时不补排。
  - `docx`、`xlsx`、`pptx` 加了密码的实际是 OLE 文件，里面有 `EncryptedPackage`。也照常发给 Gotenberg，它说转不了时才按这个认定有密码（正文抽取记为 `locked`）：Excel“保护工作簿”存出来的也是这样，但不用密码就能打开。旧格式加了密码认不出来。
  - 边解密边发给 Gotenberg，得到的 PDF 边收边加密存成派生 blob，记在 `preview_blob_id`，明文不落盘；发过去的文件名统一是 `document.<扩展名>`，不带原文件名。
  - Gotenberg 不认 WPS 的 `et`、`dps`，会把 `wps` 当成微软 Works 的文档；这三种按文件头换成对应的扩展名：OLE 格式换成 `doc`、`xls`、`ppt`，ZIP 格式换成 `docx`、`xlsx`、`pptx`。
  - Gotenberg 8 里的 LibreOffice 一次只转一个，第 2 个的等待时间会算进它自己的 120 秒，所以同时只转 1 个（在技术设计“同时最多 2 个”之内）。120 秒含发送文件的时间，由 Gotenberg 的启动参数 `--api-timeout=120s` 控制，它的默认值只有 30 秒，部署时必须改。
  - 文档已损坏、加了密码时记为 `failed`（`convert_failed`），超时记为 `failed`（`convert_timeout`，库里是 `timeout`），都不重试。Gotenberg 返回 5xx 时最多转 3 次，仍不行记为 `convert_failed`，因为文档让 LibreOffice 崩溃时它也返回 500。
  - 连不上 Gotenberg、读写磁盘或数据库出错时退回 `queued`，由任务框架分级重试；仍失败进死信，这时停在 `queued`，在后台重新投递后再转换。
  - 文档里引用的外部图片、链接一律不取（启动参数 `--libreoffice-deny-private-ips`、`--libreoffice-deny-public-ips`），免得有人用文档探测内网，这些图片在预览里是空的。
  - 服务器上没有宋体、微软雅黑这些字体：转换用的镜像（`deploy/gotenberg`）把宋体、仿宋、楷体类的换成思源宋体，黑体、雅黑、等线类的换成思源黑体（镜像自带的 Noto CJK，是同一套字形）。没有列出的字体由系统自己挑。字宽相近但不完全相同，换行和分页可能和原文不一样。
- `GET …/thumbnail`：缩略图按 blob 的 `thumb_status` 返回：`none` 回 `preview_unavailable`（`type_unsupported`），`pending` 回 `preview_not_ready`，`failed` 回 `preview_unavailable`（`convert_failed`）。`ETag` 是缩略图 blob 的 ID。不记操作日志。
- `GET …/preview/content`：图片、PDF 返回原文件，`Content-Type` 同 `preview.content_type`；Office 返回转换出来的 PDF，`ETag` 是那个 PDF 的 blob ID，`Content-Disposition` 里仍是原文件名；还在转换的回 `preview_not_ready`，不是 `ready` 的按 `preview.reason` 回 `preview_unavailable`。用票据不能取预览内容。
- 文本预览：
  - `truncated` 按原文件是否超过 1 MB（1,048,576 字节）定。返回的是原文件前 1 MB 转码后的全部内容，GBK 文本转成 UTF-8 后会超过 1 MB，最多约 1.5 MB。
  - 只有取到的前 1 MB 不是合法 UTF-8 时才按 GB18030 解码，解不出的字节换成 U+FFFD，不报错；UTF-8 的 BOM 原样返回。
  - `Range`、`Content-Length` 按转码后的内容算；`ETag` 是原文件的 `ETag` 加 `-text`，和下载原文件的不同。
- 「在消息里使用文件」：`msg.send` 的图片、文件、表情（检查顺序见 [../ws.md](../ws.md#实现说明)）和转发（见 [convs.md](convs.md#实现说明)）都已接上，文件库的文件“发到会话”也走这里：按本人能不能访问所在的目录项判断，在会话里新建一条聊天文件记录。
- 头像：用途为 `avatar` 的文件记录由 [org.md](org.md#put-apiv1orgmeavatar) 的上传头像接口经 `server/internal/file` 的 `SaveAvatar` 建立，同一内容不重复存储，建立时就记下 `bound_at`；换下来的记录由 org 删除。头像不生成缩略图，也不能经本文的接口访问（`not_found`）。
- 表情加进收藏、换上头像时给本人的文件记录记下 `bound_at`，所以「无人引用的文件」只会删上传后 7 天还没用掉的。
- 每天的清理（im-worker 的定时任务，时间是服务器本地时间）：
  - `upload_cleanup`（03:20）：删除到期（创建后 7 天）的上传会话和它们的临时块；上传后 7 天没用掉的文件记录；加进收藏满 7 天、又已经移出收藏的表情图片；`tmp/` 里 8 天以前留下的临时文件。`stats` 为 `uploads_deleted`、`files_deleted`；删了文件记录时写操作日志 `file.upload_cleanup`。
  - `blob_gc`（03:30，[monitor.md](monitor.md#定时任务)）：先记下没有文件记录引用的 blob（`blobs.orphaned_at`，迁移 000053），满 24 小时仍没有引用的删除，连同缩略图、转换的 PDF 和抽取的正文；期间又被引用（秒传到同样的内容）的，从再次没有人引用时重新算满 24 小时。先删数据库里的，再删磁盘上的；磁盘上没删成的记服务日志，要人工删除。删了才写操作日志。
- 文件对象：
  - `preview`：图片和 PDF 为 `ready`；文本文件为 `ready`；Office 文件见「Office 转换任务」；HTML、SVG 等为 `unsafe_type`。
  - `thumb_status`：见「缩略图任务」；完成上传的响应里图片一般是 `pending`，客户端先显示占位，稍后再取缩略图。

## 待确认

1. **Office 以外的文档格式**：ODF（odt、ods、odp）、RTF 等技术设计没有列出，本文按只能下载处理。是否预览由「工程与技术验证 · 验证：Office 预览」一并评估后定。
