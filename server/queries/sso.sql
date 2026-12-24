-- 统一认证（server/internal/sso）。

-- name: SSOKeys :many
-- 还能验签的签名密钥，正在用的排第一。
SELECT kid, private_enc, created_at, expires_at FROM sso_keys WHERE expires_at IS NULL OR expires_at > ?
ORDER BY expires_at IS NULL DESC, created_at DESC, kid DESC;

-- name: InsertSSOKey :exec
INSERT INTO sso_keys (kid, private_enc, created_at) VALUES (?, ?, ?);

-- name: SSOSession :one
SELECT s.id, s.user_id, s.auth_at, s.expires_at, s.last_seen_at, s.apps, u.username, u.display_name, u.status
FROM sso_sessions s JOIN users u ON u.id = s.user_id
WHERE s.token_hash = ? AND s.revoked_at IS NULL;

-- name: LockSSOSession :one
-- 锁住没有结束的会话，再改它或结束它。
SELECT id FROM sso_sessions WHERE token_hash = ? AND revoked_at IS NULL FOR UPDATE;

-- name: LockUserSSOSessions :many
-- 一个账号还没到期的会话。
SELECT id, token_hash, device_id FROM sso_sessions WHERE user_id = ? AND revoked_at IS NULL AND expires_at > ? FOR UPDATE;

-- name: InsertSSOSession :exec
INSERT INTO sso_sessions (id, token_hash, user_id, via, device_id, created_at, auth_at, expires_at, last_seen_at, apps)
VALUES (sqlc.arg(id), sqlc.arg(token_hash), sqlc.arg(user_id), sqlc.arg(via), sqlc.narg(device_id), sqlc.arg(at), sqlc.arg(at), sqlc.arg(expires_at), sqlc.arg(at), '[]');

-- name: RenewSSOSession :exec
-- 同一个人再次登录时沿用；device_id 为空时不改记在哪个终端下。
UPDATE sso_sessions SET auth_at = ?, expires_at = ?, last_seen_at = ?, device_id = COALESCE(sqlc.narg(device_id), device_id) WHERE id = ?;

-- name: UseSSOSession :exec
UPDATE sso_sessions SET apps = ?, last_seen_at = ? WHERE id = ?;

-- name: RevokeSSOSession :exec
UPDATE sso_sessions SET revoked_at = ? WHERE id = ?;

-- name: SSOSessionEnded :one
SELECT NOT EXISTS (SELECT 1 FROM sso_sessions WHERE sso_sessions.id = ? AND sso_sessions.revoked_at IS NULL) AS ended;

-- name: SSOUser :one
SELECT username, display_name, employee_no, status FROM users WHERE id = ?;

-- name: LockDeviceSignedIn :one
-- 终端是不是还登录着这个账号。加共享锁：同时在让它下线时，等这边建好会话再去结束，不会漏掉。
SELECT id FROM sessions WHERE device_id = ? AND user_id = ? AND revoked_at IS NULL AND expires_at > ? LIMIT 1 FOR SHARE;

-- name: DeleteExpiredSSOSessions :execrows
DELETE FROM sso_sessions WHERE expires_at < ? LIMIT 5000;

-- name: SSOAppsWithLogoutURL :many
SELECT id FROM apps WHERE id IN (sqlc.slice(ids)) AND logout_url <> '' ORDER BY id;

-- name: SSONotice :one
-- 发一条退出通知要用的内容。会话的记录已经清理时 session_apps 是空数组。
SELECT u.username, u.display_name, a.app_id, a.name AS app_name, a.sso_protocol, a.logout_url, COALESCE(s.apps, JSON_ARRAY()) AS session_apps
FROM users u JOIN apps a ON a.id = sqlc.arg(app_id) LEFT JOIN sso_sessions s ON s.id = sqlc.arg(session_id)
WHERE u.id = sqlc.arg(user_id);

-- name: CountLogoutNotices :one
-- 一条退出通知（target 是 sso_notice:<任务 ID>）已经试过几次。
SELECT COUNT(*) FROM audit_log WHERE target = ? AND action = 'sso.logout_notify';

-- name: LockSSOKeys :many
-- 轮换前锁住全部签名密钥，两个人同时轮换时依次进行。
SELECT kid, expires_at FROM sso_keys ORDER BY kid FOR UPDATE;

-- name: DeleteOldSSOKeys :exec
DELETE FROM sso_keys WHERE expires_at IS NOT NULL;

-- name: ExpireSSOKey :exec
UPDATE sso_keys SET expires_at = ? WHERE expires_at IS NULL;

-- name: CountSSOLogins :many
-- 从 since 起每个应用（target 是 app:<ID>）的单点登录次数，和其中没成功的次数。
SELECT target, COUNT(*) AS total, COUNT(CASE WHEN INSTR(detail, '"result":"success"') = 0 THEN 1 END) AS rejected
FROM audit_log WHERE action = 'sso.login' AND at >= sqlc.arg(since) GROUP BY target;
