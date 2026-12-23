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
