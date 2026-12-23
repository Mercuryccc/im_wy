-- 管理后台（internal/admin，docs/api/http/admin.md）。

-- name: CountMessagesBefore :one
-- 保留期预估：早于截止时间的消息条数，走 idx_messages_created。
SELECT COUNT(*) FROM messages WHERE created_at < ?;

-- name: CountChatFilesBefore :one
-- 保留期预估：早于截止时间上传的聊天文件记录数和总字节数（去重前）。
SELECT COUNT(*) AS files, CAST(COALESCE(SUM(b.size), 0) AS SIGNED) AS bytes
FROM files f JOIN blobs b ON b.id = f.blob_id
WHERE f.purpose IN ('chat', 'open') AND f.created_at < ?;

-- name: ListAdminUsers :many
-- 人员的后台字段；user_id 为 0 时列出全部人员（规模几百到几千，筛选和分页在内存里做）。
SELECT id, username, display_name, employee_no, phone, email, joined_on, status, failed_count, locked_until,
       disabled_reason, disabled_at, source, last_login_at, created_at
FROM users
WHERE sqlc.arg(user_id) = 0 OR id = sqlc.arg(user_id)
ORDER BY username;

-- name: ListAllRoles :many
SELECT user_id, role, dept_id
FROM user_roles
ORDER BY role DESC, user_id, dept_id;
