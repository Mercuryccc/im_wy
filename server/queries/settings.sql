-- name: GetSetting :one
SELECT value
FROM settings
WHERE name = ?;

-- name: SettingUpdated :one
SELECT updated_at FROM settings WHERE name = ?;

-- name: SettingChange :one
-- 一组设置最近一次是谁、什么时候改的。
SELECT updated_by, updated_at FROM settings WHERE name = ?;

-- name: LockSetting :one
-- 在事务里读出并锁住一组设置，同时保存的两次修改因此依次进行，日志里的旧值才准。
SELECT value
FROM settings
WHERE name = ?
FOR UPDATE;

-- name: PutSetting :exec
INSERT INTO settings (name, value, updated_by, updated_at)
VALUES (?, ?, ?, ?)
ON DUPLICATE KEY UPDATE value = VALUES(value), updated_by = VALUES(updated_by), updated_at = VALUES(updated_at);
