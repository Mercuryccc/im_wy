-- 签发过的设备证书（docs/api/offline.md「POST /api/v1/ca/device-cert」），每次申请、续期一行，补传降级消息时按序号查公钥验签。
-- 技术设计之外补的表。过期的也保留：终端可能隔很久才恢复连接、补传当时的消息。
CREATE TABLE device_certs (
  serial        CHAR(32)       CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT '小写十六进制',
  user_id       BIGINT         NOT NULL,
  device_id     VARCHAR(32)    CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  public_key    VARBINARY(128) NOT NULL COMMENT 'PKIX DER',
  issuer        BINARY(32)     NOT NULL COMMENT '签发它的设备 CA 证书的 SHA-256',
  not_before    DATETIME(3)    NOT NULL,
  not_after     DATETIME(3)    NOT NULL,
  revoked_at    DATETIME(3)    NULL,
  revoke_reason VARCHAR(32)    CHARACTER SET ascii COLLATE ascii_bin NULL,
  created_at    DATETIME(3)    NOT NULL,
  PRIMARY KEY (serial),
  KEY idx_device_certs_device (user_id, device_id),
  KEY idx_device_certs_not_after (not_after)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
