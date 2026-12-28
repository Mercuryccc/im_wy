package task

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
)

// waitingJob 是只在等的定时任务：等到 release 关闭才做完，im-worker 要停时不等了。started 数开始了几次。
func waitingJob(started *atomic.Int32, release <-chan struct{}) *Registry {
	reg := NewRegistry()
	reg.AddJob(Job{Kind: "t_wait", Label: "等着", Run: func(ctx context.Context, _ *JobRun) (Result, error) {
		started.Add(1)
		select {
		case <-release:
			return Result{Summary: "做完了"}, nil
		case <-Stopping(ctx):
			return Result{}, fmt.Errorf("等队列：%w", ErrStopped)
		}
	}})
	return reg
}

// settled 记下一条消息怎么确认的。
type settled struct{ how string }

func (s *settled) Ack(uint64, bool) error { s.how = "确认"; return nil }
func (s *settled) Nack(_ uint64, _, requeue bool) error {
	s.how = fmt.Sprintf("退回队列 %v", requeue)
	return nil
}
func (s *settled) Reject(uint64, bool) error { s.how = "拒绝"; return nil }

// 只在等的定时任务，im-worker 要停时马上退回队列，运行记录还是 running；再取到时从头执行。没有用 RabbitMQ。
func TestStopRequeuesWaitingJob(t *testing.T) {
	conn, release := mysqltest.New(t), make(chan struct{})
	var started atomic.Int32
	w := NewWorker(conn, nil, DefaultTopology(), waitingJob(&started, release), nil)
	id, err := TriggerJob(t.Context(), conn, w.reg, "t_wait", protocol.MonitorTriggerManual, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var tid, payload []byte
	if err := conn.QueryRow("SELECT task_id, payload FROM outbox").Scan(&tid, &payload); err != nil {
		t.Fatal(err)
	}
	take := func(stop bool) string {
		before := started.Load()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var s settled
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.process(WithStop(ctx, ctx.Done()), nil, w.reg.Queues()[0], amqp.Delivery{Acknowledger: &s, MessageId: fmt.Sprintf("%x", tid), Type: JobKind.Name, Body: payload})
		}()
		waitFor(t, 10*time.Second, "开始执行", func() bool { return started.Load() > before })
		if stop {
			cancel()
		} else {
			close(release)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("10 秒内没有处理完")
		}
		return s.how
	}
	for _, c := range []struct {
		stop        bool
		how, status string
	}{{true, "退回队列 true", protocol.MonitorRunRunning}, {false, "确认", protocol.MonitorRunSucceeded}} {
		how := take(c.stop)
		if r, err := db.New(conn).GetJobRun(t.Context(), id); err != nil || how != c.how || r.Status != c.status || r.Error != "" {
			t.Errorf("要停 %v：%s，运行记录 = %+v %v", c.stop, how, r, err)
		}
	}
}

// 对着真的 RabbitMQ：停止时很快退出，不进重试和死信，重新启动后接着执行。
func TestWorkerStopsWhileWaiting(t *testing.T) {
	e, release := newEnv(t, JobKind.Queue), make(chan struct{})
	var started atomic.Int32
	reg := waitingJob(&started, release)
	if _, err := TriggerJob(t.Context(), e.db, reg, "t_wait", protocol.MonitorTriggerManual, 1, time.Now()); err != nil {
		t.Fatal(err)
	}
	e.publishAll(t)
	stop := startWorker(t, NewWorker(e.db, e.conn, e.topo, reg, nil))
	waitFor(t, 10*time.Second, "开始执行", func() bool { return started.Load() == 1 })
	stop()
	if n := e.count(t, "SELECT COUNT(*) FROM job_runs WHERE status = 'running'"); n != 1 {
		t.Errorf("停下后还在运行的记录 %d 条，应为 1 条", n)
	}
	close(release)
	startWorker(t, NewWorker(e.db, e.conn, e.topo, reg, nil))
	waitFor(t, 10*time.Second, "重新启动后做完", func() bool {
		return e.count(t, "SELECT COUNT(*) FROM job_runs WHERE status = 'succeeded'") == 1
	})
	if n := messages(t, e.channel(t), e.topo.RetryQueue(JobKind.Queue, 0)) + e.count(t, "SELECT COUNT(*) FROM dead_tasks"); n != 0 {
		t.Errorf("重试和死信里有 %d 条", n)
	}
}
