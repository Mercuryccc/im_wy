-- 模型名分大小写、全角半角：按模型统计时，只差大小写的不能并成一个（docs/api/http/ai.md「用量」）。
ALTER TABLE ai_usage MODIFY model VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL;
