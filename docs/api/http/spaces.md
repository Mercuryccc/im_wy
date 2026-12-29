# 文件库接口（/api/v1/spaces）

**状态**：已实现（`server/internal/space`），几处要等其他交付项接上，见「实现说明」；接口桩（`IM_STUBS=on`）仍保留，桩里的行为和不模拟的部分见 [stub.md](../stub.md)。提供方 A 的「公告与文件库 · 公告、文件库与 Office 预览」，使用方 C 的「公告与文件库 · 公告、文件库与预览界面」「工作台 · 工作台页」、B 的「公告与文件库 · 公告与文件库」「工作台 · 工作台页」；调整空间容量、删除无人管理的空间由 A 的「管理后台与审计 · 组织管理页面」（消息与文件设置页）使用。

- 依据：技术设计「文件服务与 Office 预览」（文件库、回收与容量、下载与权限）「数据模型」（spaces、space\_acl、space\_entries、files）「权限」，需求「共享文件库」「AI 助手」（文件与知识库问答），原型 Files、FilePreview、GroupSettings（开启群空间、部门群的“群文件”）、Workbench、MobileWorkbench、AdminSystem（空间默认容量、回收站保留天数）。
- 结构定义在 `server/internal/protocol/space.go`。
- 相关接口：文件的上传、下载、缩略图、在线预览和预览状态见 [files.md](files.md)；搜索全部空间或某个空间见 [search.md](search.md)；“问这个文件”和知识库问答见 [ai.md](ai.md)；空间默认容量和回收站保留天数是系统参数，见 [admin.md](admin.md)；部门群见 [convs.md](convs.md)。
- 本文的规则已经确认；可调的默认值见文末。

## 概念

### 空间

| `kind` | 怎样产生 | 成员 | 空间管理员 |
| --- | --- | --- | --- |
| `dept` | 每个部门自动有一个；新建部门时自动创建 | 该部门及其全部下级部门的在职人员（与部门群一致，[convs.md](convs.md)） | 该部门的部门管理员，以及上级部门的部门管理员（部门管理员的管理范围含下级部门，[admin.md](admin.md)） |
| `group` | 群主在群设置里开启（`POST /api/v1/spaces`）；部门群不开群空间 | 当前群成员 | 群主 |
| `personal` | 每人一个，首次使用文件库时建立（`GET /api/v1/spaces` 时还没有就建立） | 只有本人；文件夹可以共享给指定的人，见「共享给指定的人」 | 本人 |

- 空间名称由服务端生成，随部门名、群名、姓名变化：部门空间为“<部门名>空间”，群空间为“<群名>群空间”，个人空间为“<姓名>的个人空间”，例如“信息技术部空间”“项目周会群空间”“王强的个人空间”。客户端把本人的个人空间显示为“我的文件”（原型 Files）。
- 部门群（会话带 `dept_id`，见 [convs.md](convs.md)）的“群文件”就是该部门的部门空间：`GET /api/v1/spaces?conv_id=<部门群>` 返回部门空间，部门群不能另开群空间。
- 只有个人空间的文件夹能共享给指定的人；部门空间、群空间不做。原型里部门空间的“全单位可看”和“共享给你 2 个文件夹”V1 不做。

### 权限

| `perm` | 谁 | 能做什么 |
| --- | --- | --- |
| `admin` | 空间管理员 | `readwrite` 的全部；彻底删除回收站里的项目；部门空间、群空间里把成员设为只读或恢复读写；个人空间的主人还能共享文件夹 |
| `readwrite` | 部门空间、群空间的成员，默认 | 浏览、下载、预览、查看和下载历史版本；上传、新建目录、移动、重命名、删除、恢复旧版本；查看回收站、从回收站恢复 |
| `readonly` | 被空间管理员设为只读的成员；群解散后的原群主 | 只能浏览、下载、预览、查看和下载历史版本 |

个人空间里被共享的文件夹，被共享的人按共享权限使用这个文件夹和其中的全部内容：

| 共享权限 | 能做什么 |
| --- | --- |
| `view` | 浏览、下载、预览、查看和下载历史版本 |
| `edit` | `view` 的全部；上传、新建目录、移动（只在这个文件夹里）、重命名、删除（进主人的回收站）、恢复旧版本 |

- 不是成员、不是空间管理员、也没被共享的人看不到这个空间，所有接口返回 `not_found`。
- 下文的“有写权限的人”指：部门空间、群空间的读写成员和空间管理员；个人空间的主人；被共享了 `edit` 的人（只在共享的文件夹里）。只有只读权限的人（只读成员、群解散后的原群主、共享权限为 `view` 的人）做写操作时返回 `space_readonly`。
- 系统管理员只能查看全部空间的名称、人数、容量、已用和状态，调整容量，删除无人管理的空间；不能浏览别人空间里的文件（本人能访问的空间照常使用）。
- 空间管理员不能被设为只读。

### 目录项

- 空间里是一棵目录树，每个节点是一个目录项（space\_entries）：`kind` 为 `dir`（目录）或 `file`（文件）。
- **根目录用 0 表示**：`parent_id` 为 0 的目录项在空间根目录下。
- 文件目录项引用当前版本的文件记录（`file`，结构同消息里的文件引用，见 [../messages.md](../messages.md#文件引用)），预览和下载按 `file.id` 走 [files.md](files.md)。
- 同一目录下名称不能重复，比较时不区分大小写；例外是上传同名文件，它成为已有文件的新版本，见「历史版本」。
- 重命名文件时，当前版本的文件记录名称一起改，`file.name` 与 `name` 始终一致，下载时用这个名称；历史版本保留各自上传时的名称。

### 回收站与容量

- 删除的目录项进入空间回收站，保留 30 天后由每日任务彻底删除（天数是系统参数，管理员可调，见 [admin.md](admin.md)）；空间管理员可以提前彻底删除，见「彻底删除」。
- 删除目录时，目录和其中的全部内容作为一项进入回收站，一起恢复；删除文件时，它的全部历史版本一起进入。
- 回收站里的文件不能下载和预览，先恢复再用。
- 空间容量（`quota_bytes`）由系统管理员设置；新空间用系统设置里的默认容量：部门空间 200 GB（`dept_space_quota`）、群空间 20 GB（`group_space_quota`）、个人空间 5 GB（`personal_space_quota`，5368709120），见 [admin.md](admin.md)。
- 已用容量（`used_bytes`）是空间里全部文件大小之和，**含历史版本和回收站里的文件**（防止反复上传删除占满磁盘）；同一文件实体被多次存入时按每次的大小计算（物理上只存一份）。
- 上传前检查容量：创建上传和登记文件时都检查，超过返回 `space_quota_exceeded`。
- 文件库的文件（含历史版本）不随文件保留期删除：保留期只清理聊天文件（[files.md](files.md#保留期与清理)）。

### 空间状态

| `state` | 什么时候 | 谁能访问 |
| --- | --- | --- |
| `active` | 正常 | 按上面的权限 |
| `group_dissolved` | 群已解散 | 只有解散时的群主，只读 |
| `owner_disabled` | 个人空间的主人已停用 | 没有人 |
| `dept_deleted` | 部门已删除 | 没有人 |

- 不是 `active` 的空间和其中的文件都保留，系统管理员可以在后台删除整个空间（`DELETE /api/v1/spaces/{space_id}`），删除后不能恢复。
- 停用的账号重新启用后，个人空间恢复为 `active`；停用时删掉的共享不恢复。
- 群空间开启后不能关闭；群解散后空间不能再改回 `active`。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 写操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/spaces` | 我能访问的空间（含本人的个人空间） | 已登录用户 | 否 |
| `POST /api/v1/spaces` | 为本群开启群空间 | 群主 | 是，`space.open` |
| `GET /api/v1/spaces/recent` | 我能访问的文件里最近修改的 | 已登录用户 | 否 |
| `GET /api/v1/spaces/shared-with-me` | 共享给我的文件夹 | 已登录用户 | 否 |
| `GET /api/v1/spaces/{space_id}` | 空间信息（容量、已用、我的权限） | 成员、空间管理员 | 否 |
| `GET /api/v1/spaces/{space_id}/entries` | 目录列表 | 能访问这个目录的人 | 否 |
| `GET /api/v1/spaces/{space_id}/entries/{entry_id}` | 目录项详情，含复制用的链接 | 能访问这个目录项的人 | 否 |
| `POST /api/v1/spaces/{space_id}/dirs` | 新建目录 | 有写权限的人 | 是，`space.mkdir` |
| `POST /api/v1/spaces/{space_id}/files` | 把已上传的文件或别处的文件登记到目录（上传到空间、存入文件库）；同名文件成为新版本 | 有写权限的人 | 是，`space.add_file` |
| `PATCH /api/v1/spaces/{space_id}/entries/{entry_id}` | 重命名 | 有写权限的人 | 是，`space.rename` |
| `POST /api/v1/spaces/{space_id}/entries/{entry_id}/move` | 移动到本空间的另一个目录 | 有写权限的人 | 是，`space.move` |
| `DELETE /api/v1/spaces/{space_id}/entries/{entry_id}` | 删除（进回收站） | 有写权限的人 | 是，`space.delete` |
| `GET /api/v1/spaces/{space_id}/entries/{entry_id}/versions` | 文件的历史版本 | 能访问这个文件的人 | 否 |
| `POST /api/v1/spaces/{space_id}/entries/{entry_id}/versions/{version}/restore` | 把旧版本恢复为最新版本 | 有写权限的人 | 是，`space.restore_version` |
| `GET /api/v1/spaces/{space_id}/entries/{entry_id}/shares` | 文件夹的共享名单 | 个人空间的主人 | 否 |
| `PUT /api/v1/spaces/{space_id}/entries/{entry_id}/shares` | 设置文件夹的共享名单 | 个人空间的主人 | 是，`space.share` |
| `GET /api/v1/spaces/{space_id}/trash` | 回收站列表 | 读写成员、空间管理员 | 否 |
| `POST /api/v1/spaces/{space_id}/trash/{entry_id}/restore` | 从回收站恢复 | 读写成员、空间管理员 | 是，`space.restore` |
| `DELETE /api/v1/spaces/{space_id}/trash/{entry_id}` | 彻底删除回收站里的一项 | 空间管理员 | 是，`space.purge` |
| `DELETE /api/v1/spaces/{space_id}/trash` | 清空回收站 | 空间管理员 | 是，`space.empty_trash` |
| `GET /api/v1/spaces/{space_id}/members` | 空间成员和权限（部门空间、群空间） | 空间管理员 | 否 |
| `PATCH /api/v1/spaces/{space_id}/members/{user_id}` | 设为只读或恢复读写 | 空间管理员 | 是，`space.set_perm` |
| `GET /api/v1/spaces/quotas` | 全部空间的容量、已用和状态 | 系统管理员 | 否 |
| `PUT /api/v1/spaces/{space_id}/quota` | 调整单个空间的容量 | 系统管理员 | 是，`space.set_quota` |
| `DELETE /api/v1/spaces/{space_id}` | 删除无人管理的空间（状态不是 `active`） | 系统管理员 | 是，`space.delete_space` |

- 降级模式下文件库不可用。

## 空间对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 空间 ID |
| `kind` | string | `dept`、`group` 或 `personal` |
| `name` | string | 空间名称，如“信息技术部空间” |
| `dept` | DeptRef | 部门空间所属的部门；其他空间没有这个字段 |
| `conv_id` | number | 群空间所属的群；其他空间没有这个字段 |
| `owner` | UserRef | 个人空间的主人；其他空间没有这个字段 |
| `owner_username` | string | 个人空间主人的工号，用来区分同名的人；只有系统管理员的容量列表和调整容量的响应里有 |
| `state` | string | `active`、`group_dissolved`、`owner_disabled`、`dept_deleted`，见「空间状态」 |
| `member_count` | number | 成员人数（“23 人”）；个人空间为 1，不含被共享的人 |
| `my_perm` | string | 我的权限：`admin`、`readwrite`、`readonly`；系统管理员的容量列表里没有这个字段 |
| `quota_bytes` | number | 容量，字节 |
| `used_bytes` | number | 已用，字节，含历史版本和回收站 |
| `created_at` | string | 创建（开启）时间 |

## 目录项对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 目录项 ID |
| `space_id` | number | 所在空间 |
| `parent_id` | number | 上级目录，0 表示根目录 |
| `kind` | string | `dir` 或 `file` |
| `name` | string | 名称 |
| `file` | object | 只有 `file` 有：当前版本的文件引用 `id`、`name`、`size`、`mime` |
| `version` | number | 只有 `file` 有：当前版本号，从 1 开始（原型“第 3 版”） |
| `dir_count`、`file_count` | number | 只有 `dir` 有：直接下级的目录数、文件数（“12 个文件”），缺省为 0 |
| `share_count` | number | 只有个人空间的 `dir` 有，只返回给主人：共享给了几个人，缺省为 0 |
| `kb_status` | string | 只有 `file` 有：AI 知识库状态（当前版本的），`pending`（解析中）、`done`（已入库）、`failed`（失败）、`skipped`（不入库）；AI 知识库没开或还没排进队列时缺省 |
| `updated_by` | UserRef | 最后修改人 |
| `updated_at` | string | 最后修改时间 |
| `path` | object[] | 只在详情里返回：从根目录下第一级到上级目录的各级目录 `{id, name}`，在根目录下时为空数组；被共享的人看到的路径从共享的文件夹开始 |
| `my_perm` | string | 只在详情里返回：我对这个目录项的权限，`admin`、`readwrite`、`readonly`，或共享权限 `view`、`edit` |
| `link` | string | 只在详情里返回：复制链接用的完整地址，见「链接」 |

- “修改”指：文件的上传登记、产生新版本、重命名、移动、从回收站恢复；目录自身的新建、重命名、移动、恢复，以及直接下级的增减和改名。
- `kb_status` 取自 AI 知识库的索引状态，由「AI 助手 · 知识库问答服务」维护，见 [ai.md](ai.md)。

## GET /api/v1/spaces

我能访问的空间（原型 Files 左栏、Workbench 的“文件库”卡片）。本人的个人空间在最前，然后是部门空间、群空间，各组按名称的拼音排序（规则见「实现说明」）。不分页。

- 本人的个人空间总在列表里：还没有时当场建立，容量取系统设置 `personal_space_quota`（[admin.md](admin.md)）。
- 群解散后的原群主仍能看到原来的群空间（`state` 为 `group_dissolved`，`my_perm` 为 `readonly`）。
- 共享给我的文件夹不在这里，见 `GET /api/v1/spaces/shared-with-me`。

查询参数（都可选，用于查某个部门或群有没有空间）：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | `dept`、`group` 或 `personal` |
| `dept_id` | number | 只返回这个部门的空间 |
| `conv_id` | number | 只返回这个群的空间；部门群返回该部门的部门空间。群设置里据此显示“开启群空间”还是“打开群空间”“群文件” |

响应 200：`{"items": [空间对象, ...]}`

```json
{"items": [
  {"id": 40, "kind": "personal", "name": "王强的个人空间", "owner": {"id": 9, "display_name": "王强"}, "state": "active", "member_count": 1, "my_perm": "admin", "quota_bytes": 5368709120, "used_bytes": 734003200, "created_at": "2026-12-21T02:10:00.000Z"},
  {"id": 3, "kind": "dept", "name": "信息技术部空间", "dept": {"id": 3, "name": "信息技术部"}, "state": "active", "member_count": 23, "my_perm": "readwrite", "quota_bytes": 214748364800, "used_bytes": 49392123904, "created_at": "2026-12-21T02:00:00.000Z"},
  {"id": 12, "kind": "group", "name": "项目周会群空间", "conv_id": 2048, "state": "active", "member_count": 7, "my_perm": "readwrite", "quota_bytes": 21474836480, "used_bytes": 3221225472, "created_at": "2027-01-05T06:12:00.000Z"}
]}
```

## POST /api/v1/spaces

群主为本群开启群空间（原型 GroupSettings“开启群空间”）。部门空间、个人空间自动创建，不用这个接口。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `conv_id` | number | 是 | 群的会话 ID；必须是群聊 |

响应 201：空间对象。容量取系统参数里的群空间默认容量。

- 开启后群成员都可以读写；群主是空间管理员。
- 群成员的在线终端收到 `space_updated`。
- 开启后不能关闭。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `forbidden` | 403 | 不是群主 | — |
| `not_member` | 403 | 不在这个群里，或群已解散 | — |
| `invalid_request` | 400 | 不是群聊（单聊、应用会话、文件传输助手不能开） | `fields` |
| `conflict` | 409 | 这个群已经开过群空间；部门群已有部门空间 | `space_id`：已有的空间 |

## GET /api/v1/spaces/recent

我能访问的文件里最近修改的，按修改时间倒序，不含回收站里的。范围包括我能访问的全部空间和共享给我的文件夹。用于原型 Files 的“最近使用”和 Workbench 的“最近打开”。

查询参数：`limit`，默认 10，最大 50。不分页。

响应 200：

```json
{"items": [
  {"space_name": "信息技术部空间", "entry": {"id": 901, "space_id": 3, "parent_id": 880, "kind": "file", "name": "V1 技术设计.docx",
   "file": {"id": 6001, "name": "V1 技术设计.docx", "size": 2516582, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
   "version": 3, "kb_status": "done", "updated_by": {"id": 17, "display_name": "张伟"}, "updated_at": "2026-12-15T02:05:00.000Z"}}
]}
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `space_name` | string | 所在空间名称 |
| `entry` | object | 目录项对象 |

## GET /api/v1/spaces/shared-with-me

别人从个人空间共享给我的文件夹（原型 Files 的“共享给我”）。按共享时间倒序，不分页。

响应 200：`{"items": [...]}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `space_id` | number | 所在的个人空间 |
| `entry` | object | 被共享的文件夹（目录项对象） |
| `owner` | UserRef | 共享的人（个人空间的主人） |
| `perm` | string | 我的共享权限：`view` 或 `edit` |
| `shared_at` | string | 共享时间 |

- 同一个人共享了嵌套的两个文件夹时，两项都列出；在里层文件夹里按两者中较大的权限。
- 文件夹进了主人的回收站、主人停用、取消共享后，这一项不再出现。
- 在共享的文件夹里浏览时，用 `GET /api/v1/spaces/{space_id}/entries?parent_id=<文件夹 ID>`；文件夹以外的部分（包括空间根目录和空间信息）返回 `not_found`。

```json
{"items": [
  {"space_id": 41, "entry": {"id": 1203, "space_id": 41, "parent_id": 0, "kind": "dir", "name": "试点资料", "dir_count": 1, "file_count": 6,
   "updated_by": {"id": 21, "display_name": "李娜"}, "updated_at": "2026-12-16T03:20:00.000Z"},
   "owner": {"id": 21, "display_name": "李娜"}, "perm": "edit", "shared_at": "2026-12-16T03:22:41.000Z"}
]}
```

## GET /api/v1/spaces/{space_id}

空间信息：容量、已用、我的权限。客户端据此显示“46 / 200 GB”“已用 23%”，以及只读成员不显示上传、新建目录等入口。

响应 200：空间对象。

错误：`not_found`（空间不存在或我不能访问；只通过共享访问的人也返回 `not_found`）。

## GET /api/v1/spaces/{space_id}/entries

列出一个目录的直接下级。目录总在文件前面，各自按 `sort` 排序。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `parent_id` | number | 否 | 目录 ID，不填或 0 表示根目录；被共享的人只能列共享的文件夹和其中的目录 |
| `sort` | string | 否 | `updated_at`（按修改时间，默认）、`name`（按名称的拼音）、`size`（按大小，目录按名称的拼音）；时间、大小相同的也按名称的拼音 |
| `order` | string | 否 | `desc`（默认）或 `asc`；按名称时默认 `asc` |
| `limit`、`cursor` | — | 否 | 分页 |

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `items` | object[] | 目录项对象（不带 `path`、`my_perm`、`link`） |
| `next_cursor` | string | 下一页游标 |
| `path` | object[] | 当前目录的路径，从根目录下第一级到当前目录本身 `{id, name}`；在根目录时为空数组；被共享的人从共享的文件夹开始；用于面包屑 |
| `dir_count`、`file_count` | number | 当前目录的直接下级目录数、文件数（“3 个文件夹 · 8 个文件”） |
| `my_perm` | string | 我在当前目录的权限：`admin`、`readwrite`、`readonly`，或共享权限 `view`、`edit`；客户端据此显示上传、新建目录等入口 |

```json
{
  "items": [
    {"id": 880, "space_id": 3, "parent_id": 0, "kind": "dir", "name": "技术方案", "file_count": 12, "updated_by": {"id": 17, "display_name": "张伟"}, "updated_at": "2026-12-15T02:05:00.000Z"},
    {"id": 902, "space_id": 3, "parent_id": 0, "kind": "file", "name": "产品需求文档.docx",
     "file": {"id": 6002, "name": "产品需求文档.docx", "size": 1153434, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
     "version": 1, "kb_status": "done", "updated_by": {"id": 21, "display_name": "李娜"}, "updated_at": "2026-12-14T10:30:00.000Z"},
    {"id": 905, "space_id": 3, "parent_id": 0, "kind": "file", "name": "网络拓扑.pdf",
     "file": {"id": 6010, "name": "网络拓扑.pdf", "size": 6081740, "mime": "application/pdf"},
     "version": 1, "kb_status": "pending", "updated_by": {"id": 21, "display_name": "李娜"}, "updated_at": "2026-12-14T08:40:00.000Z"}
  ],
  "path": [],
  "dir_count": 3,
  "file_count": 8,
  "my_perm": "readwrite"
}
```

错误：`not_found`（空间或目录不存在、目录在回收站里、我不能访问）。

## GET /api/v1/spaces/{space_id}/entries/{entry_id}

目录项详情（原型 Files 右侧的“文件详情”：大小、最后修改、版本、位置、AI 知识库、复制链接）。打开文件库链接时也调它。

响应 200：目录项对象，带 `path`、`my_perm`、`link`。

```json
{"id": 901, "space_id": 3, "parent_id": 880, "kind": "file", "name": "V1 技术设计.docx",
 "file": {"id": 6001, "name": "V1 技术设计.docx", "size": 2516582, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
 "version": 3, "kb_status": "done", "updated_by": {"id": 17, "display_name": "张伟"}, "updated_at": "2026-12-15T02:05:00.000Z",
 "path": [{"id": 880, "name": "技术方案"}], "my_perm": "readwrite", "link": "https://im.local/spaces/3/entries/901"}
```

错误：`not_found`（不存在、在回收站里、我不能访问）。

## 上传到空间

上传到空间分两步，先传文件，再登记到目录：

1. 用 [files.md](files.md) 创建上传，`purpose` 为 `space`，带上 `space_id` 和目标目录 `parent_id`。files 模块在开始传输前检查：
   - 我在目标目录有写权限，只有只读权限时返回 `space_readonly`，不能访问时返回 `not_found`；
   - 目标目录存在且不在回收站里；
   - 剩余容量够放这个文件，否则返回 `space_quota_exceeded`。
2. 分块上传或秒传完成，得到文件 ID（断点续传同 files.md）。
3. 调用 `POST /api/v1/spaces/{space_id}/files` 把文件登记到目录，此时再检查一次权限、目录和容量；登记时的 `parent_id` 以本接口为准。

- 根目录：本文用 0 表示；files.md 创建上传时 `parent_id` 不传、为 null 或为 0 都表示根目录。被共享的人不能上传到根目录。
- 上传完成但一直没有登记的文件，按无人引用的文件清理（files.md：7 天）。
- 目标目录已有同名文件时，登记成为该文件的新版本（见「历史版本」）；已有同名目录时登记失败（`space_name_exists`）。

## POST /api/v1/spaces/{space_id}/files

把一个文件登记到目录。两种来源：

| 来源 | 用途 | 处理 |
| --- | --- | --- |
| 本人用 `purpose: space` 上传到本空间、还没登记的文件 | 上传到空间 | 直接登记 |
| 本人有权下载的其他文件：聊天里的文件、其他空间或共享给我的文件夹里的文件 | 聊天文件“存入文件库”；从别的空间复制 | 新建一条属于本空间的文件记录（同一份文件实体，不重复上传、不重复存储），再登记 |

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `parent_id` | number | 是 | 目标目录，0 为根目录 |
| `file_id` | number | 是 | 文件 ID |
| `name` | string | 否 | 名称，不填用文件原名（以前收下的原名里有改变文字方向的字符时先去掉）；规则见「名称规则」 |

响应：

- 201：新的目录项对象（存入文件库时 `file.id` 是新文件记录的 ID）。
- 200：目标目录已有同名文件，这个文件成为它的新版本；返回该目录项，`version` 加 1，`file` 是新版本。

- 聊天文件的下载权限按 [files.md](files.md)：要求是会话成员、消息在其可见范围内、没有撤回、没过保留期；不满足时返回 `not_found`。
- 能访问该目录的在线终端收到 `space_entries_changed`。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `space_readonly` | 403 | 我在这里只有只读权限 | — |
| `space_quota_exceeded` | 409 | 容量不够（与 [files.md](files.md) 创建上传时的同名错误一致） | `quota_bytes`、`used_bytes`、`need_bytes` |
| `space_name_exists` | 409 | 目标目录已有同名目录 | `suggested_name`：服务端建议的新名称，如“技术方案 (1)” |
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

错误：`space_readonly`、`space_name_exists`（同名的目录或文件）、`not_found`、`invalid_request`（目录层级超过 20 级时 `fields.parent_id` 为 `too_deep`），含义同上。

## PATCH /api/v1/spaces/{space_id}/entries/{entry_id}

重命名。重命名不产生新版本；改成同一目录里已有的名称时返回 `space_name_exists`。

请求：`{"name": "V1 技术设计（定稿）.docx"}`

响应 200：修改后的目录项对象。

- 被共享的人不能重命名共享的文件夹本身，只能改其中的内容（返回 `forbidden`）。

错误：`space_readonly`、`space_name_exists`、`forbidden`、`not_found`、`invalid_request`。

## POST /api/v1/spaces/{space_id}/entries/{entry_id}/move

移动到本空间的另一个目录。不做跨空间移动；要放到别的空间，用登记文件接口复制一份。被共享的人只能在共享的文件夹里移动，不能移动共享的文件夹本身。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `parent_id` | number | 是 | 目标目录，0 为根目录 |

响应 200：移动后的目录项对象。

- 移动共享过的文件夹时，共享跟着文件夹；把文件移出共享的文件夹后，被共享的人就看不到它了。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `space_readonly` | 403 | 只有只读权限 | — |
| `forbidden` | 403 | 被共享的人移动共享的文件夹本身 | — |
| `space_name_exists` | 409 | 目标目录已有同名项 | `suggested_name` |
| `invalid_request` | 400 | 把目录移到它自己或它的下级里，或层级超过 20 级 | `fields.parent_id`：`inside_self` 或 `too_deep` |
| `not_found` | 404 | 目录项或目标目录不存在、在回收站里，或目标目录在共享的文件夹以外 | — |

## DELETE /api/v1/spaces/{space_id}/entries/{entry_id}

删除，进入回收站。删除目录时其中的全部内容一起进入回收站；删除文件时全部历史版本一起进入。

响应 204。

- 文件进入回收站后，AI 知识库里的对应片段同步删除（[ai.md](ai.md)）；恢复后重新入库。
- 删除共享过的文件夹时，它和其中各级文件夹的共享一并删除，从回收站恢复后不恢复共享。
- 被共享的人不能删除共享的文件夹本身（返回 `forbidden`）；删除其中的内容时进主人的回收站。
- 能访问该目录的在线终端收到 `space_entries_changed`。

错误：`space_readonly`、`forbidden`、`not_found`。

## 历史版本

- 同一目录里登记同名文件（不区分大小写）时，不新建目录项，而是成为该文件的新版本：目录项指向新的文件记录，`version` 加 1。上传、存入文件库、从别的空间复制都一样。
- 版本只由登记同名文件和恢复旧版本产生；重命名、移动不产生新版本。
- 每个文件保留最近 20 个版本；产生第 21 个时删除最早的一个（它的文件记录随之删除，腾出容量）。
- 全部版本计入空间容量。删除、恢复、彻底删除文件时，全部版本一起处理。
- 旧版本的下载和预览按它的 `file.id` 走 [files.md](files.md)，能访问这个文件的人都能下载任一版本。
- AI 知识库和文件搜索只用最新版本：当前版本变化后重新建索引（[ai.md](ai.md)、[search.md](search.md)）。

### GET /api/v1/spaces/{space_id}/entries/{entry_id}/versions

文件的历史版本（原型 Files、FilePreview 的“历史版本”），新的在前。不分页（最多 20 个）。

响应 200：`{"items": [...]}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `version` | number | 版本号 |
| `file` | object | 这个版本的文件引用 `id`、`name`、`size`、`mime`；下载、预览按 `file.id` |
| `created_by` | UserRef | 上传或恢复出这个版本的人 |
| `created_at` | string | 产生时间 |
| `restored_from` | number | 由旧版本恢复而来时，原来的版本号；否则缺省 |
| `current` | boolean | 是否当前版本 |

```json
{"items": [
  {"version": 3, "file": {"id": 6001, "name": "V1 技术设计.docx", "size": 2516582, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
   "created_by": {"id": 17, "display_name": "张伟"}, "created_at": "2026-12-15T02:05:00.000Z", "current": true},
  {"version": 2, "file": {"id": 5870, "name": "V1 技术设计.docx", "size": 2411724, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
   "created_by": {"id": 17, "display_name": "张伟"}, "created_at": "2026-12-12T09:18:00.000Z", "current": false},
  {"version": 1, "file": {"id": 5602, "name": "技术设计初稿.docx", "size": 1887436, "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
   "created_by": {"id": 21, "display_name": "李娜"}, "created_at": "2026-12-08T06:40:00.000Z", "current": false}
]}
```

错误：`not_found`（不存在、在回收站里、我不能访问）、`invalid_request`（目录没有版本）。

### POST /api/v1/spaces/{space_id}/entries/{entry_id}/versions/{version}/restore

把旧版本恢复为最新版本。恢复也是新建一个版本：版本号为当前最大版本号加 1，`restored_from` 为原版本号；新版本是同一文件实体的新文件记录，名称用目录项当前的名称，计入容量。无请求体。

响应 200：目录项对象（`version` 为新版本号）。

- 能访问该目录的在线终端收到 `space_entries_changed`。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `space_readonly` | 403 | 只有只读权限 | — |
| `space_quota_exceeded` | 409 | 容量不够 | `quota_bytes`、`used_bytes`、`need_bytes` |
| `conflict` | 409 | 要恢复的就是当前版本 | — |
| `not_found` | 404 | 文件或版本不存在（超过 20 个被自动删除的也是），或我不能访问 | — |

## 共享给指定的人

个人空间的主人可以把自己个人空间里的**文件夹**共享给指定的人（原型 Files 的“共享给我”）。

- 只能共享文件夹，不能共享单个文件或根目录；部门空间、群空间不能共享。
- 只能共享给本人在通讯录里看得到的在职人员（可见性规则见 [org.md](org.md)），不能共享给自己；每个文件夹最多 100 人。
- 被共享的人不能再共享给别人。
- 被共享的人上传的文件计入主人的个人空间容量；删除的内容进主人的回收站，被共享的人看不到回收站。
- 共享跟着文件夹：文件夹移动、改名后共享不变；文件夹进回收站时共享删除。
- 主人停用时，他发出的共享和别人共享给他的共享全部删除。
- 共享名单变化后，增减或改了权限的人的在线终端收到 `space_updated`，客户端刷新“共享给我”。

### GET /api/v1/spaces/{space_id}/entries/{entry_id}/shares

一个文件夹的共享名单。只有个人空间的主人能调。

响应 200：`{"items": [...]}`，按共享时间先后，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user` | UserRef | 被共享的人 |
| `perm` | string | `view` 或 `edit` |
| `shared_at` | string | 共享时间；改权限不改这个时间 |

错误：`not_found`（文件夹不存在、在回收站里，或不是本人的个人空间）、`invalid_request`（不是文件夹）。

### PUT /api/v1/spaces/{space_id}/entries/{entry_id}/shares

设置一个文件夹的共享名单，整体替换：名单里新出现的人被共享，不在名单里的人取消共享，已有的人按新权限。空数组表示取消全部共享。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `items` | object[] | 是 | 共享名单，最多 100 项：`user_id` 用户 ID、`perm` 为 `view` 或 `edit` |

```json
{"items": [{"user_id": 9, "perm": "edit"}, {"user_id": 23, "perm": "view"}]}
```

响应 200：设置后的共享名单，同 GET。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 不是文件夹、是根目录、不是个人空间、超过 100 人、`perm` 不合法；或名单里有自己、已停用或看不到的人 | `fields`；`user_ids`：不能共享的人 |
| `not_found` | 404 | 文件夹不存在、在回收站里，或不是本人的个人空间 | — |

## GET /api/v1/spaces/{space_id}/trash

回收站列表，按删除时间倒序。只列被直接删除的项；随目录一起删除的内容不单独列出。只读权限的人和被共享的人看不到回收站。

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
- 恢复时目标目录已有同名项返回 `space_name_exists`，不会合并成新版本。

错误：`space_readonly`、`space_name_exists`（带 `suggested_name`）、`not_found`（不在回收站里或已彻底删除）。

## 彻底删除

空间管理员（部门空间、群空间的空间管理员，个人空间的主人）可以不等到期，立即彻底删除回收站里的项目，腾出容量。彻底删除不能恢复，客户端调用前要二次确认。

### DELETE /api/v1/spaces/{space_id}/trash/{entry_id}

彻底删除回收站里的一项，含其中的全部内容和全部历史版本。

响应 204。

错误：`forbidden`（不是空间管理员）、`not_found`（不在回收站里或已彻底删除）。

### DELETE /api/v1/spaces/{space_id}/trash

清空回收站。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `purged_count` | number | 彻底删除的项数（回收站列表里的项） |
| `freed_bytes` | number | 腾出的容量，字节 |

错误：`forbidden`、`not_found`。

- 彻底删除后，空间成员的在线终端收到 `space_updated`（已用容量变化）。
- 文件记录删除后，没有其他文件记录引用的文件实体按 [files.md](files.md#保留期与清理) 回收。

## GET /api/v1/spaces/{space_id}/members

部门空间、群空间的成员和各自的权限，供空间管理员设置只读成员。按权限（`admin`、`readonly`、`readwrite`）、再按姓名排序。个人空间没有成员设置（用共享），返回 `invalid_request`。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `keyword` | string | 否 | 按姓名、拼音、工号筛选 |
| `perm` | string | 否 | 只看某种权限 |
| `limit`、`cursor` | — | 否 | 分页 |

响应 200：`{"items": [...], "next_cursor": "..."}`，每项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user` | UserRef | 成员或空间管理员 |
| `perm` | string | `admin`、`readwrite`、`readonly` |

错误：`forbidden`（不是空间管理员）、`invalid_request`（个人空间）、`not_found`。

## PATCH /api/v1/spaces/{space_id}/members/{user_id}

把部门空间、群空间的成员设为只读，或恢复读写。

请求：`{"perm": "readonly"}`，`perm` 只能是 `readonly` 或 `readwrite`。

响应 200：修改后的成员项 `{user, perm}`。

- 该成员的在线终端收到 `space_updated`，客户端刷新权限、隐藏上传等入口。
- 成员退群或调离部门后，只读设置保留；再加入时仍是只读。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `forbidden` | 403 | 不是空间管理员；或要修改的人是空间管理员 |
| `not_found` | 404 | 空间不存在，或这个人不是成员 |
| `invalid_request` | 400 | `perm` 不合法；个人空间 |

## GET /api/v1/spaces/quotas

全部空间的容量、已用和状态，供系统管理员调整容量、删除无人管理的空间。不返回任何文件信息。

查询参数：

| 参数 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `kind` | string | 否 | `dept`、`group` 或 `personal` |
| `state` | string | 否 | 只看某种状态，如 `group_dissolved` |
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

## DELETE /api/v1/spaces/{space_id}

系统管理员删除无人管理的空间：群已解散、个人空间的主人已停用、部门已删除（`state` 不是 `active`）。空间、目录、全部文件和历史版本（含回收站）一并彻底删除，不能恢复；AI 知识库里的片段同步删除。后台页面调用前二次确认，系统管理员看不到其中的文件。

响应 204。

- 群空间的原群主的在线终端收到 `space_updated`，空间从列表里消失。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `forbidden` | 403 | 不是系统管理员 | — |
| `not_found` | 404 | 空间不存在 | — |
| `conflict` | 409 | 空间还在正常使用（`state` 为 `active`） | `state` |

## event.push

服务端 → 客户端。推送可能丢失，客户端打开文件库页时以接口结果为准。

### space\_entries\_changed

空间里的目录有变化（上传登记、新版本、新建、重命名、移动、删除、恢复），发给能访问这个目录的在线终端：部门空间、群空间的成员和空间管理员；个人空间的主人，以及被共享了包含这个目录的文件夹的人。同一空间 2 秒内的变化合并成一条。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"space_entries_changed"` |
| `space_id` | number | 空间 ID |
| `dir_ids` | number[] | 内容有变化的目录，0 表示根目录；客户端正在显示其中某个目录时重新拉取 |

### space\_updated

空间本身或我在空间里的权限有变化：开启群空间、容量调整、彻底删除后已用变化、空间改名、空间状态变化或被删除、我被设为只读或恢复读写、我加入或失去访问权、共享给我的文件夹增减或改了权限。客户端重新调用 `GET /api/v1/spaces` 和 `GET /api/v1/spaces/shared-with-me`，失去访问权的空间和文件夹从列表里消失。

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"space_updated"` |
| `space_id` | number | 空间 ID |

```json
{"t": "event.push", "d": {"kind": "space_entries_changed", "space_id": 3, "dir_ids": [0, 880]}}
{"t": "event.push", "d": {"kind": "space_updated", "space_id": 12}}
```

## 规则

### 名称规则

- 1–128 字，去掉首尾空白；
- 不能含 `/ \ : * ? " < > |`、控制字符和改变文字方向的字符（同 [files.md](files.md) 的文件名规则，下载到 Windows 时也能用）；
- 不能是 `.` 或 `..`；
- 同一目录下不区分大小写地唯一（登记同名文件成为新版本，见「历史版本」）；
- 目录最多 20 级。

### 链接

- “复制链接”复制目录项详情里的 `link`：`https://<服务器>/spaces/{space_id}/entries/{entry_id}`，文件和文件夹都可以。
- 客户端识别本服务器的这个路径，在应用内打开，不交给系统浏览器（同公告的 `/notices/{id}`，聊天里的链接见 [../messages.md](../messages.md)）：调用 `GET /api/v1/spaces/{space_id}/entries/{entry_id}`，文件夹打开目录列表，文件打开文件详情和预览。
- 打开时按打开人的权限判断；返回 `not_found` 时提示“无权访问，或文件已删除”。不做匿名链接，不做外链：链接里只有 ID，没有令牌，服务器以外的人打不开。
- 在浏览器里直接打开这个地址时进入浏览器端，登录后打开同一位置。
- 目录项改名、移动后链接仍有效；进回收站、彻底删除或空间被删除后打不开。

### 预览与下载

- 空间文件的预览、下载、缩略图都按 `file.id` 走 [files.md](files.md)：要求我能访问这个目录项（成员、只读成员、空间管理员；个人空间的主人和被共享了所在文件夹的人；群解散后的原群主），且目录项不在回收站里。历史版本同样。
- “发到会话”用聊天的发文件流程，按 `file.id` 发送，见 [../messages.md](../messages.md#文件引用)；会话里会生成一条新的聊天文件记录。
- 下载、预览写操作日志，由 files 模块记录。

### 成员与状态变化

| 变化 | 结果 |
| --- | --- |
| 新建部门 | 自动创建部门空间，容量取默认值 |
| 部门改名、群改名、姓名修改 | 空间名称跟着变 |
| 人员调入或调离部门（含下级部门）、加入或退出群 | 成员随之变化；本人收到 `space_updated` |
| 任免部门管理员（含上级部门的）、转让群主 | 空间管理员随之变化 |
| 群解散 | 群空间变为 `group_dissolved`：解散时的群主保留只读，其他人失去访问权 |
| 部门删除 | 部门空间变为 `dept_deleted`，没有人能访问 |
| 账号停用 | 个人空间变为 `owner_disabled`，保留；他发出的共享和别人共享给他的共享全部删除；部门空间、群空间的成员随之变化 |
| 账号重新启用 | 个人空间恢复为 `active`，共享不恢复 |

- 不是 `active` 的空间由系统管理员在后台删除，见 `DELETE /api/v1/spaces/{space_id}`。

### 与 AI 知识库的关系

- 文件登记到空间（部门空间、群空间、个人空间）后，由「AI 助手 · 知识库问答服务」异步建索引，只索引最新版本，状态显示为 `kb_status`；产生新版本、恢复旧版本后重新入队。
- 知识库问答只检索本人能打开的整个空间：部门空间、群空间（含群解散后原群主只读的）和本人的个人空间。别人共享给本人的文件夹不在知识库检索范围内，但其中的文件仍能“问这个文件”（[ai.md](ai.md)）。
- 文件进回收站、被移出空间、被彻底删除或空间被删除时，知识库里的片段同步删除。

### 频率限制

- 写接口（除 `GET` 以外的）每人同时最多进行 6 个，合计每分钟 600 次；同一个空间的写操作本来就要排队。
- 移动、删除、恢复文件夹合计每人每分钟 30 次：每次都要更新里面全部文件的搜索索引。移动、删除、恢复文件不算在内。

超过的返回 429 `rate_limited`，带 `Retry-After`，什么都不改。上传文件的限额见 [files.md](files.md)「频率限制」。

### 操作日志

文件库的写操作全部记操作日志；action 命名以 [audit.md](audit.md) 为准。对象 `target` 是目录项 `space_entry:<id>` 或空间 `space:<id>`，对象说明是空间名称；调整容量、删除空间的身份是 `sysadmin`，其余是 `user`。

| action | 记录内容 |
| --- | --- |
| `space.open` | 空间 ID、群 ID |
| `space.mkdir`、`space.add_file`、`space.rename`、`space.move`、`space.delete`、`space.restore` | 空间 ID、目录项 ID、名称（改名、移动时记前后的名称和目录）；存入文件库时记来源文件 ID；成为新版本时记版本号 |
| `space.restore_version` | 空间 ID、目录项 ID、恢复的版本号、新版本号 |
| `space.share` | 空间 ID、文件夹 ID、新增、取消和改了权限的人及权限 |
| `space.purge`、`space.empty_trash` | 空间 ID、彻底删除的目录项 ID 或项数、腾出的字节数 |
| `space.trash_purge` | 到期清理（`system`，有删除时才写）：`spaces`、`items_purged`、`bytes_freed`、`spaces_failed` |
| `space.set_perm` | 空间 ID、被修改的用户、新权限 |
| `space.set_quota` | 空间 ID、原容量、新容量 |
| `space.delete_space` | 空间 ID、类型、名称、状态、删除的文件数和字节数 |

## 实现说明

- 数据存放（`imserver migrate` 建表）：`spaces` 的 `kind` 加所属的部门、群或人的 ID 唯一。空间状态、空间管理员不存库（技术设计的 `state`、`dissolved_owner_id` 没有建列），每次按部门、群、账号的当前数据算，所以部门删除、群解散、停用账号、任免部门管理员、转让群主后立即生效。只有被设为只读的成员存在 `space_acl`。
- 部门空间：新建部门的接口由「管理后台与审计 · 管理后台接口」提供；在那之前，以及导入的部门，在第一次有人打开文件库时补建，结果一样。
- 空间默认容量取后台的消息与文件设置，在空间第一次建立时用；之后改默认容量不影响已有的空间。
- `POST /api/v1/spaces` 按不在群里、不是群聊、已有空间、不是群主的顺序检查。
- 名称的次序（目录列表的三种排序和空间列表都用它）：汉字换成全拼，读音和姓名拼音一样（不带声调，多音字只取默认读音）；字母转小写，数字、标点和其他字符原样保留，都按字符编码比。读音相同的再比名称，最后比 ID。数字按字符比，所以“第10章”在“第2章”前面。同名判断不用拼音，“方案”和“反感”读音相同但不算同名。
- 目录列表翻页用上一页最后一项的排序键定位，翻页中途有新增、删除、改名时，没变的项不会重复或漏掉；改了名的那一项按新名称的位置出现，可能重复或看不到。按拼音排序以前的服务端发出的 `cursor` 不能再用，返回 `invalid_request`（`fields.cursor` 为 `invalid`），从第一页重新取就行。
- `kb_status` 直接读 `ai_index_jobs`。状态变化时不推 `space_entries_changed`，刷新目录后更新；服务端没有接 Elasticsearch 时一直缺省。
- 改空间内容的操作（目录、文件、版本、回收站、共享、成员权限、容量）先锁住 `spaces` 的那一行，锁住后再判断权限、同名和容量，同一空间的写操作排队进行。
- 名称比较的是小写后的字符，不做其他归并：“报告①”和“报告1”不算同名。`suggested_name` 超过 128 字时截短主名。
- `space_entries_changed` 的接收人在推送时才算：能访问整个空间的人收到全部有变化的目录，被共享的人只收到他看得到的目录。合并在处理请求的 im-server 内进行。
- 删除目录前已经单独删除的下级，仍是回收站里单独的一项，不随这个目录恢复或彻底删除。
- 移动目录时，最大层级只看没有删除的下级目录。
- 重命名文件时按新的扩展名更新 `mime`；改成图片、PDF 或纯文本的名称时补做缩略图和正文抽取。
- 文件记录登记到目录后在 `space_file_versions` 有一行（历史版本也是）；没有这一行的就是还没登记，只有上传人能访问。登记以后按目录项的权限判断，上传人没有额外权限。
- 登记文件时先检查目标目录的权限，再检查来源文件，然后是容量和同名。来源只能是聊天文件和文件库文件；已撤回的聊天文件也返回 `not_found`。
- 删除最早的版本时先腾出它的容量，但登记前的容量检查仍按“已用 + 新文件大小”算。
- 恢复目录时，如果原来的上级目录后来被移动过，恢复到它现在的位置；放回去会超过 20 级时恢复到根目录。
- 回收站保留天数取后台的消息与文件设置 `trash_keep_days`（默认 30 天）：列表的 `purge_at` 和每天的清理都按当时的值算。
- 到期清理是定时任务 `space_trash_purge`（“文件库回收站到期清理”），im-worker 每天 03:00 运行，在回收 blob（`blob_gc`，03:30）之前；`stats` 的键为 `spaces`、`items_purged`、`bytes_freed`、`spaces_failed`。它不推 `space_updated`，客户端下次取空间信息时看到新的已用容量。
- 彻底删除同时删掉文件记录，内容没有别的记录引用时由 `blob_gc` 回收（「管理后台与审计 · 保留期清理、后台任务与监控告警」）。
- 停用账号时删除双向共享由 `space.Service.UserDisabled` 完成，后台的停用操作提交后调用；权限按账号状态实时判断，停用期间谁也看不到他的个人空间。
- 成员列表按姓名排序时比较拼音全拼。成员权限没有变化的设置不推送、不记操作日志。
- 删除整个空间时，已上传但还没登记到目录的文件不在空间里，不一起删，按无人引用的文件清理（[files.md](files.md#保留期与清理)）。
- 群的变化（加人、移人、退群、转让群主、改群名、解散）提交后由会话模块通知文件库，开过群空间的推 `space_updated`：改名、解散推给全体成员，其他只推给身份有变化的人；其余成员看到的 `member_count` 在下次取空间列表时更新。
- 部门、部门成员、部门管理员的变化和停用账号对空间立即生效。所属部门变化后，本人收到涉及的部门（含各级上级部门）空间的 `space_updated`；部门管理员任免后，本人收到所管部门（含下级部门）空间的 `space_updated`；部门改名后，成员收到它的空间的；移动部门后，部门里的人收到新旧各级上级部门空间的；其余成员看到的成员数在下次取空间信息时更新。

## 可调的默认值

下面的数值是默认值，实现时可按实测调整，改了要同步本文。

- **默认容量**：部门空间 200 GB、群空间 20 GB、个人空间 5 GB（前两个取自原型 Files 的示例数字）。
- **每个文件保留的版本数**：20（更早的自动删除，避免历史版本占满容量）。
- **每个文件夹的共享人数**：最多 100 人。
- **名称规则和目录层级**：名称 1–128 字，目录最多 20 级（下载到 Windows 时路径不至于过长）。
- **群空间的空间管理员**：只有群主，不含群管理员（需求写的是“群主”）。
- **退出后再加入的只读设置**：保留，再加入仍是只读（避免退出再加入绕过只读）。
- **“最近使用”“最近打开”**：按我能访问的文件里最近修改的返回，不记录每个人打开过哪些文件（原型显示的时间与修改时间一致）。
- **跨空间移动**：不做，用复制代替（跨空间移动要同时改两边的权限和容量）。
- **聊天文件“已存部门空间”标记**：不提供查询接口，客户端只在本人刚存入后显示。
- **调整单个空间容量、删除无人管理的空间的页面**：在后台的消息与文件设置页下面，“全部空间”（AdminSystem 只画了默认容量）。
- **写操作全部记操作日志**：文件库的写操作全部记录（需求没要求，按保守处理）。

## 待确认

1. **一个目录最多放多少项**：需求没有规定，现在不限。目录里的内容越多，打开、查重名越慢；可以定一个上限（例如 1 万项），超过时提示分目录存放。
2. **写操作的频率**：需求没有规定，现在每人每分钟全部写操作 600 次、文件夹的移动、删除和恢复 30 次。
