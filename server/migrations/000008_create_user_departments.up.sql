-- 人员所属部门（技术设计「数据模型」user_departments），一人可属于多个部门，其中正好一个是主部门。
-- 所属关系变化时，写入方给人员行和涉及的部门（含各级上级）都取新的 org_seq，见 internal/org 的 Store 注释。
CREATE TABLE user_departments (
  user_id    BIGINT      NOT NULL,
  dept_id    BIGINT      NOT NULL,
  title      VARCHAR(32) NOT NULL DEFAULT '' COMMENT '在该部门的职务',
  is_primary BOOLEAN     NOT NULL DEFAULT FALSE,
  sort       INT         NOT NULL DEFAULT 0 COMMENT '在该部门成员里的排序，小的在前',
  org_seq    BIGINT      NOT NULL DEFAULT 0,
  PRIMARY KEY (user_id, dept_id),
  KEY idx_user_departments_dept (dept_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
