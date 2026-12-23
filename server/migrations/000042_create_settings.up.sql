-- 系统参数：一组设置一行，值是整组的 JSON（有哪些组见 internal/settings）。没有这一行的用默认值。
-- 技术设计里的列名 key 是 MySQL 的保留字，用 name。
CREATE TABLE settings (
  name       VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'login、messages、fields',
  value      JSON        NOT NULL,
  updated_by BIGINT      NOT NULL COMMENT '最后修改的管理员',
  updated_at DATETIME(3) NOT NULL,
  PRIMARY KEY (name)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
