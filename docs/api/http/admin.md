# 管理后台接口（/api/v1/admin）

**状态**：草案。提供方 A 的「管理后台与审计 · 管理后台接口」，使用方 A 的「管理后台与审计 · 组织管理页面」、C 的「管理后台与审计 · 后台框架与公共组件」（后台登录与角色）。

- 依据：技术设计「安全设计 · 权限」「数据模型」（users、departments、user\_departments、user\_roles、visibility\_rules、devices、settings）「服务端模块」（admin、org、auth）「消息同步 · 保留期清理」「回收与容量」，需求「账号来源」「组织架构」「通讯录可见性规则」「角色与权限」「管理后台规则」「数据保留」，原型 AdminUsers、AdminVisibility、AdminDevices、AdminSystem、Register。
- Go 协议结构见 `server/internal/protocol/admin.go`；「管理后台与审计 · 管理后台接口」开工时按本文做接口桩，再把状态改为「接口桩」。
- 文中标「待确认」的规则是本草案的提议，确认前按最保守的方式实现。
- 相关接口：
  - 后台登录和当前用户的管理角色用 `GET /api/v1/auth/me`（[auth.md](auth.md#get-apiv1authme)），本文不另设；
  - 运行概览、告警、后台任务、保留期清理任务、集群与备份见 [monitor.md](monitor.md)；
  - 审计检索、操作日志和 action 命名见 [audit.md](audit.md)；
  - 空间容量见 [spaces.md](spaces.md)，应用与机器人见 [apps.md](apps.md)，统一认证见 [../sso.md](../sso.md)，AI 设置见 [ai.md](ai.md)；
  - 通讯录（用户看到的人员和部门、可见性的计算）见 [org.md](org.md)；
  - 账号停用时的群主转让见 [convs.md](convs.md#账号停用时的群主转让)。

## 接口一览

| 方法与路径 | 用途 | 谁能调 | 操作日志 |
| --- | --- | --- | --- |
| `GET /api/v1/admin/users` | 人员列表（筛选、分页） | 系统管理员；部门管理员（管理范围内） | 写（第一页），`admin.user.query` |
| `GET /api/v1/admin/users/{user_id}` | 人员详情 | 同上 | 写，`admin.user.view` |
| `POST /api/v1/admin/users` | 新建人员 | 系统管理员 | 写，`admin.user.create` |
| `PATCH /api/v1/admin/users/{user_id}` | 修改资料和所属部门 | 系统管理员；部门管理员（限定字段） | 写，`admin.user.update` |
| `POST /api/v1/admin/users/{user_id}/disable` | 禁用账号（离职） | 系统管理员 | 写，`admin.user.disable` |
| `POST /api/v1/admin/users/{user_id}/enable` | 恢复账号 | 系统管理员 | 写，`admin.user.enable` |
| `POST /api/v1/admin/users/{user_id}/reset-password` | 重置密码 | 系统管理员 | 写，`admin.user.reset_password` |
| `POST /api/v1/admin/users/{user_id}/unlock` | 解除锁定 | 系统管理员 | 写，`admin.user.unlock` |
| `POST /api/v1/admin/users/batch` | 批量禁用、重置密码、调整部门 | 系统管理员 | 每人写一条，同单个操作 |
| `POST /api/v1/admin/users/export` | 导出人员 Excel | 系统管理员；部门管理员（管理范围内） | 写，`admin.user.export` |
| `GET /api/v1/admin/locked-users` | 当前锁定的账号 | 系统管理员 | 写，`admin.locked_user.query` |
| `GET /api/v1/admin/user-search` | 按姓名、拼音、工号、部门检索人员（后台和审计的人员选择框） | 系统管理员；部门管理员（管理范围内）；审计员 | 不写 |
| `GET /api/v1/admin/roles` | 全部管理角色 | 系统管理员 | 不写 |
| `PUT /api/v1/admin/users/{user_id}/roles` | 设置某人的管理角色 | 系统管理员 | 写，`admin.role.update` |
| `GET /api/v1/admin/depts` | 部门树 | 系统管理员；部门管理员；审计员 | 不写 |
| `POST /api/v1/admin/depts` | 新建部门 | 系统管理员 | 写，`admin.dept.create` |
| `PATCH /api/v1/admin/depts/{dept_id}` | 改名、编号、上级部门、部门领导 | 系统管理员 | 写，`admin.dept.update` |
| `POST /api/v1/admin/depts/sort` | 同级部门排序 | 系统管理员 | 写，`admin.dept.sort` |
| `DELETE /api/v1/admin/depts/{dept_id}` | 删除空部门 | 系统管理员 | 写，`admin.dept.delete` |
| `PUT /api/v1/admin/depts/{dept_id}/admins` | 设置部门管理员 | 系统管理员 | 写，`admin.dept.set_admins` |
| `GET /api/v1/admin/import/template` | 下载导入模板 | 系统管理员 | 不写 |
| `POST /api/v1/admin/import` | 上传 Excel，逐行校验 | 系统管理员 | 写，`admin.import.upload` |
| `GET /api/v1/admin/import/{import_id}` | 校验报告和导入结果 | 系统管理员 | 不写 |
| `GET /api/v1/admin/import/{import_id}/issues` | 下载问题清单 | 系统管理员 | 不写 |
| `POST /api/v1/admin/import/{import_id}/confirm` | 确认写入 | 系统管理员 | 写，`admin.import.confirm` |
| `GET /api/v1/admin/import/{import_id}/passwords` | 下载新账号的初始密码（一次） | 系统管理员 | 写，`admin.import.passwords_download` |
| `GET /api/v1/admin/registrations` | 注册申请列表 | 系统管理员 | 写（第一页），`admin.registration.query` |
| `POST /api/v1/admin/registrations/{reg_id}/approve` | 通过 | 系统管理员 | 写，`admin.registration.approve` |
| `POST /api/v1/admin/registrations/{reg_id}/reject` | 退回，可写原因 | 系统管理员 | 写，`admin.registration.reject` |
| `GET /api/v1/admin/visibility/rules` | 可见性规则列表 | 系统管理员 | 不写 |
| `POST /api/v1/admin/visibility/rules` | 新建规则 | 系统管理员 | 写，`admin.visibility_rule.create` |
| `PATCH /api/v1/admin/visibility/rules/{rule_id}` | 修改、启用、停用规则 | 系统管理员 | 写，`admin.visibility_rule.update` |
| `DELETE /api/v1/admin/visibility/rules/{rule_id}` | 删除规则 | 系统管理员 | 写，`admin.visibility_rule.delete` |
| `GET /api/v1/admin/visibility/preview` | 预览某人能看到谁 | 系统管理员 | 不写 |
| `GET /api/v1/admin/visibility/fields` | 资料字段的可见范围 | 系统管理员 | 不写 |
| `PUT /api/v1/admin/visibility/fields` | 设置资料字段的可见范围 | 系统管理员 | 写，`admin.field_visibility.update` |
| `GET /api/v1/admin/devices` | 在线终端和已登录终端 | 系统管理员 | 写（第一页），`admin.device.query` |
| `POST /api/v1/admin/devices/{device_id}/kick` | 强制下线（移除该终端的登录） | 系统管理员 | 写，`admin.device.kick` |
| `POST /api/v1/admin/devices/{device_id}/wipe` | 远程擦除本地数据 | 系统管理员 | 写，`admin.device.wipe` |
| `GET /api/v1/admin/settings/login` | 登录限制与密码策略 | 系统管理员 | 不写 |
| `PUT /api/v1/admin/settings/login` | 修改登录限制与密码策略 | 系统管理员 | 写，`admin.settings.update` |
| `GET /api/v1/admin/settings/messages` | 消息与文件设置 | 系统管理员 | 不写 |
| `PUT /api/v1/admin/settings/messages` | 修改消息与文件设置 | 系统管理员 | 写，`admin.settings.update` |
| `GET /api/v1/admin/retention/preview` | 按拟设的保留期限，预估下一次清理的数量 | 系统管理员 | 不写 |

本文共 44 个接口；另定义 1 个 event.push 类型 `device_wipe`（见「device\_wipe」）。

## 通用规则

### 角色与管理范围

| 角色 | 本文里能做的事 |
| --- | --- |
| 系统管理员（`sysadmin`） | 本文全部接口 |
| 部门管理员（`dept_admin`） | 查看、导出、检索管理范围内的人员；修改他们的资料（姓名、手机号、邮箱、入职日期）和他们在所管部门里的职务、排序；查看部门树 |
| 审计员（`auditor`） | 只读：部门树、人员检索（审计时选人用）；其余接口返回 `forbidden` |
| 普通用户 | 全部返回 `forbidden` |

- **管理范围**：被任命的部门本身，不含下级部门（最保守，待确认）；一人管多个部门时取并集。部门管理员调用时，所有列表只返回管理范围内的人；访问范围外的人返回 `not_found`，不暴露是否存在。
- [spaces.md](spaces.md)、[notices.md](notices.md) 里“部门管理员的管理范围”都按本条。
- 角色从 `user_roles` 实时读取，每个请求在服务端逐一校验，不依赖前端隐藏菜单（技术设计「权限」）。
- 被禁用的账号不能调任何接口（令牌已吊销）。

### 系统管理员不能读消息内容

需求「角色与权限」：系统管理员不能查看聊天内容和审计记录。

- 本文和 [monitor.md](monitor.md) 的接口都不返回消息正文、文件内容和文件名。
- `/api/v1/audit/*` 对系统管理员一律返回 403 `forbidden`（[audit.md](audit.md)）；系统管理员和审计员互斥（见「管理角色」），所以不会有人同时有这两种权限。
- 读消息和文件的普通接口（[convs.md](convs.md)、[search.md](search.md)、[files.md](files.md)）只按会话成员和空间权限校验，管理角色不带来任何额外权限。
- 「管理后台与审计 · 管理后台接口」的验收用例：用系统管理员的令牌调用上述接口读自己不在的会话，全部被拒绝。

### 分页

- 人员列表、注册申请列表、终端列表用页码分页：查询参数 `page`（从 1 开始）、`page_size`（默认 20，最大 100），响应带 `total`。原型 AdminUsers 显示“共 23 人”和页码，游标分页做不到跳页。这是 [README.md](../README.md) 游标分页约定的例外（待确认）。
- 其余列表数据量小，一次全部返回。

### 操作日志

- 每个写接口成功后写一条操作日志；失败的不写（权限不足的写，见 [audit.md](audit.md#哪些操作写日志)）。动作名见「接口一览」的最后一列，命名规则和 `detail` 字段见 [audit.md](audit.md#action-命名)。
- 返回人员个人信息的列表和详情也写一条“查看”日志：列表只在第一页（`page` 为 1 或不传）时写，翻页不重复写。
- 日志不记密码、初始密码和令牌；资料修改只记改了哪些字段和新旧值（手机号、邮箱记新旧值，待确认）。
- 「管理后台与审计 · 审计与操作日志」合并前，先写服务日志。

### 时间和格式

- 日期（入职日期）用 `YYYY-MM-DD` 字符串，其余时间用 RFC 3339 UTC。
- 手机号 11 位数字；工号 1–32 个字符，只含字母、数字、`-` 和 `_`，不区分大小写比较（待确认）。

## 人员

### 人员对象

`GET /api/v1/admin/users/{user_id}` 和列表里的一项：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 用户 ID |
| `display_name` | string | 姓名 |
| `username` | string | 登录账号：普通账号等于工号；系统内置管理员为 `admin` |
| `employee_no` | string | 工号；系统内置管理员为空字符串 |
| `phone` | string | 手机号；系统内置管理员可为空 |
| `email` | string | 邮箱，没有时缺省 |
| `joined_on` | string | 入职日期 `YYYY-MM-DD`，没有时缺省 |
| `depts` | object[] | 所属部门，主部门在最前；每项 `{dept_id, title, primary, sort}`，同 [org.md](org.md) 的所属关系。部门名称从 `GET /admin/depts` 取 |
| `roles` | object[] | 管理角色，同 `GET /api/v1/auth/me` 的 `roles`；普通用户为 `[]` |
| `state` | string | `active`（正常）、`not_activated`（待激活：新建或导入后还没登录过）、`locked`（连续输错密码，锁定中）、`disabled`（已禁用） |
| `disabled_reason` | string | 禁用原因，如“离职”；只在 `disabled` 时可能出现 |
| `disabled_at` | string | 禁用时间，只在 `disabled` 时出现 |
| `locked_until` | string | 自动解锁时间，只在 `locked` 时出现 |
| `source` | string | 账号来源：`builtin`（系统内置）、`manual`（后台新建）、`import`（Excel 导入）、`register`（自助注册） |
| `builtin` | boolean | 为 true 表示系统内置管理员：不能禁用，工号、部门和系统管理员角色不能改（原型 AdminUsers） |
| `last_login_at` | string \| null | 最近一次登录成功的时间，从未登录为 null |
| `created_at` | string | 账号创建时间 |

- `state` 的优先级：已禁用 > 锁定中 > 待激活 > 正常。
- “待激活”只表示还没登录过；账号可以直接用初始密码登录，不需要激活步骤（原型写“发送激活短信”，本系统不调用公网短信服务，见待确认）。

```json
{
  "id": 17, "display_name": "张伟", "username": "IT0012", "employee_no": "IT0012",
  "phone": "13700008812", "email": "zhangwei@corp.local", "joined_on": "2016-09-01",
  "depts": [{"dept_id": 31, "title": "网络工程师", "primary": true, "sort": 3}],
  "roles": [], "state": "active", "source": "import", "builtin": false,
  "last_login_at": "2027-01-11T01:40:00.000Z", "created_at": "2026-12-20T02:00:00.000Z"
}
```

### GET /api/v1/admin/users

人员列表。

查询参数：

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `dept_id` | number | 按部门筛选，默认连同下级部门（原型“信息技术部 23 人 · 含下级部门”） |
| `direct_only` | boolean | 为 true 时只列直属该部门的人 |
| `state` | string | `active`、`not_activated`、`locked`、`disabled` |
| `source` | string | `builtin`、`manual`、`import`、`register` |
| `role` | string | `sysadmin`、`auditor`、`dept_admin` |
| `joined_from`、`joined_to` | string | 入职日期范围，`YYYY-MM-DD`，含两端 |
| `q` | string | 在姓名、工号、手机号里查找的片段（MySQL 查询，不经 Elasticsearch） |
| `page`、`page_size` | number | 见「分页」 |

响应 200：`{items: 人员对象[], total}`。按主部门的排序、再按工号排列；部门管理员只看到管理范围内的人。

错误：`invalid_request`（400，参数不合法，`details.fields`）、`forbidden`（403）。

### GET /api/v1/admin/users/{user_id}

人员详情。响应 200：人员对象。错误：`not_found`（404，不存在或不在部门管理员的管理范围内）。

### POST /api/v1/admin/users

新建人员。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `display_name` | string | 是 | 姓名，最多 32 字 |
| `employee_no` | string | 是 | 工号，也是登录账号 |
| `phone` | string | 是 | 手机号 |
| `email` | string | 否 | 邮箱 |
| `joined_on` | string | 否 | 入职日期 |
| `depts` | object[] | 是 | 所属部门 `{dept_id, title, primary, sort}`：至少一个，有且只有一个 `primary`；主部门的 `title` 必填（原型“职务 *”）；`sort` 不填时排在该部门最后 |

响应 201：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user` | object | 新建的人员对象，`state` 为 `not_activated`，`source` 为 `manual` |
| `initial_password` | string | 服务端随机生成的初始密码（12 位，满足当前密码策略），只在本响应里出现一次；服务端只存哈希 |

- 管理员把初始密码当面或经内部渠道交给本人；密码策略的 `force_change_after_reset` 为 true（默认）时，首次登录必须先改密码（[auth.md](auth.md)）。
- 新人员按可见性规则出现在通讯录里，服务端推送 `org_changed`（[org.md](org.md)）。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 字段缺失、超长、格式不对，部门不存在，主部门不是正好一个 | `fields` |
| `username_taken` | 409 | 工号已有账号或已有待审核的注册申请（同 [auth.md](auth.md) 的错误码） | — |
| `conflict` | 409 | 手机号与已有人员相同 | `field`：`phone`；`user_id`：已有人员 |

```json
{"display_name": "唐亮", "employee_no": "IT0041", "phone": "15100009024", "joined_on": "2026-12-14",
 "depts": [{"dept_id": 32, "title": "机房值班员", "primary": true}]}
```

### PATCH /api/v1/admin/users/{user_id}

修改资料和所属部门，只改出现的字段。

| 字段 | 类型 | 谁能改 | 说明 |
| --- | --- | --- | --- |
| `display_name` | string | 系统管理员、部门管理员 | 姓名 |
| `employee_no` | string | 系统管理员 | 工号；改工号即改登录账号，已登录的终端不受影响，下次登录用新工号 |
| `phone` | string | 系统管理员、部门管理员 | 手机号 |
| `email` | string | 系统管理员、部门管理员 | 传空字符串表示清空 |
| `joined_on` | string | 系统管理员、部门管理员 | 传空字符串表示清空 |
| `depts` | object[] | 系统管理员整体替换；部门管理员只能改所管部门那一条的 `title`、`sort` | 规则同新建 |

响应 200：修改后的人员对象。

- 系统内置管理员的 `employee_no`、`depts` 不能改，返回 `builtin_account`。
- 部门管理员传了不能改的字段、或改了所管部门以外的条目，返回 `forbidden`，`details.fields` 列出这些字段。
- 姓名、部门、职务变化后推送 `org_changed`；部门变化可能使此人失去某些部门管理员角色（不再是该部门成员时自动撤销，日志里记明）。

错误：`invalid_request`（400）、`forbidden`（403）、`not_found`（404）、`builtin_account`（403）、`username_taken`（409）、`conflict`（409，手机号重复）。

### POST /api/v1/admin/users/{user_id}/disable

禁用账号。需求「组织架构」：人员离职时禁用账号，保留其历史消息供审计，其建立的群自动转交给群内其他管理员。

请求：`{"reason": "离职"}`，`reason` 可空，最多 32 字（原型显示“已禁用 · 离职”）。

在同一个事务里：

1. 标记账号禁用，记下原因和时间；
2. 吊销此人全部终端的访问令牌和刷新令牌；在线终端收到 `kicked`（`reason` 为 `account_disabled`），随后以 4003 断开（[../ws.md](../ws.md)）；
3. 吊销此人全部设备证书，吊销原因 `account_disabled`（[../offline.md](../offline.md)）；
4. 此人担任群主的群按 [convs.md](convs.md#账号停用时的群主转让) 转给其他人；
5. 撤销此人的全部管理角色（待确认），记在日志详情里；
6. 推送 `org_changed`：通讯录里此人显示为已停用（[org.md](org.md)）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user` | object | 禁用后的人员对象 |
| `transferred_groups` | number | 群主已转给别人的群数 |
| `untransferred_groups` | number | 群里没有其他可用成员、没有转让的群数 |

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `builtin_account` | 403 | 系统内置管理员不能禁用 |
| `self_operation` | 409 | 不能禁用自己 |
| `last_sysadmin` | 409 | 此人是最后一名账号正常的系统管理员 |
| `conflict` | 409 | 账号已经是禁用状态 |
| `not_found` | 404 | 人员不存在 |

- 不提供删除人员的接口：账号只禁用不删除，历史消息和日志里的姓名保持可查。
- 操作日志 `detail`：`reason`、`revoked_devices`（数量）、`transferred`（`[{conv_id, new_owner_id}]`）、`untransferred`（`[conv_id]`）、`revoked_roles`。

### POST /api/v1/admin/users/{user_id}/enable

恢复已禁用的账号。请求体为空。

- 状态回到 `active`（从未登录过的回到 `not_activated`）；密码不变，需要时再重置密码。
- 禁用时撤销的管理角色、转走的群主都不恢复。
- 推送 `org_changed`。

响应 200：人员对象。错误：`conflict`（409，账号不是禁用状态）、`not_found`（404）。

### POST /api/v1/admin/users/{user_id}/reset-password

重置密码。请求体为空。

- 服务端生成新的随机初始密码，只在响应里出现一次；同时清零失败计数、解除锁定。
- 吊销此人全部终端的令牌和设备证书，在线终端收到 `kicked`（`reason` 为 `admin`），随后以 4003 断开（待确认：也可以只改密码不下线）。
- 密码策略的 `force_change_after_reset` 为 true 时，下次登录必须先改密码。

响应 200：`{"initial_password": "…", "must_change_password": true}`。

错误：`builtin_account`（403，不能在这里重置内置管理员的密码，见待确认）、`conflict`（409，账号已禁用）、`not_found`（404）。

### POST /api/v1/admin/users/{user_id}/unlock

解除连续输错密码造成的锁定，并清零失败计数（[auth.md](auth.md#失败计数与锁定)）。请求体为空。响应 204。没有锁定时也返回 204，不写日志。

### POST /api/v1/admin/users/batch

批量操作（原型 AdminUsers 选中多人后的“调整部门”“重置密码”“禁用账号”）。

请求：

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| `action` | string | 是 | `disable`、`reset_password`、`move_dept` |
| `user_ids` | number[] | 是 | 最多 200 个 |
| `reason` | string | 否 | 禁用原因，只用于 `disable` |
| `from_dept_id`、`to_dept_id` | number | `move_dept` 时必填 | 把各人在 `from_dept_id` 的所属关系换成 `to_dept_id`，职务、主部门标记和排序沿用原条目；本来不在 `from_dept_id` 的人跳过 |

响应 200：`{items: [{user_id, ok, err?, initial_password?}]}`，顺序同 `user_ids`。

- 逐人执行，每人一个事务，互不影响；失败的人 `ok` 为 false，`err` 是错误对象 `{code, msg}`，错误码同单个操作。
- `reset_password` 成功的人带 `initial_password`。页面应提示管理员立即保存，关闭后无法再看到。

错误（整个请求）：`invalid_request`（400，`action` 不对、超过 200 人、缺 `move_dept` 的部门）。

### POST /api/v1/admin/users/export

导出人员 Excel（原型“导出”“导出所选”）。请求字段同人员列表的筛选条件（JSON），另有 `user_ids`：不为空时只导出这些人。

- 响应 200：`Content-Type: application/vnd.openxmlformats-officedocument.spreadsheetml.sheet`，`Content-Disposition: attachment; filename="人员-20270111.xlsx"`。
- 列：姓名、工号、手机号、邮箱、入职日期、部门（主部门在前，多个用“、”分隔）、职务、账号来源、状态、最近登录。不含密码。
- 最多 5000 行，超过返回 `invalid_request`（`details.max_rows`）。
- 部门管理员只导出管理范围内的人。

### GET /api/v1/admin/locked-users

当前处于锁定状态的账号（原型 AdminDevices 的锁定账号列表）。

响应 200：`{items: [...]}`，按锁定时间从新到旧：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user` | object | `{id, display_name}` |
| `username` | string | 工号 |
| `source` | string | 账号来源 |
| `locked_at` | string | 锁定时间 |
| `locked_until` | string | 自动解锁时间 |
| `ip` | string | 最后一次输错密码的来源 IP |
| `failed_count` | number | 连续输错的次数 |

### GET /api/v1/admin/user-search

后台和审计控制台的人员选择框：按姓名、全拼、拼音首字母、工号、部门名检索（技术设计「全文搜索」的人员索引，见 [search.md](search.md)）。

| 参数 | 类型 | 说明 |
| --- | --- | --- |
| `q` | string | 必填，至少 1 个字符 |
| `limit` | number | 默认 20，最大 50 |

响应 200：`{items: [{user: {id, display_name}, username, depts: [{id, name}], state}]}`，按相关度排列。

- 已禁用的人也返回（审计时要查离职人员），`state` 标明。
- 不按通讯录可见性规则过滤；部门管理员只返回管理范围内的人。
- Elasticsearch 不可用时返回 503 `unavailable`；页面可改用人员列表的 `q`。

## 管理角色

### GET /api/v1/admin/roles

全部管理角色。响应 200：`{items: [{user: {id, display_name}, username, role, dept?}]}`，按 `sysadmin`、`auditor`、`dept_admin` 排列，`dept` 只在 `dept_admin` 时出现。

### PUT /api/v1/admin/users/{user_id}/roles

整体替换某人的管理角色。

请求：`{"roles": [{"role": "dept_admin", "dept_id": 3}]}`；空列表表示撤销全部管理角色。

| 规则 | 不满足时 |
| --- | --- |
| `role` 只能是 `sysadmin`、`auditor`、`dept_admin`；`dept_admin` 必须带 `dept_id` | `invalid_request` |
| 系统管理员和审计员互斥，审计员也不能兼部门管理员（需求“两员分离”，硬性禁止，待确认） | `role_conflict` |
| 部门管理员必须是所管部门的直属成员（待确认） | `invalid_request`，`details.fields` |
| 不能给已禁用的账号设角色 | `invalid_request` |
| 不能撤销自己的系统管理员 | `self_operation` |
| 系统内置管理员的 `sysadmin` 不能撤销 | `builtin_account` |
| 至少保留一名账号正常的系统管理员 | `last_sysadmin` |

响应 200：人员对象。

- 角色变化立即对后台接口生效；后台页面按 `GET /api/v1/auth/me` 刷新菜单（[auth.md](auth.md#get-apiv1authme)）。
- 部门管理员的变化同时影响部门空间的管理员（[spaces.md](spaces.md)）和公告发布范围（[notices.md](notices.md)）。

## 部门

### 部门对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 部门 ID |
| `parent_id` | number \| null | 上级部门；根部门（“本单位”）为 null |
| `name` | string | 名称 |
| `code` | string | 部门编号，如 `D-0102`，没有时缺省 |
| `sort` | number | 同级排序，小的在前 |
| `leaders` | object[] | 部门领导 `{id, display_name}`，第一个是部门负责人（原型“部门负责人 赵磊”）；同 [org.md](org.md) 的 `leader_ids` |
| `admins` | object[] | 部门管理员 `{id, display_name}` |
| `member_count` | number | 直属本部门、账号未禁用的人数 |
| `total_count` | number | 本部门及全部下级部门里账号未禁用的人数，一人多部门只算一次 |

### GET /api/v1/admin/depts

部门树，平铺返回，按 `parent_id`、`sort` 排列，客户端组成树。响应 200：`{items: 部门对象[]}`。

- 部门管理员只拿到所管部门和它们的各级上级（上级只给 `id`、`parent_id`、`name`、`sort`，计数为 0）。

### POST /api/v1/admin/depts

请求：`{parent_id, name, code?, leader_ids?}`。名称最多 32 字，同一上级下不能重名；编号填了不能与其他部门重复；部门领导必须是该部门的成员（新部门还没有成员，所以新建时只能为空，待确认）。

响应 201：部门对象，排在同级最后。

错误：`invalid_request`（400）、`not_found`（404，上级部门不存在）、`conflict`（409，`details.field` 为 `name` 或 `code`）。

### PATCH /api/v1/admin/depts/{dept_id}

只改出现的字段：`parent_id`（移动部门）、`name`、`code`（空字符串表示清空）、`leader_ids`（整体替换，空列表表示清空）。

- 根部门不能移动；不能移到自己或自己的下级下面（`invalid_request`）。
- 移动部门不改变成员；可见性规则按新位置重新计算。
- 推送 `org_changed`。

响应 200：部门对象。错误同新建。

### POST /api/v1/admin/depts/sort

请求：`{"parent_id": 1, "dept_ids": [5, 3, 8, 12]}`，必须恰好是该上级下的全部直属部门。响应 204。错误：`invalid_request`（列表不完整或有多余），`details.expected` 为当前全部直属部门 ID。

### DELETE /api/v1/admin/depts/{dept_id}

删除部门。需求没写删除有人的部门怎么办，本文只允许删除空部门（最保守）。

下列任何一项不为 0 时返回 409 `dept_not_empty`，`details` 给出各项数量（为 0 的不出现）：

| details 字段 | 含义 |
| --- | --- |
| `members` | 部门里的人数，含已禁用的账号（先把人调到别的部门） |
| `children` | 下级部门数 |
| `pending_registrations` | 申请加入本部门、还没审核的注册申请 |
| `visibility_rules` | 引用本部门的可见性规则 |
| `space_entries` | 部门空间里的目录项，含回收站 |

- 根部门不能删除（`invalid_request`）。
- 删除后：部门管理员角色随之撤销；空的部门空间一并删除；已发公告里的部门名称照旧显示。
- 部门行留删除标记，供通讯录增量同步（[org.md](org.md)）；推送 `org_changed`。

响应 204。

### PUT /api/v1/admin/depts/{dept_id}/admins

整体替换部门管理员（原型部门详情的“部门管理员 · 更换”）。请求：`{"user_ids": [2]}`；空列表表示不设。

- 必须是本部门的直属成员、账号正常；审计员不能任（`role_conflict`）。
- 与 `PUT /users/{user_id}/roles` 改的是同一份数据。

响应 200：部门对象。

## Excel 导入

流程（原型 AdminUsers“Excel 批量导入”）：下载模板 → 上传 → 逐行校验报告 → 确认写入 → 下载初始密码。

### GET /api/v1/admin/import/template

下载模板 `人员导入模板.xlsx`，两个工作表：

**「人员」**（必填）：

| 列 | 必填 | 说明 |
| --- | --- | --- |
| 姓名 | 是 | 最多 32 字 |
| 工号 | 是 | 即登录账号 |
| 手机号 | 是 | 11 位数字 |
| 部门 | 是 | 部门路径，下级用“/”，如“信息技术部/运维组”（不写“本单位”）；多个部门用“、”分隔，第一个为主部门（原型说明） |
| 职务 | 是 | 主部门的职务 |
| 邮箱 | 否 | |
| 入职日期 | 否 | Excel 日期或 `YYYY-MM-DD` |

**「部门」**（可选，需要同时新建部门时填）：

| 列 | 必填 | 说明 |
| --- | --- | --- |
| 部门路径 | 是 | 同上；上级部门必须已存在，或在本表更前面的行里 |
| 部门编号 | 否 | |

- 模板第一行是表头，第二行是示例（以“示例”开头的行不导入）。

### POST /api/v1/admin/import

上传并校验。`multipart/form-data`，字段 `file`：`.xlsx`，最大 10 MB，「人员」表最多 5000 行。

- 校验在请求里同步完成（500 行约 1 秒），不写入任何人员和部门。
- 已存在的部门（路径相同）直接使用；「部门」表里组织中没有的部门在确认时新建。
- 只新建人员，不更新已有人员（工号已存在的行是错误，待确认）。

响应 201：导入对象（下一节）。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `import_bad_file` | 400 | 不是 xlsx、缺少「人员」表或表头不对、超过 10 MB 或 5000 行 | `reason`：`not_xlsx`、`bad_header`、`too_large`、`too_many_rows` |
| `payload_too_large` | 413 | 请求体超过上限 | — |

### 导入对象

`GET /api/v1/admin/import/{import_id}` 的响应：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 导入 ID |
| `file_name`、`file_size` | string、number | 上传的文件 |
| `status` | string | `checked`（已校验，等待确认）、`importing`（写入中）、`done`、`failed`（已整体回滚）、`expired`（30 分钟没确认，已作废） |
| `dept_rows`、`new_depts` | number | 「部门」表行数、确认后会新建的部门数 |
| `user_rows` | number | 「人员」表的数据行数 |
| `ok_rows` | number | 可以导入的行数（原型“16 行可导入”） |
| `error_rows` | number | 有错误、不导入的行数（原型“1 行有错误，不导入”） |
| `confirm_rows` | number | 需确认、默认跳过的行数（原型“1 行需确认，默认跳过”） |
| `issues` | object[] | 全部问题，按工作表、行号排列，见下表 |
| `result` | object | 只在 `done` 时出现：`created_depts`、`created_users`、`skipped_rows`、`finished_at`、`passwords_available`、`passwords_expire_at` |
| `error` | string | 只在 `failed` 时出现 |
| `created_at` | string | 上传时间 |
| `expires_at` | string | 校验结果的过期时间（上传后 30 分钟） |

`issues[]`：

| 字段 | 说明 |
| --- | --- |
| `sheet` | `users`（人员）或 `depts`（部门） |
| `row` | Excel 行号，与 Excel 左侧显示的一致 |
| `name` | 这一行的姓名或部门路径 |
| `column` | 出问题的列名，如“工号” |
| `level` | `error`（不导入）或 `confirm`（需确认，默认跳过） |
| `code` | 问题类型，见下表 |
| `msg` | 中文说明，如“工号 IT0012 已存在（信息技术部 · 张伟）” |

| code | level | 含义 |
| --- | --- | --- |
| `required` | error | 必填列为空 |
| `invalid` | error | 格式不对：手机号、邮箱、日期、工号字符 |
| `too_long` | error | 超过长度上限 |
| `duplicate_in_file` | error | 文件里工号重复，或「部门」表里路径重复 |
| `employee_no_exists` | error | 工号已有账号或待审核的注册申请 |
| `dept_not_found` | confirm | 部门不在组织里，也不在「部门」表里（原型“部门‘后勤处’不存在，可先新建部门”） |
| `phone_exists` | confirm | 手机号与已有人员或文件里的其他行相同 |

- V1 的“需确认”行一律跳过，不提供逐行改为导入的选项（待确认）。修正后可以再导一次。

### GET /api/v1/admin/import/{import_id}/issues

下载问题清单 `导入问题清单.xlsx`：有问题的原始行，末尾加“问题”“处理”两列。没有问题时返回只有表头的文件。

### POST /api/v1/admin/import/{import_id}/confirm

确认写入。请求体为空。响应 202：导入对象，`status` 为 `importing`；页面每 2 秒查一次，直到 `done` 或 `failed`。

- 由 im-worker 在一个事务里写入：先建部门，再建人员（`source` 为 `import`，`state` 为 `not_activated`，各生成随机初始密码）；中途出错整体回滚，`status` 为 `failed`。
- 写入前按当时的数据重新校验；校验后被别人占用了工号的行跳过，计入 `result.skipped_rows`。
- 完成后推送一次 `org_changed`。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `import_expired` | 410 | 校验结果已过期（30 分钟）或已经确认过；需要重新上传 |
| `conflict` | 409 | 另一次导入正在写入，`details.import_id` |
| `invalid_request` | 400 | 没有可导入的行 |

### GET /api/v1/admin/import/{import_id}/passwords

下载本次新建账号的初始密码 `初始密码-<导入ID>.xlsx`（姓名、工号、主部门、初始密码）。

- 只能下载一次，且只在导入完成后 30 分钟内；之后服务端删除明文，返回 410 `passwords_unavailable`。
- 原型“导入后给新人员发送激活短信”不做（不调用公网服务）；改由管理员把密码交给本人，首次登录强制改密。

## 注册审核

自助注册见 [auth.md](auth.md#post-apiv1authregister)。只有系统管理员审核（待确认：部门管理员是否可审核申请到本部门的人）。

### 注册申请对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 申请 ID |
| `status` | string | `pending`、`approved`、`rejected`（同 [auth.md](auth.md)） |
| `name` | string | 姓名 |
| `username` | string | 工号，即申请的登录账号 |
| `dept` | object | 申请的部门 `{id, name}` |
| `title` | string | 职务，没填时缺省 |
| `phone` | string | 手机号，完整号码（列表页由前端打码显示，原型“139\*\*\*\*0021”） |
| `note` | string | 申请说明，没填时缺省 |
| `platform` | string | 提交申请的终端类型，原型“注册终端” |
| `ip` | string | 提交时的来源 IP |
| `submitted_at` | string | 提交时间；重新提交后为最近一次 |
| `reviewer` | object \| null | 审核人 `{id, display_name}` |
| `reviewed_at` | string \| null | 审核时间 |
| `reject_reason` | string | 退回原因，只在退回且填写了时出现 |
| `user_id` | number | 通过后开通的账号，只在 `approved` 时出现 |

### GET /api/v1/admin/registrations

| 参数 | 说明 |
| --- | --- |
| `status` | `pending`、`approved`、`rejected`；不传表示全部 |
| `days` | 已处理的只列最近几天，默认 30（原型“最近处理 近 30 天”）；待审核的不受限制 |
| `page`、`page_size` | 见「分页」 |

响应 200：`{items, total, pending_count}`。待审核的在前（按提交时间从早到晚），已处理的在后（按处理时间从新到旧）；`pending_count` 是全部待审核数，供页签上的数字。

### POST /api/v1/admin/registrations/{reg_id}/approve

通过。请求体为空。

- 开通账号：工号、姓名、手机号、部门、职务取自申请；密码用申请时设置的密码；`source` 为 `register`；不要求首次改密。通过后立即可登录（原型“通过后账号立即可登录”）。
- 推送 `org_changed`。

响应 200：注册申请对象（带 `user_id`）。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `registration_reviewed` | 409 | 申请已被处理过（别的管理员刚处理，或申请人刚改过、请刷新） |
| `username_taken` | 409 | 申请期间这个工号已经被后台新建或导入 |
| `not_found` | 404 | 申请不存在 |

### POST /api/v1/admin/registrations/{reg_id}/reject

退回。请求：`{"reason": "申请部门与人事部入职名单不一致，请联系人事部核实后重新提交。"}`，`reason` 可空（原型“拒绝原因（选填）”），最多 200 字。

- 申请人查询进度或登录时看到原因，可以修改后重新提交（[auth.md](auth.md#put-apiv1authregister)）。

响应 200：注册申请对象。错误：`registration_reviewed`（409）、`not_found`（404）。

## 通讯录可见性

默认全员互相可见；规则只描述例外（需求「通讯录可见性规则」）。规则的计算和对客户端的效果见 [org.md](org.md#可见性规则)，本节只管维护。

- 规则保存后，服务端重算可见性缓存并推送 `org_changed`，各终端 1 分钟内生效（原型“规则 1 分钟内在所有终端生效”）。
- 已在同一个群里的人不受影响；已有的单聊历史照常可看（[org.md](org.md)）。

### 规则对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | number | 规则 ID |
| `kind` | string | `dept_isolation`（部门隔离）或 `user_hidden`（人员隐藏） |
| `enabled` | boolean | 是否生效 |
| `depts` | object[] | `dept_isolation`：互相隔离的两个部门 `{id, name}`，各含下级部门；双方互相看不到、不能发起单聊 |
| `hidden_users` | object[] | `user_hidden`：被隐藏的人 `{id, display_name}` |
| `visible_depts` | object[] | `user_hidden`：能看到他们的部门（含下级部门） |
| `visible_users` | object[] | `user_hidden`：另外能看到他们的人 |
| `updated_at` | string | 最后修改时间 |

- 被隐藏的人自己看别人不受影响。

### GET /api/v1/admin/visibility/rules

响应 200：`{items: 规则对象[]}`，按创建时间排列。

### POST /api/v1/admin/visibility/rules

请求：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 必填 |
| `enabled` | boolean | 默认 true |
| `dept_ids` | number[] | `dept_isolation` 必填：正好 2 个，不能是根部门，不能互为上下级 |
| `hidden_user_ids` | number[] | `user_hidden` 必填，最多 50 人 |
| `visible_dept_ids` | number[] | `user_hidden`：与 `visible_user_ids` 至少填一项 |
| `visible_user_ids` | number[] | 最多 200 人 |

响应 201：规则对象。错误：`invalid_request`（400）、`conflict`（409，已有同样两个部门的隔离规则）。

### PATCH /api/v1/admin/visibility/rules/{rule_id}

只改出现的字段：`enabled`、`dept_ids`、`hidden_user_ids`、`visible_dept_ids`、`visible_user_ids`（数组整体替换）；`kind` 不能改。响应 200：规则对象。

### DELETE /api/v1/admin/visibility/rules/{rule_id}

响应 204。

### GET /api/v1/admin/visibility/preview

按当前启用的规则，预览某人的通讯录（原型“规则预览：能看到 / 看不到 / 不能主动单聊 / 命中规则”）。

参数 `user_id`。响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `user` | object | 被预览的人 |
| `visible_count` | number | 他能看到的人数（不含本人和已禁用账号） |
| `hidden_users` | object[] | 他看不到的人 |
| `no_chat_users` | object[] | 他不能主动发起单聊的人 |
| `matched_rule_ids` | number[] | 对他生效的规则 |

### GET /api/v1/admin/visibility/fields

资料字段的可见范围（原型“手机号、分机、办公室：全员 / 仅本部门 / 不公开”）。

响应 200：

```json
{
  "items": [
    {"field": "phone", "scope": "same_dept"},
    {"field": "extension", "scope": "all"},
    {"field": "office", "scope": "all"}
  ],
  "overrides": [
    {"user_id": 12, "display_name": "赵磊", "field": "phone", "scope": "nobody"}
  ]
}
```

| 字段 | 说明 |
| --- | --- |
| `items[].field` | `phone`、`extension`、`office`（同 [org.md](org.md) 的 `restricted`） |
| `items[].scope` | `all`（全员，默认）、`same_dept`（仅本部门：与此人至少同属一个部门，不含上下级，同 [org.md](org.md)）、`nobody`（不公开，只有本人可见） |
| `overrides[]` | 对个别人单独设的范围，优先于 `items`（原型“单位领导的手机号对所有人不公开”）；`display_name` 只在响应里出现 |

### PUT /api/v1/admin/visibility/fields

请求同上一个接口的响应：`items` 必须列出全部 3 个字段；`overrides` 整体替换，最多 200 条。响应 200：保存后的设置。

## 终端管控

### 终端对象

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 设备 ID |
| `user` | object | `{id, display_name}` |
| `platform` | string | `windows`、`web`、`android`、`harmony` |
| `name` | string | 登录时上报的终端名称，没有时缺省 |
| `ip` | string | 最近一次登录或建连的来源 IP |
| `client_version` | string | 客户端版本 |
| `outdated` | boolean | 版本低于该端当前发布的版本（原型“旧版本”标记；发布清单见 [client.md](client.md)） |
| `online` | boolean | 现在是否有 WebSocket 连接 |
| `logged_in_at` | string | 本次登录时间 |
| `last_seen_at` | string \| null | 最近一次在线的时间 |
| `wipe` | string | 远程擦除进度：`pending`（已下达，终端还没连上）、`delivered`（已送达）；没下达过时缺省 |
| `current` | boolean | 是否是发起本次请求的终端（原型“当前登录的终端”） |

### GET /api/v1/admin/devices

| 参数 | 说明 |
| --- | --- |
| `platform` | `windows`、`web`、`android`、`harmony`（原型页签“全部 / Windows / 浏览器 / 安卓”） |
| `status` | `online`（默认，只列有连接的）或 `all`（登录状态有效的全部终端，含离线） |
| `user_id` | 只看某人的终端 |
| `q` | 在姓名、工号、终端名称、IP 里查找 |
| `page`、`page_size` | 见「分页」 |

响应 200：`{items, total, online_devices, online_users}`，按登录时间从新到旧；后两项是全部在线终端数和在线人数，不受筛选影响。

### POST /api/v1/admin/devices/{device_id}/kick

强制下线，即移除这个终端的登录。请求体为空。

- 吊销该终端的访问令牌、刷新令牌和设备证书（吊销原因 `device_removed`，[../offline.md](../offline.md)）；
- 在线时先推送 `kicked`（`reason` 为 `device_removed`），再以 4003 断开；
- 不删除终端本地数据（要删除用远程擦除）。终端要重新输密码登录。

响应 204（原型提示“已下线”）。错误：`self_operation`（409，不能下线自己正在用的这个终端）、`not_found`（404，设备不存在或登录已失效）。

### POST /api/v1/admin/devices/{device_id}/wipe

远程擦除：让终端删除本机的全部本地数据（本地加密库、库密钥、令牌、设备 ID、缓存的文件和图片），回到登录页。用于电脑或手机丢失、人员离职交还设备等。请求体为空。

1. 吊销该终端的令牌和设备证书（吊销原因 `device_wiped`），标记 `wipe_pending`；
2. 终端在线：推送 `device_wipe`（见下一节），再以 4003 断开，进度改为 `delivered`；
3. 终端离线：它下次建连（WebSocket `auth`）、刷新令牌或带这个设备 ID 登录时，服务端返回 403 `device_wiped`（`details.device_id`，[../ws.md](../ws.md)），进度改为 `delivered`；终端收到后执行同样的擦除。原型“离线终端在下次连接时执行”。

响应 202：`{"wipe": "pending"}` 或 `{"wipe": "delivered"}`（原型提示“清除指令已发送”）。

错误：

| code | HTTP | 含义 |
| --- | --- | --- |
| `wipe_not_supported` | 400 | 浏览器端不在本地保存数据，只能强制下线（原型“浏览器只能强制下线”） |
| `self_operation` | 409 | 不能擦除自己正在用的这个终端 |
| `not_found` | 404 | 设备不存在 |

- 服务端只能确认“已送达”，无法确认终端真的删干净了（待确认）。
- 已下达擦除的设备 ID 永久作废；终端擦除后重新登录会得到新的设备 ID。

### device\_wipe

`event.push` 的一种，服务端 → 客户端：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `kind` | string | 固定为 `"device_wipe"` |
| `device_id` | string | 要擦除的设备 ID；客户端核对是本机后执行 |
| `msg` | string | 展示给用户的提示 |

```json
{"t": "event.push", "d": {"kind": "device_wipe", "device_id": "dv_7Hk2xQ9m", "msg": "管理员已清除本机的聊天数据，请重新登录"}}
```

- 随后服务端以关闭码 4003 断开；客户端不重连，擦除完成后回到登录页并显示 `msg`。
- Go 结构：`AdminDeviceWipeEvent`，kind 常量 `EventDeviceWipe`。

## 登录限制与密码策略

### GET /api/v1/admin/settings/login

响应 200：`{settings, defaults}`，两者结构相同，`defaults` 供“恢复默认”：

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `ip_allowlist` | string[] | `[]` | 允许登录的 IP 段，CIDR 或单个地址，IPv4、IPv6 均可，最多 100 条；空表示不限制（原型“每行一个，留空不限制”） |
| `device_limits` | object[] | 各 1 | 每类终端的数量上限 `{class, max}`，`class` 为 `windows`、`web`、`mobile`（同 [auth.md](auth.md) 的终端类别），`max` 为 1–5 |
| `on_exceed` | string | `kick_oldest` | 超出上限时：`kick_oldest`（新登录生效，挤掉同类最早的）或 `reject`（拒绝新登录） |
| `password.min_length` | number | 8 | 最短长度，8–32 |
| `password.rules` | string[] | `["upper_lower", "digit", "not_username"]` | 除长度外启用的规则：`upper_lower`、`digit`、`char_classes`、`not_username`，含义同 [auth.md](auth.md#密码规则) |
| `password.min_char_classes` | number | — | 启用 `char_classes` 时要求的类数，2–4（原型“至少包含 3 类”） |
| `password.lock_threshold` | number | 5 | 连续输错几次锁定，3–10 |
| `password.lock_duration` | number | 900 | 锁定时长，秒，300–86400 |
| `password.force_change_after_reset` | boolean | true | 新建账号、重置密码后首次登录须先改密码 |

- 前三项和 `password.min_length`、`rules`、`min_char_classes` 正是 `GET /api/v1/auth/password-policy`、`GET /api/v1/auth/devices` 返回给客户端的内容，两边由同一份设置生成。
- 原型 AdminDevices 的“至少包含 N 类字符”对应 `rules` 含 `char_classes`；“含大小写字母、含数字”对应 `upper_lower`、`digit`。两种可以同时启用。

### PUT /api/v1/admin/settings/login

请求：完整的 `settings`（整体替换）。响应 200：`{settings, defaults}`。

- 立即生效：IP 段和终端数上限从下一次登录开始检查，已登录的终端不受影响（待确认）；密码规则从下一次设置密码开始检查，不强制已有密码修改（待确认）；锁定次数和时长从下一次输错开始。
- 统一认证的登录页和开放平台用同一套规则（[../sso.md](../sso.md)、[apps.md](apps.md)）。

错误：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 取值超出范围、CIDR 格式不对、`char_classes` 缺类数 | `fields` |
| `self_ip_excluded` | 409 | 保存后你当前的 IP 将不能再登录，防止把自己锁在外面 | `ip`：你当前的 IP |

## 消息与文件设置

### GET /api/v1/admin/settings/messages

响应 200：`{settings, defaults}`：

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `recall_window` | number | 120 | 发送者撤回自己消息的时限，秒，60–86400 且为 60 的整数倍（页面按分钟显示）；群主和群管理员撤回不受限（[../ws.md](../ws.md)） |
| `group_max_members` | number | 500 | 群成员上限；V1 固定 500，只读，保存时忽略（[convs.md](convs.md)） |
| `max_file_size` | number | 4294967296 | 单文件大小上限，字节，1 MB–4 GB，聊天和文件库共用 |
| `type_rule` | string | `blacklist` | 文件类型限制方式：`blacklist`（只禁止列出的）或 `whitelist`（只允许列出的），二选一 |
| `extensions` | string[] | `[]` | 名单里的扩展名，小写、不带点，最多 200 个；白名单时至少 1 个 |
| `dept_space_quota` | number | 214748364800 | 部门空间默认容量，字节（200 GB，[spaces.md](spaces.md)） |
| `group_space_quota` | number | 21474836480 | 群空间默认容量，字节（20 GB） |
| `trash_keep_days` | number | 30 | 文件库回收站保留天数，1–365 |
| `message_retention` | object | `{"enabled": false, "keep_years": 3}` | 消息保留期限：`enabled` 为 false 表示不清理；`keep_years` 为 1–30 |
| `file_retention` | object | `{"enabled": false, "keep_years": 5}` | 文件保留期限，按上传时间计算；含聊天文件和文件库文件（待确认） |
| `audit_log_keep_months` | number | 0 | 操作日志保留几个月：0 表示不清理；否则不少于 6（技术设计「操作日志防篡改」）。清理只由服务器上的 `imctl` 用单独的数据库账号执行（[monitor.md](monitor.md)） |

- 文件策略经 `GET /api/v1/files/policy` 给客户端（[files.md](files.md#get-apiv1filespolicy)）；撤回时限由服务端在撤回时检查（[../ws.md](../ws.md)）。
- 原型 AdminSystem 里的“客户端升级”归 [client.md](client.md)，不在本接口。

### PUT /api/v1/admin/settings/messages

请求：完整的 `settings`（整体替换，`group_max_members` 忽略）。响应 200：`{settings, defaults}`。

- 撤回时限、文件策略立即生效；空间默认容量只影响之后新建的空间；回收站天数在下一次每日清理时按新值计算。
- 保留期限：开启或缩短后，下一次 01:00 的清理任务就会删除早于截止时间的数据，删除后不能恢复，审计也查不到（需求「数据保留」）。页面在保存前用下面的预估接口显示影响，并二次确认。清理任务、执行记录和通知终端的 `retention` 推送见 [monitor.md](monitor.md#保留期清理)。

错误：`invalid_request`（400，`details.fields`）。

### GET /api/v1/admin/retention/preview

按拟设的期限预估下一次清理会删除多少。参数 `message_keep_years`、`file_keep_years`（至少给一个）。

响应 200：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `run_at` | string | 下一次清理时间（每天 01:00，服务器时区） |
| `messages_before` | string \| null | 消息截止时间，早于它的消息会被删除；没给消息年数时为 null |
| `message_count` | number | 会删除的消息条数 |
| `files_before` | string \| null | 文件截止时间 |
| `file_count` | number | 会删除的文件记录数 |
| `file_bytes` | number | 这些文件的总字节数（去重前；实际释放的空间可能更少） |

## 错误码

本文新增的错误码（Go 常量在 `admin.go`），通用错误码见 [README.md](../README.md)：

| code | HTTP | 含义 | details |
| --- | --- | --- | --- |
| `device_wiped` | 403 | 本终端已被远程擦除；WebSocket `auth`、刷新令牌、带该设备 ID 登录时返回 | `device_id` |
| `wipe_not_supported` | 400 | 浏览器端只能强制下线 | — |
| `self_operation` | 409 | 不能对自己做这个操作 | — |
| `builtin_account` | 403 | 系统内置管理员不能禁用、不能在后台重置密码，工号、部门和系统管理员角色不能改 | — |
| `last_sysadmin` | 409 | 至少要保留一名账号正常的系统管理员 | — |
| `role_conflict` | 409 | 审计员不能同时是系统管理员或部门管理员 | `role`：冲突的角色 |
| `dept_not_empty` | 409 | 部门里还有人、下级部门或被引用 | 见「DELETE /api/v1/admin/depts/{dept\_id}」 |
| `registration_reviewed` | 409 | 注册申请已被处理过 | — |
| `import_bad_file` | 400 | 导入文件不合格 | `reason` |
| `import_expired` | 410 | 校验结果已过期或已导入 | — |
| `passwords_unavailable` | 410 | 初始密码清单已下载过或已过期 | — |
| `self_ip_excluded` | 409 | 保存后你当前的 IP 将不能登录 | `ip` |

另用到 [auth.md](auth.md) 的 `username_taken`（409）。

## 操作日志的 detail

动作名见「接口一览」。各动作 `detail` 的主要字段（不记密码和令牌）：

| 动作 | target | detail |
| --- | --- | --- |
| `admin.user.query` | — | 筛选条件、`total` |
| `admin.user.view` | `user:<id>` | — |
| `admin.user.create` | `user:<id>` | `employee_no`、`display_name`、`depts` |
| `admin.user.update` | `user:<id>` | `changes`：`{字段: [旧值, 新值]}`；`revoked_roles` |
| `admin.user.disable` | `user:<id>` | `reason`、`revoked_devices`、`transferred`、`untransferred`、`revoked_roles` |
| `admin.user.enable`、`admin.user.reset_password`、`admin.user.unlock` | `user:<id>` | `revoked_devices`（重置密码时） |
| `admin.user.export` | — | 筛选条件或 `user_ids`、`count` |
| `admin.locked_user.query` | — | `total` |
| `admin.role.update` | `user:<id>` | `before`、`after` |
| `admin.dept.create`、`update`、`delete` | `dept:<id>` | `name`、`parent_id`、`changes` |
| `admin.dept.sort` | `dept:<parent_id>` | `dept_ids` |
| `admin.dept.set_admins` | `dept:<id>` | `before`、`after` |
| `admin.import.upload` | `import:<id>` | `file_name`、`user_rows`、`ok_rows`、`error_rows`、`confirm_rows` |
| `admin.import.confirm` | `import:<id>` | `created_depts`、`created_users`、`skipped_rows`（完成后补记一条结果，待确认） |
| `admin.import.passwords_download` | `import:<id>` | `count` |
| `admin.registration.query` | — | `status`、`total` |
| `admin.registration.approve`、`reject` | `registration:<id>` | `username`、`name`、`dept_id`、`reason`、`user_id` |
| `admin.visibility_rule.create`、`update`、`delete` | `visibility_rule:<id>` | 规则内容的前后值 |
| `admin.field_visibility.update` | — | `before`、`after` |
| `admin.device.query` | — | 筛选条件、`total` |
| `admin.device.kick`、`admin.device.wipe` | `device:<id>` | `user_id`、`platform`、`online` |
| `admin.settings.update` | `settings:login` 或 `settings:messages` | `changes`：`{字段: [旧值, 新值]}` |

## 频率限制

本文接口按用户计数，每人每分钟 120 次；导入上传每人每分钟 5 次；导出每人每分钟 5 次。超过返回 429 `rate_limited`（草案值，待确认）。

## 待确认

1. **页码分页**：人员、注册申请、终端列表按原型用页码和总数，是 [README.md](../README.md) 游标分页约定的例外。如坚持游标分页，页面改为“加载更多”，不显示总页数。
2. **激活短信**：原型 AdminUsers 写“创建后给手机号发送激活短信”“导入后发送激活短信”。短信要调公网服务，违反“无公网依赖”。本文改为服务端生成一次性初始密码（新建、重置密码时在响应里，导入时下载一次），首次登录强制改密。
3. **两员分离是否硬性禁止**：本文硬性禁止同一人同时是系统管理员和审计员，并且审计员也不能兼部门管理员（最保守）。
4. **部门管理员的管理范围**：本文只含被任命的部门本身，不含下级部门。原型“信息技术部 23 人 · 含下级部门”是系统管理员的视图；如果希望部门主任也管下属小组，改为含下级部门。[spaces.md](spaces.md)、[notices.md](notices.md) 引用本条。
5. **部门管理员能做什么**：需求只写“维护本部门人员信息”。本文允许改姓名、手机号、邮箱、入职日期和本部门的职务、排序；不能新建、禁用、重置密码、调整部门、审核注册。如需要放开，逐项确认。
6. **删除部门**：需求没写。本文只允许删除空部门（没有人、下级部门、待审核申请、可见性规则引用、空间文件）。
7. **禁用时撤销管理角色**：本文禁用账号时自动撤销其全部管理角色，恢复账号时不恢复。
8. **重置密码是否同时下线**：本文吊销此人全部终端的登录（含设备证书），更安全，但会打断正在用的人。
9. **内置管理员的密码**：本文不允许在后台重置内置管理员 `admin` 的密码（防止系统管理员之间互相夺权），只能由本人修改或在服务器上用 `imctl` 重置（需运维在「部署、运维与高可用 · imctl、离线包、备份恢复与升级」里提供 `imctl admin reset-password`）。
10. **手机号重复**：后台新建时拒绝，导入时列为“需确认”默认跳过。如果允许多人共用一个号码，两处都放开。
11. **导入只新建不更新**：工号已存在的行是错误，不会改已有人员的资料；“需确认”的行一律跳过，V1 不提供逐行改为导入。
12. **导入模板**：多个部门用“、”分隔、第一个为主部门、只填主部门的职务，按原型说明；部门路径用“/”。需求只说“Excel 模板”，列和格式是本文草拟。
13. **部门领导、部门管理员必须是部门成员**：本文要求是直属成员。新建部门时还没有成员，只能先建部门、调人进来，再设领导。
14. **账号来源和人员字段**：技术设计 users 表的 `source` 只有 `local`、`hr`，也没有手机号、邮箱、入职日期、禁用原因；departments 表没有部门编号和部门领导。本文按原型增加，需技术设计的数据模型补充。
15. **登录账号就是工号**：原型 AdminUsers 编辑框把“登录账号”和“工号”分开，注册审核列表里的登录账号是拼音（如 zhenghao）；注册页原型和 [auth.md](auth.md) 都是“工号就是登录账号”。本文按后者，编辑框只有工号。
16. **IP 段和密码规则的生效范围**：改了 IP 段，已登录的终端不会被踢；改了密码规则，已有密码不强制修改。如需更严格，可在保存时提供“立即让不符合的终端下线”“下次登录强制改密”两个选项。
17. **文件保留期的范围**：需求“文件保留 5 年”没说是否含文件库。本文按 [files.md](files.md) 含全部文件记录（聊天文件和文件库文件），按上传时间计算；如只想清理聊天文件，需改清理任务。
18. **操作日志保留期的默认值**：本文默认 0（不清理）；开启时不少于 6 个月。
19. **远程擦除的确认**：服务端只能确认指令已送达，不能确认终端真的删除了数据。如需回执，客户端擦除完成后要再调一个接口，但那时令牌已失效，需另设一次性回执码。
20. **资料修改日志记录新旧值**：手机号、邮箱等个人信息的新旧值写进操作日志，审计员可见；如认为不妥，改为只记字段名。
21. **频率限制的数值**：草案值。
