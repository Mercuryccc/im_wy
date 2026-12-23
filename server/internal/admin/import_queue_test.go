package admin

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/mq/mqtest"
	"im/server/internal/task"
)

// 走一遍真实的任务队列：确认导入后经 RabbitMQ 交给 im-worker 写入，im-server 通知并补记日志。
func TestImportThroughQueue(t *testing.T) {
	conn, prefix := mqtest.New(t)
	e := newEnv(t)
	topo := task.Topology{Prefix: prefix, Delays: task.DefaultTopology().Delays}
	reg := task.NewRegistry()
	e.svc.RegisterTasks(reg)
	t.Cleanup(func() {
		ch, err := conn.Channel(context.Background())
		if err != nil {
			return
		}
		defer func() { _ = ch.Close() }()
		_ = topo.DeleteQueues(ch, KindImport.Queue)
		_, _ = ch.QueueDelete(topo.DeadQueue(), false, false, false)
	})
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	stop := sync.OnceFunc(func() { cancel(); wg.Wait() })
	defer stop()
	wg.Go(func() { task.NewPublisher(e.conn, conn, topo, nil).Run(ctx) })
	wg.Go(func() { task.NewWorker(e.conn, conn, topo, reg, nil).Run(ctx) })
	wg.Go(func() { e.svc.RunImports(ctx) })

	id := e.confirmed(t, []string{"甲|N0001|13900000001|后勤处|司机||", "乙|N0002|13900000002|财务部|会计||"}, []string{"后勤处|"})
	deadline := time.Now().Add(time.Minute)
	for e.row(t, "SELECT COUNT(logged_at) FROM user_imports") != "1" {
		if time.Now().After(deadline) {
			t.Fatalf("1 分钟内没有写完：%+v", e.imported(t, id))
		}
		time.Sleep(100 * time.Millisecond)
	}
	stop()
	if v := e.imported(t, id); v.Status != "done" || v.Result.CreatedUsers != 2 || v.Result.CreatedDepts != 1 || e.orgN != 1 {
		t.Errorf("导入 = %+v %+v，推送 %d 次", v, v.Result, e.orgN)
	}
	if a := e.logs(); strings.Join(a, "，") != "admin.import.upload import:1，admin.import.confirm import:1，admin.import.confirm import:1" {
		t.Errorf("日志 = %q", a)
	}
}
