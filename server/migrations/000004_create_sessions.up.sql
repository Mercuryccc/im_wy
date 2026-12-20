-- 登录会话（技术设计「数据模型」sessions）：一次登录一行，刷新时原地换上新令牌的哈希。
-- id 是 16 字节随机数，也写在刷新令牌里，用来找到会话并识别已换发过的旧令牌；令牌本身只存 SHA-256。
-- user_id、access_hash、access_expires_at、created_at、refreshed_at、revoke_reason 是技术设计之外补的列：
-- 访问令牌也要只存哈希，终端列表要显示登录时间。
CREATE TABLE sessions (
  id                BINARY(16)  NOT NULL,
  device_id         VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  user_id           BIGINT      NOT NULL,
  refresh_hash      BINARY(32)  NOT NULL,
  expires_at        DATETIME(3) NOT NULL COMMENT '刷新令牌到期时间，每次刷新顺延到刷新时刻起 30 天',
  access_hash       BINARY(32)  NOT NULL,
  access_expires_at DATETIME(3) NOT NULL,
  created_at        DATETIME(3) NOT NULL COMMENT '登录时间',
  refreshed_at      DATETIME(3) NULL,
  revoked_at        DATETIME(3) NULL,
  revoke_reason     VARCHAR(32) NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_sessions_access_hash (access_hash),
  KEY idx_sessions_user (user_id),
  KEY idx_sessions_device (device_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
