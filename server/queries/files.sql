-- 文件、blob 和上传会话（server/internal/file）。

-- name: InsertUpload :exec
INSERT INTO upload_sessions (id, user_id, name, sha256, size, purpose, conv_id, space_id, parent_id, status,
                             challenge_offset, challenge_length, challenge_nonce, chunk_size, received, blob_id,
                             dek_wrapped, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetUpload :one
SELECT * FROM upload_sessions WHERE id = ?;

-- name: LockUpload :one
-- 锁住会话行到事务结束：写位图、应答、完成时先拿它。
SELECT * FROM upload_sessions WHERE id = ? FOR UPDATE;

-- name: FindReusableUpload :one
-- 同一个人、同一内容、同一用途和目标、未过期、未完成的会话，取最新的一个。
SELECT * FROM upload_sessions
WHERE user_id = ? AND sha256 = ? AND size = ? AND purpose = ?
  AND conv_id <=> sqlc.narg(conv_id) AND space_id <=> sqlc.narg(space_id) AND parent_id <=> sqlc.narg(parent_id)
  AND status IN ('challenge', 'uploading') AND expires_at > sqlc.arg(now)
ORDER BY created_at DESC
LIMIT 1;

-- name: CountOpenUploads :one
SELECT COUNT(*) FROM upload_sessions
WHERE user_id = ? AND status IN ('challenge', 'uploading') AND expires_at > sqlc.arg(now);

-- name: RenameUpload :exec
UPDATE upload_sessions SET name = ? WHERE id = ?;

-- name: SetUploadStatus :exec
-- 秒传应答过（不论对错）或直接传块后挑战作废，challenge_* 清空。
UPDATE upload_sessions
SET status = ?, challenge_offset = NULL, challenge_length = NULL, challenge_nonce = NULL
WHERE id = ?;

-- name: DeleteUpload :exec
DELETE FROM upload_sessions WHERE id = ?;

-- name: KeepBlob :exec
-- 又要引用这份内容：等着回收的不再等，以后没有人引用时重新算满 24 小时。
UPDATE blobs SET orphaned_at = NULL WHERE sha256 = ? AND orphaned_at IS NOT NULL;

-- name: GetBlobBySHA :one
-- 在事务里加共享锁：引用它的文件记录提交前，清理任务删不掉这个 blob。
SELECT * FROM blobs WHERE sha256 = ? FOR SHARE;

-- name: FinishUpload :exec
UPDATE upload_sessions
SET status = 'completed', file_id = ?, challenge_offset = NULL, challenge_length = NULL, challenge_nonce = NULL
WHERE id = ?;

-- name: InsertFile :execlastid
INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, conv_id, space_id, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetFile :one
-- 文件记录和它的 blob（文件对象要用 sha256 和缩略图状态，下载要用数据密钥），
-- 以及判断 user_id 能否访问要用的：所在消息的序号和撤回时间、本人在所属会话里的成员状态、是不是所在公告的接收人（公告没撤回）。
SELECT f.id, f.blob_id, f.name, f.mime, f.uploader_kind, f.uploader_id, f.purpose, f.conv_id, f.space_id, f.msg_id,
       f.bound_at, f.created_at, b.sha256, b.size, b.dek_wrapped, b.thumb_status, b.thumb_blob_id,
       b.preview_status, b.preview_blob_id, m.seq AS msg_seq, m.recalled_at, cm.status AS member_status, cm.joined_seq, cm.left_seq,
       f.ann_id, (a.status = 'published' AND a.recalled_at IS NULL AND r.user_id IS NOT NULL) AS ann_readable
FROM files f
JOIN blobs b ON b.id = f.blob_id
LEFT JOIN messages m ON m.id = f.msg_id AND m.conv_id = f.conv_id
LEFT JOIN conversation_members cm ON cm.conv_id = f.conv_id AND cm.user_id = sqlc.arg(user_id)
LEFT JOIN announcements a ON a.id = f.ann_id
LEFT JOIN announcement_recipients r ON r.ann_id = f.ann_id AND r.user_id = sqlc.arg(user_id)
WHERE f.id = sqlc.arg(id);

-- name: MarkChunk :exec
-- 记下收到的块；在 challenge 状态直接传块时挑战作废，转为 uploading。
UPDATE upload_sessions
SET received = ?, status = 'uploading', challenge_offset = NULL, challenge_length = NULL, challenge_nonce = NULL
WHERE id = ?;

-- name: InsertBlob :exec
INSERT INTO blobs (id, sha256, size, dek_wrapped, thumb_status, created_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: GetBlob :one
SELECT id, size, dek_wrapped, thumb_status, text_status, preview_status, preview_blob_id FROM blobs WHERE id = ?;

-- name: MarkPreviewQueued :execrows
-- 名称是 Office 文档、不超过 size 字节、blob 还没安排过转换时改为 queued（同一内容只转换一次）。
UPDATE blobs SET preview_status = 'queued' WHERE id = ? AND preview_status IS NULL AND size <= ?;

-- name: SetPreviewConverting :exec
UPDATE blobs SET preview_status = 'converting' WHERE id = ? AND preview_status = 'queued';

-- name: SetPreviewRequeued :exec
UPDATE blobs SET preview_status = 'queued' WHERE id = ? AND preview_status = 'converting';

-- name: LockPreview :one
SELECT preview_status FROM blobs WHERE id = ? FOR UPDATE;

-- name: SetPreview :exec
UPDATE blobs SET preview_status = ?, preview_blob_id = ? WHERE id = ?;

-- name: MarkTextPending :execrows
-- blob 还没安排过正文抽取时改为 pending（同一内容只抽取一次）。扩展名改对以后要再抽取一次：以前当成 Office 文件没转成的，
-- 和以前当成 PDF、文本没抽出来、现在转成了 PDF 的。
UPDATE blobs SET text_status = 'pending' WHERE id = ?
  AND (text_status = 'none' OR text_status = 'failed' AND text_blob_id IS NULL AND preview_status IN ('ready', 'failed', 'timeout'));

-- name: LockText :one
SELECT text_status FROM blobs WHERE id = ? FOR UPDATE;

-- name: SetText :exec
UPDATE blobs SET text_status = ?, text_blob_id = ? WHERE id = ?;

-- name: MarkThumbPending :execrows
-- 名称是能生成缩略图的图片、blob 还没安排过缩略图时改为 pending（同一内容只生成一次）。
UPDATE blobs SET thumb_status = 'pending' WHERE id = ? AND thumb_status = 'none';

-- name: LockThumb :one
SELECT thumb_status FROM blobs WHERE id = ? FOR UPDATE;

-- name: SetThumb :exec
UPDATE blobs SET thumb_status = ?, thumb_blob_id = ? WHERE id = ?;

-- name: BindFile :execresult
-- 把会话里还没被消息引用的聊天文件绑定到消息 msg_id；已被引用时不改（影响 0 行）。
UPDATE files SET msg_id = ?, bound_at = ?
WHERE id = ? AND conv_id = ? AND purpose = 'chat' AND msg_id IS NULL;

-- name: RenameMsgFile :exec
-- 改消息 msg_id 里的文件名：补传的降级消息用签名里的文件名，不用上传时的。
UPDATE files SET name = ?, mime = ? WHERE id = ? AND msg_id = ?;

-- name: CopyFile :execresult
-- 为会话新建一条属于消息 msg_id 的聊天文件记录，引用同一个 blob（转发、发表情、再发一次、应用发文件）。
INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, conv_id, msg_id, bound_at, created_at)
SELECT f.blob_id, f.name, f.mime, sqlc.arg(uploader_kind), sqlc.arg(uploader_id), 'chat', sqlc.arg(conv_id), sqlc.arg(msg_id),
       sqlc.arg(bound_at), sqlc.arg(created_at)
FROM files f WHERE f.id = sqlc.arg(id);

-- name: MarkFileUsed :exec
-- 记下本人的文件被用掉的时间（表情加进收藏、换上头像），免得按“上传后 7 天没用掉”删除。
UPDATE files SET bound_at = ? WHERE id = ? AND bound_at IS NULL;

-- name: GetAvatarFile :one
SELECT f.mime, b.id AS blob_id, b.size, b.dek_wrapped
FROM files f
JOIN blobs b ON b.id = f.blob_id
WHERE f.id = ? AND f.purpose = 'avatar';

-- name: DeleteAvatarFile :exec
DELETE FROM files WHERE id = ? AND purpose = 'avatar';

-- name: FilesToIndexByMsgs :many
-- 这些消息里的聊天文件，写进搜索索引用；聊天记录条目里的文件和表情不进文件搜索。
SELECT f.id, f.name, f.conv_id, m.id AS msg_id, m.seq, m.sender_kind, m.sender_id, m.created_at, m.recalled_at,
       t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM messages m
JOIN files f ON f.msg_id = m.id AND f.conv_id = m.conv_id AND f.purpose = 'chat'
JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE m.id IN (sqlc.slice(msg_ids)) AND m.kind IN ('image', 'file')
ORDER BY f.id;

-- name: FilesToIndex :many
-- 这些文件记录里已经发出的聊天文件，补正文用。
SELECT f.id, f.name, f.conv_id, m.id AS msg_id, m.seq, m.sender_kind, m.sender_id, m.created_at, m.recalled_at,
       t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM files f
JOIN messages m ON m.id = f.msg_id AND m.conv_id = f.conv_id AND m.kind IN ('image', 'file')
JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE f.id IN (sqlc.slice(ids)) AND f.purpose = 'chat'
ORDER BY f.id;

-- name: FilesToIndexByBlob :many
-- 引用这个 blob、已经发出的聊天文件：正文抽取好以后更新索引。按 ID 升序，从 after 之后取 n 条。
SELECT f.id, f.name, f.conv_id, m.id AS msg_id, m.seq, m.sender_kind, m.sender_id, m.created_at, m.recalled_at,
       t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM files f
JOIN messages m ON m.id = f.msg_id AND m.conv_id = f.conv_id AND m.kind IN ('image', 'file')
JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE f.blob_id = sqlc.arg(blob_id) AND f.purpose = 'chat' AND f.id > sqlc.arg(after_id)
ORDER BY f.id
LIMIT ?;

-- name: SearchableFiles :many
-- 复核文件搜索的结果：这些 ID 里本人现在仍能搜到的聊天文件（仍在会话里、入群之后的、消息没撤回）。
-- STRAIGHT_JOIN 固定先按 ID 取文件，原因同 SearchableMessages。
SELECT STRAIGHT_JOIN f.id, f.name, f.mime, b.size, m.id AS msg_id, m.conv_id, m.seq, m.sender_kind, m.sender_id, m.created_at
FROM files f
JOIN blobs b ON b.id = f.blob_id
JOIN messages m ON m.id = f.msg_id AND m.conv_id = f.conv_id
JOIN conversation_members cm ON cm.conv_id = m.conv_id AND cm.user_id = sqlc.arg(user_id)
WHERE f.id IN (sqlc.slice(ids)) AND f.purpose = 'chat' AND m.kind IN ('image', 'file')
  AND cm.status = 'active' AND m.seq > cm.joined_seq AND m.recalled_at IS NULL;

-- name: FilesToReindex :many
-- 重建索引时按 ID 顺序读全部已发出的聊天文件，从 after_id 之后取 n 条。
SELECT f.id, f.name, f.conv_id, m.id AS msg_id, m.seq, m.sender_kind, m.sender_id, m.created_at, m.recalled_at,
       t.id AS text_id, t.dek_wrapped AS text_dek, t.size AS text_size
FROM files f
JOIN messages m ON m.id = f.msg_id AND m.conv_id = f.conv_id AND m.kind IN ('image', 'file')
JOIN blobs b ON b.id = f.blob_id
LEFT JOIN blobs t ON t.id = b.text_blob_id
WHERE f.id > sqlc.arg(after_id) AND f.purpose = 'chat'
ORDER BY f.id
LIMIT ?;

-- name: FileDays :many
-- 对账：每天（UTC，按所在消息的时间）应当进搜索索引的聊天文件数，其中撤回的、有正文的各几个。
SELECT DATE(m.created_at) AS day, COUNT(*) AS total, COUNT(m.recalled_at) AS recalled,
       COUNT(b.text_blob_id) AS with_text
FROM files f
JOIN messages m ON m.id = f.msg_id AND m.conv_id = f.conv_id AND m.kind IN ('image', 'file')
JOIN blobs b ON b.id = f.blob_id
WHERE f.purpose = 'chat' AND m.created_at < sqlc.arg(to_time)
GROUP BY day;

-- name: FileStates :many
-- 对账：这段时间里应当进搜索索引的聊天文件、所在消息，以及有没有撤回、有没有正文。
SELECT f.id, f.msg_id, m.created_at, m.recalled_at, b.text_blob_id
FROM files f
JOIN messages m ON m.id = f.msg_id AND m.conv_id = f.conv_id AND m.kind IN ('image', 'file')
JOIN blobs b ON b.id = f.blob_id
WHERE f.purpose = 'chat' AND m.created_at >= sqlc.arg(from_time) AND m.created_at < sqlc.arg(to_time);

-- name: RenameFile :exec
UPDATE files SET name = ?, mime = ? WHERE id = ?;

-- name: FileBlobID :one
SELECT blob_id FROM files WHERE id = ?;

-- name: CopyFileToSpace :execresult
-- 存入文件库：为空间新建一条文件记录，引用同一个 blob。
INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, space_id, bound_at, created_at)
SELECT f.blob_id, sqlc.arg(name), sqlc.arg(mime), 'user', sqlc.arg(uploader_id), 'space', sqlc.arg(space_id),
       sqlc.arg(bound_at), sqlc.arg(created_at)
FROM files f WHERE f.id = sqlc.arg(id);

-- name: GetExpiredFile :one
-- 记录已按保留期删掉、所在消息还在的聊天文件：判断 user_id 原来能不能访问要用的。
SELECT m.seq, m.recalled_at, cm.status, cm.joined_seq, cm.left_seq
FROM expired_files x
JOIN messages m ON m.id = x.msg_id AND m.conv_id = x.conv_id
JOIN conversation_members cm ON cm.conv_id = x.conv_id AND cm.user_id = sqlc.arg(user_id)
WHERE x.id = sqlc.arg(id);

-- name: ExpiredUploads :many
SELECT id FROM upload_sessions WHERE expires_at < ? LIMIT 500;

-- name: DeleteExpiredUpload :exec
DELETE FROM upload_sessions WHERE id = ? AND expires_at < ?;

-- name: DeleteUnusedFiles :execrows
-- 上传后一直没被用掉的文件记录，走 idx_files_unbound。
DELETE FROM files WHERE bound_at IS NULL AND created_at < ? LIMIT 5000;

-- name: RemovedStickerFiles :many
-- 移出了收藏的表情图片：文件记录还在，收藏里已经没有了。
SELECT f.id FROM files f
WHERE f.purpose = 'sticker' AND f.bound_at < ? AND NOT EXISTS (SELECT 1 FROM user_stickers s WHERE s.file_id = f.id)
LIMIT 5000;

-- name: ClearOrphans :exec
-- 又有文件记录引用的（秒传到同样的内容），不再当作没人引用。
UPDATE blobs b JOIN files f ON f.blob_id = b.id SET b.orphaned_at = NULL WHERE b.orphaned_at IS NOT NULL;

-- name: NewOrphans :many
-- 编号在 after_id 之后、没有文件记录引用、还没记下的 blob。缩略图这类派生的没有 sha256，跟着原文件删，不算在内。
SELECT b.id FROM blobs b
WHERE b.id > sqlc.arg(after_id) AND b.sha256 IS NOT NULL AND b.orphaned_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM files f WHERE f.blob_id = b.id)
ORDER BY b.id
LIMIT ?;

-- name: MarkOrphans :exec
UPDATE blobs SET orphaned_at = ? WHERE id IN (sqlc.slice(ids));

-- name: OldOrphans :many
SELECT id FROM blobs WHERE orphaned_at <= ? ORDER BY orphaned_at LIMIT ?;

-- name: LockOrphan :one
-- 锁住再查有没有人引用：秒传要先拿共享锁（GetBlobBySHA），所以查过以后不会再有新的引用。
SELECT size, thumb_blob_id, preview_blob_id, text_blob_id FROM blobs WHERE id = ? AND orphaned_at IS NOT NULL FOR UPDATE;

-- name: BlobUsed :one
SELECT EXISTS (SELECT 1 FROM files WHERE blob_id = ?) AS used;

-- name: BlobsSize :one
SELECT CAST(COALESCE(SUM(size), 0) AS SIGNED) FROM blobs WHERE id IN (sqlc.slice(ids));

-- name: DeleteBlobs :exec
DELETE FROM blobs WHERE id IN (sqlc.slice(ids));

-- name: SessionLive :one
-- 会话还登录着、账号没有停用：取用下载票据时核对。
SELECT EXISTS (SELECT 1 FROM sessions JOIN users ON users.id = sessions.user_id
  WHERE sessions.id = ? AND sessions.revoked_at IS NULL AND sessions.expires_at > ? AND users.status = 'active') AS live;
