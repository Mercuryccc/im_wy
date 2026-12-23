-- 公告附件的文件记录（技术设计之外补的列）：ann_id 是它所在的公告，还没发布的（含存在草稿里的）为 NULL，判断接收人能不能下载用；
-- 一条记录只属于一条公告，同一个附件再用到别的公告或草稿时新建记录。source 是从文件库选来时的位置，例如“综合办公室空间 / 值班安排”。
ALTER TABLE files
  ADD COLUMN ann_id BIGINT NULL,
  ADD COLUMN source TEXT   NULL;
