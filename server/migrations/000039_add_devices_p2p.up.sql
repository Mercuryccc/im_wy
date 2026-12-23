-- 降级直连用的列（技术设计「数据模型」devices）：最近一次建连上报的局域网地址和直连端口，当前设备证书的序列号和到期时间。
-- lan_addrs 为 NULL 表示没有上报；cert_serial 为 NULL 表示没有可用的证书（没申请过，或已吊销）。
ALTER TABLE devices
  ADD COLUMN lan_addrs       JSON              NULL,
  ADD COLUMN p2p_port        SMALLINT UNSIGNED NOT NULL DEFAULT 0,
  ADD COLUMN cert_serial     CHAR(32)          CHARACTER SET ascii COLLATE ascii_bin NULL,
  ADD COLUMN cert_expires_at DATETIME(3)       NULL;
