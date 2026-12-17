# 数据库迁移

用 golang-migrate 管理，文件名 `<6 位序号>_<英文短名>.up.sql`，例如 `000001_create_users.up.sql`。

- 只向前：不写 `.down.sql`，出错时再加一个新迁移修正。
- 每个文件只放一条 DDL（MySQL 的 DDL 不能随事务回滚）。
- 全部表 InnoDB、utf8mb4；UUID 存 `BINARY(16)`；时间用 `DATETIME(3)` 存 UTC；标为 JSON 的列只存不查。
- 大表加列优先用 `ALGORITHM=INSTANT`。
- 表结构以技术设计「数据模型」为准，改动要同步写进接口文档或技术设计。

A-01 不建业务表，第一批表在 A-05（users、user_roles、devices、sessions）。
