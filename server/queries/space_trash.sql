-- 文件库的回收站（server/internal/space）。直接删除的项 deleted_at 不为空，trash_id 是它自己；随它删除的下级 trash_id 也是它。

-- name: SpaceTrash :many
-- 从 (deleted_at, id) 之后取 n 条，按删除时间倒序。
SELECT * FROM space_entries
WHERE space_id = ? AND deleted_at <= sqlc.arg(cutoff) AND (deleted_at < sqlc.arg(cutoff) OR id < sqlc.arg(before_id))
ORDER BY deleted_at DESC, id DESC
LIMIT ?;

-- name: SpaceTrashIDs :many
-- 回收站里在 cutoff 或之前删除的项，最多 n 个。
SELECT id FROM space_entries WHERE space_id = ? AND deleted_at <= sqlc.arg(cutoff) ORDER BY deleted_at LIMIT ?;

-- name: SpacesWithTrash :many
-- 有到期没清理的项的空间。
SELECT DISTINCT space_id FROM space_entries WHERE deleted_at <= sqlc.arg(cutoff);

-- name: SpaceTrashDeepest :one
-- 随 trash_id 一起删除的目录里最深的层级；没有时为 0。
SELECT CAST(COALESCE(MAX(LENGTH(path) - LENGTH(REPLACE(path, '/', ''))), 0) AS SIGNED) AS level
FROM space_entries
WHERE trash_id = ? AND is_dir;

-- name: RestoreSpaceEntry :exec
UPDATE space_entries
SET parent_id = ?, path = ?, name = ?, name_key = ?, updated_by = ?, updated_at = ?,
    trash_id = NULL, deleted_at = NULL, deleted_by = NULL, original_path = NULL, rev = rev + 1
WHERE id = ?;

-- name: RestoreSpaceSubtree :exec
-- 随 trash_id 一起删除的下级跟着恢复，path 去掉前 skip 个字符、换成 prefix。
UPDATE space_entries
SET path = CONCAT(CONVERT(sqlc.arg(prefix) USING ascii), SUBSTRING(path, sqlc.arg(skip) + 1)), trash_id = NULL, rev = rev + 1
WHERE trash_id = ?;

-- name: SpaceTrashSize :one
-- 回收站里这些项的全部文件、全部版本的大小。
SELECT CAST(COALESCE(SUM(v.size), 0) AS SIGNED) AS size, COUNT(*) AS files
FROM space_entries e
JOIN space_file_versions v ON v.entry_id = e.id
WHERE e.trash_id IN (sqlc.slice(trash_ids));

-- name: SpaceTrashFileEntries :many
-- 回收站里这些项的全部文件的目录项，彻底删除后从搜索索引里去掉。
SELECT id FROM space_entries WHERE trash_id IN (sqlc.slice(trash_ids)) AND is_dir = FALSE;

-- name: PurgeTrashFiles :exec
DELETE f FROM files f
JOIN space_file_versions v ON v.file_id = f.id
JOIN space_entries e ON e.id = v.entry_id
WHERE e.trash_id IN (sqlc.slice(trash_ids));

-- name: PurgeTrashVersions :exec
DELETE v FROM space_file_versions v
JOIN space_entries e ON e.id = v.entry_id
WHERE e.trash_id IN (sqlc.slice(trash_ids));

-- name: PurgeTrashEntries :exec
DELETE FROM space_entries WHERE trash_id IN (sqlc.slice(trash_ids));
