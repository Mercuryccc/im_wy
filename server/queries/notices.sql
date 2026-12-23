-- 公告（server/internal/notice）。

-- name: BindNoticeFile :execrows
-- 把本人还没发布的公告附件绑定到公告 ann_id；已经属于别的公告时不改（影响 0 行）。
UPDATE files SET ann_id = ?, bound_at = ? WHERE id = ? AND purpose = 'notice' AND ann_id IS NULL;

-- name: UseNoticeFile :execrows
-- 把刚上传、还没用掉的公告附件放进草稿；已经在别的草稿或公告里时不改（影响 0 行）。
UPDATE files SET bound_at = ? WHERE id = ? AND purpose = 'notice' AND bound_at IS NULL;

-- name: ReleaseNoticeFiles :exec
-- 从草稿里去掉的附件，没发布的改回没用掉，之后按无人引用清理。
UPDATE files SET bound_at = NULL WHERE id IN (sqlc.slice(ids)) AND purpose = 'notice' AND ann_id IS NULL;

-- name: CopyNoticeFile :execresult
-- 为公告新建一条附件记录，引用同一个 blob：从文件库选的，和已经用在别的公告、草稿里的。
INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, ann_id, source, bound_at, created_at)
SELECT f.blob_id, f.name, f.mime, 'user', sqlc.arg(uploader_id), 'notice', sqlc.narg(ann_id),
       COALESCE(sqlc.narg(source), f.source) AS source, sqlc.arg(bound_at), sqlc.arg(created_at)
FROM files f WHERE f.id = sqlc.arg(id);

-- name: NoticeFiles :many
-- 这些公告附件的名称、大小和来源。
SELECT f.id, f.name, b.size, f.mime, f.source
FROM files f JOIN blobs b ON b.id = f.blob_id
WHERE f.id IN (sqlc.slice(ids)) AND f.purpose = 'notice';

-- name: LockNoticeAuthor :exec
-- 新建草稿时锁住起草人，两台电脑同时存时不会超过份数上限。
SELECT id FROM users WHERE id = ? FOR UPDATE;

-- name: CountNoticeDrafts :one
SELECT COUNT(*) FROM announcement_drafts WHERE author_id = ?;

-- name: InsertNoticeDraft :execlastid
INSERT INTO announcement_drafts (author_id, title, body, attachments, scope, important, publish_dept_id, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateNoticeDraft :exec
UPDATE announcement_drafts
SET title = ?, body = ?, attachments = ?, scope = ?, important = ?, publish_dept_id = ?, updated_at = ?
WHERE id = ?;

-- name: NoticeDrafts :many
SELECT * FROM announcement_drafts WHERE author_id = ? ORDER BY updated_at DESC, id DESC;

-- name: GetNoticeDraft :one
SELECT * FROM announcement_drafts WHERE id = ? AND author_id = ?;

-- name: LockNoticeDraft :one
SELECT * FROM announcement_drafts WHERE id = ? AND author_id = ? FOR UPDATE;

-- name: DeleteNoticeDraft :exec
DELETE FROM announcement_drafts WHERE id = ?;

-- name: NoticeByRequest :one
-- 同一发布人用这个 request_id 发布过的公告。
SELECT id FROM announcements WHERE publisher_id = ? AND request_id = ?;

-- name: InsertNotice :execlastid
INSERT INTO announcements (title, summary, body, attachments, scope, scope_kind, important, publisher_id, publish_dept_id, request_id, status, published_at)
VALUES (?, ?, ?, '[]', ?, ?, ?, ?, ?, ?, 'publishing', ?);

-- name: SetNoticeAttachments :exec
UPDATE announcements SET attachments = ? WHERE id = ?;

-- name: GetNotice :one
SELECT * FROM announcements WHERE id = ? AND status = 'published';

-- name: LockNotice :one
SELECT * FROM announcements WHERE id = ? FOR UPDATE;

-- name: ClearNoticeRecipients :execrows
-- 上次发布中途断开留下的接收人，分批删。
DELETE FROM announcement_recipients WHERE ann_id = ? LIMIT ?;

-- name: InsertNoticeRecipients :execrows
INSERT INTO announcement_recipients (ann_id, user_id, need_ack)
SELECT sqlc.arg(ann_id), u.id, sqlc.arg(need_ack) FROM users u WHERE u.id IN (sqlc.slice(user_ids));

-- name: MarkNoticePublished :exec
UPDATE announcements SET status = 'published', recipient_count = ? WHERE id = ?;

-- name: NoticeRecipient :one
SELECT read_at, acked_at FROM announcement_recipients WHERE ann_id = ? AND user_id = ?;
