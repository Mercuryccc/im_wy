# 数据库迁移

用 golang-migrate 管理，文件名 `<6 位序号>_<英文短名>.up.sql`，例如 `000001_create_users.up.sql`。

- 只向前：不写 `.down.sql`，出错时再加一个新迁移修正。
- 每个文件只放一条 DDL（MySQL 的 DDL 不能随事务回滚）。
- 全部表 InnoDB、utf8mb4；UUID 存 `BINARY(16)`；时间用 `DATETIME(3)` 存 UTC；标为 JSON 的列只存不查。
- 大表加列优先用 `ALGORITHM=INSTANT`。
- 表结构以技术设计「数据模型」为准，改动要同步写进接口文档或技术设计。

## 序号冲突

两个分支同时加迁移时可能取到同一个序号。文件名不同，git 不会报冲突，golang-migrate 运行时却会因重复版本报错。

- 加迁移前先 rebase 最新的 main，取下一个未用的序号。
- 合并请求里发现序号被别人先合并了：后合并的一方改自己的文件名，不改已经合并的。
- `migrations_test.go` 在 CI 里检查：序号 6 位且不重复、文件名格式正确、没有 `.down.sql`。
- 分支保护里建议勾选“合并前分支必须是最新的”，这样两个都通过 CI 的分支不会在合并后才撞号。

服务端骨架不建业务表，第一批表在「账号、登录与终端」（users、user_roles、devices、sessions、registrations）。

## 运行

- 迁移文件编译进 im-server（`embed.go`）。`imserver migrate` 迁移到最新版本；`imserver serve` 启动时只检查版本，
  不是最新（或上次迁移中断留下 dirty）就拒绝启动，不自动迁移。两个命令都读 `IM_MYSQL_DSN`。
- 服务器上另设 `IM_MYSQL_ADMIN_DSN`（能建表、能授权、能读 `mysql` 库的账号，只给 `imserver migrate` 用）：用它迁移，迁移后把
  `IM_MYSQL_DSN` 的账号限制成只能读写数据，对操作日志 `audit_log` 只能查和写，单独给过表、列的多余权限也会收回（`internal/mysql/grants.go`）。
  新表的权限也是这时给的，所以每次升级都要用它运行一次。账号由运维先建好，不用授权；`IM_MYSQL_AUDIT_DSN` 要用另一个账号。
  改权限之前先检查这几个账号，配错时报错退出，一条权限也不改。
- 本机开发 `make dev` 会先迁移再启动。
- 测试用 `internal/mysql/mysqltest` 为每个测试建一个临时库并迁移；需要 `IM_TEST_MYSQL_DSN`（有建库权限的账号），
  没设时跳过，CI 里总会设置。
