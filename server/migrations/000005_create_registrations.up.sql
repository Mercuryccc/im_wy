-- 自助注册申请（技术设计「数据模型」registrations），与账号分开，审核通过才建账号；一个工号只有一份申请。
-- reviewer_role 是技术设计之外补的列：申请进度要显示审核人当时的角色。
CREATE TABLE registrations (
  id            BIGINT       NOT NULL AUTO_INCREMENT,
  username      VARCHAR(64)  NOT NULL,
  display_name  VARCHAR(32)  NOT NULL,
  phone         VARCHAR(11)  NOT NULL,
  dept_id       BIGINT       NOT NULL,
  title         VARCHAR(32)  NOT NULL DEFAULT '',
  note          VARCHAR(200) NOT NULL DEFAULT '',
  password_hash VARCHAR(255) NOT NULL,
  status        VARCHAR(16)  NOT NULL COMMENT 'pending、approved、rejected',
  platform      VARCHAR(16)  NOT NULL DEFAULT '',
  ip            VARCHAR(45)  NOT NULL DEFAULT '' COMMENT '最近一次提交的来源 IP',
  submitted_at  DATETIME(3)  NOT NULL,
  reviewer_id   BIGINT       NULL,
  reviewer_role VARCHAR(16)  NULL,
  reviewed_at   DATETIME(3)  NULL,
  reject_reason VARCHAR(200) NULL,
  user_id       BIGINT       NULL COMMENT '通过后开通的账号',
  PRIMARY KEY (id),
  UNIQUE KEY uk_registrations_username (username),
  KEY idx_registrations_status (status, submitted_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
