-- 锁定账号列表（docs/api/http/admin.md「GET /api/v1/admin/locked-users」）要显示的两项，技术设计之外补的列：
-- 锁定的时间，和最后一次输错密码的来源 IP。
ALTER TABLE users
  ADD COLUMN locked_at DATETIME(3) NULL COMMENT '最近一次锁定的时间（UTC）；没锁定时为 NULL',
  ADD COLUMN failed_ip VARCHAR(45) NOT NULL DEFAULT '' COMMENT '最后一次输错密码的来源 IP';
