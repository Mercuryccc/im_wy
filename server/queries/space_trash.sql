-- 文件库的回收站（server/internal/space）。直接删除的项 deleted_at 不为空，trash_id 是它自己；随它删除的下级 trash_id 也是它。

-- name: SpaceTrash :many
-- 从 (deleted_at, id) 之后取 n 条，按删除时间倒序。
SELECT * FROM space_entries
WHERE space_id = ? AND deleted_at <= sqlc.arg(cutoff) AND (deleted_at < sqlc.arg(cutoff) OR id < sqlc.arg(before_id))
ORDER BY deleted_at DESC, id DESC
LIMIT ?;

-- name: SpaceTrashDeepest :one
-- 随 trash_id 一起删除的目录里最深的层级；没有时为 0。
SELECT CAST(COALESCE(MAX(LENGTH(path) - LENGTH(REPLACE(path, '/', ''))), 0) AS SIGNED) AS level
FROM space_entries
WHERE trash_id = ? AND is_dir;

-- name: RestoreSpaceEntry :exec
UPDATE space_entries
SET parent_id = ?, path = ?, name = ?, name_key = ?, updated_by = ?, updated_at = ?,
    trash_id = NULL, deleted_at = NULL, deleted_by = NULL, original_path = NULL
WHERE id = ?;

-- name: RestoreSpaceSubtree :exec
-- 随 trash_id 一起删除的下级跟着恢复，path 去掉前 skip 个字符、换成 prefix。
UPDATE space_entries
SET path = CONCAT(CONVERT(sqlc.arg(prefix) USING ascii), SUBSTRING(path, sqlc.arg(skip) + 1)), trash_id = NULL
WHERE trash_id = ?;
