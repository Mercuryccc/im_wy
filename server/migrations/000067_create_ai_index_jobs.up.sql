-- AI 知识库里文件库文件的索引状态（技术设计「数据模型」ai_index_jobs，docs/api/http/ai.md「知识库索引」）。
-- 每个文件一行，记的是当前版本；进回收站、彻底删除后删掉。片段在 Elasticsearch 里，可以从文件库重建。
CREATE TABLE ai_index_jobs (
  entry_id    BIGINT       NOT NULL COMMENT 'space_entries.id',
  space_id    BIGINT       NOT NULL,
  file_id     BIGINT       NOT NULL COMMENT 'files.id，建索引的那个版本',
  version     BIGINT       NOT NULL COMMENT '按哪个修订号、有没有正文算出来的，晚到的旧状态不会盖掉新的',
  status      VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'pending、done、failed、skipped',
  skip_reason VARCHAR(12)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '' COMMENT 'unsupported、encrypted、no_text',
  chunks      INT          NOT NULL DEFAULT 0,
  error       VARCHAR(100) NOT NULL DEFAULT '',
  queued_at   DATETIME(3)  NOT NULL COMMENT '最近一次变成 pending 的时间',
  updated_at  DATETIME(3)  NOT NULL COMMENT '状态最后变化的时间',
  PRIMARY KEY (entry_id),
  KEY idx_ai_index_jobs_status (status, updated_at, entry_id),
  KEY idx_ai_index_jobs_time (updated_at, entry_id),
  KEY idx_ai_index_jobs_file (file_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
