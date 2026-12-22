-- 文件记录（技术设计「数据模型」files，docs/api/http/files.md「用途」「访问权限」）：同一个 blob 可以有多条记录，
-- 每条有自己的用途、名称和归属，转发、发表情、存入文件库都新建记录。聊天文件被消息引用后 msg_id 指向那条消息
-- （一条记录只属于一条消息，一条聊天记录消息可以有多条），撤回和保留期按消息各自生效。
-- bound_at 是被用掉的时间（聊天文件发出、文件库文件登记到目录、公告附件随公告发布、表情加进收藏）；上传后 7 天还没用掉的记录按无人引用删除。
CREATE TABLE files (
  id            BIGINT       NOT NULL AUTO_INCREMENT,
  blob_id       BINARY(16)   NOT NULL,
  name          VARCHAR(255) NOT NULL,
  mime          VARCHAR(127) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  uploader_kind VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'user、app',
  uploader_id   BIGINT       NOT NULL,
  purpose       VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'chat、space、notice、sticker、avatar、open',
  conv_id       BIGINT       NULL,
  space_id      BIGINT       NULL,
  msg_id        BINARY(16)   NULL,
  bound_at      DATETIME(3)  NULL,
  created_at    DATETIME(3)  NOT NULL,
  PRIMARY KEY (id),
  KEY idx_files_blob (blob_id),
  KEY idx_files_msg (msg_id),
  KEY idx_files_unbound (bound_at, created_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
