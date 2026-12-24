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

-- name: OpenGroups :many
-- 按 ID 查群的名称和还有没有人：解散后没有在群里的人。
SELECT c.id, c.name, c.dept_id, EXISTS (SELECT 1 FROM conversation_members m WHERE m.conv_id = c.id AND m.status = 'active') AS live
FROM conversations c WHERE c.type = 'group' AND c.id IN (sqlc.slice(ids));
