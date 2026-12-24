-- 保留期清理（server/internal/retention）。

-- name: ExpiredMessages :many
-- 最早的一批到期消息，走 idx_messages_created。
SELECT id FROM messages WHERE created_at < ? ORDER BY created_at LIMIT ?;

-- name: DeleteMessages :execrows
DELETE FROM messages WHERE id IN (sqlc.slice(ids));

-- name: DeleteMessageSources :exec
-- 补传入库的降级消息另存了原始字节，里面有正文，和消息一起删。
DELETE FROM message_p2p WHERE msg_id IN (sqlc.slice(ids));

-- name: DeleteMessageFiles :execrows
DELETE FROM files WHERE msg_id IN (sqlc.slice(ids)) AND purpose IN ('chat', 'open');

-- name: DeleteExpiredFilesOf :exec
DELETE FROM expired_files WHERE msg_id IN (sqlc.slice(ids));

-- name: ExpiredChatFiles :many
-- 编号在 after_id 之后、到期的聊天文件记录，按编号升序。
SELECT id FROM files
WHERE id > sqlc.arg(after_id) AND purpose IN ('chat', 'open') AND created_at < sqlc.arg(before)
ORDER BY id
LIMIT ?;

-- name: KeepExpiredFiles :exec
-- 所在消息还在的，留下编号：再打开时才能回“已过保留期”。
INSERT INTO expired_files (id, conv_id, msg_id, created_at)
SELECT f.id, f.conv_id, f.msg_id, sqlc.arg(now) FROM files f
WHERE f.id IN (sqlc.slice(ids)) AND f.msg_id IS NOT NULL AND f.conv_id IS NOT NULL;

-- name: DeleteFiles :execrows
DELETE FROM files WHERE id IN (sqlc.slice(ids));

-- name: DeleteForwardsBefore :execrows
-- 转发请求的结果只用来认出 24 小时内的重试。
DELETE FROM forward_requests WHERE created_at < ? LIMIT 5000;

-- name: RecentRetentions :many
-- 最近结束的几次保留期清理，从新到旧。
SELECT id, stats FROM job_runs WHERE kind = 'retention' AND finished_at IS NOT NULL ORDER BY id DESC LIMIT ?;
