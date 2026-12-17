# 文件库接口（/api/v1/spaces）

**状态**：草案。提供方 A 的「公告与文件库 · 公告、文件库与 Office 预览」，使用方 C 的「公告与文件库 · 公告、文件库与预览界面」「工作台 · 工作台页」、B 的「公告与文件库 · 公告与文件库」「工作台 · 工作台页」；空间容量的调整由 A 的后台页面使用（页面归属见「待确认」）。

- 依据：技术设计「文件服务与 Office 预览」（文件库、回收与容量、下载与权限）「数据模型」（spaces、space\_acl、space\_entries、files）「权限」，需求「共享文件库」「AI 助手 · 文件与知识库问答」，原型 Files、FilePreview、GroupSettings（开启群空间）、Workbench、MobileWorkbench、AdminSystem（空间默认容量、回收站保留天数）。
- 结构定义在 `server/internal/protocol/space.go`。
- 相关接口：文件的上传、下载、缩略图、在线预览和预览状态见 [files.md](files.md)；搜索全部空间或某个空间见 [search.md](search.md)；“问这个文件”和知识库问答见 [ai.md](ai.md)；空间默认容量和回收站保留天数是系统参数，见 [admin.md](admin.md)。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。

## 概念

### 空间

| `kind` | 怎样产生 | 成员 | 空间管理员 |
| --- | --- | --- | --- |
| `dept` | 每个部门自动有一个；新建部门时自动创建 | 直接属于该部门的人（不含下级部门，待确认） | 该部门的部门管理员 |
| `group` | 群主在群设置里开启（`POST /api/v1/spaces`） | 当前群成员 | 群主 |

- 空间名称由服务端生成，随部门名、群名变化：部门空间为“<部门名>空间”，群空间为“<群名>群空间”，例如“信息技术部空间”“项目周会群空间”。
- 原型里的“我的文件 · 个人空间”“共享给我”“全单位可看”“共享给你 2 个文件夹”需求没有写，V1 不做（待确认）。

### 权限

| `perm` | 谁 | 能做什么 |
| --- | --- | --- |
| `admin` | 空间管理员 | `readwrite` 的全部，加上把成员设为只读或恢复读写 |
| `readwrite` | 成员，默认 | 浏览、下载、预览；上传、新建目录、移动、重命名、删除；查看回收站、恢复 |
| `readonly` | 被空间管理员设为只读的成员 | 只能浏览、下载、预览 |

- 不是成员也不是空间管理员的人看不到这个空间，所有接口返回 `not_found`。
- 系统管理员只能查看全部空间的名称、人数、容量和已用，并调整容量；不能浏览别人空间里的文件（本人是成员的空间照常使用）。
- 审计员按成员身份使用文件库，与普通用户相同。
- 空间管理员不能被设为只读。

### 目录项

- 空间里是一棵目录树，每个节点是一个目录项（space\_entries）：`kind` 为 `dir`（目录）或 `file`（文件）。
- **根目录用 0 表示**：`parent_id` 为 0 的目录项在空间根目录下。
- 文件目录项引用一条文件记录（`file`，结构同消息里的文件引用，见 [../messages.md](../messages.md#文件引用)），预览和下载按 `file.id` 走 [files.md](files.md)。
- 同一目录下名称不能重复，比较时不区分大小写。
- 重命名文件时，文件记录的名称一起改，`file.name` 与 `name` 始终一致，下载时用这个名称。

### 回收站与容量

- 删除的目录项进入空间回收站，保留 30 天后由每日任务彻底删除（天数是系统参数，管理员可调，见 [admin.md](admin.md)）。
- 删除目录时，目录和其中的全部内容作为一项进入回收站，一起恢复。
- 回收站里的文件不能下载和预览，先恢复再用。
- 空间容量（`quota_bytes`）由系统管理员设置；新空间用系统参数里的默认容量（草案：部门空间 200 GB、群空间 20 GB，见原型 Files）。
- 已用容量（`used_bytes`）是空间里全部文件大小之和，**含回收站里的文件**（待确认）；同一文件实体被多次存入时按每次的大小计算（物理上只存一份）。
- 上传前检查容量：创建上传和登记文件时都检查，超过返回 `space_quota_exceeded`。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 写操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/spaces` | 我能访问的空间 | 已登录用户 | 否 |
| `POST /api/v1/spaces` | 为本群开启群空间 | 群主 | 是，`space.open` |
| `GET /api/v1/spaces/recent` | 我能访问的空间里最近修改的文件 | 已登录用户 | 否 |
| `GET /api/v1/spaces/{space_id}` | 空间信息（容量、已用、我的权限） | 成员、空间管理员 | 否 |
| `GET /api/v1/spaces/{space_id}/entries` | 目录列表 | 成员、空间管理员 | 否 |
| `GET /api/v1/spaces/{space_id}/entries/{entry_id}` | 目录项详情 | 成员、空间管理员 | 否 |
| `POST /api/v1/spaces/{space_id}/dirs` | 新建目录 | 读写成员、空间管理员 | 是，`space.mkdir` |
| `POST /api/v1/spaces/{space_id}/files` | 把已上传的文件或聊天里的文件登记到目录（上传到空间、存入文件库） | 读写成员、空间管理员 | 是，`space.add_file` |
| `PATCH /api/v1/spaces/{space_id}/entries/{entry_id}` | 重命名 | 读写成员、空间管理员 | 是，`space.rename` |
| `POST /api/v1/spaces/{space_id}/entries/{entry_id}/move` | 移动到本空间的另一个目录 | 读写成员、空间管理员 | 是，`space.move` |
| `DELETE /api/v1/spaces/{space_id}/entries/{entry_id}` | 删除（进回收站） | 读写成员、空间管理员 | 是，`space.delete` |
| `GET /api/v1/spaces/{space_id}/trash` | 回收站列表 | 读写成员、空间管理员 | 否 |
| `POST /api/v1/spaces/{space_id}/trash/{entry_id}/restore` | 从回收站恢复 | 读写成员、空间管理员 | 是，`space.restore` |
| `GET /api/v1/spaces/{space_id}/members` | 空间成员和权限 | 空间管理员 | 否 |
| `PATCH /api/v1/spaces/{space_id}/members/{user_id}` | 设为只读或恢复读写 | 空间管理员 | 是，`space.set_perm` |
| `GET /api/v1/spaces/quotas` | 全部空间的容量与已用 | 系统管理员 | 否 |
| `PUT /api/v1/spaces/{space_id}/quota` | 调整单个空间的容量 | 系统管理员 | 是，`space.set_quota` |

- 彻底删除回收站里的条目：需求没写谁能做，本文不提供接口，只由每日任务到期清理（待确认）。
- 降级模式下文件库不可用。

## 空间对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 空间 ID |
| `kind` | string | `dept` 或 `group` |
| `name` | string | 空间名称，如“信息技术部空间” |
| `dept` | DeptRef | 部门空间所属的部门；群空间没有这个字段 |
| `conv_id` | number | 群空间所属的群；部门空间没有这个字段 |
| `member_count` | number | 成员人数（“23 人”） |
| `my_perm` | string | 我的权限：`admin`、`readwrite`、`readonly`；系统管理员的容量列表里没有这个字段 |
| `quota_bytes` | number | 容量，字节 |
| `used_bytes` | number | 已用，字节，含回收站 |
| `created_at` | string | 创建（开启）时间 |

## 目录项对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 目录项 ID |
| `space_id` | number | 所在空间 |
| `parent_id` | number | 上级目录，0 表示根目录 |
| `kind` | string | `dir` 或 `file` |
| `name` | string | 名称 |
| `file` | object | 只有 `file` 有：文件引用 `id`、`name`、`size`、`mime` |
| `dir_count`、`file_count` | number | 只有 `dir` 有：直接下级的目录数、文件数（“12 个文件”），缺省为 0 |
| `kb_status` | string | 只有 `file` 有：AI 知识库状态，`pending`（解析中）、`done`（已入库）、`failed`（失败）、`skipped`（不入库）；AI 知识库没开或还没排进队列时缺省 |
| `updated_by` | UserRef | 最后修改人 |
| `updated_at` | string | 最后修改时间 |
| `path` | object[] | 只在详情里返回：从根目录到上级目录的各级目录 `{id, name}`，在根目录下时为空数组 |

- “修改”指：文件的上传登记、重命名、移动、从回收站恢复；目录自身的新建、重命名、移动、恢复，以及直接下级的增减和改名。
- `kb_status` 取自 AI 知识库的索引状态，由「AI 助手 · 知识库问答服务」维护，见 [ai.md](ai.md)。

## GET /api/v1/spaces

我能访问的空间（原型 Files 左栏、Workbench 的“文件库”卡片）。按部门空间、群空间分组，各组按名称排序。不分页。

查询参数（都可选，用于查某个部门或群有没有空间）：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | `dept` 或 `group` |
| `dept_id` | number | 只返回这个部门的空间 |
| `conv_id` | number | 只返回这个群的空间；群设置里据此显示“开启群空间”还是“打开群空间” |

响应 200：`{"items": [空间对象, ...]}`

```json
{"items": [
  {"id": 3, "kind": "dept", "name": "信息技术部空间", "dept": {"id": 3, "name": "信息技术部"}, "member_count": 23, "my_perm": "readwrite", "quota_bytes": 214748364800, "used_bytes": 49392123904, "created_at": "2026-12-21T02:00:00.000Z"},
  {"id": 12, "kind": "group", "name": "项目周会群空间", "conv_id": 2048, "member_count": 7, "my_perm": "readwrite", "quota_bytes": 21474836480, "used_bytes": 3221225472, "created_at": "2027-01-05T06:12:00.000Z"}
]}
```

## POST /api/v1/spaces

群主为本群开启群空间（原型 GroupSettings“开启群空间”）。部门空间自动创建，不用这个接口。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `conv_id` | number | 是 | 群的会话 ID；必须是群聊 |

响应 201：空间对象。容量取系统参数里的群空间默认容量。

- 开启后群成员都可以读写；群主是空间管理员。
- 群成员的在线终端收到 `space_updated`。
- 开启后不能关闭（需求没写，待确认）。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `forbidden` | 403 | 不是群主 | — |
| `not_member` | 403 | 不在这个群里 | — |
| `invalid_request` | 400 | 不是群聊（单聊、应用会话不能开） | `fields` |
| `conflict` | 409 | 这个群已经开过群空间 | `space_id` |

## GET /api/v1/spaces/recent

我能访问的空间里最近修改的文件，按修改时间倒序，不含回收站里的。用于原型 Files 的“最近使用”和 Workbench 的“最近打开”（待确认）。

查询参数：`limit`，默认 10，最大 50。不分页。

响应 200：

```json
{"items": [
  {"space_name": "信息技术部空间", "entry": {"id": 901, "space_id": 3, "parent_id": 0, "kind": "file", "name": "V1 技术设计.docx",
   "file": {"id": 6001, "name": "V1 技术设计.docx", "size": 2516582, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
   "kb_status": "done", "updated_by": {"id": 17, "display_name": "张伟"}, "updated_at": "2026-12-15T02:05:00.000Z"}}
]}
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `space_name` | string | 所在空间名称 |
| `entry` | object | 目录项对象 |

## GET /api/v1/spaces/{space_id}

空间信息：容量、已用、我的权限。客户端据此显示“46 / 200 GB”“已用 23%”，以及只读成员不显示上传、新建目录等入口。

响应 200：空间对象。

错误：`not_found`（空间不存在或我不能访问）。

## GET /api/v1/spaces/{space_id}/entries

列出一个目录的直接下级。目录总在文件前面，各自按 `sort` 排序。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `parent_id` | number | 否 | 目录 ID，不填或 0 表示根目录 |
| `sort` | string | 否 | `updated_at`（按修改时间，默认）、`name`（按名称）、`size`（按大小，目录按名称） |
| `order` | string | 否 | `desc`（默认）或 `asc`；按名称时默认 `asc` |
| `limit`、`cursor` | — | 否 | 分页 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 目录项对象（不带 `path`） |
| `next_cursor` | string | 下一页游标 |
| `path` | object[] | 当前目录的路径，从根目录下第一级到当前目录本身 `{id, name}`；在根目录时为空数组；用于面包屑 |
| `dir_count`、`file_count` | number | 当前目录的直接下级目录数、文件数（“3 个文件夹 · 8 个文件”） |

```json
{
  "items": [
    {"id": 880, "space_id": 3, "parent_id": 0, "kind": "dir", "name": "技术方案", "file_count": 12, "updated_by": {"id": 17, "display_name": "张伟"}, "updated_at": "2026-12-15T02:05:00.000Z"},
    {"id": 901, "space_id": 3, "parent_id": 0, "kind": "file", "name": "V1 技术设计.docx",
     "file": {"id": 6001, "name": "V1 技术设计.docx", "size": 2516582, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
     "kb_status": "done", "updated_by": {"id": 17, "display_name": "张伟"}, "updated_at": "2026-12-15T02:05:00.000Z"},
    {"id": 905, "space_id": 3, "parent_id": 0, "kind": "file", "name": "网络拓扑.pdf",
     "file": {"id": 6010, "name": "网络拓扑.pdf", "size": 6081740, "mime": "application/pdf"},
     "kb_status": "pending", "updated_by": {"id": 21, "display_name": "李娜"}, "updated_at": "2026-12-14T08:40:00.000Z"}
  ],
  "path": [],
  "dir_count": 3,
  "file_count": 8
}
```

错误：`not_found`（空间或目录不存在、目录在回收站里、我不能访问）。

## GET /api/v1/spaces/{space_id}/entries/{entry_id}

目录项详情（原型 Files 右侧的“文件详情”：大小、最后修改、位置、AI 知识库）。

响应 200：目录项对象，带 `path`。

错误：`not_found`（不存在、在回收站里、我不能访问）。

## 上传到空间

上传到空间分两步，先传文件，再登记到目录：

1. 用 [files.md](files.md) 创建上传，`purpose` 为 `space`，带上 `space_id` 和目标目录 `parent_id`。files 模块在开始传输前检查：
   - 我是该空间的读写成员或空间管理员，只读成员返回 `space_readonly`，不能访问的空间返回 `not_found`；
   - 目标目录存在且不在回收站里；
   - 剩余容量够放这个文件，否则返回 `space_quota_exceeded`。
2. 分块上传或秒传完成，得到文件 ID（断点续传同 files.md）。
3. 调用 `POST /api/v1/spaces/{space_id}/files` 把文件登记到目录，此时再检查一次权限、目录和容量；登记时的 `parent_id` 以本接口为准。

- 根目录：本文用 0 表示；files.md 创建上传时 `parent_id` 不传、为 null 或为 0 都表示根目录。
- 上传完成但一直没有登记的文件，按无人引用的文件清理（files.md：7 天）。
- 同一目录已有同名文件时登记失败（`space_name_exists`），客户端可改名后再登记；V1 不做版本覆盖和历史版本（待确认）。

## POST /api/v1/spaces/{space_id}/files

把一个文件登记到目录。两种来源：

| 来源 | 用途 | 处理 |
| --- | --- | --- |
| 本人用 `purpose: space` 上传到本空间、还没登记的文件 | 上传到空间 | 直接登记 |
| 本人有权下载的其他文件：聊天里的文件、其他空间的文件 | 聊天文件“存入文件库”；从别的空间复制 | 新建一条属于本空间的文件记录（同一份文件实体，不重复上传、不重复存储），再登记 |

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `parent_id` | number | 是 | 目标目录，0 为根目录 |
| `file_id` | number | 是 | 文件 ID |
| `name` | string | 否 | 名称，不填用文件原名；规则见「名称规则」 |

响应 201：新的目录项对象（存入文件库时 `file.id` 是新文件记录的 ID）。

- 聊天文件的下载权限按 [files.md](files.md)：要求是会话成员、消息在其可见范围内、没有撤回、没过保留期；不满足时返回 `not_found`。
- 空间成员的在线终端收到 `space_entries_changed`。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `space_readonly` | 403 | 我是只读成员 | — |
| `space_quota_exceeded` | 409 | 容量不够（与 [files.md](files.md) 创建上传时的同名错误一致） | `quota_bytes`、`used_bytes`、`need_bytes` |
| `space_name_exists` | 409 | 目标目录已有同名项 | `suggested_name`：服务端建议的新名称，如“V1 技术设计 (1).docx” |
| `not_found` | 404 | 空间、目录或文件不存在，或我无权访问 | — |
| `invalid_request` | 400 | 名称不合法 | `fields` |

## POST /api/v1/spaces/{space_id}/dirs

新建目录。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `parent_id` | number | 是 | 上级目录，0 为根目录 |
| `name` | string | 是 | 目录名，见「名称规则」 |

响应 201：新的目录项对象。

错误：`space_readonly`、`space_name_exists`、`not_found`、`invalid_request`（目录层级超过 20 级时 `fields.parent_id` 为 `too_deep`），含义同上。

## PATCH /api/v1/spaces/{space_id}/entries/{entry_id}

重命名。

请求：`{"name": "V1 技术设计（定稿）.docx"}`

响应 200：修改后的目录项对象。

错误：`space_readonly`、`space_name_exists`、`not_found`、`invalid_request`。

## POST /api/v1/spaces/{space_id}/entries/{entry_id}/move

移动到本空间的另一个目录。跨空间移动不做（需求没写，待确认）；要放到别的空间，用登记文件接口复制一份。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `parent_id` | number | 是 | 目标目录，0 为根目录 |

响应 200：移动后的目录项对象。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `space_readonly` | 403 | 只读成员 | — |
| `space_name_exists` | 409 | 目标目录已有同名项 | `suggested_name` |
| `invalid_request` | 400 | 把目录移到它自己或它的下级里，或层级超过 20 级 | `fields.parent_id`：`inside_self` 或 `too_deep` |
| `not_found` | 404 | 目录项或目标目录不存在、在回收站里 | — |

## DELETE /api/v1/spaces/{space_id}/entries/{entry_id}

删除，进入回收站。删除目录时其中的全部内容一起进入回收站。

响应 204。

- 文件进入回收站后，AI 知识库里的对应片段同步删除（[ai.md](ai.md)）；恢复后重新入库。
- 空间成员的在线终端收到 `space_entries_changed`。

错误：`space_readonly`、`not_found`。

## GET /api/v1/spaces/{space_id}/trash

回收站列表，按删除时间倒序。只列被直接删除的项；随目录一起删除的内容不单独列出。

查询参数：`limit`、`cursor`。

响应 200：`{"items": [...], "next_cursor": "..."}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `entry` | object | 目录项对象（删除时的状态） |
| `original_path` | string | 删除前所在的目录，如“技术方案 / 2026”；在根目录时为空字符串 |
| `deleted_by` | UserRef | 删除人 |
| `deleted_at` | string | 删除时间 |
| `purge_at` | string | 到期彻底删除的时间 |

错误：`space_readonly`（只读成员看不到回收站）、`not_found`。

## POST /api/v1/spaces/{space_id}/trash/{entry_id}/restore

从回收站恢复到原来的目录；原目录已删除或已不存在时恢复到根目录。

请求（可空）：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `name` | string | 否 | 恢复时改用的名称，用于解决同名冲突 |

响应 200：恢复后的目录项对象（`parent_id` 为实际恢复到的目录）。

- 恢复不检查容量（回收站里的文件本来就计入已用）。

错误：`space_readonly`、`space_name_exists`（带 `suggested_name`）、`not_found`（不在回收站里或已彻底删除）。

## GET /api/v1/spaces/{space_id}/members

空间成员和各自的权限，供空间管理员设置只读成员。按权限（`admin`、`readonly`、`readwrite`）、再按姓名排序。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `keyword` | string | 否 | 按姓名、拼音、工号筛选 |
| `perm` | string | 否 | 只看某种权限 |
| `limit`、`cursor` | — | 否 | 分页 |

响应 200：`{"items": [...], "next_cursor": "..."}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user` | UserRef | 成员 |
| `perm` | string | `admin`、`readwrite`、`readonly` |

错误：`forbidden`（不是空间管理员）、`not_found`。

## PATCH /api/v1/spaces/{space_id}/members/{user_id}

把成员设为只读，或恢复读写。

请求：`{"perm": "readonly"}`，`perm` 只能是 `readonly` 或 `readwrite`。

响应 200：修改后的成员项 `{user, perm}`。

- 该成员的在线终端收到 `space_updated`，客户端刷新权限、隐藏上传等入口。
- 成员退群或调离部门后，只读设置保留；再加入时仍是只读（待确认）。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `forbidden` | 403 | 不是空间管理员；或要修改的人是空间管理员 |
| `not_found` | 404 | 空间不存在，或这个人不是成员 |
| `invalid_request` | 400 | `perm` 不合法 |

## GET /api/v1/spaces/quotas

全部空间的容量与已用，供系统管理员调整容量。不返回任何文件信息。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | string | 否 | `dept` 或 `group` |
| `keyword` | string | 否 | 按空间名称筛选 |
| `limit`、`cursor` | — | 否 | 分页；按已用比例从高到低排序 |

响应 200：`{"items": [空间对象（没有 my_perm）, ...], "next_cursor": "..."}`

错误：`forbidden`（不是系统管理员）。

## PUT /api/v1/spaces/{space_id}/quota

调整单个空间的容量。只有系统管理员能调。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `quota_bytes` | number | 是 | 新容量，字节，不小于 0 |

响应 200：空间对象（没有 `my_perm`）。

- 可以调到小于已用：已有文件不受影响，之后的上传被拒绝，直到已用降到容量以下。
- 空间成员的在线终端收到 `space_updated`。

错误：`forbidden`、`not_found`、`invalid_request`。

## event.push

服务端 → 客户端。推送可能丢失，客户端打开文件库页时以接口结果为准。

### space\_entries\_changed

空间里的目录有变化（上传登记、新建、重命名、移动、删除、恢复），发给该空间成员的在线终端。同一空间 2 秒内的变化合并成一条。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"space_entries_changed"` |
| `space_id` | number | 空间 ID |
| `dir_ids` | number[] | 内容有变化的目录，0 表示根目录；客户端正在显示其中某个目录时重新拉取 |

### space\_updated

空间本身或我在空间里的权限有变化：开启群空间、容量调整、空间改名、我被设为只读或恢复读写、我加入或失去访问权。客户端重新调用 `GET /api/v1/spaces`，失去访问权的空间从列表里消失。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"space_updated"` |
| `space_id` | number | 空间 ID |

```json
{"t": "event.push", "d": {"kind": "space_entries_changed", "space_id": 3, "dir_ids": [0, 880]}}
{"t": "event.push", "d": {"kind": "space_updated", "space_id": 12}}
```

## 规则

### 名称规则（待确认）

- 1–128 字，去掉首尾空白；
- 不能含 `/ \ : * ? " < > |` 和控制字符（下载到 Windows 时也能用）；
- 不能是 `.` 或 `..`；
- 同一目录下不区分大小写地唯一；
- 目录最多 20 级。

### 预览与下载

- 空间文件的预览、下载、缩略图都按 `file.id` 走 [files.md](files.md)：要求我是该空间的成员或空间管理员（只读成员也可以），且目录项不在回收站里。
- “发到会话”用聊天的发文件流程，按 `file.id` 发送，见 [../messages.md](../messages.md#文件引用)；会话里会生成一条新的聊天文件记录。
- 下载、预览写操作日志，由 files 模块记录。

### 成员变化

| 变化 | 结果 |
| --- | --- |
| 新建部门 | 自动创建部门空间，容量取默认值 |
| 部门改名、群改名 | 空间名称跟着变 |
| 人员加入或调离部门、加入或退出群 | 成员随之变化；本人收到 `space_updated` |
| 部门管理员变化、转让群主 | 空间管理员随之变化 |
| 部门删除、群解散 | 空间和文件保留，成员都失去访问权；系统管理员仍能在容量列表里看到（待确认） |

### 与 AI 知识库的关系

- 文件登记到空间后，由「AI 助手 · 知识库问答服务」异步建索引，状态显示为 `kb_status`。
- 只有能打开这个空间的人才能通过 AI 检索到其中的内容；文件进回收站、被移出空间或过保留期时，知识库里的片段同步删除（[ai.md](ai.md)）。

### 频率限制

按服务端的通用限额，本组接口没有单独的限额。

### 操作日志

| action | 记录内容 |
| --- | --- |
| `space.open` | 空间 ID、群 ID |
| `space.mkdir`、`space.add_file`、`space.rename`、`space.move`、`space.delete`、`space.restore` | 空间 ID、目录项 ID、名称（改名、移动时记前后的名称和目录）；存入文件库时记来源文件 ID |
| `space.set_perm` | 空间 ID、被修改的用户、新权限 |
| `space.set_quota` | 空间 ID、原容量、新容量 |

- 文件库的写操作全部记日志（需求没要求，按保守处理，待确认）；action 命名以 [audit.md](audit.md) 为准。

## 待确认

1. **部门空间的成员范围**：本文只算直接属于该部门的人，不含下级部门的人；上级部门的部门管理员是否同时管理下级部门的空间，以 [admin.md](admin.md) 对部门管理员管理范围的定义为准。
2. **原型里需求没写的空间**：“我的文件 · 个人空间”“共享给我”“全单位可看”“共享给你 2 个文件夹”V1 都不做；原型群设置里“部门群自动使用信息技术部空间”也不做（会话和部门之间没有关联）。
3. **回收站计入已用容量**：本文计入，防止反复上传删除占满磁盘；同时**没有手动彻底删除**，只能等 30 天到期。如果要让空间管理员手动彻底删除，加 `DELETE /api/v1/spaces/{space_id}/trash/{entry_id}`。
4. **群空间能否关闭、群解散或部门删除后的空间**：本文开启后不能关闭；群解散、部门删除后空间和文件保留但没人能访问，最终如何处理（删除、转给谁）需要确认。
5. **群管理员是否是空间管理员**：需求写的是“群主”，本文只有群主。
6. **退出后再加入的只读设置**：本文保留，再加入仍是只读。
7. **默认容量**：部门空间 200 GB、群空间 20 GB 取自原型 Files 的示例数字。
8. **“最近使用”“最近打开”**：原型标的是“最近打开”，但显示的时间与文件的修改时间一致；本文按“我能访问的空间里最近修改的文件”返回，不记录每个人打开过哪些文件。
9. **版本**：原型有“第 3 版”“历史版本”；需求和技术设计都没写，V1 不做版本，同名文件登记被拒绝。
10. **跨空间移动**：本文不做，用复制代替。
11. **“复制链接”**：原型文件详情有“复制链接”，链接格式和打开方式没有定，V1 先不做。
12. **聊天文件“已存部门空间”标记**：原型的聊天文件卡显示“已存部门空间”，本文不提供查询接口，客户端只在本人刚存入后显示。
13. **名称规则和目录层级**：128 字、20 级均为草拟。
14. **调整单个空间容量的页面**：AdminSystem 只画了默认容量；单个空间的容量放在哪个后台页面（建议放在「管理后台与审计 · 组织管理页面」的消息与文件设置页里），需要确认。
15. **全部写操作记操作日志**：需求没要求，本文按保守处理全部记录。
