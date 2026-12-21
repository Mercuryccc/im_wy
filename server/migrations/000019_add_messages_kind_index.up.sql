-- 会话文件（docs/api/http/convs.md「GET /api/v1/convs/{conv_id}/files」）按类型在会话里倒序翻页：
-- 没有这个索引时，文件少、消息多的会话要沿主键扫过大量别的消息才凑满一页。
ALTER TABLE messages ADD KEY idx_messages_conv_kind (conv_id, kind, seq), ALGORITHM = INPLACE, LOCK = NONE;
