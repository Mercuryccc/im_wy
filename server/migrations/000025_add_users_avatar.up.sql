-- 人员的头像（docs/api/http/org.md「PUT /api/v1/org/me/avatar」）：avatar_file_id 是用途为 avatar 的文件记录，NULL 表示没有头像。
-- avatar_ver 是用过的最大头像版本，只增不减：删除头像只清 avatar_file_id（对外的版本为 0），再上传接着往上加，
-- 客户端按版本缓存的旧图不会被误用。
ALTER TABLE users
  ADD COLUMN avatar_file_id BIGINT NULL COMMENT '头像的文件记录（files.id），NULL 表示没有头像',
  ADD COLUMN avatar_ver     BIGINT NOT NULL DEFAULT 0 COMMENT '用过的最大头像版本，只增不减';
