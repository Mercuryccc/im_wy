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
	run := func(name string, hours int, at func(hour float64) float64) (string, error) {
		data := "秒 " + name + "\n0 1\n"
		for m := 1; m <= hours*60; m++ {
			data += fmt.Sprintf("%d %.1f\n", m*60, at(float64(m)/60))
		}
		path := filepath.Join(t.TempDir(), "samples")
		if err := os.WriteFile(path, fmt.Appendf(nil, "%s%d 1\n", data, hours*3600+20), 0o600); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		err := resources(path, &out)
		return out.String(), err
	}
	rise := func(from, perHour float64) func(float64) float64 {
		return func(h float64) float64 { return from + perHour*h }
	}
	filling := func(h float64) float64 { return 500 + 520*min(h, 1) }      // 头 1 小时涨 520 个，之后不变
	wave := func(h float64) float64 { return 500 + 300*float64(int(h)%2) } // 每小时上下一次
	for _, c := range []struct {
		name  string
		hours int
		at    func(float64) float64
		leak  bool
	}{
		{"Redis键", 3, filling, false},
		{"Redis键", 4, filling, false},
		{"Redis键", 5, filling, false},
		{"Redis键", 4, rise(1000, 60), true},
		{"RabbitMQ积压", 4, wave, false},
		{"im-server协程", 4, rise(3600, 26), true}, // 按一成算查不出来
		{"im-server协程", 4, rise(3600, 20), false},
		{"MySQL连接", 4, rise(16, 26), true},
		{"im-server打开的文件", 4, rise(1600, 26), true},
		{"im-server堆MB", 4, rise(55, 6), true},
		{"im-server内存MB", 4, rise(200, 6), false},
		{"im-server内存MB", 4, rise(200, 15), true},
	} {
		got, err := run(c.name, c.hours, c.at)
		if (err != nil) != c.leak || strings.Contains(got, "**一直在涨**") != c.leak || !strings.Contains(got, "第四段") {
			t.Errorf("%s 挂 %d 小时，应当报 %v：%v\n%s", c.name, c.hours, c.leak, err, got)
		}
	}
	if got, err := run("Redis键", 2, filling); err != nil || !strings.Contains(got, "没有判断") || strings.Contains(got, "第四段") {
		t.Errorf("不到 3 小时的不该判断：%v\n%s", err, got)
	}
	if got, err := run("协程", 4, rise(100, 30)); err == nil || !strings.Contains(got, "| +30.0 | **一直在涨** |") {
		t.Errorf("每小时涨 30 的没有写对：%v\n%s", err, got)
	}
}
