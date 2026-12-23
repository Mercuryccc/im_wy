-- 文件库空间（技术设计「数据模型」spaces，docs/api/http/spaces.md「空间」）。owner_ref 是部门、会话（群）或用户的 ID，
-- 每个部门、群、人各最多一个空间。used_bytes 含历史版本和回收站里的文件；改空间内容的操作都先锁住这一行。
-- 技术设计里的 state、dissolved_owner_id 不建列：状态和群解散时的群主按部门、群、账号的当前数据算，不会漏更新。
CREATE TABLE spaces (
  id          BIGINT      NOT NULL AUTO_INCREMENT,
  kind        VARCHAR(8)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'dept、group、personal',
  owner_ref   BIGINT      NOT NULL,
  quota_bytes BIGINT      NOT NULL,
  used_bytes  BIGINT      NOT NULL DEFAULT 0,
  created_at  DATETIME(3) NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_spaces_owner (kind, owner_ref)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
