-- 文件库的目录项（server/internal/space）。

-- name: GetSpaceEntry :one
SELECT * FROM space_entries WHERE id = ? AND space_id = ?;

-- name: SpaceChildren :many
-- 目录的直接下级，不含回收站里的。
SELECT * FROM space_entries WHERE space_id = ? AND parent_id = ? AND trash_id IS NULL;

-- name: SpaceDirCounts :many
-- 各目录的直接下级数。目录本身在回收站里时，数的是和它一起删除的下级。
SELECT parent_id, is_dir, COUNT(*) AS n
FROM space_entries
WHERE space_id = ? AND parent_id IN (sqlc.slice(dirs)) AND (trash_id IS NULL OR trash_id = parent_id)
GROUP BY parent_id, is_dir;

-- name: LiveFileEntries :many
-- 这些目录项里的文件，不含回收站里的。
SELECT * FROM space_entries WHERE id IN (sqlc.slice(ids)) AND is_dir = FALSE AND trash_id IS NULL;

-- name: SpaceEntryNames :many
SELECT id, name FROM space_entries WHERE id IN (sqlc.slice(ids));

-- name: MyShares :many
-- 这些目录里共享给 user_id 的。
SELECT entry_id, perm FROM space_shares WHERE user_id = ? AND entry_id IN (sqlc.slice(entry_ids));

-- name: ShareCounts :many
SELECT entry_id, COUNT(*) AS n FROM space_shares WHERE entry_id IN (sqlc.slice(entry_ids)) GROUP BY entry_id;

-- name: SharesInSpace :many
SELECT entry_id, user_id FROM space_shares WHERE space_id = ?;

-- name: SpaceEntryPaths :many
-- 这些目录项的位置，不含回收站里的。
SELECT id, path FROM space_entries WHERE id IN (sqlc.slice(ids)) AND trash_id IS NULL;

-- name: SpaceEntryByName :one
SELECT * FROM space_entries WHERE space_id = ? AND parent_id = ? AND name_key = ?;

-- name: SpaceNameKeys :many
SELECT name_key FROM space_entries WHERE space_id = ? AND parent_id = ? AND name_key IS NOT NULL;

-- name: InsertSpaceEntry :execlastid
INSERT INTO space_entries (space_id, parent_id, path, is_dir, name, name_key, file_id, version, size, updated_by, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: TouchSpaceEntry :exec
UPDATE space_entries SET updated_by = ?, updated_at = ? WHERE id = ?;

-- name: RenameSpaceEntry :exec
UPDATE space_entries SET name = ?, name_key = ?, updated_by = ?, updated_at = ?, rev = rev + 1 WHERE id = ?;

-- name: MoveSpaceEntry :exec
UPDATE space_entries SET parent_id = ?, path = ?, updated_by = ?, updated_at = ?, rev = rev + 1 WHERE id = ?;

-- name: SpaceDeepestDir :one
-- 路径符合 under的目录里最深的层级（根目录下为 1）；没有时为 0。
SELECT CAST(COALESCE(MAX(LENGTH(path) - LENGTH(REPLACE(path, '/', ''))), 0) AS SIGNED) AS level
FROM space_entries
WHERE space_id = ? AND path LIKE sqlc.arg(under) AND is_dir AND trash_id IS NULL;

-- name: MoveSpaceSubtree :exec
-- 目录移动后更新全部下级的 path：去掉前 skip 个字符，换成 prefix。单独进了回收站的不改，恢复时按当时的上级目录重算。
UPDATE space_entries SET path = CONCAT(CONVERT(sqlc.arg(prefix) USING ascii), SUBSTRING(path, sqlc.arg(skip) + 1)), rev = rev + 1
WHERE space_id = ? AND path LIKE sqlc.arg(under) AND trash_id IS NULL;

-- name: TrashSpaceEntry :exec
UPDATE space_entries
SET trash_id = id, name_key = NULL, deleted_at = ?, deleted_by = ?, original_path = ?, rev = rev + 1
WHERE id = ?;

-- name: TrashSpaceSubtree :exec
-- 随目录 trash_id 一起进回收站；之前单独删除的仍是回收站里单独的一项。
UPDATE space_entries SET trash_id = ?, rev = rev + 1
WHERE space_id = ? AND path LIKE sqlc.arg(under) AND trash_id IS NULL;

-- name: SharesUnder :many
-- 目录 entry_id 和它的下级（路径符合 under）的共享。
SELECT s.entry_id, s.user_id
FROM space_shares s
JOIN space_entries e ON e.id = s.entry_id
WHERE s.space_id = ? AND (s.entry_id = ? OR e.path LIKE sqlc.arg(under));

-- name: DeleteSharesOf :exec
DELETE FROM space_shares WHERE entry_id IN (sqlc.slice(entry_ids));

-- name: RecentInSpace :many
-- 空间里最近修改的 n 个文件，不含回收站里的。
SELECT * FROM space_entries
WHERE space_id = ? AND is_dir = FALSE AND trash_id IS NULL
ORDER BY updated_at DESC, id DESC
LIMIT ?;

-- name: RecentUnder :many
-- 目录（路径以 under 开头）里最近修改的 n 个文件。
SELECT * FROM space_entries
WHERE space_id = ? AND path LIKE sqlc.arg(under) AND is_dir = FALSE AND trash_id IS NULL
ORDER BY updated_at DESC, id DESC
LIMIT ?;
