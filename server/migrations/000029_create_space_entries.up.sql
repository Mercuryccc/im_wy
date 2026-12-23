-- 文件库的目录项：目录和文件（技术设计「数据模型」space_entries，docs/api/http/spaces.md「目录项」）。parent_id 为 0 表示在根目录下。
-- path 是各级上级目录的 ID，根目录下为 /，在 880 下的 881 里为 /880/881/；最多 20 级，判断上下级和共享都用它。
-- name_key 是小写的名称，同一目录下唯一；被直接删除的项改成 NULL，不再占用名称。
-- trash_id 是把它带进回收站的那一项：直接删除的是自己，随目录删除的是那个目录；不在回收站时为 NULL。
-- deleted_at、deleted_by、original_path 只有直接删除的项有。file_id、version、size 是文件当前版本的。
CREATE TABLE space_entries (
  id            BIGINT        NOT NULL AUTO_INCREMENT,
  space_id      BIGINT        NOT NULL,
  parent_id     BIGINT        NOT NULL,
  path          VARCHAR(512)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  is_dir        BOOLEAN       NOT NULL,
  name          VARCHAR(128)  NOT NULL,
  name_key      VARCHAR(128)  CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NULL,
  file_id       BIGINT        NULL,
  version       INT           NOT NULL DEFAULT 0,
  size          BIGINT        NOT NULL DEFAULT 0,
  updated_by    BIGINT        NOT NULL,
  updated_at    DATETIME(3)   NOT NULL,
  trash_id      BIGINT        NULL,
  deleted_at    DATETIME(3)   NULL,
  deleted_by    BIGINT        NULL,
  original_path TEXT          NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_space_entries_name (space_id, parent_id, name_key),
  KEY idx_space_entries_path (space_id, path),
  KEY idx_space_entries_recent (space_id, is_dir, trash_id, updated_at),
  KEY idx_space_entries_trash (trash_id),
  KEY idx_space_entries_deleted (deleted_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
