-- 吊销列表的版本号（docs/api/offline.md「吊销」）。技术设计之外补的表，只有 id = 1 一行，第一次吊销时插入。
CREATE TABLE ca_state (
  id         TINYINT     NOT NULL,
  crl_number BIGINT      NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  PRIMARY KEY (id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
