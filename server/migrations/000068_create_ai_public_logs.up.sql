-- 发往公网模型的请求和回答，都是脱敏以后的（技术设计「数据模型」ai_public_logs，docs/api/http/ai.md「公网：出网、脱敏、敏感词与留存」）。
-- 只存不查：没有查询和导出的接口，日后需要时由运维从数据库导出。按消息的保留期删除。
CREATE TABLE ai_public_logs (
  usage_id   BIGINT      NOT NULL COMMENT 'ai_usage.id，在那里看得到是谁、哪项能力、哪个模型',
  request    JSON        NOT NULL COMMENT '发出的全部内容，发出以前就写好',
  response   MEDIUMTEXT  NOT NULL COMMENT '模型的回答，还原占位符以前的；没有收到或者还没有结束时为空',
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (usage_id),
  KEY idx_ai_public_logs_time (created_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
