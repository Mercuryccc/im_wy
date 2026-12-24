-- AI 助手（server/internal/ai）。

-- name: AIProviders :many
SELECT * FROM ai_providers ORDER BY id;

-- name: LockAIProviders :many
-- 改提供方以前先锁住全部，同时来的修改依次进行。
SELECT * FROM ai_providers ORDER BY id FOR UPDATE;

-- name: InsertAIProvider :execlastid
INSERT INTO ai_providers (name, kind, base_url, models, max_concurrency, timeout_s, use_proxy, enabled, created_at, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, sqlc.arg(at), sqlc.arg(at), ?);

-- name: UpdateAIProvider :exec
UPDATE ai_providers SET name = ?, base_url = ?, models = ?, max_concurrency = ?, timeout_s = ?, use_proxy = ?, enabled = ?, updated_at = ?, updated_by = ?
WHERE id = ?;

-- name: SetAIProviderKey :exec
UPDATE ai_providers SET api_key_enc = ?, api_key_last4 = ? WHERE id = ?;

-- name: DeleteAIProvider :exec
DELETE FROM ai_providers WHERE id = ?;

-- name: ClearAIProxy :exec
-- 清空出网代理时，原来经代理的改为直连。
UPDATE ai_providers SET use_proxy = FALSE WHERE use_proxy;
