-- 操作日志（internal/audit）。应用的数据库账号对 audit_log 只有插入和查询权限，这里不能有 UPDATE；
-- DELETE 只给 imctl audit prune 用，它连的是单独的账号。

-- name: LastAuditLog :one
SELECT id, hash FROM audit_log ORDER BY id DESC LIMIT 1;

-- name: FirstAuditLogID :one
SELECT id FROM audit_log ORDER BY id LIMIT 1;

-- name: InsertAuditLog :exec
INSERT INTO audit_log (id, at, actor_role, actor_id, action, target, target_label, summary, detail, ip, prev_hash, hash)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: AuditLogBatch :many
-- 校验哈希链时按 id 顺序分批读。
SELECT * FROM audit_log WHERE id > sqlc.arg(after_id) AND id <= sqlc.arg(to_id) ORDER BY id LIMIT ?;

-- name: AuditLogsUpTo :many
-- 从新往旧读 id 及之前的，校验清理后剩下的。
SELECT * FROM audit_log WHERE id <= ? ORDER BY id DESC LIMIT ?;

-- name: FirstAuditLogSince :one
-- 从最旧的往后找第一条还在保留期内的。不按 at 取边界：时钟错过的个别日志不能让它前面没到期的也被删。
SELECT id FROM audit_log WHERE at >= ? ORDER BY id LIMIT 1;

-- name: DeleteAuditLogsTo :execrows
-- 只给 imctl audit prune 用。
DELETE FROM audit_log WHERE id <= ? ORDER BY id LIMIT ?;

-- name: ListAuditLogs :many
-- 从新到旧。没给的条件传空字符串、0 或最宽的时间范围，MySQL 执行时会去掉它们，按给了的条件选索引。
-- all_actors 为 1 表示不限操作人；给了 actor_id 没给身份时只找人。（cursor_at、cursor_id）是上一页最后一条，首页传最大值。姓名、应用和机器人的名称取现在的，系统、imctl 为空。
-- 应用和机器人的身份都是 app，机器人只有推送这一个动作。
SELECT l.*, COALESCE(u.display_name, a.name, r.name, '') AS actor_name
FROM audit_log l
LEFT JOIN users u ON u.id = l.actor_id AND l.actor_role IN ('sysadmin', 'dept_admin', 'user')
LEFT JOIN apps a ON a.id = l.actor_id AND l.actor_role = 'app' AND l.action <> 'open.robot.push'
LEFT JOIN robots r ON r.id = l.actor_id AND l.action = 'open.robot.push'
WHERE (sqlc.arg(all_actors) = 1 OR l.actor_id = sqlc.arg(actor_id))
  AND (sqlc.arg(all_actors) = 1 OR sqlc.arg(actor_role) <> '' OR l.actor_role IN ('sysadmin', 'dept_admin', 'user'))
  AND (sqlc.arg(actor_role) = '' OR l.actor_role = sqlc.arg(actor_role))
  AND (sqlc.arg(action) = '' OR l.action = sqlc.arg(action))
  AND (sqlc.arg(action_like) = '' OR l.action LIKE sqlc.arg(action_like))
  AND (sqlc.arg(target) = '' OR l.target = sqlc.arg(target))
  AND (sqlc.arg(ip) = '' OR l.ip = sqlc.arg(ip))
  AND (sqlc.arg(q) = '' OR INSTR(l.summary, sqlc.arg(q)) > 0 OR INSTR(l.target_label, sqlc.arg(q)) > 0)
  AND l.at >= sqlc.arg(from_at) AND l.at < sqlc.arg(to_at)
  AND l.at <= sqlc.arg(cursor_at) AND (l.at < sqlc.arg(cursor_at) OR l.id < sqlc.arg(cursor_id))
ORDER BY l.at DESC, l.id DESC
LIMIT ?;

-- name: ListAuditVerifies :many
-- 哈希链校验的运行记录，正在运行的在前，其余从新到旧。
SELECT j.*, COALESCE(u.display_name, '') AS operator_name
FROM job_runs j LEFT JOIN users u ON u.id = j.operator_id
WHERE j.kind = 'audit_verify'
ORDER BY j.status = 'running' DESC, j.id DESC
LIMIT ?;

-- name: ListAppRecords :many
-- 从新到旧读和应用有关的日志（调用记录、单点登录记录）。一条退出通知试了几次就有几条日志、target 相同，合并成一条：位置取第一次的 l，内容取最近一次的 r，
-- tries 是一共试了几次（detail 里的 attempts 在重新投递后从 1 重新数）。
-- detail 是键按字典序排好的紧凑 JSON，值里的引号写成 \"，所以按 "result":"success" 找不会认错。应用记在哪里：open. 开头的是 actor_id，
-- sso.login 是 target，其余在 detail 里（app_mark 是 "app_id":ID,）。（cursor_at、cursor_id）是上一页最后一条，首页传最大值。
SELECT l.id, l.at, l.action, l.actor_id, l.target, l.ip, r.summary, r.detail,
  CASE WHEN l.action = 'sso.logout_notify' THEN (SELECT COUNT(*) FROM audit_log x WHERE x.target = l.target AND x.action = 'sso.logout_notify') ELSE 1 END AS tries
FROM audit_log l
JOIN audit_log r ON r.id = CASE WHEN l.action = 'sso.logout_notify' THEN (SELECT MAX(x.id) FROM audit_log x WHERE x.target = l.target AND x.action = 'sso.logout_notify') ELSE l.id END
WHERE l.action IN (sqlc.slice(actions)) AND l.at >= sqlc.arg(from_at) AND l.at < sqlc.arg(to_at)
  AND (l.action <> 'sso.logout_notify' OR l.id = (SELECT MIN(x.id) FROM audit_log x WHERE x.target = l.target AND x.action = 'sso.logout_notify'))
  AND (sqlc.arg(app_id) = 0 OR CASE WHEN l.action LIKE 'open.%' THEN l.actor_id = sqlc.arg(app_id) ELSE l.target = sqlc.arg(app_target) OR INSTR(l.detail, sqlc.arg(app_mark)) > 0 END)
  AND (sqlc.arg(id) = 0 OR l.id = sqlc.arg(id))
  AND (sqlc.arg(result) = '' OR (INSTR(r.detail, '"result":"success"') > 0) = (sqlc.arg(result) = 'success'))
  AND l.at <= sqlc.arg(cursor_at) AND (l.at < sqlc.arg(cursor_at) OR l.id < sqlc.arg(cursor_id))
ORDER BY l.at DESC, l.id DESC
LIMIT ?;

-- name: CountAppRecords :one
-- 同样条件的有多少条，其中多少条没成功。
SELECT COUNT(*) AS total, COUNT(CASE WHEN INSTR(r.detail, '"result":"success"') = 0 THEN 1 END) AS failed
FROM audit_log l
JOIN audit_log r ON r.id = CASE WHEN l.action = 'sso.logout_notify' THEN (SELECT MAX(x.id) FROM audit_log x WHERE x.target = l.target AND x.action = 'sso.logout_notify') ELSE l.id END
WHERE l.action IN (sqlc.slice(actions)) AND l.at >= sqlc.arg(from_at) AND l.at < sqlc.arg(to_at)
  AND (l.action <> 'sso.logout_notify' OR l.id = (SELECT MIN(x.id) FROM audit_log x WHERE x.target = l.target AND x.action = 'sso.logout_notify'))
  AND (sqlc.arg(app_id) = 0 OR CASE WHEN l.action LIKE 'open.%' THEN l.actor_id = sqlc.arg(app_id) ELSE l.target = sqlc.arg(app_target) OR INSTR(l.detail, sqlc.arg(app_mark)) > 0 END)
  AND (sqlc.arg(result) = '' OR (INSTR(r.detail, '"result":"success"') > 0) = (sqlc.arg(result) = 'success'));
