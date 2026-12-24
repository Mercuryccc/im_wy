-- 群机器人（server/internal/open/robots.go）。

-- name: ListRobots :many
-- 没删除的机器人，按添加的先后。conv_id、id 为 0 时不限。
SELECT id, conv_id, name, description, format, sign_secret_enc IS NOT NULL AS sign_enabled, ip_allowlist, created_by, created_at, disabled_at, disabled_by_admin,
       last_pushed_at, pushed_day, pushed_count
FROM robots
WHERE deleted_at IS NULL AND (sqlc.arg(conv_id) = 0 OR conv_id = sqlc.arg(conv_id)) AND (sqlc.arg(id) = 0 OR id = sqlc.arg(id))
ORDER BY id;

-- name: InsertRobot :execlastid
INSERT INTO robots (conv_id, name, description, format, key_hash, ip_allowlist, created_by, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, sqlc.arg(created_at), sqlc.arg(created_at));

-- name: SetRobotSign :exec
-- 换签名密钥；关闭签名时为空。
UPDATE robots SET sign_secret_enc = ?, updated_at = ? WHERE id = ?;

-- name: UpdateRobot :exec
UPDATE robots SET name = ?, description = ?, format = ?, ip_allowlist = ?, updated_at = ? WHERE id = ?;

-- name: SetRobotKey :exec
UPDATE robots SET key_hash = ?, updated_at = ? WHERE id = ?;

-- name: SetRobotDisabled :exec
UPDATE robots SET disabled_at = ?, disabled_by_admin = ?, updated_at = ? WHERE id = ?;

-- name: DeleteRobot :exec
-- 地址和签名密钥不留，名称留着给历史消息显示。
UPDATE robots SET deleted_at = ?, key_hash = NULL, sign_secret_enc = NULL, updated_at = ? WHERE id = ?;

-- name: AdminRobots :many
-- 后台的列表：没删除、所在群没解散的，新添加的在前；列同 ListRobots。conv_id 为 0、status 为空时不限。
SELECT id, conv_id, name, description, format, sign_secret_enc IS NOT NULL AS sign_enabled, ip_allowlist, created_by, created_at, disabled_at, disabled_by_admin,
       last_pushed_at, pushed_day, pushed_count
FROM robots
WHERE deleted_at IS NULL AND id < sqlc.arg(before_id) AND (sqlc.arg(conv_id) = 0 OR robots.conv_id = sqlc.arg(conv_id))
  AND (sqlc.arg(status) = '' OR (sqlc.arg(status) = 'disabled') = (disabled_at IS NOT NULL))
  AND EXISTS (SELECT 1 FROM conversation_members m WHERE m.conv_id = robots.conv_id AND m.status = 'active')
ORDER BY id DESC
LIMIT ?;

-- name: RobotProfiles :many
-- 给普通用户看的机器人信息，含已删除的；只有 user_id 所在或曾经在的群里的。
SELECT r.id, r.conv_id, r.name, r.description, r.format, r.disabled_at, r.deleted_at
FROM robots r JOIN conversation_members m ON m.conv_id = r.conv_id AND m.user_id = sqlc.arg(user_id)
WHERE r.id IN (sqlc.slice(ids))
ORDER BY r.id;

-- name: RobotNames :many
-- 含已删除的，转发它以前发的消息时用。
SELECT id, name FROM robots WHERE id IN (sqlc.slice(ids));

-- name: RobotByKey :one
-- 按 Webhook 地址找机器人；删除后 key_hash 为空，找不到。
SELECT id, conv_id, name, format, sign_secret_enc, ip_allowlist, disabled_at FROM robots WHERE key_hash = ?;

-- name: TouchRobot :exec
-- 推送成功：记下时间和这一天的条数（SET 按顺序执行，先用旧的日期算条数）。
UPDATE robots SET pushed_count = IF(pushed_day <=> sqlc.arg(day), pushed_count + 1, 1), pushed_day = sqlc.arg(day), last_pushed_at = sqlc.arg(at) WHERE id = sqlc.arg(id);
