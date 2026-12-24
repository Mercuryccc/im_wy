//go:build !linux

package monitor

import (
	"errors"

	"im/server/internal/protocol"
)

// diskUsage 只在 Linux 上实现；服务端只部署在 Linux 上，别的系统只用来开发。
func diskUsage(string) (protocol.MonitorDisk, error) {
	return protocol.MonitorDisk{}, errors.New("这个系统上读不了磁盘用量")
}
