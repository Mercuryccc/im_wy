-- 文件库（server/internal/space）。

-- name: InsertSpaces :exec
-- 建空间；已经有了的不动（部门空间、个人空间并发建立时）。
INSERT IGNORE INTO spaces (kind, owner_ref, quota_bytes, created_at) VALUES (?, ?, ?, ?);

-- name: InsertGroupSpace :execlastid
INSERT INTO spaces (kind, owner_ref, quota_bytes, created_at) VALUES ('group', ?, ?, ?);

-- name: SpacesByOwner :many
SELECT id, kind, owner_ref, quota_bytes, used_bytes, created_at
FROM spaces
WHERE kind = ? AND owner_ref IN (sqlc.slice(refs));

-- name: GetSpace :one
SELECT id, kind, owner_ref, quota_bytes, used_bytes, created_at FROM spaces WHERE id = ?;

-- name: SpaceGroups :many
-- 群空间要用的群：名称、群主、人数，群主和 user_id 的成员状态（解散后都是 dissolved，解散时的群主保留只读）。
SELECT c.id, c.type, c.name, c.owner_id, c.dept_id, o.status AS owner_status, m.status AS my_status,
       (SELECT COUNT(*) FROM conversation_members n WHERE n.conv_id = c.id AND n.status IN ('active', 'dissolved')) AS members
FROM conversations c
LEFT JOIN conversation_members o ON o.conv_id = c.id AND o.user_id = c.owner_id
LEFT JOIN conversation_members m ON m.conv_id = c.id AND m.user_id = sqlc.arg(user_id)
WHERE c.id IN (sqlc.slice(ids));

-- name: GroupsOfUser :many
-- 本人在其中的群，和本人是成员时解散了的群。
SELECT m.conv_id
FROM conversation_members m
JOIN conversations c ON c.id = m.conv_id
WHERE m.user_id = ? AND m.status IN ('active', 'dissolved') AND c.type = 'group' AND c.dept_id IS NULL;

-- name: AdminDepts :many
-- 本人被任命为部门管理员的部门（管理范围还含它们的下级），先任命的在前。
SELECT dept_id FROM user_roles WHERE user_id = ? AND role = 'dept_admin' ORDER BY created_at, dept_id;

-- name: IsSysadmin :one
SELECT EXISTS (SELECT 1 FROM user_roles WHERE user_id = ? AND role = 'sysadmin') AS yes;

-- name: DeptAdmins :many
-- 这些部门的部门管理员。
SELECT DISTINCT user_id FROM user_roles WHERE role = 'dept_admin' AND dept_id IN (sqlc.slice(dept_ids));

-- name: ReadonlySpaces :many
-- 本人被设为只读的空间。
SELECT space_id FROM space_acl WHERE user_id = ? AND perm = 'readonly';

-- name: LockSpace :one
-- 锁住空间到事务结束：改空间内容、共享、成员权限和容量的操作都先拿它。
SELECT id, kind, owner_ref, quota_bytes, used_bytes, created_at FROM spaces WHERE id = ? FOR UPDATE;

-- name: SpaceReadonlyUsers :many
SELECT user_id FROM space_acl WHERE space_id = ? AND perm = 'readonly';

-- name: SetSpaceReadonly :exec
INSERT IGNORE INTO space_acl (space_id, user_id, perm, created_at) VALUES (?, ?, 'readonly', ?);

-- name: ClearSpaceReadonly :exec
DELETE FROM space_acl WHERE space_id = ? AND user_id = ?;

-- name: SpacesByID :many
SELECT id, kind, owner_ref, quota_bytes, used_bytes, created_at FROM spaces WHERE id IN (sqlc.slice(ids));
