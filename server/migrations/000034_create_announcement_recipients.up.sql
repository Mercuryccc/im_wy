-- 公告的接收人和阅读状态（技术设计「数据模型」announcement_recipients）。发布时按范围展开写入，之后不增不减；撤回后保留。
-- need_ack 表示是重要公告、还没点“已阅”，点了以后改为 0：启动时查没点“已阅”的公告，不用翻全部普通公告。
CREATE TABLE announcement_recipients (
  ann_id   BIGINT      NOT NULL,
  user_id  BIGINT      NOT NULL,
  need_ack BOOLEAN     NOT NULL,
  read_at  DATETIME(3) NULL,
  acked_at DATETIME(3) NULL,
  PRIMARY KEY (ann_id, user_id),
  KEY idx_announcement_recipients_user (user_id, ann_id),
  KEY idx_announcement_recipients_unread (user_id, read_at, ann_id),
  KEY idx_announcement_recipients_ack (user_id, need_ack, ann_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
