-- 管理角色（技术设计「数据模型」user_roles）：sysadmin 的 dept_id 为 0；dept_admin 的 dept_id 是被任命的部门，管理范围含其下级部门。
CREATE TABLE user_roles (
  user_id    BIGINT      NOT NULL,
  role       VARCHAR(16) NOT NULL COMMENT 'sysadmin 或 dept_admin',
  dept_id    BIGINT      NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, role, dept_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
