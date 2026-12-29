-- name: GetUserByUsername :one
SELECT id, username, display_name, password_hash, status, failed_count, locked_until, must_change_password, source
FROM users
WHERE username = ?;

-- name: GetUserByID :one
SELECT id, username, display_name, password_hash, status, failed_count, locked_until, must_change_password
FROM users
WHERE id = ?;

-- name: LockUser :one
-- 在事务里锁住账号行：同一账号的登录、改密、失败计数因此串行。
SELECT id, username, display_name, password_hash, status, failed_count, locked_until, must_change_password
FROM users
WHERE id = ?
FOR UPDATE;

-- name: SetUserFailures :exec
UPDATE users
SET failed_count = ?, locked_until = ?, locked_at = ?, failed_ip = ?, updated_at = ?
WHERE id = ?;

-- name: SetUserLoggedIn :exec
UPDATE users
SET failed_count = 0, locked_until = NULL, locked_at = NULL, last_login_at = ?, updated_at = ?
WHERE id = ?;

-- name: SetUserPassword :exec
UPDATE users
SET password_hash = ?, must_change_password = ?, failed_count = 0, locked_until = NULL, locked_at = NULL, updated_at = ?
WHERE id = ?;

-- name: ListUserRoles :many
SELECT role, dept_id
FROM user_roles
WHERE user_id = ?
ORDER BY role, dept_id;

-- name: GetDevice :one
SELECT id, user_id, platform, name, client_version, ip, wipe_pending, wipe_delivered_at, last_seen_at
FROM devices
WHERE id = ?;

-- name: CreateDevice :exec
INSERT INTO devices (id, user_id, platform, name, ip, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: SetDeviceLogin :exec
UPDATE devices
SET name = ?, ip = ?, updated_at = ?
WHERE id = ?;

-- name: SetDeviceConnected :exec
-- 没有上报名称的，不改原来的。
UPDATE devices
SET client_version = ?, ip = ?, name = COALESCE(sqlc.narg(name), name), last_seen_at = ?, updated_at = ?
WHERE id = ?;

-- name: SetDeviceSeen :exec
UPDATE devices
SET last_seen_at = ?, updated_at = ?
WHERE id = ?;

-- name: SetWipeDelivered :exec
UPDATE devices
SET wipe_delivered_at = ?, updated_at = ?
WHERE id = ? AND wipe_pending AND wipe_delivered_at IS NULL;

-- name: CreateSession :exec
INSERT INTO sessions (id, device_id, user_id, refresh_hash, expires_at, access_hash, access_expires_at, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: LockSession :one
SELECT id, device_id, user_id, refresh_hash, expires_at, revoked_at
FROM sessions
WHERE id = ?
FOR UPDATE;

-- name: RotateSession :exec
UPDATE sessions
SET refresh_hash = ?, expires_at = ?, access_hash = ?, access_expires_at = ?, refreshed_at = ?
WHERE id = ?;

-- name: RevokeSession :exec
UPDATE sessions
SET revoked_at = ?, revoke_reason = ?
WHERE id = ? AND revoked_at IS NULL;

-- name: GetSessionByAccess :one
-- 按访问令牌的哈希找会话，带上账号和终端的状态，供每个需要登录的请求校验。
SELECT s.id, s.device_id, s.user_id, s.access_expires_at, s.expires_at, s.revoked_at,
       u.status AS user_status, u.must_change_password, d.platform, d.wipe_pending
FROM sessions s
JOIN users u ON u.id = s.user_id
JOIN devices d ON d.id = s.device_id
WHERE s.access_hash = ?;

-- name: ListActiveSessions :many
-- 本人登录状态有效（未吊销、刷新令牌未过期）的会话和它们的终端，按登录时间从早到晚。
SELECT s.id, s.device_id, s.created_at, d.platform, d.name, d.ip, d.client_version, d.last_seen_at
FROM sessions s
JOIN devices d ON d.id = s.device_id
WHERE s.user_id = ? AND s.revoked_at IS NULL AND s.expires_at > ?
ORDER BY s.created_at, s.id;

-- name: ListBuiltinRevokedDevices :many
-- 内置管理员在这个时间之后被吊销、现在没有有效登录的终端。
SELECT DISTINCT s.device_id
FROM users u
JOIN sessions s ON s.user_id = u.id
WHERE u.username = 'admin' AND u.source = 'builtin' AND s.revoked_at >= ? AND s.revoke_reason = ?
  AND NOT EXISTS (SELECT 1 FROM sessions n WHERE n.device_id = s.device_id AND n.revoked_at IS NULL AND n.expires_at > ?);

-- name: GetRegistrationByUsername :one
SELECT id, username, display_name, phone, dept_id, title, note, password_hash, status, platform,
       submitted_at, reviewer_id, reviewer_role, reviewed_at, reject_reason
FROM registrations
WHERE username = ?;

-- name: CreateRegistration :exec
INSERT INTO registrations (username, display_name, phone, dept_id, title, note, password_hash, status, platform, ip, submitted_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateRegistration :exec
-- 修改申请：内容整体替换，版本加 1；审核人、审核时间和退回原因按调用方给的值写（重新提交时清空）。
UPDATE registrations
SET username = ?, display_name = ?, phone = ?, dept_id = ?, title = ?, note = ?, password_hash = ?, status = ?,
    platform = ?, ip = ?, submitted_at = ?, reviewer_id = ?, reviewer_role = ?, reviewed_at = ?, reject_reason = ?,
    version = version + 1
WHERE id = ?;

-- name: LockRegistration :one
-- 锁住申请到事务结束，修改和审核不会同时进行。
SELECT status FROM registrations WHERE id = ? FOR UPDATE;
