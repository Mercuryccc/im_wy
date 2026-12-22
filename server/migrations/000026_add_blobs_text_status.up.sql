-- 正文抽取的状态（技术设计之外补的列，同 thumb_status）：none 不抽取、pending 抽取中、ready 已抽取（没有文字时 text_blob_id 仍为 NULL）、
-- failed 抽取失败。「服务端搜索」据此判断文件正文是否还要等。
ALTER TABLE blobs
  ADD COLUMN text_status VARCHAR(8) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'none' COMMENT 'none、pending、ready、failed';
