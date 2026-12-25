package task

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"im/server/internal/db"
	"im/server/internal/mq"
	"im/server/internal/mq/mqtest"
	"im/server/internal/mysql"
	"im/server/internal/protocol"
)

var kindCount = Kind{
	Name:    "test.count",
	Queue:   "test.count",
	Summary: func(p []byte) string { return "计数 " + string(p) },
}

// counterTable 建一张计数表，handler 在任务的事务里给它加 1，用来检查任务生效了几次。
func (e *env) counterTable(t *testing.T) {
	t.Helper()
	if _, err := e.db.Exec("CREATE TABLE test_counter (id INT PRIMARY KEY, n INT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec("INSERT INTO test_counter VALUES (1, 0)"); err != nil {
		t.Fatal(err)
	}
}

func (e *env) counter(t *testing.T) int { return e.count(t, "SELECT n FROM test_counter WHERE id = 1") }

// increment 是给计数表加 1 的 handler。
func increment(ctx context.Context, t *Task) error {
	tx, err := t.Tx(ctx)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE test_counter SET n = n + 1 WHERE id = 1")
	return err
}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	r.AddQueue(QueueConfig{Name: "a", Label: "甲", Concurrency: 4})
	r.Handle(Kind{Name: "k1", Queue: "a"}, increment)
	r.Handle(Kind{Name: "k2", Queue: "b"}, increment)
	r.AddQueue(QueueConfig{Name: "b", Label: "乙"})
	qs := r.Queues()
	if len(qs) != 2 || qs[0].Concurrency != 4 || qs[1].Label != "乙" || qs[1].Concurrency != 1 || qs[1].Timeout != DefaultTimeout {
		t.Errorf("队列 = %+v", qs)
	}
	if r.handler("k2") == nil || r.handler("none") != nil {
		t.Error("handler 查找不对")
	}
	if r.summary("k1", []byte("{}")) != "" {
		t.Error("没登记 Summary 时应为空")
	}
	defer func() {
		if recover() == nil {
			t.Error("重复登记应 panic")
		}
	}()
	r.Handle(Kind{Name: "k1", Queue: "a"}, increment)
}

func TestPermanentAndTruncate(t *testing.T) {
	err := fmt.Errorf("包装：%w", Permanent(errors.New("坏")))
	if !isPermanent(err) || isPermanent(errors.New("x")) || err.Error() != "包装：坏" {
		t.Errorf("Permanent = %v", err)
	}
	if truncate("一二三四", 2) != "一二" || truncate("ab", 5) != "ab" {
		t.Error("truncate 不对")
	}
	task := &Task{Kind: "k", Payload: []byte("{bad")}
	var v map[string]any
	if err := task.Decode(&v); !isPermanent(err) {
		t.Errorf("内容不合法应是不可重试的错误：%v", err)
	}
}

// 同一任务投递两次（例如投递后没来得及删 outbox）只生效一次。
func TestConsumerIdempotent(t *testing.T) {
	e := newEnv(t, kindCount.Queue)
	e.counterTable(t)
	reg := NewRegistry()
	var calls atomic.Int32
	reg.Handle(kindCount, func(ctx context.Context, t *Task) error { calls.Add(1); return increment(ctx, t) })

	id := NewID()
	for range 2 {
		if err := enqueueID(context.Background(), e.db, id, kindCount, 1, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	e.publishAll(t)
	startWorker(t, NewWorker(e.db, e.conn, e.topo, reg, nil))
	ch := e.channel(t)
	waitFor(t, 10*time.Second, "两条消息都处理完", func() bool {
		return messages(t, ch, e.topo.Queue(kindCount.Queue)) == 0 && e.count(t, "SELECT COUNT(*) FROM task_done") == 1
	})
	time.Sleep(300 * time.Millisecond)
	if n := e.counter(t); n != 1 {
		t.Errorf("生效 %d 次，应为 1 次（handler 调用 %d 次）", n, calls.Load())
	}
}

// 并发数不超过设置；收到停止信号时做完正在处理的任务再退出，没开始的留在队列里。
func TestConsumerConcurrencyAndGracefulStop(t *testing.T) {
	e := newEnv(t, kindCount.Queue)
	e.counterTable(t)
	reg := NewRegistry()
	reg.AddQueue(QueueConfig{Name: kindCount.Queue, Concurrency: 2})
	var running, peak, started atomic.Int32
	release := make(chan struct{})
	reg.Handle(kindCount, func(ctx context.Context, t *Task) error {
		n := running.Add(1)
		defer running.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		started.Add(1)
		<-release
		return increment(ctx, t)
	})
	for i := range 5 {
		e.enqueue(t, kindCount, i)
	}
	e.publishAll(t)
	stop := startWorker(t, NewWorker(e.db, e.conn, e.topo, reg, nil))
	waitFor(t, 10*time.Second, "两个任务开始处理", func() bool { return started.Load() == 2 })
	time.Sleep(300 * time.Millisecond)
	if started.Load() != 2 || peak.Load() != 2 {
		t.Fatalf("并发上限 2：开始了 %d 个，最多同时 %d 个", started.Load(), peak.Load())
	}

	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("正在处理任务时就退出了")
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(20 * time.Second):
		t.Fatal("任务做完后没有退出")
	}
	if n := e.counter(t); n != 2 || started.Load() != 2 {
		t.Errorf("停止时做完的任务 = %d，开始的 = %d，都应为 2", n, started.Load())
	}
	ch := e.channel(t)
	waitFor(t, 5*time.Second, "没开始的 3 个任务留在队列里", func() bool {
		return messages(t, ch, e.topo.Queue(kindCount.Queue)) == 3
	})
}

// 验收：一直失败的任务重试四次后进死信，能重新投递。
func TestRetryDeadAndRequeue(t *testing.T) {
	e := newEnv(t, kindCount.Queue)
	e.counterTable(t)
	reg := NewRegistry()
	var calls atomic.Int32
	var healthy atomic.Bool
	var gaps []time.Duration
	var mu sync.Mutex
	last := time.Time{}
	reg.Handle(kindCount, func(ctx context.Context, t *Task) error {
		mu.Lock()
		if !last.IsZero() {
			gaps = append(gaps, time.Since(last))
		}
		last = time.Now()
		mu.Unlock()
		if int(calls.Add(1))-1 != t.Attempts && !healthy.Load() {
			return Permanent(fmt.Errorf("第 %d 次调用的 Attempts = %d", calls.Load(), t.Attempts))
		}
		if !healthy.Load() {
			return errors.New("一直失败")
		}
		return increment(ctx, t)
	})
	id := e.enqueue(t, kindCount, 7)
	e.publishAll(t)
	startWorker(t, NewWorker(e.db, e.conn, e.topo, reg, nil))

	var dead db.DeadTask
	waitFor(t, 30*time.Second, "进死信", func() bool {
		rows, err := db.New(e.db).ListDeadTasks(context.Background(), e.topo.Queue(kindCount.Queue))
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 {
			dead = rows[0]
			return true
		}
		return false
	})
	if calls.Load() != 5 {
		t.Errorf("处理了 %d 次，应为 5 次（1 次加 4 次重试）", calls.Load())
	}
	mu.Lock()
	for i, d := range gaps {
		if want := e.topo.Delays[i]; d < want {
			t.Errorf("第 %d 次重试只等了 %v，应至少 %v", i+1, d, want)
		}
	}
	mu.Unlock()
	if dead.Attempts != 5 || dead.LastError != "一直失败" || dead.TaskKind != kindCount.Name || dead.Summary != "计数 7" ||
		dead.Status != protocol.MonitorDeadPending || string(dead.TaskID) != string(id[:]) || string(dead.Payload) != "7" ||
		dead.FirstFailedAt.After(dead.DeadAt) || dead.DeadAt.Sub(dead.FirstFailedAt) < 1900*time.Millisecond {
		t.Errorf("死信 = %+v", dead)
	}
	ch := e.channel(t)
	for level := range e.topo.Delays {
		if n := messages(t, ch, e.topo.RetryQueue(kindCount.Queue, level)); n != 0 {
			t.Errorf("重试队列 %d 还有 %d 条", level, n)
		}
	}
	if n, err := Backlog(context.Background(), e.conn, e.db, e.topo, kindCount.Queue); err != nil || n != 0 {
		t.Errorf("都做完后的积压 = %d %v", n, err)
	}
	other := e.topo.RetryQueue("other", 0)
	if _, err := ch.QueueDeclare(other, true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = ch.QueueDelete(other, false, false, false) }()
	if err := ch.PublishWithContext(context.Background(), "", other, false, false, amqp.Publishing{Body: []byte("1")}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, "第二个队列有任务时也算积压", func() bool {
		n, err := Backlog(context.Background(), e.conn, e.db, e.topo, kindCount.Queue, "other")
		return err == nil && n == 1
	})
	stats, err := QueueStats(context.Background(), e.conn, e.db, e.topo, reg.Queues())
	if err != nil || len(stats) != 1 || stats[0].Dead != 1 || stats[0].Consumers != 1 || stats[0].Name != e.topo.Queue(kindCount.Queue) {
		t.Errorf("队列统计 = %+v %v", stats, err)
	}
	m := &Meter{DB: e.db, Conn: e.conn, KV: mapKV{}, Topo: e.topo}
	if got, err := m.Queues(context.Background(), reg.Queues(), time.Now()); err != nil || len(got) != 1 || got[0].Dead != 1 || got[0].OldestSeconds != 0 || got[0].Unfinished != 0 {
		t.Errorf("带等待时间的统计 = %+v %v", got, err)
	}
	if n, err := DeadCounts(context.Background(), e.db); err != nil || len(n) != 1 || n[e.topo.Queue(kindCount.Queue)] != 1 {
		t.Errorf("待处理死信 = %v %v", n, err)
	}

	// 修好后重新投递：同一任务 ID、重试次数清零，生效一次。
	healthy.Store(true)
	ctx := context.Background()
	if _, _, err := Requeue(ctx, e.db, e.topo, reg, DeadAction{}, 9, time.Now()); !errors.Is(err, ErrInvalidDeadAction) {
		t.Errorf("没选死信 = %v", err)
	}
	done, skipped, err := Requeue(ctx, e.db, e.topo, reg, DeadAction{IDs: []int64{dead.ID, 99999}}, 9, time.Now())
	if err != nil || done != 1 || skipped != 1 {
		t.Fatalf("重新投递 = %d %d %v", done, skipped, err)
	}
	var tid []byte
	if err := e.db.QueryRow("SELECT task_id FROM outbox").Scan(&tid); err != nil || string(tid) != string(id[:]) {
		t.Fatalf("outbox 里应是原任务 ID：%x %v", tid, err)
	}
	e.publishAll(t)
	waitFor(t, 10*time.Second, "重新投递的任务完成", func() bool { return e.counter(t) == 1 })
	if done, skipped, _ := Requeue(ctx, e.db, e.topo, reg, DeadAction{IDs: []int64{dead.ID}}, 9, time.Now()); done != 0 || skipped != 1 {
		t.Errorf("已处理的应跳过：%d %d", done, skipped)
	}
	var status string
	var by sql.NullInt64
	_ = e.db.QueryRow("SELECT status, handled_by FROM dead_tasks WHERE id = ?", dead.ID).Scan(&status, &by)
	if status != protocol.MonitorDeadRequeued || by.Int64 != 9 {
		t.Errorf("死信状态 = %s %v", status, by)
	}
}

// 不可重试的错误直接进死信；按队列放弃。
func TestPermanentFailureAndDiscard(t *testing.T) {
	e := newEnv(t, kindCount.Queue)
	reg := NewRegistry()
	var calls atomic.Int32
	reg.Handle(kindCount, func(ctx context.Context, t *Task) error {
		calls.Add(1)
		var v struct{ N int }
		return t.Decode(&v)
	})
	e.enqueue(t, kindCount, "不是对象")
	e.enqueue(t, kindCount, []int{1})
	e.publishAll(t)
	startWorker(t, NewWorker(e.db, e.conn, e.topo, reg, nil))
	queue := e.topo.Queue(kindCount.Queue)
	waitFor(t, 10*time.Second, "两个任务进死信", func() bool {
		return e.count(t, "SELECT COUNT(*) FROM dead_tasks WHERE queue = ? AND attempts = 1", queue) == 2
	})
	if calls.Load() != 2 {
		t.Errorf("不可重试的任务处理了 %d 次", calls.Load())
	}
	done, skipped, err := Discard(context.Background(), e.db, DeadAction{Queue: queue}, 9, time.Now())
	if err != nil || done != 2 || skipped != 0 {
		t.Fatalf("放弃 = %d %d %v", done, skipped, err)
	}
	if n := e.count(t, "SELECT COUNT(*) FROM dead_tasks WHERE status = 'discarded' AND handled_at IS NOT NULL"); n != 2 {
		t.Errorf("已放弃 = %d", n)
	}
	if n := e.outboxCount(t); n != 0 {
		t.Errorf("放弃不应重新投递：outbox 有 %d 条", n)
	}
}

// 验收：im-worker 消费到一半被杀，重启后任务完成，且只生效一次。用子进程真杀：
//   - before_commit：handler 改了数据库、还没提交时被杀；数据库回滚，任务重新投递后生效一次；
//   - after_commit：提交了、还没确认消息时被杀；任务重新投递，按任务 ID 跳过，不再生效。
func TestKilledWorkerExactlyOnce(t *testing.T) {
	for _, stage := range []string{"before_commit", "after_commit"} {
		t.Run(stage, func(t *testing.T) {
			e := newEnv(t, kindCount.Queue)
			e.counterTable(t)
			e.enqueue(t, kindCount, 1)
			e.publishAll(t)

			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperWorkerProcess$", "-test.count=1", "-test.v") //nolint:gosec // 启动测试程序自己
			cmd.Env = append(os.Environ(),
				"IM_TEST_TASK_CHILD="+stage,
				"IM_TEST_TASK_DSN="+e.dsn,
				"IM_TEST_TASK_PREFIX="+e.topo.Prefix,
			)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ready := make(chan bool, 1)
			go func() {
				sc := bufio.NewScanner(out)
				for sc.Scan() {
					if strings.Contains(sc.Text(), "WORKER_READY") {
						ready <- true
						break
					}
				}
				for sc.Scan() { // 读完，免得子进程写满管道
				}
			}()
			select {
			case <-ready:
			case <-time.After(30 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatal("子进程 30 秒内没处理到任务")
			}
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			wantBefore := map[string]int{"before_commit": 0, "after_commit": 1}[stage]
			if n := e.counter(t); n != wantBefore {
				t.Fatalf("被杀后计数 = %d，应为 %d", n, wantBefore)
			}

			// “重启”：本进程起一个新的 Worker。
			reg := NewRegistry()
			var calls atomic.Int32
			reg.Handle(kindCount, func(ctx context.Context, t *Task) error { calls.Add(1); return increment(ctx, t) })
			startWorker(t, NewWorker(e.db, e.conn, e.topo, reg, nil))
			ch := e.channel(t)
			waitFor(t, 20*time.Second, "任务重新投递并处理完", func() bool {
				return e.count(t, "SELECT COUNT(*) FROM task_done") == 1 && messages(t, ch, e.topo.Queue(kindCount.Queue)) == 0
			})
			time.Sleep(500 * time.Millisecond)
			if n := e.counter(t); n != 1 {
				t.Errorf("任务生效 %d 次，应为 1 次", n)
			}
			wantCalls := map[string]int32{"before_commit": 1, "after_commit": 0}[stage]
			if calls.Load() != wantCalls {
				t.Errorf("重启后 handler 调用 %d 次，应为 %d 次", calls.Load(), wantCalls)
			}
		})
	}
}

// TestHelperWorkerProcess 是 TestKilledWorkerExactlyOnce 启动的子进程：处理到指定阶段时打印 WORKER_READY 并卡住，等着被杀。
func TestHelperWorkerProcess(t *testing.T) {
	stage := os.Getenv("IM_TEST_TASK_CHILD")
	if stage == "" {
		t.Skip("只作为 TestKilledWorkerExactlyOnce 的子进程运行")
	}
	ctx := context.Background()
	sqlDB, err := mysql.Open(ctx, os.Getenv("IM_TEST_TASK_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	conn := mq.New(mqtest.URL(t), "im-test-child")
	reg := NewRegistry()
	hang := func() {
		fmt.Println("WORKER_READY")
		time.Sleep(time.Hour)
	}
	reg.Handle(kindCount, func(ctx context.Context, t *Task) error {
		if err := increment(ctx, t); err != nil {
			return err
		}
		if stage == "before_commit" {
			hang()
		}
		return nil
	})
	w := NewWorker(sqlDB, conn, testTopology(os.Getenv("IM_TEST_TASK_PREFIX")), reg, nil)
	if stage == "after_commit" {
		w.afterCommit = func(*Task) { hang() }
	}
	w.Run(ctx)
}
