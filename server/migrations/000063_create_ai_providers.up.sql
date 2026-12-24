-- AI 模型提供方（技术设计「数据模型」ai_providers，docs/api/http/ai.md「模型提供方」）。密钥用主密钥加密，只写不读。
-- api_key_last4、use_proxy、created_at、updated_at、updated_by 是技术设计之外补的列（提供方对象有这些字段）。
CREATE TABLE ai_providers (
  id              BIGINT          NOT NULL AUTO_INCREMENT,
  name            VARCHAR(32)     NOT NULL,
  kind            VARCHAR(8)      CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'intranet 内网平台，public 第三方公网',
  base_url        VARCHAR(2048)   NOT NULL,
  api_key_enc     VARBINARY(2048) NOT NULL DEFAULT '' COMMENT '没有密钥时为空',
  api_key_last4   VARCHAR(4)      CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '' COMMENT '密钥太短时不存',
  models          JSON            NOT NULL COMMENT '可用的模型名',
  max_concurrency INT             NOT NULL,
  timeout_s       INT             NOT NULL COMMENT '等待首个输出片段的超时，秒',
  use_proxy       BOOLEAN         NOT NULL DEFAULT FALSE,
  enabled         BOOLEAN         NOT NULL DEFAULT FALSE,
  created_at      DATETIME(3)     NOT NULL,
  updated_at      DATETIME(3)     NOT NULL,
  updated_by      BIGINT          NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_ai_providers_name (name)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
