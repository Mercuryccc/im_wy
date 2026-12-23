-- 系统管理员管理空间：容量列表、调容量、删除整个空间（server/internal/space）。

-- name: AllSpaces :many
SELECT id, kind, owner_ref, quota_bytes, used_bytes, created_at FROM spaces ORDER BY id;

-- name: SetSpaceQuota :exec
UPDATE spaces SET quota_bytes = ? WHERE id = ?;

-- name: SpaceFileCount :one
-- 空间里全部文件的全部版本，含回收站里的。
SELECT COUNT(*) FROM space_entries e JOIN space_file_versions v ON v.entry_id = e.id WHERE e.space_id = ?;

-- name: SpaceFileEntries :many
SELECT id FROM space_entries WHERE space_id = ? AND is_dir = FALSE;

-- name: DeleteFilesOfSpace :exec
DELETE f FROM files f
JOIN space_file_versions v ON v.file_id = f.id
JOIN space_entries e ON e.id = v.entry_id
WHERE e.space_id = ?;

-- name: DeleteVersionsOfSpace :exec
DELETE v FROM space_file_versions v
JOIN space_entries e ON e.id = v.entry_id
WHERE e.space_id = ?;

-- name: DeleteEntriesOfSpace :exec
DELETE FROM space_entries WHERE space_id = ?;

-- name: DeleteACLOfSpace :exec
DELETE FROM space_acl WHERE space_id = ?;

-- name: DeleteSpace :exec
DELETE FROM spaces WHERE id = ?;

-- name: SpaceEntryCount :one
-- 空间里的目录项数，含回收站里的。
SELECT COUNT(*) FROM space_entries WHERE space_id = ?;
