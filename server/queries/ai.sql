-- AI 助手（server/internal/ai）。

-- name: AIProviders :many
SELECT * FROM ai_providers ORDER BY id;

-- name: LockAIProviders :many
-- 改提供方、改能力路由都先锁住全部提供方：被路由引用的提供方和模型不会同时被删掉。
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

-- name: AIRoutes :many
SELECT * FROM ai_routes;

-- name: PutAIRoute :exec
INSERT INTO ai_routes (feature, primary_model, fallback_model, selectable_models, allow_public, public_scope, public_dept_ids, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE primary_model = VALUES(primary_model), fallback_model = VALUES(fallback_model), selectable_models = VALUES(selectable_models),
  allow_public = VALUES(allow_public), public_scope = VALUES(public_scope), public_dept_ids = VALUES(public_dept_ids), updated_at = VALUES(updated_at), updated_by = VALUES(updated_by);

-- name: InsertAIUsage :execlastid
INSERT INTO ai_usage (user_id, feature, provider_id, model, tokens_in, tokens_out, is_public, status, quota_hit, ttft_ms, latency_ms, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: FinishAIUsage :exec
-- 公网的调用在发出以前就记了，结束时补上结果。
UPDATE ai_usage SET tokens_in = ?, tokens_out = ?, status = ?, ttft_ms = ?, latency_ms = ?, created_at = ? WHERE id = ?;

-- name: InsertAIPublicLog :exec
INSERT INTO ai_public_logs (usage_id, request, response, created_at) VALUES (?, ?, '', ?);

-- name: FinishAIPublicLog :exec
UPDATE ai_public_logs SET response = ? WHERE usage_id = ?;

-- name: HasExpiredAIPublicLogs :one
SELECT EXISTS (SELECT 1 FROM ai_public_logs WHERE ai_public_logs.created_at < ?) AS found;

-- name: DeleteAIPublicLogs :execrows
-- 保留期清理用，从最早的删起。
DELETE FROM ai_public_logs WHERE created_at < ? ORDER BY created_at LIMIT ?;

-- name: AITokensSince :one
-- 某人从 since 起用掉的 token，输入加输出；后台测试连接不算。
SELECT CAST(COALESCE(SUM(tokens_in + tokens_out), 0) AS SIGNED) AS used FROM ai_usage WHERE user_id = ? AND created_at >= sqlc.arg(since) AND feature <> 'test';
