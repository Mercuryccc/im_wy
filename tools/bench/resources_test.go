package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResources(t *testing.T) {
	run := func(data string) (string, error) {
		path := filepath.Join(t.TempDir(), "samples")
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		err := resources(path, &out)
		return out.String(), err
	}
	// 平均和最高只看压测期间的，开始前、结束后各列一次；缺了一项的那次不算
	got, err := run("秒 内存MB 协程\n0 50 30\n10 100 2000\n20 1 \n30 200 3000\n40 80 40\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"记了 4 次，漏了 1 次", "| 内存MB | 50 | 150 | 200 | 80 |", "| 协程 | 30 | 2500 | 3000 | 40 |"} {
		if !strings.Contains(got, want) {
			t.Errorf("没有 %q：\n%s", want, got)
		}
	}
	for _, bad := range []string{"秒 内存MB\n0 50\n10 60\n", "秒 内存MB\n0 50\n10 x\n20 60\n"} {
		if _, err := run(bad); err == nil {
			t.Errorf("%q 应当报错", bad)
		}
	}
}
