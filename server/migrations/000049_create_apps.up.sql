-- 第三方应用和接入统一认证的系统（技术设计「数据模型」apps，docs/api/http/apps.md「应用对象」）。
-- 本系统自带的应用（AI 助手、公告助手、系统通知）写在程序里，不进这张表；它们的 ID 是 1、2、3，登记的应用从 1001 开始，不会重复。
-- 应用密钥用主密钥加密（secret_enc），轮换后旧的留 24 小时（old_secret_enc）。技术设计的 icon 拆成图片和版本号，
-- kinds 由 scopes 算出，不存。created_at、updated_at、disabled_at、secret_last4 是技术设计之外补的列（应用对象有这些字段）。
CREATE TABLE apps (
  id                    BIGINT       NOT NULL AUTO_INCREMENT,
  app_id                VARCHAR(32)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT '凭证里的应用 ID',
  name                  VARCHAR(32)  NOT NULL,
  description           VARCHAR(64)  NOT NULL DEFAULT '',
  contact               VARCHAR(64)  NOT NULL DEFAULT '' COMMENT '对接方',
  icon                  MEDIUMBLOB   NULL COMMENT '128×128 的 PNG',
  icon_version          INT          NOT NULL DEFAULT 0 COMMENT '每换一次加 1，没有图标时为 0',
  scopes                JSON         NOT NULL,
  visible_scope         JSON         NOT NULL,
  group_ids             JSON         NOT NULL COMMENT '可发消息的群',
  ip_allowlist          JSON         NOT NULL,
  redirect_uris         JSON         NOT NULL,
  logout_url            VARCHAR(2048) NOT NULL DEFAULT '',
  home_url              VARCHAR(2048) NOT NULL DEFAULT '',
  sso_protocol          VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '' COMMENT 'oidc、cas',
  oidc_public_client    BOOLEAN      NOT NULL DEFAULT FALSE,
  status                VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'active、disabled',
  secret_enc            VARBINARY(255) NOT NULL,
  secret_last4          CHAR(4)      CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  old_secret_enc        VARBINARY(255) NULL,
  old_secret_expires_at DATETIME(3)  NULL,
  created_by            BIGINT       NOT NULL,
  created_at            DATETIME(3)  NOT NULL,
  updated_at            DATETIME(3)  NOT NULL,
  disabled_at           DATETIME(3)  NULL,
  last_called_at        DATETIME(3)  NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_apps_app_id (app_id),
  UNIQUE KEY uk_apps_name (name)
) ENGINE = InnoDB AUTO_INCREMENT = 1001 DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
