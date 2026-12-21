-- 转发请求（docs/api/http/convs.md「POST /api/v1/convs/{conv_id}/forward」）：同一个人 24 小时内的同一请求 ID 只执行一次。
-- digest 是请求内容（来源会话、方式、消息、目标）的 SHA-256，用来分辨重试和内容不同的复用；response 是第一次的响应（JSON 只存不查）。
-- 过期的行在这个人下一次转发时删掉。
CREATE TABLE forward_requests (
  user_id    BIGINT      NOT NULL,
  id         BINARY(16)  NOT NULL,
  digest     BINARY(32)  NOT NULL,
  response   JSON        NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
