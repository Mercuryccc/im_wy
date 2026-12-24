-- 图标的版本号只增不减：删除图标只清 icon，再上传接着往上加，客户端按版本缓存的旧图不会被误用（和 users.avatar_ver 一样）。
ALTER TABLE apps MODIFY COLUMN icon_version INT NOT NULL DEFAULT 0 COMMENT '用过的最大图标版本，只增不减；有没有图标看 icon 是不是空';
