-- 已完成的异步任务（「即时通讯 · Redis 与异步任务框架」）：消费者在处理任务的同一事务里写一行，
-- 同一任务重复投递（发布后没来得及删 outbox、消费到一半进程被杀、确认没送到）时查到就跳过，只生效一次。
-- 保留 30 天，由 task 模块每天清理（待确认：保留时长）。
CREATE TABLE task_done (
  task_id BINARY(16)  NOT NULL,
  kind    VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  done_at DATETIME(3) NOT NULL,
  PRIMARY KEY (task_id),
  KEY idx_task_done_done_at (done_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
