-- 统一认证（server/internal/sso）。

-- name: SSOKeys :many
-- 还能验签的签名密钥，正在用的排第一。
SELECT kid, private_enc, created_at, expires_at FROM sso_keys WHERE expires_at IS NULL OR expires_at > ?
ORDER BY expires_at IS NULL DESC, created_at DESC, kid DESC;

-- name: InsertSSOKey :exec
INSERT INTO sso_keys (kid, private_enc, created_at) VALUES (?, ?, ?);
