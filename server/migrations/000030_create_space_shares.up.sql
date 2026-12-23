-- 个人空间里共享给别人的文件夹（docs/api/http/spaces.md「共享给指定的人」）。技术设计没有列这张表，按接口文档补。
CREATE TABLE space_shares (
  entry_id   BIGINT      NOT NULL,
  user_id    BIGINT      NOT NULL,
  space_id   BIGINT      NOT NULL,
  perm       VARCHAR(4)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'view、edit',
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (entry_id, user_id),
  KEY idx_space_shares_user (user_id),
  KEY idx_space_shares_space (space_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
