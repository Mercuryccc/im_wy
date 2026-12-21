-- 通讯录可见性例外（技术设计「数据模型」visibility_rules；规则见 docs/api/http/org.md「可见性规则」）。
-- subject：dept_isolation 是互相隔离的两个部门 ID，user_hidden 是被隐藏的人的用户 ID（JSON 数组）。
-- scope：user_hidden 是能看到他们的范围 {"dept_ids": [...], "user_ids": [...]}，dept_isolation 为 NULL。两列只存不查。
-- enabled、created_at、updated_at 是技术设计之外补的列（后台规则对象有“是否生效”和修改时间）。
CREATE TABLE visibility_rules (
  id         BIGINT      NOT NULL AUTO_INCREMENT,
  kind       VARCHAR(16) NOT NULL COMMENT 'dept_isolation 或 user_hidden',
  subject    JSON        NOT NULL,
  scope      JSON        NULL,
  enabled    BOOLEAN     NOT NULL DEFAULT TRUE,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  PRIMARY KEY (id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
