-- 待投递到 RabbitMQ 的异步任务（技术设计「数据模型」outbox、「关键取舍」后台任务走消息队列）：
-- 业务代码在自己的事务里写一行，提交后由投递协程发布，收到发布确认后删除这一行。
-- task_id 是任务 ID：消费者按它幂等，死信重新投递时沿用原来的 ID。
-- queue 是队列短名（不含前缀，如 search.index），kind 是任务类型（如 search.index_message）：
-- 技术设计的 topic 拆成了这两列；收到确认就删行，所以没有 published_at。
CREATE TABLE outbox (
  id         BIGINT      NOT NULL AUTO_INCREMENT,
  task_id    BINARY(16)  NOT NULL,
  queue      VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  kind       VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  payload    JSON        NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
