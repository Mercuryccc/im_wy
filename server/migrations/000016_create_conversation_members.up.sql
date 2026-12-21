-- 会话成员（技术设计「数据模型」conversation_members）。退出、被移出、群解散的成员行保留，用 status 区分
-- （status 是技术设计之外补的列：会话对象要区分 left、removed、dissolved），可见范围是 (joined_seq, left_seq]。
-- joined_seq 是加入事件的序号减 1，建群时的成员为 0；read_seq、mention_seq、hidden_seq 是指针，只增不减。
CREATE TABLE conversation_members (
  conv_id     BIGINT      NOT NULL,
  user_id     BIGINT      NOT NULL,
  role        VARCHAR(8)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'member' COMMENT 'owner、admin、member',
  status      VARCHAR(10) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'active' COMMENT 'active、left、removed、dissolved',
  joined_seq  BIGINT      NOT NULL DEFAULT 0,
  joined_at   DATETIME(3) NOT NULL,
  read_seq    BIGINT      NOT NULL DEFAULT 0,
  mention_seq BIGINT      NOT NULL DEFAULT 0,
  pinned      BOOLEAN     NOT NULL DEFAULT FALSE,
  muted       BOOLEAN     NOT NULL DEFAULT FALSE,
  hidden_seq  BIGINT      NOT NULL DEFAULT 0,
  left_seq    BIGINT      NULL,
  left_at     DATETIME(3) NULL,
  PRIMARY KEY (conv_id, user_id),
  KEY idx_conversation_members_user (user_id, conv_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
