-- 文件库里每个文件保留的版本，含当前版本，最多 20 个（docs/api/http/spaces.md「历史版本」）。在技术设计「数据模型」的字段之外补 size、restored_from，上传人存为 created_by。
-- 有这张表的一行，文件记录才算登记到了目录：没登记的只有上传人能访问。size 是这个版本的大小，算已用容量用。
CREATE TABLE space_file_versions (
  entry_id      BIGINT      NOT NULL,
  version       INT         NOT NULL,
  file_id       BIGINT      NOT NULL,
  size          BIGINT      NOT NULL,
  created_by    BIGINT      NOT NULL,
  created_at    DATETIME(3) NOT NULL,
  restored_from INT         NOT NULL DEFAULT 0 COMMENT '由旧版本恢复而来时原来的版本号，否则为 0',
  PRIMARY KEY (entry_id, version),
  UNIQUE KEY uk_space_file_versions_file (file_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
