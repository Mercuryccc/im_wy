-- “公告助手”为一条公告发出的卡片（发布时的和提醒的），撤回公告时按它逐条撤回，撤回完删掉（docs/api/http/notices.md「送达方式」）。
-- 技术设计没有这张表，是补的：只靠接收人名单算不出发过哪几次提醒。
CREATE TABLE notice_cards (
  ann_id     BIGINT     NOT NULL,
  message_id BINARY(16) NOT NULL,
  PRIMARY KEY (ann_id, message_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
