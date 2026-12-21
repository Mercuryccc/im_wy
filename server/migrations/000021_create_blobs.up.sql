-- blob：去重后的一份加密内容（技术设计「数据模型」blobs、「加密存储」，docs/api/http/files.md）。
-- 文件在 <数据目录>/blobs/<ID 前两位>/<ID>，路径由 ID 推出，不另存 path 列；dek_wrapped 是主密钥包装后的数据密钥。
-- sha256 是明文的 SHA-256，同一内容只存一份；缩略图、抽取的正文这类派生 blob 没有 sha256（NULL，不参与去重和秒传）。
-- thumb_status 是技术设计之外补的列（缩略图生成失败要告诉客户端）：none 不是图片、pending 生成中、ready、failed。
-- preview_blob_id、preview_status 由「公告与文件库 · 公告、文件库与 Office 预览」的 Office 转换使用；text_blob_id 是抽取的正文。
CREATE TABLE blobs (
  id              BINARY(16)     NOT NULL,
  sha256          BINARY(32)     NULL,
  size            BIGINT         NOT NULL,
  dek_wrapped     VARBINARY(128) NOT NULL,
  thumb_blob_id   BINARY(16)     NULL,
  thumb_status    VARCHAR(8)     CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'none',
  preview_blob_id BINARY(16)     NULL,
  preview_status  VARCHAR(12)    CHARACTER SET ascii COLLATE ascii_bin NULL,
  text_blob_id    BINARY(16)     NULL,
  created_at      DATETIME(3)    NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_blobs_sha256 (sha256)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
