-- 公告（技术设计「数据模型」announcements，docs/api/http/notices.md）。body 是净化过的 HTML；attachments 是附件的文件 ID 数组，
-- 按显示顺序；scope 是发布时选的范围（NoticeScope）。scope_kind 是范围类型，summary 是正文纯文本的前 100 字，列表用。
-- 发布时先写这一行（status 为 publishing，谁都看不到），再分批写接收人，写完改为 published；中途断开的留在 publishing，
-- 用同一个 request_id 重试时接着做。recipient_count 是接收人数，发布后不变。reminded_at 是最近一次提醒未读的时间。
CREATE TABLE announcements (
  id              BIGINT       NOT NULL AUTO_INCREMENT,
  title           VARCHAR(60)  NOT NULL,
  summary         VARCHAR(100) NOT NULL,
  body            MEDIUMTEXT   NOT NULL,
  attachments     JSON         NOT NULL,
  scope           JSON         NOT NULL,
  scope_kind      VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'all、depts、users',
  important       BOOLEAN      NOT NULL,
  publisher_id    BIGINT       NOT NULL,
  publish_dept_id BIGINT       NOT NULL,
  request_id      VARCHAR(64)  CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NULL,
  status          VARCHAR(10)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'publishing、published',
  recipient_count INT          NOT NULL DEFAULT 0,
  published_at    DATETIME(3)  NOT NULL,
  recalled_at     DATETIME(3)  NULL,
  reminded_at     DATETIME(3)  NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_announcements_request (publisher_id, request_id),
  KEY idx_announcements_publisher (publisher_id, id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
