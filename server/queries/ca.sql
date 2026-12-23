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
