-- 操作日志（技术设计「操作日志防篡改」、docs/api/http/audit.md「哈希链校验」）：只增不改，每条的 hash 接着上一条算。
-- id 不自增，由写入方在命名锁里取上一条加 1，中间缺号说明有记录被删。应用的数据库账号对本表只有插入和查询权限，
-- 过期日志只能由 imctl audit prune 用单独的账号删。detail 存紧凑的 JSON 文本，不用 JSON 类型：MySQL 会改写 JSON 的键顺序和数字，
-- 哈希就对不上了。target_label、summary 是写入当时的说明，也算进哈希。
CREATE TABLE audit_log (
  id           BIGINT        NOT NULL,
  at           DATETIME(3)   NOT NULL,
  actor_role   VARCHAR(16)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  actor_id     BIGINT        NOT NULL,
  action       VARCHAR(64)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  target       VARCHAR(100)  COLLATE utf8mb4_0900_bin NOT NULL,
  target_label VARCHAR(300)  NOT NULL,
  summary      VARCHAR(1000) NOT NULL,
  detail       MEDIUMTEXT    NOT NULL,
  ip           VARCHAR(45)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  prev_hash    CHAR(64)      CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  hash         CHAR(64)      CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  PRIMARY KEY (id),
  KEY idx_audit_log_at (at),
  KEY idx_audit_log_actor (actor_id, at),
  KEY idx_audit_log_action (action, at),
  KEY idx_audit_log_target (target, at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
