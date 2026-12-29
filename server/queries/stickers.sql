-- name: ListStickers :many
-- 本人的收藏表情，按排好的顺序。
SELECT s.id, s.width, s.height, s.created_at, f.id AS file_id, f.name, f.mime, b.size
FROM user_stickers s
JOIN files f ON f.id = s.file_id
JOIN blobs b ON b.id = f.blob_id
WHERE s.user_id = ?
ORDER BY s.position, s.id DESC;

-- name: LockStickers :many
-- 锁住本人的全部收藏（加入、排序时），按当前顺序。
SELECT id, blob_id, position FROM user_stickers WHERE user_id = ? ORDER BY position, id DESC FOR UPDATE;

-- name: InsertSticker :execlastid
INSERT INTO user_stickers (user_id, file_id, blob_id, width, height, position, created_at) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: DeleteSticker :execresult
DELETE FROM user_stickers WHERE id = ? AND user_id = ?;

-- name: StickerExists :one
SELECT EXISTS (SELECT 1 FROM user_stickers WHERE id = ?);

-- name: OrderStickers :exec
-- ids 是这个人的全部收藏，按新顺序以逗号分隔。
UPDATE user_stickers SET position = FIND_IN_SET(id, sqlc.arg(ids)) - 1 WHERE user_id = sqlc.arg(user_id);
