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
SELECT id, username, display_name, employee_no, phone, email, joined_on, office, status, failed_count, locked_until,
       locked_at, failed_ip, disabled_reason, disabled_at, source, last_login_at, created_at
FROM users
WHERE sqlc.arg(user_id) = 0 OR id = sqlc.arg(user_id)
ORDER BY username;

-- name: ListAllRoles :many
SELECT user_id, role, dept_id
FROM user_roles
ORDER BY role DESC, user_id, dept_id;

-- name: InsertAdminUser :execlastid
INSERT INTO users (username, employee_no, display_name, pinyin, password_hash, phone, email, joined_on, office, status, source,
                   must_change_password, org_seq, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?, ?, ?);

-- name: UpdateAdminUser :exec
UPDATE users
SET username = ?, employee_no = ?, display_name = ?, pinyin = ?, phone = ?, email = ?, joined_on = ?, office = ?, org_seq = ?, updated_at = ?
WHERE id = ?;

-- name: DeleteUserDepartments :exec
DELETE FROM user_departments WHERE user_id = ?;

-- name: InsertUserDepartment :exec
INSERT INTO user_departments (user_id, dept_id, title, is_primary, sort, org_seq)
VALUES (?, ?, ?, ?, ?, ?);

-- name: DeleteUserRole :exec
DELETE FROM user_roles WHERE user_id = ? AND role = ? AND dept_id = ?;

-- name: DeleteRejectedRegistration :exec
-- 工号的账号已由后台开通，已退回的申请作废：否则用它登录时一直提示申请被退回。
DELETE FROM registrations WHERE username = ? AND status = 'rejected';

-- name: DeleteOpenRegistration :execrows
-- 创建系统内置管理员时，还没通过的同名申请作废：这时还没有人能到后台去退回。
DELETE FROM registrations WHERE username = ? AND status <> 'approved';

-- name: SetUserDisabled :exec
UPDATE users
SET status = ?, disabled_reason = ?, disabled_at = ?, org_seq = ?, updated_at = ?
WHERE id = ?;

-- name: DeleteUserRoles :exec
DELETE FROM user_roles WHERE user_id = ?;

-- name: UnlockUser :exec
UPDATE users SET failed_count = 0, locked_until = NULL, locked_at = NULL, updated_at = ? WHERE id = ?;

-- name: InsertUserRole :exec
INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, ?, ?, ?);

-- name: ListDeptCodes :many
SELECT id, COALESCE(code, '') AS code FROM departments WHERE deleted_at IS NULL AND code IS NOT NULL;

-- name: InsertDepartment :execlastid
-- path 含自己的 ID，插入后再写。
INSERT INTO departments (parent_id, name, path, sort, source, code, org_seq, created_at, updated_at)
VALUES (?, ?, '', ?, ?, ?, ?, ?, ?);

-- name: SetDepartmentPath :exec
UPDATE departments SET path = ? WHERE id = ?;

-- name: UpdateDepartment :exec
UPDATE departments
SET parent_id = ?, name = ?, sort = ?, code = ?, leader_ids = ?, org_seq = ?, updated_at = ?
WHERE id = ?;

-- name: SetDepartmentSort :exec
UPDATE departments SET sort = ?, org_seq = ?, updated_at = ? WHERE id = ?;

-- name: DeleteDepartment :exec
-- 留着行，供通讯录增量同步。
UPDATE departments SET deleted_at = ?, org_seq = ?, updated_at = ? WHERE id = ?;

-- name: DeleteDeptRoles :exec
DELETE FROM user_roles WHERE role = 'dept_admin' AND dept_id = ?;

-- name: CountPendingRegistrations :one
SELECT COUNT(*) FROM registrations WHERE status = 'pending' AND dept_id = ?;

-- name: ListRegistrations :many
-- 后台的注册申请：待审核的全部，已处理的只列 since 之后的；id 不为 0 时只读这一条。
SELECT id, username, display_name, phone, dept_id, title, note, password_hash, status, platform, ip,
       submitted_at, reviewer_id, reviewed_at, reject_reason, user_id, version
FROM registrations
WHERE id = sqlc.arg(id) OR sqlc.arg(id) = 0 AND (status = 'pending' OR reviewed_at >= sqlc.arg(since));

-- name: ReviewRegistration :exec
UPDATE registrations
SET status = ?, reviewer_id = ?, reviewer_role = ?, reviewed_at = ?, reject_reason = ?, user_id = ?
WHERE id = ?;

-- name: InsertVisibilityRule :execlastid
INSERT INTO visibility_rules (kind, subject, scope, enabled, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: UpdateVisibilityRule :exec
UPDATE visibility_rules SET subject = ?, scope = ?, enabled = ?, updated_at = ? WHERE id = ?;

-- name: DeleteVisibilityRule :exec
DELETE FROM visibility_rules WHERE id = ?;

-- name: ListAdminDevices :many
-- 登录状态有效的终端，和下达过远程擦除的终端（不管现在有没有登录）；同一终端可能有几行，按登录时间从新到旧。
SELECT d.id, d.user_id, d.platform, d.name, d.client_version, d.ip, d.wipe_pending, d.wipe_delivered_at, d.last_seen_at, s.created_at AS logged_in_at
FROM sessions s
JOIN devices d ON d.id = s.device_id
WHERE s.revoked_at IS NULL AND s.expires_at > ? AND NOT d.wipe_pending
UNION ALL
SELECT d.id, d.user_id, d.platform, d.name, d.client_version, d.ip, d.wipe_pending, d.wipe_delivered_at, d.last_seen_at, s.created_at AS logged_in_at
FROM devices d
JOIN sessions s ON s.device_id = d.id
WHERE d.wipe_pending
ORDER BY logged_in_at DESC, id;

-- name: ListLoggedOutDevices :many
-- 登录已经失效、还没有送达过远程擦除的桌面端和手机端：退出登录不删本地库，那台机器上可能还有数据。
-- 已经下达、还没送达的也列：清除几台以后翻页，后面的不会往前挪、被跳过。
-- 每台一行，按最近在线从新到旧，从没连上过的按登录时间；logged_in_at 是最近一次登录。
SELECT d.id, d.user_id, d.platform, d.name, d.client_version, d.ip, d.wipe_pending, d.wipe_delivered_at, d.last_seen_at,
       CAST(MAX(s.created_at) AS DATETIME(3)) AS logged_in_at
FROM devices d
JOIN sessions s ON s.device_id = d.id
WHERE (NOT d.wipe_pending OR d.wipe_delivered_at IS NULL) AND d.platform <> 'web'
  AND NOT EXISTS (SELECT 1 FROM sessions v WHERE v.device_id = d.id AND v.revoked_at IS NULL AND v.expires_at > ?)
GROUP BY d.id
ORDER BY COALESCE(d.last_seen_at, MAX(s.created_at)) DESC, d.id;

-- name: SetDeviceWipe :exec
UPDATE devices SET wipe_pending = TRUE, wipe_delivered_at = NULL, updated_at = ? WHERE id = ?;

-- name: ListPendingUsernames :many
SELECT username FROM registrations WHERE status = 'pending';

-- name: InsertImport :execlastid
INSERT INTO user_imports (file_name, file_size, status, dept_rows, new_depts, user_rows, ok_rows, error_rows, confirm_rows, data, issues, created_by, created_at, expires_at)
VALUES (?, ?, 'checked', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetImport :one
SELECT id, file_name, file_size, status, dept_rows, new_depts, user_rows, ok_rows, error_rows, confirm_rows, issues,
       CAST(COALESCE(result, 'null') AS JSON) AS result, passwords IS NOT NULL AS has_passwords, passwords_expire_at, error, created_at, expires_at
FROM user_imports
WHERE id = ?;

-- name: GetImportData :one
SELECT data FROM user_imports WHERE id = ?;

-- name: GetRunningImport :one
SELECT id FROM user_imports WHERE status = 'importing' LIMIT 1;

-- name: StartImport :exec
UPDATE user_imports SET status = 'importing', confirmed_by = ?, confirmed_ip = ?, confirmed_at = ? WHERE id = ?;

-- name: LockImport :one
SELECT status, confirmed_by, confirmed_ip FROM user_imports WHERE id = ? FOR UPDATE;

-- name: FinishImport :exec
UPDATE user_imports SET status = 'done', result = ?, passwords = ?, passwords_expire_at = ? WHERE id = ?;

-- name: FailImport :exec
UPDATE user_imports SET status = 'failed', error = ? WHERE id = ? AND status = 'importing';

-- name: FailStuckImports :exec
UPDATE user_imports SET status = 'failed', error = ? WHERE status = 'importing' AND confirmed_at < ?;

-- name: ListFinishedImports :many
-- 写入完成（或失败）、还没有通知在线终端和写日志的导入。
SELECT id, file_name, status, CAST(COALESCE(result, 'null') AS JSON) AS result, error, confirmed_by, confirmed_ip
FROM user_imports
WHERE status IN ('done', 'failed') AND logged_at IS NULL
ORDER BY id;

-- name: SetImportLogged :exec
UPDATE user_imports SET logged_at = ? WHERE id = ?;

-- name: LockImportPasswords :one
SELECT file_name, passwords, passwords_expire_at FROM user_imports WHERE id = ? FOR UPDATE;

-- name: ClearImportPasswords :exec
UPDATE user_imports SET passwords = NULL WHERE id = ?;

-- name: ClearExpiredImportPasswords :exec
UPDATE user_imports SET passwords = NULL WHERE passwords IS NOT NULL AND passwords_expire_at <= ?;
