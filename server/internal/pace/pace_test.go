package pace

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// 用假时钟：base 每次 10 毫秒，run 依次用 took 里的毫秒数，用完以后一直用最后一个。
func TestCompare(t *testing.T) {
	for _, c := range []struct {
		name string
		took []int
		ok   bool
		runs int
	}{
		{"没超过，一次就够", []int{100}, true, 1},
		{"被打断了几次的不算", []int{900, 500, 40}, true, 3},
		{"一直慢", []int{160}, false, rounds},
		{"慢得多的不跑满", []int{12_000}, false, 3},
	} {
		synctest.Test(t, func(t *testing.T) {
			runs := 0
			wait := func(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }
			fast, slow, ok := compare(10, func() { wait(10) }, func() { wait(c.took[min(runs, len(c.took)-1)]); runs++ })
			if ok != c.ok || runs != c.runs || fast != 10*time.Millisecond || slow != time.Duration(slices.Min(c.took))*time.Millisecond {
				t.Errorf("%s：%v，跑了 %d 次，%v 和 %v", c.name, ok, runs, fast, slow)
			}
		})
	}
}
