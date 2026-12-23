-- Excel 导入人员与部门（技术设计「数据模型」user_imports，docs/api/http/admin.md「Excel 导入」）。
-- file_size、data、confirmed_by、confirmed_ip、confirmed_at、passwords_expire_at、error、logged_at 是技术设计之外补的列：
-- 确认写入时要按当时的数据重新校验，问题清单要列出原始行，所以存下上传的数据行；写入由 im-worker 做，完成后由 im-server 通知在线终端、写日志。
CREATE TABLE user_imports (
  id                  BIGINT       NOT NULL AUTO_INCREMENT,
  file_name           VARCHAR(255) NOT NULL,
  file_size           BIGINT       NOT NULL,
  status              VARCHAR(16)  NOT NULL COMMENT 'checked、importing、done、failed；expired 由 checked 和 expires_at 得出，不存',
  dept_rows           INT          NOT NULL,
  new_depts           INT          NOT NULL,
  user_rows           INT          NOT NULL,
  ok_rows             INT          NOT NULL,
  error_rows          INT          NOT NULL,
  confirm_rows        INT          NOT NULL,
  data                JSON         NOT NULL COMMENT '两个工作表的数据行',
  issues              JSON         NOT NULL,
  result              JSON         NULL,
  passwords           MEDIUMBLOB   NULL COMMENT '初始密码清单，用主密钥加密；下载一次或过期后清空',
  passwords_expire_at DATETIME(3)  NULL,
  error               VARCHAR(255) NOT NULL DEFAULT '',
  created_by          BIGINT       NOT NULL,
  created_at          DATETIME(3)  NOT NULL,
  expires_at          DATETIME(3)  NOT NULL COMMENT '校验结果的过期时间，上传后 30 分钟',
  confirmed_by        BIGINT       NULL,
  confirmed_ip        VARCHAR(45)  NOT NULL DEFAULT '',
  confirmed_at        DATETIME(3)  NULL,
  logged_at           DATETIME(3)  NULL COMMENT '完成后已通知在线终端并写了日志',
  PRIMARY KEY (id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
