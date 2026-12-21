-- 组织变更序号（docs/api/http/org.md「增量的实现」）。技术设计之外补的表，只有 id = 1 一行，第一次取号时插入。
-- seq：全局序号，users、departments、user_departments 每次变更都取下一个号，记在变更的行的 org_seq 上。
-- full_seq：最近一次要求客户端全量同步的变更（可见性规则、部门移动和删除）取到的号。
CREATE TABLE org_state (
  id       TINYINT NOT NULL,
  seq      BIGINT  NOT NULL,
  full_seq BIGINT  NOT NULL,
  PRIMARY KEY (id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
