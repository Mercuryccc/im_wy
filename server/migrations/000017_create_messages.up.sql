-- 消息（技术设计「数据模型」messages，docs/api/messages.md）。主键 (conv_id, seq)；id 是发送端生成的 UUIDv7，
-- 唯一，重复发送同一 id 只入库一次。content 是结构化内容（JSON 只存不查），content_text 是给搜索用的纯文本。
-- hlc：高 48 位毫秒、低 16 位计数，在线消息由服务端生成。撤回的三列在这里先建好（撤回由「同步、已读、撤回与群管理」做），
-- 未读数和最近一条消息要排除已撤回的；降级补传的 p2p_sig 由「降级模式」加列。
CREATE TABLE messages (
  conv_id          BIGINT      NOT NULL,
  seq              BIGINT      NOT NULL,
  id               BINARY(16)  NOT NULL,
  sender_kind      VARCHAR(8)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'user、app、robot、system',
  sender_id        BIGINT      NOT NULL DEFAULT 0,
  sender_device_id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NULL,
  kind             VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  content          JSON        NOT NULL,
  content_text     TEXT        NOT NULL,
  hlc              BIGINT      NOT NULL,
  created_at       DATETIME(3) NOT NULL,
  origin           VARCHAR(8)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'online' COMMENT 'online、p2p',
  recalled_at      DATETIME(3) NULL,
  recalled_by      BIGINT      NULL,
  recalled_by_kind VARCHAR(8)  CHARACTER SET ascii COLLATE ascii_bin NULL COMMENT 'user、app',
  PRIMARY KEY (conv_id, seq),
  UNIQUE KEY uk_messages_id (id),
  KEY idx_messages_created (created_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
