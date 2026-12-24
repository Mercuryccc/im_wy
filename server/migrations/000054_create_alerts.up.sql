-- 告警（docs/api/http/monitor.md「告警」「数据存放」）：从条件成立到恢复为一行，恢复后保留 180 天，由 task 模块每天清理。
-- 同一个告警（kind、subject）同时只有一行没恢复的：firing 只在这时有值，恢复后为 NULL，不占唯一键。
-- notified_tone 是已经通知到哪一步：空（还没通知）、warn、bad、resolved（恢复也通知过了）。
-- nonce 是随机串，用来算通知的消息 ID；不出现在接口里，别人算不出来，占不了。
CREATE TABLE alerts (
  id            BIGINT       NOT NULL AUTO_INCREMENT,
  kind          VARCHAR(32)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  subject       VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL DEFAULT '',
  tone          VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  title         VARCHAR(200) NOT NULL,
  detail        VARCHAR(500) NOT NULL DEFAULT '',
  status        VARCHAR(16)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  fired_at      DATETIME(3)  NOT NULL,
  last_seen_at  DATETIME(3)  NOT NULL,
  resolved_at   DATETIME(3)  NULL,
  notified_tone VARCHAR(16)  CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  nonce         CHAR(26)     CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  firing        TINYINT      GENERATED ALWAYS AS (IF(status = 'firing', 1, NULL)) VIRTUAL,
  PRIMARY KEY (id),
  UNIQUE KEY uk_alerts_firing (kind, subject, firing),
  KEY idx_alerts_status (status, fired_at),
  KEY idx_alerts_fired (fired_at),
  KEY idx_alerts_resolved (resolved_at)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
