-- 会话（技术设计「数据模型」conversations，docs/api/http/convs.md「会话对象」）。
-- 单聊按 direct_key（较小用户 ID:较大用户 ID）唯一；文件传输助手每人一个，direct_key 为“本人 ID:本人 ID”（技术设计
-- 没写怎么保证唯一，借用这一列）；部门群按 dept_id 唯一。max_seq 是最近一条消息的序号，发消息时用
-- UPDATE ... SET max_seq = LAST_INSERT_ID(max_seq + 1) 分配，行锁让同一会话的写入串行、序号连续。
-- created_at、updated_at 是技术设计之外补的列（会话对象有 created_at）；群公告的列由「同步、已读、撤回与群管理」加。
CREATE TABLE conversations (
  id          BIGINT       NOT NULL AUTO_INCREMENT,
  type        VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'direct、group、app、self',
  direct_key  VARCHAR(40)  CHARACTER SET ascii COLLATE ascii_bin NULL,
  name        VARCHAR(64)  NOT NULL DEFAULT '' COMMENT '群名，界面最多 30 字',
  owner_id    BIGINT       NULL COMMENT '群主',
  peer_app_id BIGINT       NULL COMMENT '应用会话的应用',
  dept_id     BIGINT       NULL COMMENT '部门群对应的部门',
  mute_all    BOOLEAN      NOT NULL DEFAULT FALSE,
  title       VARCHAR(64)  NOT NULL DEFAULT '' COMMENT 'AI 对话的标题',
  max_seq     BIGINT       NOT NULL DEFAULT 0,
  created_at  DATETIME(3)  NOT NULL,
  updated_at  DATETIME(3)  NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_conversations_direct (direct_key),
  UNIQUE KEY uk_conversations_dept (dept_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
