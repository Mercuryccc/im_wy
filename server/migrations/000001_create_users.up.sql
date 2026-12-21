-- 用户账号（技术设计「数据模型」users）。本表先建登录要用的列；资料类的列（拼音、手机号、邮箱、分机、办公地点、签名、头像、org_seq 等）
-- 由「账号、组织与登录 · 组织、通讯录与可见性」加列。
-- username 用默认排序规则（不区分大小写），唯一索引因此不允许只差大小写的两个工号；登录时再按原样比对。
CREATE TABLE users (
  id                   BIGINT       NOT NULL AUTO_INCREMENT,
  username             VARCHAR(64)  NOT NULL COMMENT '工号，即登录账号',
  display_name         VARCHAR(32)  NOT NULL COMMENT '姓名',
  password_hash        VARCHAR(255) NOT NULL COMMENT 'Argon2id，PHC 字符串格式',
  status               VARCHAR(16)  NOT NULL DEFAULT 'active' COMMENT 'active 或 disabled',
  failed_count         INT          NOT NULL DEFAULT 0 COMMENT '连续输错密码的次数',
  locked_until         DATETIME(3)  NULL COMMENT '锁定到期时间（UTC）',
  source               VARCHAR(16)  NOT NULL COMMENT 'builtin、manual、import、register',
  must_change_password BOOLEAN      NOT NULL DEFAULT FALSE,
  disabled_reason      VARCHAR(200) NULL,
  disabled_at          DATETIME(3)  NULL,
  last_login_at        DATETIME(3)  NULL,
  created_at           DATETIME(3)  NOT NULL,
  updated_at           DATETIME(3)  NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_users_username (username)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
