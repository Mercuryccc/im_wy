-- 列出一个空间的回收站：直接删除的项按删除时间倒序。
ALTER TABLE space_entries ADD KEY idx_space_entries_space_deleted (space_id, deleted_at);
