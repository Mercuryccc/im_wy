-- 会话、成员和消息（server/internal/im）。

-- name: CreateConv :execlastid
INSERT INTO conversations (type, direct_key, name, owner_id, peer_app_id, dept_id, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetConv :one
SELECT id, type, direct_key, name, owner_id, peer_app_id, dept_id, mute_all, title, max_seq, created_at
FROM conversations
WHERE id = ?;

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
       hidden_seq, left_seq, left_at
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
                      created_at, origin)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetMessageByID :one
SELECT conv_id, seq, id, sender_kind, sender_id, sender_device_id, kind, content, content_text, hlc, created_at, origin,
       recalled_at, recalled_by, recalled_by_kind
FROM messages
WHERE id = ?;
