-- 管理后台（internal/admin，docs/api/http/admin.md）。

-- name: CountMessagesBefore :one
-- 保留期预估：早于截止时间的消息条数，走 idx_messages_created。
SELECT COUNT(*) FROM messages WHERE created_at < ?;

-- name: CountChatFilesBefore :one
-- 保留期预估：早于截止时间上传的聊天文件记录数和总字节数（去重前）。
SELECT COUNT(*) AS files, CAST(COALESCE(SUM(b.size), 0) AS SIGNED) AS bytes
FROM files f JOIN blobs b ON b.id = f.blob_id
WHERE f.purpose IN ('chat', 'open') AND f.created_at < ?;
