-- 应用访问令牌（技术设计「数据模型」app_tokens，docs/api/open.md「换令牌」）。只存哈希；过期的在同一应用下次换令牌时删除。
CREATE TABLE app_tokens (
  token_hash BINARY(32)  NOT NULL COMMENT '令牌的 SHA-256',
  app_id     BIGINT      NOT NULL COMMENT 'apps.id',
  expires_at DATETIME(3) NOT NULL,
  PRIMARY KEY (token_hash),
  KEY idx_app_tokens_app (app_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
