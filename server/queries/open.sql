-- 应用（server/internal/open）。

-- name: AppProfiles :many
-- 给普通用户看的应用信息，不含可见范围、白名单、地址等配置。
SELECT id, name, description, icon IS NOT NULL AS has_icon, icon_version, scopes, status FROM apps WHERE id IN (sqlc.slice(ids)) ORDER BY id;

-- name: ListApps :many
-- id 为 0 时是全部应用，否则只有这一个（MySQL 执行时按主键取）。图标只取有没有。
SELECT id, app_id, name, description, contact, icon IS NOT NULL AS has_icon, icon_version, scopes, visible_scope, group_ids, ip_allowlist, redirect_uris,
       logout_url, home_url, sso_protocol, oidc_public_client, status, secret_last4, old_secret_expires_at,
       created_by, created_at, updated_at, disabled_at, last_called_at
FROM apps WHERE sqlc.arg(id) = 0 OR id = sqlc.arg(id) ORDER BY created_at DESC, id DESC;

-- name: InsertApp :execlastid
INSERT INTO apps (app_id, name, description, contact, scopes, visible_scope, group_ids, ip_allowlist, redirect_uris, logout_url, home_url, sso_protocol,
                  oidc_public_client, status, secret_enc, secret_last4, created_by, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?, sqlc.arg(created_at), sqlc.arg(created_at));

-- name: LockApp :one
-- 改应用之前锁住这一行。
SELECT id FROM apps WHERE id = ? FOR UPDATE;

-- name: UpdateApp :exec
UPDATE apps SET name = ?, description = ?, contact = ?, scopes = ?, visible_scope = ?, group_ids = ?, ip_allowlist = ?, redirect_uris = ?, logout_url = ?,
                home_url = ?, sso_protocol = ?, oidc_public_client = ?, updated_at = ?
WHERE id = ?;

-- name: SetAppStatus :exec
UPDATE apps SET status = ?, disabled_at = ?, updated_at = ? WHERE id = ?;

-- name: RotateAppSecret :exec
-- 现在的凭证成为旧凭证，只留一个：更早的旧凭证随之失效。
UPDATE apps SET old_secret_enc = secret_enc, old_secret_expires_at = sqlc.arg(old_expires_at), secret_enc = sqlc.arg(secret_enc),
                secret_last4 = sqlc.arg(secret_last4), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id);

-- name: OpenGroups :many
-- 按 ID 查群的名称和还有没有人：解散后没有在群里的人。
SELECT c.id, c.name, c.owner_id, c.dept_id, EXISTS (SELECT 1 FROM conversation_members m WHERE m.conv_id = c.id AND m.status = 'active') AS live
FROM conversations c WHERE c.type = 'group' AND c.id IN (sqlc.slice(ids));

-- name: SetAppIcon :exec
-- icon 为空是删除；每次换上新的，版本号加 1。
UPDATE apps SET icon = sqlc.arg(icon), icon_version = icon_version + IF(sqlc.arg(added), 1, 0), updated_at = sqlc.arg(updated_at) WHERE id = sqlc.arg(id);

-- name: GetAppIcon :one
SELECT icon FROM apps WHERE id = ? AND icon IS NOT NULL;

-- name: GroupOptions :many
-- 按群名找没有解散的群，部门群的部门也要还在。
SELECT c.id, c.name, (SELECT COUNT(*) FROM conversation_members m WHERE m.conv_id = c.id AND m.status = 'active') AS members
FROM conversations c LEFT JOIN departments d ON d.id = c.dept_id
WHERE c.type = 'group' AND INSTR(c.name, sqlc.arg(q)) > 0 AND (c.dept_id IS NULL OR d.deleted_at IS NULL)
  AND EXISTS (SELECT 1 FROM conversation_members m WHERE m.conv_id = c.id AND m.status = 'active')
ORDER BY c.name, c.id LIMIT ?;

-- name: AppSecrets :one
SELECT id, secret_enc, old_secret_enc, old_secret_expires_at FROM apps WHERE app_id = ?;

-- name: AppOfToken :one
SELECT app_id FROM app_tokens WHERE token_hash = ? AND expires_at > ?;

-- name: ShortenAppTokens :exec
-- 换了新令牌，以前的最多再用到 expires_at。
UPDATE app_tokens SET expires_at = LEAST(expires_at, sqlc.arg(expires_at)) WHERE app_id = sqlc.arg(app_id);

-- name: InsertAppToken :exec
INSERT INTO app_tokens (token_hash, app_id, expires_at) VALUES (?, ?, ?);

-- name: DeleteAppTokens :exec
-- 删除应用在 before 之前过期的令牌；before 取最晚的到期时间就是全部。
DELETE FROM app_tokens WHERE app_id = ? AND expires_at <= sqlc.arg(before);

-- name: TouchApp :exec
UPDATE apps SET last_called_at = ? WHERE id = ?;

-- name: UsersByEmail :many
SELECT id, email FROM users WHERE email IN (sqlc.slice(emails));

-- name: ListOpenCalls :many
-- 调用记录：从新到旧读操作日志里的这些动作。result 为空时不限，success 之外的都算没成功。detail 是键按字典序排好的紧凑 JSON，
-- 值里的引号写成 \"，所以按 "result":"success" 找不会认错。（cursor_at、cursor_id）是上一页最后一条，首页传最大值。
SELECT l.id, l.at, l.actor_id, l.summary, l.detail, l.ip, COALESCE(a.name, '') AS app_name
FROM audit_log l
LEFT JOIN apps a ON a.id = l.actor_id
WHERE l.action IN (sqlc.slice(actions)) AND l.at >= sqlc.arg(from_at) AND l.at < sqlc.arg(to_at)
  AND (sqlc.arg(app_id) = 0 OR l.actor_id = sqlc.arg(app_id))
  AND (sqlc.arg(result) = '' OR (INSTR(l.detail, '"result":"success"') > 0) = (sqlc.arg(result) = 'success'))
  AND l.at <= sqlc.arg(cursor_at) AND (l.at < sqlc.arg(cursor_at) OR l.id < sqlc.arg(cursor_id))
ORDER BY l.at DESC, l.id DESC
LIMIT ?;

-- name: CountOpenCalls :one
-- 符合条件的调用记录有多少条，其中多少条没成功。
SELECT COUNT(*) AS total, COUNT(CASE WHEN INSTR(l.detail, '"result":"success"') = 0 THEN 1 END) AS failed
FROM audit_log l
WHERE l.action IN (sqlc.slice(actions)) AND l.at >= sqlc.arg(from_at) AND l.at < sqlc.arg(to_at)
  AND (sqlc.arg(app_id) = 0 OR l.actor_id = sqlc.arg(app_id))
  AND (sqlc.arg(result) = '' OR (INSTR(l.detail, '"result":"success"') > 0) = (sqlc.arg(result) = 'success'));

-- name: OpenCallAction :one
SELECT action FROM audit_log WHERE id = ? AND action IN (sqlc.slice(actions));
