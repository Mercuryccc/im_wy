-- imctl 最近一次上报的集群状态（docs/api/http/monitor.md「集群」），只有一行，每次上报覆盖。
-- first_at 是第一次收到上报的时间：在它以前的计划备份时间不算漏掉。
CREATE TABLE cluster_status (
  id          TINYINT     NOT NULL DEFAULT 1,
  report      JSON        NOT NULL,
  first_at    DATETIME(3) NOT NULL,
  received_at DATETIME(3) NOT NULL,
  PRIMARY KEY (id),
  CONSTRAINT ck_cluster_status_one CHECK (id = 1)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
