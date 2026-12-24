-- 群机器人（server/internal/open/robots.go）。

-- name: ListRobots :many
-- 没删除的机器人，按添加的先后。conv_id、id 为 0 时不限。
SELECT id, conv_id, name, description, format, sign_secret_enc IS NOT NULL AS sign_enabled, ip_allowlist, created_by, created_at, disabled_at, disabled_by_admin,
       last_pushed_at, pushed_day, pushed_count
FROM robots
WHERE deleted_at IS NULL AND (sqlc.arg(conv_id) = 0 OR conv_id = sqlc.arg(conv_id)) AND (sqlc.arg(id) = 0 OR id = sqlc.arg(id))
ORDER BY id;
