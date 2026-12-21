-- 人员资料的列（技术设计「数据模型」users）：拼音、工号、外部 ID、手机号、邮箱、入职日期、分机、办公室、个性签名，
-- 以及通讯录增量同步用的 org_seq（docs/api/http/org.md「增量的实现」）。
-- 头像（avatar_file_id、avatar_ver）等「文件与截图 · 文件上传、加密存储与下载」合并后再加。
-- email 选填、全单位唯一、存小写；唯一索引允许多个 NULL。
ALTER TABLE users
  ADD COLUMN pinyin      VARCHAR(255) NOT NULL DEFAULT '' COMMENT '姓名全拼，小写、无空格，写入姓名时用 org.Pinyin 生成',
  ADD COLUMN employee_no VARCHAR(64)  NOT NULL DEFAULT '' COMMENT '工号；系统内置管理员为空',
  ADD COLUMN external_id VARCHAR(64)  NULL COMMENT '外部系统里的 ID，以后接人事系统时用',
  ADD COLUMN phone       VARCHAR(16)  NOT NULL DEFAULT '' COMMENT '手机号',
  ADD COLUMN email       VARCHAR(254) NULL COMMENT '邮箱，选填，存小写',
  ADD COLUMN joined_on   DATE         NULL COMMENT '入职日期',
  ADD COLUMN extension   VARCHAR(16)  NOT NULL DEFAULT '' COMMENT '分机',
  ADD COLUMN office      VARCHAR(64)  NOT NULL DEFAULT '' COMMENT '办公室',
  ADD COLUMN signature   VARCHAR(30)  NOT NULL DEFAULT '' COMMENT '个性签名',
  ADD COLUMN org_seq     BIGINT       NOT NULL DEFAULT 0 COMMENT '最近一次变更时取的组织变更序号（org_state.seq）',
  ADD UNIQUE KEY uk_users_email (email),
  ADD KEY idx_users_org_seq (org_seq);
