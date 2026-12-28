package main

import (
	"fmt"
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

// 挂几个小时：开头涨一阵就稳住的、来回波动的不算，一直涨的才报。
func TestGrowth(t *testing.T) {
	run := func(at func(m int) (settled, wave, leak float64)) (string, error) {
		data := "秒 稳住 波动 漏\n0 1 1 1\n"
		for m := 1; m <= 240; m++ {
			a, b, c := at(m)
			data += fmt.Sprintf("%d %.1f %.1f %.1f\n", m*60, a, b, c)
		}
		path := filepath.Join(t.TempDir(), "samples")
		if err := os.WriteFile(path, []byte(data+"14460 1 1 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		err := resources(path, &out)
		return out.String(), err
	}
	steady := func(m int) (float64, float64) { return float64(min(m, 20) * 50), float64(500 + 300*(m/50%2)) }
	got, err := run(func(m int) (float64, float64, float64) { a, b := steady(m); return a, b, 100 })
	if err != nil {
		t.Errorf("没有一直涨的却报了：%v\n%s", err, got)
	}
	got, err = run(func(m int) (float64, float64, float64) { a, b := steady(m); return a, b, 200 + float64(m)/2 })
	if err == nil || strings.Count(got, "一直在涨") != 1 || !strings.Contains(got, "| 漏 | ") || !strings.Contains(got, "| +30.0 | **一直在涨** |") {
		t.Errorf("每小时涨 30 的没有报出来：%v\n%s", err, got)
	}
}
