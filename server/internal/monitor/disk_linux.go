package monitor

import (
	"fmt"
	"syscall"

	"im/server/internal/protocol"
)

// diskUsage 是目录 dir 所在文件系统的用量，已用百分比的算法同 df：不算留给 root 的部分。
func diskUsage(dir string) (protocol.MonitorDisk, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return protocol.MonitorDisk{}, fmt.Errorf("读磁盘 %s 的用量：%w", dir, err)
	}
	size := uint64(st.Bsize) //nolint:gosec,unconvert // 块大小是正数；有的平台上本来就是无符号数
	used, avail := (st.Blocks-st.Bfree)*size, st.Bavail*size
	return protocol.MonitorDisk{Mount: dir, UsedBytes: int64(used), TotalBytes: int64(st.Blocks * size), //nolint:gosec // 到不了 8 EB
		UsedPercent: percent(float64(used), float64(used+avail))}, nil
}
