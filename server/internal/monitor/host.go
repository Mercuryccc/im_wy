package monitor

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"im/server/internal/protocol"
)

// 主机的 CPU、内存和磁盘用量。容器里读到的 /proc/stat、/proc/meminfo 是宿主机的数值。

// cpuWindow 是算 CPU 使用率的时间范围。
const cpuWindow = time.Minute

// cpuSample 是开机以来各核累计的时间（时钟滴答数）。
type cpuSample struct {
	at         time.Time
	busy, all  uint64
	processors int
}

// hostMeter 采集主机用量。只在一个协程里用。
type hostMeter struct {
	proc    string // 一般是 /proc，测试时换成别的目录
	dataDir string
	samples []cpuSample // 最近一段时间的，旧的在前
}

// read 采集一次。某一项读不到时为 0，同时返回错误。
func (m *hostMeter) read(now time.Time) (protocol.MonitorHost, error) {
	h := protocol.MonitorHost{Disks: []protocol.MonitorDisk{}}
	raw, err := os.ReadFile(m.proc + "/stat")
	if err != nil {
		return h, err
	}
	s, err := parseStat(raw)
	if err != nil {
		return h, err
	}
	s.at = now
	h.CPUCores, h.CPUPercent = s.processors, m.cpu(s)
	if raw, err = os.ReadFile(m.proc + "/meminfo"); err != nil {
		return h, err
	}
	if h.MemUsedBytes, h.MemTotalBytes, err = parseMeminfo(raw); err != nil {
		return h, err
	}
	d, err := diskUsage(m.dataDir)
	if err != nil {
		return h, err
	}
	h.Disks = append(h.Disks, d)
	return h, nil
}

// cpu 加进样本 s，返回最近一分钟的使用率；第一次还没有可比的，返回 0。
func (m *hostMeter) cpu(s cpuSample) float64 {
	for len(m.samples) > 1 && s.at.Sub(m.samples[1].at) >= cpuWindow {
		m.samples = m.samples[1:]
	}
	m.samples = append(m.samples, s)
	from := m.samples[0]
	if s.all <= from.all || s.busy < from.busy { // 第一次，或者重启后换了主机
		m.samples = m.samples[len(m.samples)-1:]
		return 0
	}
	return percent(float64(s.busy-from.busy), float64(s.all-from.all))
}

// percent 是 part 占 all 的百分比，保留一位小数。
func percent(part, all float64) float64 {
	if all <= 0 {
		return 0
	}
	return math.Round(part/all*1000) / 10
}

// parseStat 解析 /proc/stat：第一行是全部核合计的 user nice system idle iowait irq softirq steal …，后面每核一行。
func parseStat(raw []byte) (s cpuSample, err error) {
	for line := range bytes.Lines(raw) {
		f := strings.Fields(string(line))
		if len(f) == 0 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		if f[0] != "cpu" {
			s.processors++
			continue
		}
		if len(f) < 9 {
			return s, fmt.Errorf("/proc/stat 的第一行不对：%q", line)
		}
		for i, v := range f[1:9] { // 后面的 guest 已经算在 user 里
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				return s, fmt.Errorf("/proc/stat：%w", err)
			}
			s.all += n
			if i != 3 && i != 4 { // idle、iowait
				s.busy += n
			}
		}
	}
	if s.all == 0 {
		return s, fmt.Errorf("/proc/stat 里没有 CPU 的统计")
	}
	return s, nil
}

// parseMeminfo 解析 /proc/meminfo，单位是 KB。已用的不含缓存：总数减去 MemAvailable。
func parseMeminfo(raw []byte) (used, total int64, err error) {
	v := map[string]int64{}
	for line := range bytes.Lines(raw) {
		f := strings.Fields(string(line))
		if len(f) >= 2 {
			v[f[0]], _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	total, free := v["MemTotal:"]<<10, v["MemAvailable:"]<<10
	if total == 0 || free == 0 {
		return 0, 0, fmt.Errorf("/proc/meminfo 里没有内存的统计")
	}
	return total - free, total, nil
}
