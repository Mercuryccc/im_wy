-- 等着推给在线终端的消息。im-worker 没有网关，它以应用身份写的消息（公告助手、系统通知）在同一事务里记到这里，
-- im-server 每秒取走、推送后删除（server/internal/im/pushes.go）。不经 Redis 或 RabbitMQ：它们出故障时的告警也要能推到。
-- 没推到不丢消息：终端靠 sync.msgs 补齐。技术设计没写这一步怎么做，这张表是补的。
CREATE TABLE message_pushes (
  id      BIGINT NOT NULL AUTO_INCREMENT,
  conv_id BIGINT NOT NULL,
  seq     BIGINT NOT NULL,
  PRIMARY KEY (id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
