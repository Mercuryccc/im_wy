-- 部门树（技术设计「数据模型」departments）。根部门（“本单位”）的 parent_id 为 NULL。
-- path 是物化路径，形如 /1/3/32/，查全部下级部门用前缀匹配。
-- 部门删除不删行，只记 deleted_at，供通讯录增量同步（docs/api/http/org.md「增量的实现」）。
-- leader_ids 是部门领导的用户 ID（JSON 数组，第一个是部门负责人），只存不查。
-- 同级不重名、编号不重复由写入方（「管理后台与审计 · 管理后台接口」）校验：已删除的部门仍留着行，不便用唯一索引。
CREATE TABLE departments (
  id          BIGINT       NOT NULL AUTO_INCREMENT,
  parent_id   BIGINT       NULL,
  name        VARCHAR(32)  NOT NULL,
  path        VARCHAR(512) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  sort        INT          NOT NULL DEFAULT 0 COMMENT '同级排序，小的在前',
  source      VARCHAR(16)  NOT NULL COMMENT 'manual、import',
  external_id VARCHAR(64)  NULL,
  code        VARCHAR(32)  NULL COMMENT '部门编号，如 D-0102',
  leader_ids  JSON         NULL,
  org_seq     BIGINT       NOT NULL DEFAULT 0,
  created_at  DATETIME(3)  NOT NULL,
  updated_at  DATETIME(3)  NOT NULL,
  deleted_at  DATETIME(3)  NULL,
  PRIMARY KEY (id),
  KEY idx_departments_parent (parent_id, sort),
  KEY idx_departments_org_seq (org_seq)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
