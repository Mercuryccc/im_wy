// Package pace 供测试判断快慢：只和同一台电脑上做的另一次比倍数，不看用了几秒，电脑忙、开了竞态检测时一样准。
package pace

import (
	"testing"
	"time"
)

const (
	warmup = 3                     // 先把 base 跑几次：第一次总要慢一些，会把倍数算小
	rounds = 10                    // 比不过时再试几轮。取的是各自最快的一次，真的慢，试多少轮都一样
	giveUp = 30 * time.Second      // 一次就要好几秒的，比不过时不跑满，免得撞上整个测试的时限
	least  = 10 * time.Millisecond // 太快的连着跑，够这么久再算平均：Windows 的时钟半毫秒才走一格
)

// Within 在 run 比 base 慢 times 倍以上时报错。
func Within(t testing.TB, what string, times int, base, run func()) {
	t.Helper()
	if fast, slow, ok := compare(times, base, run); !ok {
		t.Errorf("%s：用了 %v，是 %v 的 %.1f 倍，应在 %d 倍以内", what, slow, fast, float64(slow)/float64(fast), times)
	}
}

// Linear 在输入从 n 变成 4n、用时变成 10 倍以上时报错：和输入成正比的约 4 倍，和平方成正比的约 16 倍。
func Linear(t testing.TB, what string, n int, run func(n int)) {
	t.Helper()
	Within(t, what, 10, func() { run(n) }, func() { run(4 * n) })
}

func compare(times int, base, run func()) (fast, slow time.Duration, ok bool) {
	start := time.Now()
	fast, slow = time.Hour, time.Hour
	for range warmup {
		fast = min(fast, took(base))
	}
	for range rounds {
		if slow = min(slow, took(run)); slow <= time.Duration(times)*fast {
			return fast, slow, true
		}
		if time.Since(start) > giveUp {
			break
		}
		fast = min(fast, took(base))
	}
	return fast, slow, false
}

// took 是 f 跑一次的用时。
func took(f func()) time.Duration {
	start := time.Now()
	for n := time.Duration(1); ; n++ {
		if f(); time.Since(start) >= least {
			return time.Since(start) / n
		}
	}
}
