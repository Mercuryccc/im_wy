-- name: GetOrgState :one
SELECT seq, full_seq
FROM org_state
WHERE id = 1;

-- name: NextOrgSeq :execlastid
-- 取下一个组织变更序号：LAST_INSERT_ID(expr) 让新值作为 LastInsertId 返回。
-- 行锁到事务结束，所以并发的变更依次取号、依次提交，读到某个 seq 时，号更小的变更都已提交。
INSERT INTO org_state (id, seq, full_seq)
VALUES (1, LAST_INSERT_ID(1), 0)
ON DUPLICATE KEY UPDATE seq = LAST_INSERT_ID(seq + 1);

-- name: NextOrgSeqFull :execlastid
-- 同 NextOrgSeq，并把 full_seq 记为这个新号：之前的版本一律要全量同步。
INSERT INTO org_state (id, seq, full_seq)
VALUES (1, LAST_INSERT_ID(1), 1)
ON DUPLICATE KEY UPDATE full_seq = seq + 1, seq = LAST_INSERT_ID(seq + 1);

-- name: ListDepartments :many
-- 含已删除的部门（增量同步要把它们放进 removed_dept_ids）。
-- leader_ids 可为 NULL，而生成的 json.RawMessage 读不了 NULL，所以 NULL 读成空数组（两个参数都是 JSON 类型，结果也是）。
SELECT id, parent_id, name, sort, COALESCE(leader_ids, JSON_ARRAY()) AS leader_ids, org_seq, deleted_at
FROM departments
ORDER BY id;

-- name: ListOrgUsers :many
SELECT id, username, display_name, status, source, phone, extension, office, signature, org_seq, avatar_file_id, avatar_ver
FROM users
ORDER BY id;

-- name: ListUserDepartments :many
SELECT user_id, dept_id, title, is_primary, sort
FROM user_departments
ORDER BY user_id, dept_id;

-- name: ListVisibilityRules :many
-- scope 可为 NULL（dept_isolation），同上读成空对象。
SELECT id, kind, subject, COALESCE(scope, JSON_OBJECT()) AS scope, enabled, updated_at
FROM visibility_rules
ORDER BY id;

-- name: LockUserProfile :one
-- 在事务里读出并锁住本人可改的资料。
SELECT signature, extension
FROM users
WHERE id = ?
FOR UPDATE;

-- name: UpdateUserProfile :exec
UPDATE users
SET signature = ?, extension = ?, org_seq = ?, updated_at = ?
WHERE id = ?;

-- name: LockUserAvatar :one
SELECT avatar_file_id, avatar_ver
FROM users
WHERE id = ?
FOR UPDATE;

-- name: UpdateUserAvatar :exec
UPDATE users
SET avatar_file_id = ?, avatar_ver = ?, org_seq = ?, updated_at = ?
WHERE id = ?;

-- name: LockOrgState :exec
-- 锁住变更序号行但不取号：写组织数据的事务一开始就锁它，依次进行，校验（工号、手机号重复，管理范围）就没有竞态。
-- 要在锁人员行之前调用，全部写组织数据的事务顺序一致才不会死锁。
INSERT INTO org_state (id, seq, full_seq)
VALUES (1, 0, 0)
ON DUPLICATE KEY UPDATE id = id;

-- name: TouchDepartments :exec
UPDATE departments
SET org_seq = sqlc.arg(org_seq)
WHERE id IN (sqlc.slice(ids));
