-- name: InsertOutbox :exec
INSERT INTO outbox (task_id, queue, kind, payload, created_at)
VALUES (?, ?, ?, ?, ?);

-- name: LockOutboxBatch :many
-- 取一批待投递的任务并锁住；别的投递协程跳过这些行（SKIP LOCKED），同一行不会同时被两个协程投递。
SELECT id, task_id, queue, kind, payload, created_at
FROM outbox
ORDER BY id
LIMIT ?
FOR UPDATE SKIP LOCKED;

-- name: DeleteOutbox :exec
DELETE FROM outbox
WHERE id IN (sqlc.slice('ids'));

-- name: CountOutbox :one
SELECT COUNT(*) FROM outbox;

-- name: OldestOutbox :one
SELECT created_at
FROM outbox
ORDER BY id
LIMIT 1;
