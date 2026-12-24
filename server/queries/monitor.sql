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

-- name: AuditVerifyResults :many
-- 已经结束的哈希链校验，从新到旧。
SELECT id, status, stats FROM job_runs
WHERE kind = 'audit_verify' AND status <> 'running' AND id < sqlc.arg(before)
ORDER BY id DESC
LIMIT ?;

-- name: AccountCounts :many
-- 账号按来源和状态的个数；never 是从未登录、也没有锁定的（同后台人员列表的“待激活”），locked 是正锁定的。
SELECT source, status, COUNT(*) AS n,
  CAST(COALESCE(SUM(last_login_at IS NULL AND (locked_until IS NULL OR locked_until <= sqlc.arg(now))), 0) AS SIGNED) AS never,
  CAST(COALESCE(SUM(locked_until > sqlc.arg(now)), 0) AS SIGNED) AS locked
FROM users
GROUP BY source, status
ORDER BY source, status;

-- name: MessageCounts :one
-- 今天和最近几分钟写入的消息数，不含系统消息。
SELECT CAST(COALESCE(SUM(created_at >= sqlc.arg(today)), 0) AS SIGNED) AS today, CAST(COALESCE(SUM(created_at >= sqlc.arg(recent)), 0) AS SIGNED) AS recent
FROM messages
WHERE created_at >= sqlc.arg(since) AND kind <> 'system';

-- name: CountPendingRegs :one
SELECT COUNT(*) FROM registrations WHERE status = 'pending';

-- name: DeviceVersions :many
SELECT platform, client_version FROM devices WHERE id IN (sqlc.slice(ids));

-- name: MessagesByHour :many
-- 从 since（整点）起每小时写入的消息数，不含系统消息；hour 是第几个小时，从 0 起。
SELECT CAST(TIMESTAMPDIFF(HOUR, sqlc.arg(since), created_at) AS SIGNED) AS hour, COUNT(*) AS n
FROM messages
WHERE created_at >= sqlc.arg(since) AND kind <> 'system'
GROUP BY hour;

-- name: FinishedJobRuns :many
SELECT kind, status, finished_at, summary, error FROM job_runs
WHERE finished_at >= ?
ORDER BY finished_at DESC, id DESC
LIMIT ?;

-- name: FiringAlerts :many
SELECT * FROM alerts WHERE status = 'firing' ORDER BY fired_at DESC, id DESC;

-- name: InsertAlert :execlastid
-- 同一个告警已经有一行没恢复的（上次写进去了，只是没等到结果），就更新它，返回它的 ID。
INSERT INTO alerts (kind, subject, tone, title, detail, nonce, status, fired_at, last_seen_at, resolved_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE id = LAST_INSERT_ID(id), tone = VALUES(tone), title = VALUES(title), detail = VALUES(detail), last_seen_at = VALUES(last_seen_at);

-- name: UpdateAlert :exec
UPDATE alerts SET tone = ?, title = ?, detail = ?, status = ?, last_seen_at = ?, resolved_at = ? WHERE id = ?;

-- name: DeleteAlertsBefore :execrows
DELETE FROM alerts WHERE resolved_at < ? LIMIT 5000;

-- name: AlertsToNotify :many
-- 还要通知的告警：开始、升级为 bad、恢复。
SELECT * FROM alerts
WHERE (status = 'firing' AND (notified_tone = '' OR (tone = 'bad' AND notified_tone = 'warn')))
   OR (status = 'resolved' AND notified_tone <> 'resolved')
ORDER BY id;

-- name: SetAlertNotified :exec
UPDATE alerts SET notified_tone = ? WHERE id = ?;

-- name: AlertRecipients :many
SELECT u.id, u.display_name FROM user_roles r JOIN users u ON u.id = r.user_id
WHERE r.role = 'sysadmin' AND u.status = 'active'
ORDER BY u.id;

-- name: PageAlerts :many
-- 正在告警的在前，然后按开始时间从新到旧；kind、status 为空表示全部。past 为 1 表示正在告警的已经列完。
SELECT * FROM alerts
WHERE (sqlc.arg(kind) = '' OR kind = sqlc.arg(kind)) AND (sqlc.arg(status) = '' OR status = sqlc.arg(status))
  AND ((sqlc.arg(past) = 0 AND status = 'resolved') OR ((sqlc.arg(past) = 0 OR status = 'resolved')
    AND (fired_at < sqlc.arg(cursor_at) OR (fired_at = sqlc.arg(cursor_at) AND id < sqlc.arg(cursor_id)))))
ORDER BY status = 'firing' DESC, fired_at DESC, id DESC
LIMIT ?;

-- name: AlertsFiredSince :many
SELECT * FROM alerts WHERE fired_at >= ? ORDER BY fired_at DESC LIMIT ?;

-- name: AlertsResolvedSince :many
SELECT * FROM alerts WHERE resolved_at >= ? ORDER BY resolved_at DESC LIMIT ?;

-- name: ClusterStatus :one
SELECT * FROM cluster_status WHERE id = 1;

-- name: LockClusterStatus :one
SELECT report, first_at FROM cluster_status WHERE id = 1 FOR UPDATE;

-- name: SaveClusterStatus :exec
INSERT INTO cluster_status (report, first_at, received_at) VALUES (sqlc.arg(report), sqlc.arg(now), sqlc.arg(now))
ON DUPLICATE KEY UPDATE report = sqlc.arg(report), received_at = sqlc.arg(now);

-- name: InsertMonitorEvent :execrows
-- 同一个 ref 的已经有了时不写，返回 0。
INSERT IGNORE INTO monitor_events (at, source, tone, title, detail, ref) VALUES (?, ?, ?, ?, ?, ?);

-- name: MonitorEventsSince :many
SELECT * FROM monitor_events WHERE at >= ? ORDER BY at DESC, id DESC LIMIT ?;

-- name: DeleteMonitorEventsBefore :execrows
DELETE FROM monitor_events WHERE at < ? ORDER BY at LIMIT 5000;

-- name: InsertBackup :execlastid
-- 重复登记的返回原来那条的 ID。
INSERT INTO backups (kind, status, host, created_at, started_at, log_tail) VALUES (?, 'running', ?, ?, ?, '')
ON DUPLICATE KEY UPDATE id = LAST_INSERT_ID(id);

-- name: GetBackup :one
SELECT * FROM backups WHERE id = ?;

-- name: LockBackup :one
SELECT * FROM backups WHERE id = ? FOR UPDATE;

-- name: LockRunningBackupsBefore :many
SELECT * FROM backups WHERE status = 'running' AND started_at < ? FOR UPDATE;

-- name: SaveBackup :exec
UPDATE backups
SET status = ?, finished_at = ?, progress = ?, phase = ?, snapshot_id = ?, added_bytes = ?, total_bytes = ?, verified = ?, error = ?, log_tail = ?
WHERE id = ?;

-- name: PageBackups :many
-- 从新到旧，不取日志。
SELECT id, kind, status, host, created_at, started_at, finished_at, progress, phase, snapshot_id, added_bytes, total_bytes, verified, error, LEFT(log_tail, 0) AS log_tail
FROM backups
WHERE started_at < sqlc.arg(cursor_at) OR (started_at = sqlc.arg(cursor_at) AND id < sqlc.arg(cursor_id))
ORDER BY started_at DESC, id DESC
LIMIT ?;

-- name: LastBackup :one
-- 最近一次已结束的备份。
SELECT * FROM backups WHERE status <> 'running' ORDER BY started_at DESC, id DESC LIMIT 1;

-- name: BackupSucceededSince :one
SELECT EXISTS (SELECT 1 FROM backups WHERE status = 'succeeded' AND started_at >= ?) AS ok;
