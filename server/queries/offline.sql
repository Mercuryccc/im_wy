-- 补传降级消息（server/internal/im 的 offline.go）。

-- name: InsertMessageP2P :exec
INSERT INTO message_p2p (msg_id, raw, sig, cert_serial, created_at)
VALUES (?, ?, ?, ?, ?);

-- name: GetMessageP2P :one
SELECT msg_id, raw, sig, cert_serial, created_at
FROM message_p2p
WHERE msg_id = ?;

-- name: LockMessage :one
-- 锁住消息行到事务结束：给还缺文件的降级消息补文件时，几个人同时补只有一个成功。
SELECT conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind, content, content_text, hlc, created_at, origin,
       recalled_at, recalled_by, recalled_by_kind, ai
FROM messages
WHERE id = ?
FOR UPDATE;

-- name: SetMessageContent :exec
UPDATE messages
SET content = ?, content_text = ?
WHERE conv_id = ? AND seq = ?;
