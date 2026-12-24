-- AI 生成的内容的附加信息（docs/api/http/ai.md「消息上的 AI 字段」）：AI 助手的回答和转发的 AI 内容才有，只存不查。
-- 技术设计之外补的列。INSTANT 只改表的定义，不重写已有的行。
ALTER TABLE messages
  ADD COLUMN ai JSON NULL COMMENT '用的模型、出处、回答的是哪条提问等', ALGORITHM = INSTANT;
