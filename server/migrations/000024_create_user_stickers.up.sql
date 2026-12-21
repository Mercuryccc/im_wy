-- 收藏表情（docs/api/http/stickers.md）：每人一个列表，最多 300 个。file_id 是用途为 sticker 的文件记录；
-- blob_id 用来判断“内容相同的已在列表里”；position 越小越靠前，新加的取当前最小值减 1，整体排序时改成 0、1、2……
CREATE TABLE user_stickers (
  id         BIGINT      NOT NULL AUTO_INCREMENT,
  user_id    BIGINT      NOT NULL,
  file_id    BIGINT      NOT NULL,
  blob_id    BINARY(16)  NOT NULL,
  width      INT         NOT NULL,
  height     INT         NOT NULL,
  position   BIGINT      NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_user_stickers_blob (user_id, blob_id),
  KEY idx_user_stickers_order (user_id, position)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
