-- 备份记录（docs/api/http/monitor.md「备份」）：由服务器上的 imctl 登记和回写，后台只读；不清理。
-- 同一台服务器、同一个开始时间的只有一条：imctl 没等到响应会再登记一次。
CREATE TABLE backups (
  id          BIGINT       NOT NULL AUTO_INCREMENT,
  kind        VARCHAR(16)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  status      VARCHAR(16)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  host        VARCHAR(64)  NOT NULL,
  created_at  DATETIME(3)  NOT NULL,
  started_at  DATETIME(3)  NOT NULL,
  finished_at DATETIME(3)  NULL,
  progress    INT          NOT NULL DEFAULT 0,
  phase       VARCHAR(64)  NOT NULL DEFAULT '',
  snapshot_id VARCHAR(64)  NOT NULL DEFAULT '',
  added_bytes BIGINT       NOT NULL DEFAULT 0,
  total_bytes BIGINT       NOT NULL DEFAULT 0,
  verified    BOOLEAN      NOT NULL DEFAULT FALSE,
  error       VARCHAR(500) NOT NULL DEFAULT '',
  log_tail    TEXT         NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_backups_start (host, started_at),
  KEY idx_backups_started (started_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
