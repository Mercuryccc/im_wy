package task

import (
	"context"
	"errors"
)

// ErrStopped 是任务因为 im-worker 要停而没做完：Handler 或 Job.Run 返回它时任务退回队列，不计失败次数，
// 定时任务的运行记录留在 running，下次启动后从头再执行，和 im-worker 被杀时一样。
var ErrStopped = errors.New("im-worker 正在停止，任务下次再做")

type stopKey struct{}

// WithStop 让 Stopping 在 stop 关闭时关闭。Worker 给每个任务都带上，别处只有测试用。
func WithStop(ctx context.Context, stop <-chan struct{}) context.Context {
	return context.WithValue(ctx, stopKey{}, stop)
}

// Stopping 在 im-worker 开始停止时关闭。停止时不打断正在处理的任务，要等它做完；只是在等的（等队列清空、等依赖恢复）
// 要看着它，关闭时返回 ErrStopped，不然 im-worker 一直停不下来。不在 im-worker 里时永远不关闭。
func Stopping(ctx context.Context) <-chan struct{} {
	stop, _ := ctx.Value(stopKey{}).(<-chan struct{})
	return stop
}
