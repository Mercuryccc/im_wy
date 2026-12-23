// Package servicetest 给“停掉、重启依赖服务”的验收测试用：用 docker 命令停、启 CI 里的服务容器。
//
// 这类测试会打断同时在跑的其他测试，所以只在 CI 单独的一步里跑（ci.yml「中断依赖服务的测试」）：
// 那一步设 IM_TEST_DISRUPTIVE=1 和容器 ID（IM_TEST_REDIS_CONTAINER、IM_TEST_RABBITMQ_CONTAINER、IM_TEST_ES_CONTAINER），
// 并用 -p 1 逐个包运行；测试函数名都以 TestDisruptive 开头。没有设置时跳过。
package servicetest

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Container 返回环境变量 env 里的容器 ID；不是中断测试的那一步时跳过当前测试。
func Container(t testing.TB, env string) string {
	t.Helper()
	if os.Getenv("IM_TEST_DISRUPTIVE") == "" {
		t.Skip("没有设置 IM_TEST_DISRUPTIVE，跳过停、启依赖服务的测试")
	}
	id := os.Getenv(env)
	if id == "" {
		t.Fatalf("设置了 IM_TEST_DISRUPTIVE，但没有设置 %s", env)
	}
	return id
}

func docker(t testing.TB, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// 参数是固定的 docker 子命令和 CI 给的容器 ID，只在测试里用。
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput() //nolint:gosec // 见上一行
	if err != nil {
		t.Fatalf("docker %v：%v\n%s", args, err, out)
	}
}

// Stop 停掉容器。
func Stop(t testing.TB, id string) { t.Helper(); docker(t, "stop", id) }

// Start 启动容器（不等服务可用，调用方用 WaitFor 等）。
func Start(t testing.TB, id string) { t.Helper(); docker(t, "start", id) }

// Restart 重启容器。
func Restart(t testing.TB, id string) { t.Helper(); docker(t, "restart", id) }

// WaitFor 每隔半秒调一次 ok，直到返回 true；timeout 内没等到就失败。
func WaitFor(t testing.TB, timeout time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("等了 %s，%s", timeout, what)
		}
		time.Sleep(500 * time.Millisecond)
	}
}
