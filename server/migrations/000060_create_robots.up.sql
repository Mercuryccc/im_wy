-- 群机器人（技术设计「数据模型」robots，docs/api/hooks.md，docs/api/http/apps.md「群主和群管理员：群机器人」）。
-- 删除的留着记录，群里的历史消息还要显示它的名称。ip_allowlist 是 JSON，只存不查。
CREATE TABLE robots (
  id                BIGINT         NOT NULL AUTO_INCREMENT,
  conv_id           BIGINT         NOT NULL COMMENT '所在群',
  name              VARCHAR(16)    NOT NULL,
  description       VARCHAR(32)    NOT NULL DEFAULT '',
  format            VARCHAR(8)     CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'native、wecom、dingtalk',
  key_hash          BINARY(32)     NULL COMMENT 'Webhook 地址里那段 key 的 SHA-256；删除后为空',
  sign_secret_enc   VARBINARY(255) NULL COMMENT '签名密钥，没开启签名时为空',
  ip_allowlist      JSON           NOT NULL,
  created_by        BIGINT         NOT NULL,
  created_at        DATETIME(3)    NOT NULL,
  updated_at        DATETIME(3)    NOT NULL,
  disabled_at       DATETIME(3)    NULL,
  disabled_by_admin BOOLEAN        NOT NULL DEFAULT FALSE COMMENT '系统管理员停用的，群里不能自己启用',
  deleted_at        DATETIME(3)    NULL,
  last_pushed_at    DATETIME(3)    NULL,
  pushed_day        DATE           NULL COMMENT '最近推送的那一天，按服务器时区',
  pushed_count      INT            NOT NULL DEFAULT 0 COMMENT '那一天推送的条数',
  PRIMARY KEY (id),
  UNIQUE KEY uk_robots_key (key_hash),
  KEY idx_robots_conv (conv_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
