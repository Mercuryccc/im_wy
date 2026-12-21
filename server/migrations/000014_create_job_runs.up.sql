-- 定时任务的运行记录（docs/api/http/monitor.md「定时任务」「数据存放」）：每次运行一行，保留 180 天，由 task 模块每天清理。
-- scheduled_for 是定时触发对应的日期（服务器本地时间），手动和 imctl 触发为 NULL；(kind, scheduled_for) 唯一，
-- 同一天的定时任务只投递一次（Redis 锁丢了、两个调度器同时运行也不会重复）。monitor.md 的列表里原来没有这一列。
-- trigger 是 MySQL 保留字，要加反引号。stats 总是写 JSON 对象，不为 NULL。
CREATE TABLE job_runs (
  id            BIGINT        NOT NULL AUTO_INCREMENT,
  kind          VARCHAR(64)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `trigger`     VARCHAR(16)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  operator_id   BIGINT        NULL,
  scheduled_for DATE          NULL,
  status        VARCHAR(16)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  started_at    DATETIME(3)   NOT NULL,
  finished_at   DATETIME(3)   NULL,
  progress      INT           NULL,
  summary       VARCHAR(500)  NOT NULL DEFAULT '',
  stats         JSON          NOT NULL,
  error         VARCHAR(1000) NOT NULL DEFAULT '',
  PRIMARY KEY (id),
  UNIQUE KEY uk_job_runs_schedule (kind, scheduled_for),
  KEY idx_job_runs_kind (kind, started_at),
  KEY idx_job_runs_started (started_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
