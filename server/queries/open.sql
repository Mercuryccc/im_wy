-- 应用（server/internal/open）。

-- name: AppProfiles :many
-- 给普通用户看的应用信息，不含可见范围、白名单、地址等配置。
SELECT id, name, description, icon IS NOT NULL AS has_icon, icon_version, scopes, status FROM apps WHERE id IN (sqlc.slice(ids)) ORDER BY id;
