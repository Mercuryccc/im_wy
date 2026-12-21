-- 上传会话（技术设计「数据模型」upload_sessions、「上传流程」，docs/api/http/files.md）：保留 7 天（expires_at）。
-- received 是已收到的块位图（第 i 块是第 i/8 个字节从高位数起的第 i%8 位）。challenge_* 是秒传挑战：明文区间和随机数，
-- 每个会话只出一次，答过（不论对错）后清空。file_id 是完成后的文件记录。
-- blob_id、dek_wrapped 是技术设计之外补的列：创建时就定好将来的 blob ID 和数据密钥，块收到即按它在 blob 里的位置加密写入临时目录。
CREATE TABLE upload_sessions (
  id               BINARY(16)     NOT NULL,
  user_id          BIGINT         NOT NULL,
  name             VARCHAR(255)   NOT NULL,
  sha256           BINARY(32)     NOT NULL,
  size             BIGINT         NOT NULL,
  purpose          VARCHAR(8)     CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  conv_id          BIGINT         NULL,
  space_id         BIGINT         NULL,
  parent_id        BIGINT         NULL,
  status           VARCHAR(10)    CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'challenge、uploading、completed',
  challenge_offset BIGINT         NULL,
  challenge_length BIGINT         NULL,
  challenge_nonce  BINARY(32)     NULL,
  chunk_size       BIGINT         NOT NULL,
  received         BLOB           NOT NULL,
  blob_id          BINARY(16)     NOT NULL,
  dek_wrapped      VARBINARY(128) NOT NULL,
  file_id          BIGINT         NULL,
  created_at       DATETIME(3)    NOT NULL,
  expires_at       DATETIME(3)    NOT NULL,
  PRIMARY KEY (id),
  KEY idx_upload_sessions_user (user_id, sha256),
  KEY idx_upload_sessions_expires (expires_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
