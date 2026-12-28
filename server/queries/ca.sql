-- 设备证书和吊销列表（server/internal/ca）。

-- name: ShareSession :one
-- 会话还有效时共享锁住它到事务结束：签发证书期间，让这个终端下线的事务要等签发完，再把新证书一起吊销。
SELECT id
FROM sessions
WHERE id = ? AND revoked_at IS NULL AND expires_at > ?
FOR SHARE;

-- name: InsertDeviceCert :exec
INSERT INTO device_certs (serial, user_id, device_id, public_key, issuer, not_before, not_after, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: SetDeviceCert :exec
UPDATE devices
SET cert_serial = ?, cert_expires_at = ?, updated_at = ?
WHERE id = ?;

-- name: GetDeviceCert :one
SELECT serial, user_id, device_id, public_key, issuer, not_before, not_after, revoked_at, revoke_reason, created_at
FROM device_certs
WHERE serial = ?;

-- name: GetSessionDevice :one
SELECT user_id, device_id
FROM sessions
WHERE id = ?;

-- name: RevokeDeviceCerts :execrows
-- 吊销终端全部还能用（没过宽限期）的证书；已吊销的不变。
UPDATE device_certs
SET revoked_at = ?, revoke_reason = ?
WHERE user_id = ? AND device_id = ? AND revoked_at IS NULL AND not_after > ?;

-- name: BumpCRL :exec
INSERT INTO ca_state (id, crl_number, updated_at)
VALUES (1, 1, ?)
ON DUPLICATE KEY UPDATE crl_number = crl_number + 1, updated_at = VALUES(updated_at);

-- name: GetCRLState :one
SELECT crl_number, updated_at
FROM ca_state
WHERE id = 1;

-- name: ListRevokedCerts :many
SELECT serial, user_id, device_id, revoked_at, revoke_reason
FROM device_certs
WHERE not_after > ? AND revoked_at IS NOT NULL
ORDER BY revoked_at, serial;

-- name: SetDeviceP2P :exec
-- 终端建连时上报的局域网地址（没有时为 NULL）和直连端口。
UPDATE devices
SET lan_addrs = ?, p2p_port = ?, updated_at = ?
WHERE id = ?;

-- name: ListP2PDevices :many
-- 参与降级、有没吊销的当前证书的终端；到期时间早于参数的不要（很久没用过的）。
SELECT d.id, d.user_id, d.platform, CAST(COALESCE(d.lan_addrs, '[]') AS JSON) AS lan_addrs, d.p2p_port, d.last_seen_at, c.serial, c.not_after, c.issuer
FROM devices d
JOIN device_certs c ON c.serial = d.cert_serial
WHERE d.platform IN (sqlc.slice('platforms')) AND d.cert_expires_at > sqlc.arg('expires_after') AND c.revoked_at IS NULL;

-- name: ListGroupMembers :many
-- 全部普通群的在会话中的成员。部门群不算：根部门的群里是全单位的人，按同群下发会把隐藏、隔离的人的地址发给所有人。
SELECT m.conv_id, m.user_id
FROM conversation_members m
JOIN conversations c ON c.id = m.conv_id
WHERE c.type = 'group' AND c.dept_id IS NULL AND m.status = 'active'
ORDER BY m.conv_id, m.user_id;

-- name: ListMembersOfGroups :many
SELECT m.conv_id, m.user_id
FROM conversation_members m
JOIN conversations c ON c.id = m.conv_id
WHERE c.type = 'group' AND c.dept_id IS NULL AND m.status = 'active' AND m.conv_id IN (sqlc.slice('conv_ids'))
ORDER BY m.conv_id, m.user_id;

-- name: RevokeUserCerts :execrows
-- 吊销账号全部还能用的证书，含现在没有登录的终端的；device_id 不为空时只吊销这一个终端的。
UPDATE device_certs
SET revoked_at = sqlc.arg(revoked_at), revoke_reason = sqlc.arg(revoke_reason)
WHERE user_id = sqlc.arg(user_id) AND (sqlc.arg(device_id) = '' OR device_id = sqlc.arg(device_id))
  AND revoked_at IS NULL AND not_after > sqlc.arg(not_after);

-- name: ClearUserDeviceCerts :exec
UPDATE devices
SET cert_serial = NULL, cert_expires_at = NULL, updated_at = sqlc.arg(updated_at)
WHERE user_id = sqlc.arg(user_id) AND (sqlc.arg(device_id) = '' OR id = sqlc.arg(device_id)) AND cert_serial IS NOT NULL;
