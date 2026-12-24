package monitor

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const (
	testStat = `cpu  100 0 50 800 50 0 0 0 0 0
cpu0 50 0 25 400 25 0 0 0 0 0
cpu1 50 0 25 400 25 0 0 0 0 0
intr 1 2 3
ctxt 4
`
	testMeminfo = "MemTotal:       1000 kB\nMemFree:         100 kB\nMemAvailable:    400 kB\nBuffers:          10 kB\n"
)

// 从 /proc 读出核数、内存；磁盘用量在 Linux 上才有。
func TestHostRead(t *testing.T) {
	dir := t.TempDir()
	m := &hostMeter{proc: dir, dataDir: dir}
	if _, err := m.read(time.Now()); err == nil {
		t.Error("没有 /proc/stat 时应当报错")
	}
	for name, s := range map[string]string{"stat": testStat, "meminfo": testMeminfo} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h, err := m.read(time.Now())
	if h.CPUCores != 2 || h.MemTotalBytes != 1000<<10 || h.MemUsedBytes != 600<<10 {
		t.Errorf("= %+v", h)
	}
	if linux := runtime.GOOS == "linux"; (err == nil) != linux || (len(h.Disks) == 1) != linux {
		t.Errorf("磁盘 = %+v %v", h.Disks, err)
	} else if linux {
		if d := h.Disks[0]; d.Mount != dir || d.UsedBytes <= 0 || d.TotalBytes < d.UsedBytes || d.UsedPercent <= 0 || d.UsedPercent > 100 {
			t.Errorf("磁盘 = %+v", d)
		}
	}
}

// CPU 使用率按最近一分钟算；第一次和换了主机时没有可比的，是 0。
func TestCPUPercent(t *testing.T) {
	m := &hostMeter{}
	t0 := time.Date(2027, 1, 11, 2, 0, 0, 0, time.UTC)
	for i, c := range []struct {
		busy, all uint64
		want      float64
	}{
		{100, 1000, 0}, {200, 1100, 100}, {200, 1200, 50}, {200, 1300, 0}, {233, 1400, 16.5},
		{5, 50, 0}, {5, 60, 0}, {15, 70, 50},
	} {
		s := cpuSample{at: t0.Add(time.Duration(i) * 30 * time.Second), busy: c.busy, all: c.all}
		if got := m.cpu(s); got != c.want {
			t.Errorf("第 %d 次 = %v，应为 %v", i+1, got, c.want)
		}
	}
}

func TestParseProc(t *testing.T) {
	s, err := parseStat([]byte(testStat))
	if err != nil || s.busy != 150 || s.all != 1000 || s.processors != 2 {
		t.Errorf("= %+v %v", s, err)
	}
	for _, bad := range []string{"", "cpu 1 2\n", "cpu 1 2 3 4 5 6 7 x\n", "intr 1\n"} {
		if _, err := parseStat([]byte(bad)); err == nil {
			t.Errorf("%q 应当报错", bad)
		}
	}
	if _, _, err := parseMeminfo([]byte("MemTotal: 5 kB\n")); err == nil {
		t.Error("没有 MemAvailable 时应当报错")
	}
}
