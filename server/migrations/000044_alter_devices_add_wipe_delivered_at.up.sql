-- 远程擦除的进度（docs/api/http/admin.md「POST /api/v1/admin/devices/{device_id}/wipe」），技术设计之外补的列：
-- wipe_pending 为 TRUE 表示已下达、设备 ID 永久作废；送达后记下时间。终端列表按 wipe_pending 找出下达过擦除的终端。
ALTER TABLE devices
  ADD COLUMN wipe_delivered_at DATETIME(3) NULL COMMENT '擦除指令送达的时间（UTC）；没下达或还没送达时为 NULL' AFTER wipe_pending,
  ADD KEY idx_devices_wipe (wipe_pending);
