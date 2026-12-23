-- 个人空间文件夹的共享（server/internal/space）。

-- name: SharesOf :many
SELECT user_id, perm, created_at FROM space_shares WHERE entry_id = ? ORDER BY created_at, user_id;

-- name: PutSpaceShare :exec
-- 新增共享，或改已有共享的权限；改权限不改共享时间。
INSERT INTO space_shares (entry_id, user_id, space_id, perm, created_at) VALUES (?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE perm = VALUES(perm);

-- name: DeleteSpaceShares :exec
DELETE FROM space_shares WHERE entry_id = ? AND user_id IN (sqlc.slice(user_ids));

-- name: SharedWithMe :many
-- 共享给本人的文件夹，按共享时间倒序。
SELECT sqlc.embed(e), sqlc.embed(sp), s.perm, s.created_at AS shared_at
FROM space_shares s
JOIN space_entries e ON e.id = s.entry_id AND e.trash_id IS NULL
JOIN spaces sp ON sp.id = s.space_id
WHERE s.user_id = ?
ORDER BY s.created_at DESC, s.entry_id;

-- name: DeleteSharesInSpace :execrows
DELETE FROM space_shares WHERE space_id = ?;

-- name: DeleteSharesToUser :execrows
DELETE FROM space_shares WHERE user_id = ?;
