# SQL 语句

每个模块一个文件，例如 `auth.sql`、`im.sql`；sqlc 据此生成 `internal/db` 下的 Go 代码（`make gen`）。

- 直接写 SQL，按 sqlc 的注释格式命名：`-- name: GetUserByUsername :one`。
- 需要过滤的字段单独成列，不在 JSON 列里查。
- 生成的代码要提交，CI 检查是否与 SQL 一致。
