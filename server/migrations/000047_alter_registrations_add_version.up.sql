-- 注册申请的版本（docs/api/http/admin.md「注册审核」），技术设计之外补的列：申请人每改一次加 1，
-- 审核时带回看到的版本，不一致就不处理，免得通过了管理员没看过的内容。
ALTER TABLE registrations
  ADD COLUMN version INT NOT NULL DEFAULT 1 COMMENT '申请人每修改一次加 1';
