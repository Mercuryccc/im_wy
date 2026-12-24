-- 后台概览的最近事件（docs/api/http/monitor.md「数据存放」）：集群变化、备份结束和 imctl 的运维操作，保留 30 天。
-- 告警和定时任务的事件从各自的表里取，不在这里。
-- ref 是这个事件的标识，同一个事件重复上报时只记一次；没有的为 NULL。
CREATE TABLE monitor_events (
  id     BIGINT       NOT NULL AUTO_INCREMENT,
  at     DATETIME(3)  NOT NULL,
  source VARCHAR(16)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  tone   VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  title  VARCHAR(200) NOT NULL,
  detail VARCHAR(500) NOT NULL DEFAULT '',
  ref    VARCHAR(160) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_monitor_events_ref (ref),
  KEY idx_monitor_events_at (at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
