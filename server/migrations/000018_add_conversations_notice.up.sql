-- 群公告（docs/api/http/convs.md「会话对象」的 notice、「PATCH /api/v1/convs/{conv_id}」）：正文、最后修改人和修改时间。
-- 每个群只有一条公告，随群资料一起读，所以放在会话行上；清空公告时正文为空，修改人和时间照常记。
ALTER TABLE conversations
  ADD COLUMN notice_text       VARCHAR(1000) NOT NULL DEFAULT '' COMMENT '群公告，最多 1000 字，空表示没有公告',
  ADD COLUMN notice_updated_by BIGINT        NULL COMMENT '最后修改公告的人',
  ADD COLUMN notice_updated_at DATETIME(3)   NULL COMMENT '最后修改公告的时间',
  ALGORITHM = INSTANT;
