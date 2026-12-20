-- 已登录过的终端（技术设计「数据模型」devices）。id 是服务端分配的不透明字符串，按字节比对。
-- 本表先建登录和终端列表要用的列；降级直连的 lan_addrs、p2p_port、cert_serial、cert_expires_at
-- 由「降级模式 · 证书、地址表与补传」加列。name、client_version、ip、created_at、updated_at 是技术设计之外补的列（终端列表要显示）。
CREATE TABLE devices (
  id             VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  user_id        BIGINT      NOT NULL,
  platform       VARCHAR(16) NOT NULL COMMENT 'windows、web、android、harmony',
  name           VARCHAR(64) NOT NULL DEFAULT '' COMMENT '登录时上报的终端名称',
  client_version VARCHAR(32) NOT NULL DEFAULT '' COMMENT '最近一次建连上报的客户端版本',
  ip             VARCHAR(45) NOT NULL DEFAULT '' COMMENT '最近一次登录或建连的来源 IP',
  wipe_pending   BOOLEAN     NOT NULL DEFAULT FALSE COMMENT '已被管理员远程擦除',
  last_seen_at   DATETIME(3) NULL,
  created_at     DATETIME(3) NOT NULL,
  updated_at     DATETIME(3) NOT NULL,
  PRIMARY KEY (id),
  KEY idx_devices_user (user_id)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
