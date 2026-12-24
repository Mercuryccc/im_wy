-- name: InsertOutbox :exec
INSERT INTO outbox (task_id, queue, kind, payload, created_at)
VALUES (?, ?, ?, ?, ?);

-- name: LockOutboxBatch :many
-- 取一批待投递的任务并锁住；别的投递协程跳过这些行（SKIP LOCKED），同一行不会同时被两个协程投递。
-- skip 是建不了的队列，不能为空列表（NOT IN (NULL) 一条都取不到）。
SELECT id, task_id, queue, kind, payload, created_at
FROM outbox
WHERE queue NOT IN (sqlc.slice('skip'))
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

-- name: OldestOutboxByQueue :many
-- 各队列最早一条还没投递的任务；CAST 只是让生成的代码认出类型。
SELECT queue, CAST(MIN(created_at) AS DATETIME(3)) AS created_at FROM outbox GROUP BY queue;

-- name: TaskDone :one
SELECT COUNT(*) FROM task_done WHERE task_id = ?;

-- name: InsertTaskDone :exec
INSERT INTO task_done (task_id, kind, done_at) VALUES (?, ?, ?);

-- name: DeleteTaskDoneBefore :execrows
DELETE FROM task_done WHERE done_at < ? LIMIT 5000;

-- name: InsertDeadTask :execrows
INSERT IGNORE INTO dead_tasks (queue, task_kind, task_id, payload, summary, attempts, last_error, first_failed_at, dead_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: LockDeadTasksByID :many
SELECT id, queue, task_kind, task_id, payload, status
FROM dead_tasks
WHERE id IN (sqlc.slice('ids'))
FOR UPDATE;

-- name: LockPendingDeadTasksByQueue :many
SELECT id, queue, task_kind, task_id, payload, status
FROM dead_tasks
WHERE status = 'pending' AND queue = ?
ORDER BY id
LIMIT ?
FOR UPDATE;

-- name: MarkDeadTasks :exec
UPDATE dead_tasks
SET status = ?, handled_by = ?, handled_at = ?
WHERE id IN (sqlc.slice('ids'));

-- name: CountPendingDeadByQueue :many
SELECT queue, COUNT(*) AS n
FROM dead_tasks
WHERE status = 'pending'
GROUP BY queue;

-- name: ListDeadTasks :many
SELECT * FROM dead_tasks
WHERE queue = ?
ORDER BY id;

-- name: DeleteTaskDone :exec
DELETE FROM task_done WHERE task_id = ?;

-- name: DeleteHandledDeadTasksBefore :execrows
DELETE FROM dead_tasks WHERE status <> 'pending' AND handled_at < ? LIMIT 5000;

-- name: InsertJobRun :execlastid
INSERT INTO job_runs (kind, `trigger`, operator_id, scheduled_for, status, started_at, stats)
VALUES (?, ?, ?, ?, 'running', ?, JSON_OBJECT());

-- name: GetJobRun :one
SELECT * FROM job_runs WHERE id = ?;

-- name: StartJobRun :exec
UPDATE job_runs SET started_at = ? WHERE id = ? AND status = 'running';

-- name: SetJobRunProgress :exec
UPDATE job_runs SET progress = ? WHERE id = ? AND status = 'running';

-- name: SetJobRunStats :exec
UPDATE job_runs SET stats = ? WHERE id = ? AND status = 'running';

-- name: FinishJobRun :exec
UPDATE job_runs
SET status = ?, finished_at = ?, progress = NULL, summary = ?, stats = ?, error = ?
WHERE id = ? AND status = 'running';

-- name: FailJobRun :exec
-- 任务进了死信，这次运行不会再有结果。
UPDATE job_runs SET status = 'failed', finished_at = ?, progress = NULL, error = ? WHERE id = ? AND status = 'running';

-- name: ReopenJobRun :execrows
-- 死信重新投递，接着运行。
UPDATE job_runs SET status = 'running', finished_at = NULL, error = '' WHERE id = ? AND status = 'failed';

-- name: DeleteJobRunsBefore :execrows
DELETE FROM job_runs WHERE started_at < ? AND status <> 'running' LIMIT 5000;

-- name: RunningJob :one
-- 这种定时任务正在运行（含排队等着运行）的最近一次。
SELECT id FROM job_runs WHERE kind = ? AND status = 'running' ORDER BY id DESC LIMIT 1;
