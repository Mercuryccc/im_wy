-- 部门空间、群空间里被设为只读的成员（技术设计「数据模型」space_acl，docs/api/http/spaces.md「权限」）。
-- 只存 readonly：空间管理员按部门管理员、群主实时算，不入表。退群、调离部门后保留，再加入仍是只读。
CREATE TABLE space_acl (
  space_id   BIGINT      NOT NULL,
  user_id    BIGINT      NOT NULL,
  perm       VARCHAR(10) CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'readonly',
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (space_id, user_id),
  KEY idx_space_acl_user (user_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
