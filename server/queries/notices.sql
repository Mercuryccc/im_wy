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

-- name: NoticeRow :one
-- 不管有没有写完接收人。
SELECT * FROM announcements WHERE id = ?;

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

-- name: MyNotices :many
-- 本人收到的、没撤回的公告，按公告 ID（即发布的先后）倒序，从 before 之前取 n 条。
-- STRAIGHT_JOIN 固定先按人取接收记录，不会从公告表翻起；下面几条相同。
-- 固定索引：不指定时优化器会选以 user_id 开头的别的索引，把本人的全部记录读出来再排序。
SELECT STRAIGHT_JOIN r.ann_id
FROM announcement_recipients r FORCE INDEX (idx_announcement_recipients_user) JOIN announcements a ON a.id = r.ann_id
WHERE r.user_id = ? AND r.ann_id < sqlc.arg(before_id) AND a.status = 'published' AND a.recalled_at IS NULL
ORDER BY r.ann_id DESC LIMIT ?;

-- name: MyUnreadNotices :many
SELECT STRAIGHT_JOIN r.ann_id
FROM announcement_recipients r JOIN announcements a ON a.id = r.ann_id
WHERE r.user_id = ? AND r.read_at IS NULL AND r.ann_id < sqlc.arg(before_id) AND a.status = 'published' AND a.recalled_at IS NULL
ORDER BY r.ann_id DESC LIMIT ?;

-- name: MyUnackedNotices :many
SELECT STRAIGHT_JOIN r.ann_id
FROM announcement_recipients r JOIN announcements a ON a.id = r.ann_id
WHERE r.user_id = ? AND r.need_ack = TRUE AND r.ann_id < sqlc.arg(before_id) AND a.status = 'published' AND a.recalled_at IS NULL
ORDER BY r.ann_id DESC LIMIT ?;

-- name: NoticeSummaries :many
-- 这些公告的摘要和本人的阅读状态。
SELECT a.id, a.title, a.summary, a.important, a.scope_kind, a.publish_dept_id, a.publisher_id, a.published_at,
       JSON_LENGTH(a.attachments) AS attachments, r.read_at, r.acked_at
FROM announcements a JOIN announcement_recipients r ON r.ann_id = a.id AND r.user_id = ?
WHERE a.id IN (sqlc.slice(ids))
ORDER BY a.id DESC;

-- name: CountUnreadNotices :one
SELECT STRAIGHT_JOIN COUNT(*) FROM announcement_recipients r JOIN announcements a ON a.id = r.ann_id
WHERE r.user_id = ? AND r.read_at IS NULL AND a.status = 'published' AND a.recalled_at IS NULL;

-- name: CountUnackedNotices :one
SELECT STRAIGHT_JOIN COUNT(*) FROM announcement_recipients r JOIN announcements a ON a.id = r.ann_id
WHERE r.user_id = ? AND r.need_ack = TRUE AND a.status = 'published' AND a.recalled_at IS NULL;

-- name: PublishedNotices :many
SELECT id, title, important, scope_kind, publish_dept_id, published_at, recalled_at, recipient_count
FROM announcements
WHERE publisher_id = ? AND id < sqlc.arg(before_id) AND status = 'published'
ORDER BY id DESC LIMIT ?;

-- name: NoticeReadCounts :many
-- 这些公告的已读、“已阅”人数。
SELECT ann_id, COUNT(read_at) AS read_count, COUNT(acked_at) AS acked_count
FROM announcement_recipients WHERE ann_id IN (sqlc.slice(ids)) GROUP BY ann_id;

-- name: ShareNotice :one
-- 加共享锁：标记已读和撤回不会交错，很多人同时标记时互不等待。
SELECT important, recalled_at FROM announcements WHERE id = ? AND status = 'published' FOR SHARE;

-- name: LockNoticeRecipient :one
SELECT read_at, acked_at FROM announcement_recipients WHERE ann_id = ? AND user_id = ? FOR UPDATE;

-- name: MarkNoticeRead :exec
UPDATE announcement_recipients SET read_at = ?, acked_at = ?, need_ack = ? WHERE ann_id = ? AND user_id = ?;

-- name: NoticeRecipients :many
-- 一条公告的全部接收人和阅读状态；部门、姓名不在这张表里，排序和筛选在内存里做。
SELECT user_id, read_at, acked_at FROM announcement_recipients WHERE ann_id = ?;

-- name: UnreadRecipients :many
SELECT user_id FROM announcement_recipients WHERE ann_id = ? AND read_at IS NULL;

-- name: NoticeRecipientIDs :many
SELECT user_id FROM announcement_recipients WHERE ann_id = ?;

-- name: SetNoticeReminded :exec
UPDATE announcements SET reminded_at = ? WHERE id = ?;

-- name: SetNoticeRecalled :exec
UPDATE announcements SET recalled_at = ? WHERE id = ?;

-- name: NoticesToIndex :many
-- 已发布的公告（含撤回的），写进搜索索引用；接收人另用 NoticeRecipientIDs 取。
SELECT id, title, body, important, publisher_id, published_at, recalled_at
FROM announcements WHERE id IN (sqlc.slice(ids)) AND status = 'published';

-- name: NoticesToReindex :many
-- 重建索引时按 ID 顺序读全部已发布的公告，从 after_id 之后取 n 条。
SELECT id, title, body, important, publisher_id, published_at, recalled_at
FROM announcements WHERE id > sqlc.arg(after_id) AND status = 'published' ORDER BY id LIMIT ?;

-- name: SearchableNotices :many
-- 复核公告搜索的结果：这些 ID 里本人收到的或本人发布的、没撤回的公告。
SELECT a.id, a.title, a.important, a.publisher_id, a.published_at
FROM announcements a
WHERE a.id IN (sqlc.slice(ids)) AND a.status = 'published' AND a.recalled_at IS NULL AND (a.publisher_id = sqlc.arg(user_id)
  OR EXISTS (SELECT 1 FROM announcement_recipients r WHERE r.ann_id = a.id AND r.user_id = sqlc.arg(user_id)));

-- name: NoticeDays :many
-- 对账：每天（UTC，按发布时间）应当进搜索索引的公告数，其中撤回的几条。
SELECT DATE(published_at) AS day, COUNT(*) AS total, COUNT(recalled_at) AS recalled
FROM announcements WHERE status = 'published' AND published_at < sqlc.arg(to_time) GROUP BY day;

-- name: NoticeStates :many
-- 对账：这段时间里发布的公告有没有撤回。
SELECT id, published_at, recalled_at FROM announcements
WHERE status = 'published' AND published_at >= sqlc.arg(from_time) AND published_at < sqlc.arg(to_time);

-- name: AddNoticeCard :exec
INSERT INTO notice_cards (ann_id, message_id) VALUES (?, ?);

-- name: NoticeCards :many
SELECT message_id FROM notice_cards WHERE ann_id = ? ORDER BY message_id;

-- name: DeleteNoticeCards :exec
DELETE FROM notice_cards WHERE ann_id = ?;
