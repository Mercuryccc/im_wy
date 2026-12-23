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
