-- 死信（docs/api/http/monitor.md「死信」「数据存放」）：重试用尽的任务由死信消费者从 RabbitMQ 的死信队列转存到这里，
-- 后台从表里读、重新投递或放弃。queue 是完整队列名（如 im.search.index）。
-- 同一条死信消息重复送达时按 (task_id, dead_at) 去重。已处理的保留 30 天，由 task 模块每天清理。
CREATE TABLE dead_tasks (
  id              BIGINT       NOT NULL AUTO_INCREMENT,
  queue           VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  task_kind       VARCHAR(64)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  task_id         BINARY(16)   NOT NULL,
  payload         JSON         NOT NULL,
  summary         VARCHAR(200) NOT NULL DEFAULT '',
  attempts        INT          NOT NULL,
  last_error      VARCHAR(500) NOT NULL DEFAULT '',
  first_failed_at DATETIME(3)  NOT NULL,
  dead_at         DATETIME(3)  NOT NULL,
  status          VARCHAR(16)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'pending',
  handled_by      BIGINT       NULL,
  handled_at      DATETIME(3)  NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_dead_tasks_task (task_id, dead_at),
  KEY idx_dead_tasks_status (status, queue, dead_at),
  KEY idx_dead_tasks_handled (handled_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
