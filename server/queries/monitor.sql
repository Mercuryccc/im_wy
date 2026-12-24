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
