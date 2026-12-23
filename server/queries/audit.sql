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
