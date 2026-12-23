-- 操作日志（internal/audit）。应用的数据库账号对 audit_log 只有插入和查询权限，这里不能有 UPDATE；
-- DELETE 只给 imctl audit prune 用，它连的是单独的账号。

-- name: LastAuditLog :one
SELECT id, hash FROM audit_log ORDER BY id DESC LIMIT 1;

-- name: InsertAuditLog :exec
INSERT INTO audit_log (id, at, actor_role, actor_id, action, target, target_label, summary, detail, ip, prev_hash, hash)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: AuditLogBatch :many
-- 校验哈希链时按 id 顺序分批读。
SELECT * FROM audit_log WHERE id > sqlc.arg(after_id) AND id <= sqlc.arg(to_id) ORDER BY id LIMIT ?;

-- name: FirstAuditLogSince :one
-- 从最旧的往后找第一条还在保留期内的。不按 at 取边界：时钟错过的个别日志不能让它前面没到期的也被删。
SELECT id FROM audit_log WHERE at >= ? ORDER BY id LIMIT 1;

-- name: DeleteAuditLogsTo :execrows
-- 只给 imctl audit prune 用。
DELETE FROM audit_log WHERE id <= ? ORDER BY id LIMIT 5000;

-- name: ListAuditVerifies :many
-- 哈希链校验的运行记录，正在运行的在前，其余从新到旧。
SELECT j.*, COALESCE(u.display_name, '') AS operator_name
FROM job_runs j LEFT JOIN users u ON u.id = j.operator_id
WHERE j.kind = 'audit_verify'
ORDER BY j.status = 'running' DESC, j.id DESC
LIMIT ?;
