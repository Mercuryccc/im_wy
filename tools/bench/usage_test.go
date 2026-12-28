package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// 前后两次的差：磁盘、CPU、合并、GC 各算各的，读不到的项目报错，不当成 0。
func TestUsage(t *testing.T) {
	merges := ""
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, merges) }))
	defer hs.Close()
	t.Setenv("IM_BENCH_ES_URL", hs.URL)
	read := func(in, refault, cpu string) usage {
		t.Helper()
		u, err := readUsage(context.Background(), newES(), fstest.MapFS{
			"vmstat":  {Data: []byte("pgpgin " + in + "\npgpgout 5000000\nworkingset_refault_file " + refault + "\n")},
			"meminfo": {Data: []byte("MemTotal: 16000000 kB\nBuffers: 1000000 kB\nCached: 5000000 kB\nSwapCached: 7 kB\nSReclaimable: 500000 kB\n")},
			"stat":    {Data: []byte("cpu  " + cpu + "\ncpu0 9 9 9 9 9 9 9 9 0 0\nintr 5 5\n")},
		})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	merges = `{"nodes":{"a":{"indices":{"merges":{"current":2,"current_size_in_bytes":1500000000,"total_time_in_millis":1000}},
		"jvm":{"gc":{"collectors":{"young":{"collection_time_in_millis":10},"old":{"collection_time_in_millis":5}}}}}}}`
	from := read("1000000", "0", "100 0 100 700 100 0 0 0 50 0")
	merges = `{"nodes":{"a":{"indices":{"merges":{"current":0,"current_size_in_bytes":0,"total_time_in_millis":13500}},
		"jvm":{"gc":{"collectors":{"young":{"collection_time_in_millis":210},"old":{"collection_time_in_millis":5}}}}}}}`
	to := read("3000000", strconv.Itoa(1e9/os.Getpagesize()), "400 0 200 1100 200 50 50 0 90 0")
	to.at = from.at.Add(90 * time.Second)
	got := to.since(from)
	for _, want := range []string{"90 秒", "从磁盘读 2.05 GB（其中 1.00 GB ", "写 0.00 GB", "CPU 忙 50%，等磁盘 10%", "到 6.66 GB",
		"合并用时 12.5 秒", "从 2 个（1.50 GB）到 0 个（0.00 GB）", "GC 200 毫秒"} {
		if !strings.Contains(got, want) {
			t.Errorf("没有 %q：\n%s", want, got)
		}
	}
	if _, err := readUsage(context.Background(), newES(), fstest.MapFS{"vmstat": {}, "meminfo": {}, "stat": {}}); err == nil {
		t.Error("读不到时应报错")
	}
}
