-- 会话、成员和消息（server/internal/im）。

-- name: CreateConv :execlastid
INSERT INTO conversations (type, direct_key, name, owner_id, peer_app_id, dept_id, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetConv :one
SELECT id, type, direct_key, name, owner_id, peer_app_id, dept_id, mute_all, title, max_seq, created_at,
       notice_text, notice_updated_by, notice_updated_at
FROM conversations
WHERE id = ?;

-- name: LockConv :one
-- 锁住会话行到事务结束：改群资料和成员时先拿它，和分配序号用的是同一把锁。
SELECT id, type, direct_key, name, owner_id, peer_app_id, dept_id, mute_all, title, max_seq, created_at,
       notice_text, notice_updated_by, notice_updated_at
FROM conversations
WHERE id = ?
FOR UPDATE;

-- name: UpdateGroupInfo :exec
-- 只改给了值的字段。
UPDATE conversations
SET name              = COALESCE(sqlc.narg(name), name),
    notice_text       = COALESCE(sqlc.narg(notice_text), notice_text),
    notice_updated_by = COALESCE(sqlc.narg(notice_updated_by), notice_updated_by),
    notice_updated_at = COALESCE(sqlc.narg(notice_updated_at), notice_updated_at),
    mute_all          = COALESCE(sqlc.narg(mute_all), mute_all),
    updated_at        = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id);

-- name: NextSeq :execresult
-- 给会话分配下一个序号：LAST_INSERT_ID(expr) 让结果里的 last insert id 就是新序号；行锁到事务结束，序号连续。
UPDATE conversations
SET max_seq = LAST_INSERT_ID(max_seq + 1), updated_at = ?
WHERE id = ?;

-- name: AddMember :exec
INSERT INTO conversation_members (conv_id, user_id, role, status, joined_seq, joined_at)
VALUES (?, ?, ?, 'active', ?, ?);

-- name: GetMember :one
SELECT conv_id, user_id, role, status, joined_seq, joined_at, read_seq, mention_seq, pinned, muted,
       hidden_seq, left_seq, left_at, left_name
FROM conversation_members
WHERE conv_id = ? AND user_id = ?;

-- name: ActiveMemberIDs :many
SELECT user_id
FROM conversation_members
WHERE conv_id = ? AND status = 'active'
ORDER BY user_id;

-- name: SetMentionSeq :exec
-- 被 @ 的在会话中的成员记下这条消息的序号。和分配序号在同一事务里、持有会话行锁，所以只增不减。
UPDATE conversation_members
SET mention_seq = sqlc.arg(seq)
WHERE conv_id = sqlc.arg(conv_id) AND status = 'active' AND user_id IN (sqlc.slice(user_ids));

-- name: InsertMessage :exec
INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind, content, content_text, hlc,
                      created_at, origin, ai)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetMessageByID :one
SELECT conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind, content, content_text, hlc, created_at, origin,
       recalled_at, recalled_by, recalled_by_kind, ai
FROM messages
WHERE id = ?;

-- name: MessagesAfter :many
-- 序号在 (after_seq, upto] 里的消息，按序号升序，最多 n 条。
SELECT conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind, content, content_text, hlc, created_at, origin,
       recalled_at, recalled_by, recalled_by_kind, ai
FROM messages
WHERE conv_id = sqlc.arg(conv_id) AND seq > sqlc.arg(after_seq) AND seq <= sqlc.arg(upto)
ORDER BY seq
LIMIT ?;

-- name: MessagesBefore :many
-- 序号在 (from_seq, before_seq) 里最近的 n 条，按序号倒序。
SELECT conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind, content, content_text, hlc, created_at, origin,
       recalled_at, recalled_by, recalled_by_kind, ai
FROM messages
WHERE conv_id = sqlc.arg(conv_id) AND seq > sqlc.arg(from_seq) AND seq < sqlc.arg(before_seq)
ORDER BY seq DESC
LIMIT ?;

-- name: MessagesByIDs :many
SELECT conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind, content, content_text, hlc, created_at, origin,
       recalled_at, recalled_by, recalled_by_kind, ai
FROM messages
WHERE conv_id = sqlc.arg(conv_id) AND seq > sqlc.arg(from_seq) AND seq <= sqlc.arg(upto_seq) AND id IN (sqlc.slice(ids))
ORDER BY seq;

-- name: TextsBefore :many
-- 和 MessagesBefore 一样，只是 content 只留取文字要用的：图片、文件、卡片的内容，聊天记录的标题；其余的看 content_text。
SELECT conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind,
       CAST(CASE WHEN kind = 'chat_record' THEN JSON_OBJECT('title', JSON_EXTRACT(content, '$.title'))
                 WHEN kind IN ('image', 'file', 'card') THEN content ELSE JSON_OBJECT() END AS JSON) AS content,
       LEFT(content_text, IF(kind = 'chat_record', 0, 65535)) AS content_text, hlc, created_at, origin,
       recalled_at, recalled_by, recalled_by_kind, ai
FROM messages
WHERE conv_id = sqlc.arg(conv_id) AND seq > sqlc.arg(from_seq) AND seq < sqlc.arg(before_seq)
ORDER BY seq DESC
LIMIT ?;

-- name: BriefMessagesByIDs :many
-- 和 MessagesByIDs 一样，只是聊天记录只有标题。
SELECT conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind,
       CAST(IF(kind = 'chat_record', JSON_OBJECT('title', JSON_EXTRACT(content, '$.title')), content) AS JSON) AS content,
       LEFT(content_text, IF(kind = 'chat_record', 0, 65535)) AS content_text, hlc, created_at, origin,
       recalled_at, recalled_by, recalled_by_kind, ai
FROM messages
WHERE conv_id = sqlc.arg(conv_id) AND id IN (sqlc.slice(ids))
ORDER BY seq;

-- name: RecordBytes :one
SELECT CAST(COALESCE(SUM(LENGTH(content)), 0) AS SIGNED)
FROM messages
WHERE conv_id = sqlc.arg(conv_id) AND seq > sqlc.arg(from_seq) AND seq <= sqlc.arg(upto_seq) AND id IN (sqlc.slice(ids)) AND kind = 'chat_record';

-- name: MessageRecalls :many
-- 这些 ID 里还在的，和各自的撤回时间；过了保留期删掉的不在里面。
SELECT id, recalled_at FROM messages WHERE id IN (sqlc.slice(ids));

-- name: UserConvs :many
-- 本人的全部会话（含已退出、被移出、已解散的），带本人的成员状态。
SELECT c.id, c.type, c.direct_key, c.name, c.owner_id, c.peer_app_id, c.dept_id, c.mute_all, c.title, c.max_seq,
       c.created_at, c.notice_text, c.notice_updated_by, c.notice_updated_at, m.role, m.status, m.joined_seq, m.joined_at, m.read_seq, m.mention_seq, m.pinned, m.muted,
       m.hidden_seq, m.left_seq, m.left_at, m.left_name
FROM conversation_members m
JOIN conversations c ON c.id = m.conv_id
WHERE m.user_id = ?;

-- name: LastMessages :many
-- 本人在各会话里能看到的最后一条消息：在会话中时是会话的最后一条，离开了是 left_seq 那条。
-- 会话列表只用来显示摘要，聊天记录只取标题：里面的各条可以有几百 KB。
SELECT msg.conv_id, msg.seq, msg.id, msg.sender_kind, msg.sender_id, msg.sender_device_id, msg.kind,
       CAST(IF(msg.kind = 'chat_record', JSON_OBJECT('title', JSON_EXTRACT(msg.content, '$.title')), msg.content) AS JSON) AS content,
       LEFT(msg.content_text, 200) AS content_text, msg.hlc, msg.created_at, msg.origin, msg.recalled_at, msg.recalled_by, msg.recalled_by_kind,
       msg.ai
FROM conversation_members m
JOIN conversations c ON c.id = m.conv_id
JOIN messages msg ON msg.conv_id = m.conv_id AND msg.seq = COALESCE(m.left_seq, c.max_seq)
WHERE m.user_id = ?;

-- name: GetMessage :one
SELECT conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind, content, content_text, hlc, created_at, origin,
       recalled_at, recalled_by, recalled_by_kind, ai
FROM messages
WHERE conv_id = ? AND seq = ?;

-- name: ActiveMemberCounts :many
SELECT conv_id, COUNT(*) AS n
FROM conversation_members
WHERE status = 'active' AND conv_id IN (sqlc.slice(conv_ids))
GROUP BY conv_id;

-- name: CountUnread :one
-- 未读数：(read_seq, max_seq] 里不是本人发的、不是 system、没有撤回的消息。
SELECT COUNT(*)
FROM messages
WHERE conv_id = sqlc.arg(conv_id) AND seq > sqlc.arg(after_seq) AND seq <= sqlc.arg(max_seq)
  AND (sender_kind <> 'user' OR sender_id <> sqlc.arg(user_id)) AND kind <> 'system' AND recalled_at IS NULL;

-- name: DirectConvID :one
SELECT id FROM conversations WHERE direct_key = ?;

-- name: SharesGroup :one
-- 两人现在同在某个群里（已退出、被移出、已解散的不算）。
SELECT EXISTS (
  SELECT 1
  FROM conversation_members a
  JOIN conversation_members b ON b.conv_id = a.conv_id
  JOIN conversations c ON c.id = a.conv_id
  WHERE a.user_id = sqlc.arg(user_a) AND b.user_id = sqlc.arg(user_b) AND a.status = 'active' AND b.status = 'active'
    AND c.type = 'group'
) AS shares;

-- name: SentInConv :one
-- sender_id 在这个单聊里发过消息。
SELECT EXISTS (
  SELECT 1 FROM messages WHERE conv_id = sqlc.arg(conv_id) AND sender_kind = 'user' AND sender_id = sqlc.arg(sender_id)
) AS sent;

-- name: DeptGroups :many
-- userID 在其中的部门群：部门 ID 和会话 ID。
SELECT c.dept_id, c.id
FROM conversation_members m
JOIN conversations c ON c.id = m.conv_id
WHERE m.user_id = ? AND m.status = 'active' AND c.dept_id IS NOT NULL;

-- name: DeptGroupConvs :many
-- 全部部门群，含部门已经删除的。
SELECT id, dept_id, name FROM conversations WHERE dept_id IS NOT NULL;

-- name: DeptGroupMembers :many
-- 全部部门群里在会话中的成员。
SELECT m.conv_id, m.user_id, m.role
FROM conversations c
JOIN conversation_members m ON m.conv_id = c.id
WHERE c.dept_id IS NOT NULL AND m.status = 'active';

-- name: MarkRead :execrows
-- 已读序号只增不减。
UPDATE conversation_members
SET read_seq = sqlc.arg(read_seq)
WHERE conv_id = sqlc.arg(conv_id) AND user_id = sqlc.arg(user_id) AND read_seq < sqlc.arg(read_seq);

-- name: MemberReads :many
SELECT user_id, read_seq, joined_seq
FROM conversation_members
WHERE conv_id = ? AND status = 'active'
ORDER BY user_id;

-- name: RecallMessage :execrows
-- 标为已撤回；已经撤回过的不变（影响 0 行）。
UPDATE messages
SET recalled_at = ?, recalled_by = ?, recalled_by_kind = ?
WHERE conv_id = ? AND seq = ? AND recalled_at IS NULL;

-- name: UpdateMemberSettings :exec
-- 只改给了值的字段：两个终端同时改不同的开关不会互相覆盖。
UPDATE conversation_members
SET pinned     = COALESCE(sqlc.narg(pinned), pinned),
    muted      = COALESCE(sqlc.narg(muted), muted),
    hidden_seq = COALESCE(sqlc.narg(hidden_seq), hidden_seq)
WHERE conv_id = sqlc.arg(conv_id) AND user_id = sqlc.arg(user_id);

-- name: CommonGroups :many
-- 两人都在其中（都在会话中）的群，含部门群，按群名排序。
SELECT c.id, c.name
FROM conversation_members a
JOIN conversation_members b ON b.conv_id = a.conv_id AND b.user_id = sqlc.arg(user_b) AND b.status = 'active'
JOIN conversations c ON c.id = a.conv_id AND c.type = 'group'
WHERE a.user_id = sqlc.arg(user_a) AND a.status = 'active'
ORDER BY c.name, c.id;

-- name: MemberList :many
-- 在会话中的成员：群主、群管理员、普通成员，同一角色内按入群先后。
SELECT user_id, role
FROM conversation_members
WHERE conv_id = ? AND status = 'active'
ORDER BY CASE role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, joined_seq, user_id;

-- name: JoinMember :exec
-- 加入群：新成员插入；以前退出或被移出的按新成员处理，角色回到普通成员，可见范围从这次加入算起。
-- read_seq 至少记到 joined_seq：加入前的消息本来就看不到，也清掉上一段成员期间留下的 @ 提醒。
INSERT INTO conversation_members (conv_id, user_id, role, status, joined_seq, joined_at, read_seq)
VALUES (sqlc.arg(conv_id), sqlc.arg(user_id), 'member', 'active', sqlc.arg(joined_seq), sqlc.arg(joined_at), sqlc.arg(joined_seq))
ON DUPLICATE KEY UPDATE role = 'member', status = 'active', joined_seq = sqlc.arg(joined_seq), joined_at = sqlc.arg(joined_at),
                        read_seq = GREATEST(read_seq, sqlc.arg(joined_seq)), left_seq = NULL, left_at = NULL,
                        left_name = NULL;

-- name: LeaveMembers :exec
-- 退出、被移出、群解散：记下状态、left_seq 和这时的群名，只改还在会话中的。
UPDATE conversation_members
SET status = sqlc.arg(status), left_seq = sqlc.arg(left_seq), left_at = sqlc.arg(left_at),
    left_name = (SELECT c.name FROM conversations c WHERE c.id = sqlc.arg(conv_id))
WHERE conv_id = sqlc.arg(conv_id) AND status = 'active' AND user_id IN (sqlc.slice(user_ids));

-- name: SetMemberRole :exec
UPDATE conversation_members
SET role = sqlc.arg(role)
WHERE conv_id = sqlc.arg(conv_id) AND status = 'active' AND user_id IN (sqlc.slice(user_ids));

-- name: SetOwner :exec
UPDATE conversations SET owner_id = ?, updated_at = ? WHERE id = ?;

-- name: OwnedGroups :many
-- 本人担任群主、还没解散的群。
SELECT c.id
FROM conversations c
JOIN conversation_members m ON m.conv_id = c.id AND m.user_id = c.owner_id
WHERE c.owner_id = ? AND c.type = 'group' AND m.status = 'active' AND m.role = 'owner'
ORDER BY c.id;

-- name: FileMessages :many
-- 序号在 (from_seq, before_seq) 里、没有撤回的文件消息，按序号倒序，最多 n 条。
SELECT seq, id, sender_kind, sender_id, content, created_at
FROM messages
WHERE conv_id = sqlc.arg(conv_id) AND kind = 'file' AND recalled_at IS NULL
  AND seq > sqlc.arg(from_seq) AND seq < sqlc.arg(before_seq)
ORDER BY seq DESC
LIMIT ?;

-- name: DeleteExpiredForwards :exec
DELETE FROM forward_requests WHERE user_id = ? AND created_at < ?;

-- name: GetForward :one
SELECT digest, response FROM forward_requests WHERE user_id = ? AND id = ?;

-- name: InsertForward :exec
INSERT INTO forward_requests (user_id, id, digest, response, created_at) VALUES (?, ?, ?, ?, ?);

-- name: MessagesToIndex :many
-- 要写进搜索索引的消息。
SELECT conv_id, seq, id, sender_kind, sender_id, kind, content_text, created_at, recalled_at
FROM messages
WHERE id IN (sqlc.slice(ids));

-- name: SearchScope :many
-- 本人当前所在的会话，能搜到其中序号大于 joined_seq 的消息。
SELECT conv_id, joined_seq FROM conversation_members WHERE user_id = ? AND status = 'active';

-- name: SearchableMessages :many
-- 复核搜索结果：这些 ID 里本人现在仍能搜到的消息（仍在会话里、入群之后的、没撤回、不是 system）。
-- STRAIGHT_JOIN 固定先按 ID 取消息：MySQL 抽样估出的“每个会话有几条消息”常常少几十倍，会改成从本人的会话出发，
-- 把这些会话的消息整段扫一遍，消息越多越慢。
-- 聊天记录只取标题：搜索结果用不到里面的各条，它们可以有几百 KB。
SELECT STRAIGHT_JOIN m.conv_id, m.seq, m.id, m.sender_kind, m.sender_id, m.sender_device_id, m.kind,
       CAST(IF(m.kind = 'chat_record', JSON_OBJECT('title', JSON_EXTRACT(m.content, '$.title')), m.content) AS JSON) AS content,
       m.content_text, m.hlc, m.created_at, m.origin, m.recalled_at, m.recalled_by, m.recalled_by_kind, m.ai
FROM messages m
JOIN conversation_members cm ON cm.conv_id = m.conv_id AND cm.user_id = sqlc.arg(user_id)
WHERE m.id IN (sqlc.slice(ids)) AND cm.status = 'active' AND m.seq > cm.joined_seq
  AND m.recalled_at IS NULL AND m.kind <> 'system';

-- name: MessagesToReindex :many
-- 重建索引时按主键顺序读全部消息，从 (after_conv, after_seq) 之后取 n 条。
SELECT conv_id, seq, id, sender_kind, sender_id, kind, content_text, created_at, recalled_at
FROM messages
WHERE conv_id > sqlc.arg(after_conv) OR (conv_id = sqlc.arg(after_conv) AND seq > sqlc.arg(after_seq))
ORDER BY conv_id, seq
LIMIT ?;

-- name: CountMessages :one
SELECT COUNT(*) FROM messages;

-- name: OldestMessageTime :one
SELECT created_at FROM messages ORDER BY created_at LIMIT 1;

-- name: MessageDays :many
-- 对账：每天（UTC）应当进搜索索引的消息数和其中撤回的条数。有没有文字按字节数看，和建索引时一样：
-- 用 <> '' 比较时，只有零宽字符、控制字符的会被排序规则当成空的。
SELECT DATE(created_at) AS day, COUNT(*) AS total, COUNT(recalled_at) AS recalled
FROM messages
WHERE created_at >= sqlc.arg(from_time) AND created_at < sqlc.arg(to_time) AND kind <> 'system' AND OCTET_LENGTH(content_text) > 0
GROUP BY day;

-- name: MessageStates :many
-- 对账：这段时间里应当进搜索索引的消息和有没有撤回。
SELECT id, created_at, recalled_at
FROM messages
WHERE created_at >= sqlc.arg(from_time) AND created_at < sqlc.arg(to_time) AND kind <> 'system' AND OCTET_LENGTH(content_text) > 0;

-- name: ShareUserStatus :one
-- 读账号状态并加共享锁：正在停用此人的事务结束后才返回，停用也要等本事务结束。
SELECT status FROM users WHERE id = ? FOR SHARE;

-- name: AddMessagePush :exec
INSERT INTO message_pushes (conv_id, seq) VALUES (?, ?);

-- name: NextMessagePushes :many
SELECT * FROM message_pushes ORDER BY id LIMIT ?;

-- name: DeleteMessagePushes :exec
DELETE FROM message_pushes WHERE id IN (sqlc.slice(ids));

-- name: EmptyAIChat :one
-- 本人还没有消息的 AI 对话，取最早建的。
SELECT c.id
FROM conversation_members m
JOIN conversations c ON c.id = m.conv_id
WHERE m.user_id = sqlc.arg(user_id) AND c.type = 'app' AND c.peer_app_id = sqlc.arg(app_id) AND c.max_seq = 0
ORDER BY c.id
LIMIT 1;

-- name: SetConvTitle :exec
UPDATE conversations SET title = ?, updated_at = ? WHERE id = ?;

-- name: SetFirstTitle :execrows
UPDATE conversations SET title = ? WHERE id = ? AND title = '';

-- name: SummaryFresh :one
-- 摘要用到的提问（序号从 first_seq 到 upto）还能不能用：第一个还在（没过保留期），since 以后没有撤回过。
SELECT EXISTS (SELECT 1 FROM messages WHERE messages.conv_id = sqlc.arg(conv_id) AND messages.seq = sqlc.arg(first_seq))
   AND NOT EXISTS (SELECT 1 FROM messages WHERE messages.conv_id = sqlc.arg(conv_id) AND messages.seq >= sqlc.arg(first_seq)
                   AND messages.seq <= sqlc.arg(upto) AND messages.recalled_at >= sqlc.arg(since)) AS fresh;

-- name: ScanMessages :many
-- 会话内搜索退回 MySQL 时逐条比对用的几列，序号在 (from_seq, before_seq) 里最近的 n 条，按序号倒序。
-- 不取 content：聊天记录的可以有几百 KB，命中的再按 ID 取。
SELECT seq, id, sender_kind, sender_id, kind, content_text, created_at, recalled_at
FROM messages
WHERE conv_id = sqlc.arg(conv_id) AND seq > sqlc.arg(from_seq) AND seq < sqlc.arg(before_seq)
ORDER BY seq DESC
LIMIT ?;
