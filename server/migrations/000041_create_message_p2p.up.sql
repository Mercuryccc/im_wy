-- 补传入库的降级消息的来源（docs/api/offline.md「补传 sync.offline」）：原始字节串、签名和签名所用的证书，供日后核验。
-- 技术设计把签名写成 messages 的 p2p_sig 列；单独成表，平时读消息不用带上它们。
CREATE TABLE message_p2p (
  msg_id      BINARY(16)     NOT NULL,
  raw         MEDIUMBLOB     NOT NULL COMMENT '原始字节串，最多 64 KB',
  sig         VARBINARY(128) NOT NULL,
  cert_serial CHAR(32)       CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  created_at  DATETIME(3)    NOT NULL,
  PRIMARY KEY (msg_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
