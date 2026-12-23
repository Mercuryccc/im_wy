-- 目录项的修订号（技术设计之外补的列）：名称、位置、当前版本、进出回收站每变一次加 1，只增不减，随目录移动或删除的下级也加。
-- 搜索索引用它作文档版本，先后到达的旧内容不会盖掉新内容；对账时也靠它看出索引里的是不是旧的。
ALTER TABLE space_entries ADD COLUMN rev BIGINT NOT NULL DEFAULT 0;
