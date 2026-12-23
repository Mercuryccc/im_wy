-- 操作日志从第 1 条开始校验，不允许更小的 id：应用账号有插入权限，插一条负数的不参与校验，却会在查询页显示出来。
ALTER TABLE audit_log ADD CONSTRAINT chk_audit_log_id CHECK (id > 0);
