-- 每次调用大模型记一行，也用来算每人每天的额度（技术设计「数据模型」ai_usage，docs/api/http/ai.md「额度」）。不记提问和回答的内容。
-- quota_hit、ttft_ms 是技术设计之外补的列（用量统计的触达上限人次、模型服务指标的首字延迟）。一次请求改用备选模型时有两行。
CREATE TABLE ai_usage (
  id          BIGINT       NOT NULL AUTO_INCREMENT,
  user_id     BIGINT       NOT NULL,
  feature     VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'chat、summary、writing、kb；test 为后台测试连接，不算进额度',
  provider_id BIGINT       NOT NULL COMMENT '没有发出请求就被拒绝的为 0',
  model       VARCHAR(128) NOT NULL,
  tokens_in   BIGINT       NOT NULL,
  tokens_out  BIGINT       NOT NULL,
  is_public   BOOLEAN      NOT NULL,
  status      VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'ok、stopped 用户停止、error、blocked 没有发出请求',
  quota_hit   BOOLEAN      NOT NULL DEFAULT FALSE COMMENT '当天用量达到上限时另记的一行，不是一次请求；统计时每人每天算一次',
  ttft_ms     INT          NOT NULL COMMENT '收到首个片段的耗时，没有收到为 0',
  latency_ms  INT          NOT NULL,
  created_at  DATETIME(3)  NOT NULL,
  PRIMARY KEY (id),
  KEY idx_ai_usage_user (user_id, created_at),
  KEY idx_ai_usage_time (created_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
