-- 公告草稿（技术设计「数据模型」announcement_drafts，docs/api/http/notices.md「草稿」）：只有起草人能看到，每人最多 20 份。
-- 各列同 announcements；scope 没选时为 JSON 的 null，publish_dept_id 没选时为 0。
CREATE TABLE announcement_drafts (
  id              BIGINT      NOT NULL AUTO_INCREMENT,
  author_id       BIGINT      NOT NULL,
  title           VARCHAR(60) NOT NULL,
  body            MEDIUMTEXT  NOT NULL,
  attachments     JSON        NOT NULL,
  scope           JSON        NOT NULL,
  important       BOOLEAN     NOT NULL,
  publish_dept_id BIGINT      NOT NULL,
  created_at      DATETIME(3) NOT NULL,
  updated_at      DATETIME(3) NOT NULL,
  PRIMARY KEY (id),
  KEY idx_announcement_drafts_author (author_id, updated_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
