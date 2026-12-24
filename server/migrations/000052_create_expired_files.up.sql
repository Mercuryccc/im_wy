-- 过了保留期、记录已经删掉的聊天文件（技术设计之外补的表，docs/api/http/monitor.md「保留期清理」）：所在消息还在，点开时要能说清
-- 是过了保留期（file_gone），而不是文件不存在。只留编号和所在的消息，不留文件名；所在消息删除时一起删。
CREATE TABLE expired_files (
  id         BIGINT      NOT NULL COMMENT '原来的文件编号',
  conv_id    BIGINT      NOT NULL,
  msg_id     BINARY(16)  NOT NULL,
  created_at DATETIME(3) NOT NULL COMMENT '清理的时间',
  PRIMARY KEY (id),
  KEY idx_expired_files_msg (msg_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
