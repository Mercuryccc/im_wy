-- 发现没有文件记录引用这个 blob 的时间（技术设计之外补的列）：过了 24 小时仍没有人引用才删（docs/api/http/files.md「保留期与清理」）。
-- 又被引用时清空。
ALTER TABLE blobs
  ADD COLUMN orphaned_at DATETIME(3) NULL,
  ADD KEY idx_blobs_orphaned (orphaned_at);
