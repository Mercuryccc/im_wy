-- 运行监控接口的查询（docs/api/http/monitor.md）。

-- name: PageDeadTasks :many
-- 从新到旧；queue 为空表示全部队列。
SELECT d.id, d.queue, d.task_kind, d.summary, d.attempts, d.last_error, d.first_failed_at, d.dead_at, d.status, d.handled_by, d.handled_at,
  COALESCE(u.display_name, '') AS handler
FROM dead_tasks d
LEFT JOIN users u ON u.id = d.handled_by
WHERE d.status = sqlc.arg(status) AND (sqlc.arg(queue) = '' OR d.queue = sqlc.arg(queue))
  AND (d.dead_at < sqlc.arg(cursor_at) OR (d.dead_at = sqlc.arg(cursor_at) AND d.id < sqlc.arg(cursor_id)))
ORDER BY d.dead_at DESC, d.id DESC
LIMIT ?;

-- name: PageJobRuns :many
-- 从新到旧；kind、status 为空表示全部。
SELECT * FROM job_runs
WHERE (sqlc.arg(kind) = '' OR kind = sqlc.arg(kind)) AND (sqlc.arg(status) = '' OR status = sqlc.arg(status))
  AND (started_at < sqlc.arg(cursor_at) OR (started_at = sqlc.arg(cursor_at) AND id < sqlc.arg(cursor_id)))
ORDER BY started_at DESC, id DESC
LIMIT ?;

-- name: LastJobRuns :many
-- 每种定时任务最近的一次运行，含正在运行的。
SELECT * FROM job_runs WHERE id IN (SELECT MAX(id) FROM job_runs GROUP BY kind);
