-- 单点登录会话（技术设计「数据模型」sso_sessions，docs/api/sso.md「单点登录会话」）。apps 是 JSON，只存不查。
CREATE TABLE sso_sessions (
  id           BINARY(16)  NOT NULL COMMENT '随机数，十六进制写法就是给接入系统的 sid',
  token_hash   BINARY(32)  NOT NULL COMMENT 'Cookie im_sso 的 SHA-256',
  user_id      BIGINT      NOT NULL,
  via          VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT '建立方式：password 统一登录页，chat 浏览器端登录聊天，workbench 工作台',
  device_id    VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NULL COMMENT '记在哪个聊天终端下，它下线时一起结束',
  created_at   DATETIME(3) NOT NULL,
  auth_at      DATETIME(3) NOT NULL COMMENT '登录时间：最近一次输入密码，或从工作台打开',
  expires_at   DATETIME(3) NOT NULL COMMENT '从登录时间算起，不顺延',
  last_seen_at DATETIME(3) NOT NULL COMMENT '建立时，或最近一次用它登录接入系统',
  apps         JSON        NOT NULL COMMENT '登录过的接入系统，单点退出时逐个通知',
  revoked_at   DATETIME(3) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_sso_sessions_token (token_hash),
  KEY idx_sso_sessions_user (user_id),
  KEY idx_sso_sessions_expires (expires_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
