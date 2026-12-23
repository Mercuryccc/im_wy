package audit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

func (e *chainEnv) at(t time.Time, n int) {
	e.l.clock = func() time.Time { return t }
	e.write(n)
}

// 只删到期的，最旧的未到期日志之前全部删掉；之后的校验从清理记录接上；没有新到期的就什么都不做。
func TestPrune(t *testing.T) {
	e := newChain(t, 0)
	ctx := context.Background()
	now := time.Date(2027, 8, 31, 3, 0, 0, 0, time.UTC)
	e.c.clock = func() time.Time { return now }
	e.at(now.AddDate(0, -9, 0), 4)
	e.at(time.Date(2027, 2, 27, 0, 0, 0, 0, time.UTC), 2)
	e.at(time.Date(2027, 2, 28, 4, 0, 0, 0, time.UTC), 1) // 2 月没有 31 号，按 2 月 28 日算，还在保留期内
	e.at(now.AddDate(0, -8, 0), 1)                        // 时钟错过的一条：排在没到期的后面，不能带着前面的一起删
	e.at(now.Add(-time.Hour), 3)

	if _, err := e.c.Prune(ctx, 5, "root", "h1", nil); err == nil || !strings.Contains(err.Error(), "至少保留 6 个月") {
		t.Errorf("少于 6 个月：%v", err)
	}
	n, err := e.c.Prune(ctx, 6, "root", "h1", nil)
	if err != nil || n != 6 {
		t.Fatalf("删了 %d 条，%v", n, err)
	}
	if r := e.verify(); r.Reason != "" || r.FromID != 7 || r.ToID != 12 {
		t.Errorf("清理后 %+v", r)
	}
	if r := e.row(12); r.Action != "ops.audit_prune" || r.ActorRole != protocol.AuditActorOps || !strings.Contains(r.Detail, `"to_id":6`) ||
		!strings.Contains(r.Summary, "2027-02-28") {
		t.Errorf("操作日志 %+v", r)
	}
	if n, err := e.c.Prune(ctx, 6, "root", "h1", nil); err != nil || n != 0 {
		t.Errorf("再清理一次删了 %d 条，%v", n, err)
	}

	// 全部到期时留下最新一条，新日志接得上。
	e.c.clock = func() time.Time { return now.AddDate(2, 0, 0) }
	if n, err = e.c.Prune(ctx, 6, "root", "h1", nil); err != nil || n != 5 {
		t.Errorf("全部到期时删了 %d 条，%v", n, err)
	}
	e.l.Record(ctx, auth.AuditEntry{Action: "auth.login", ActorID: 9})
	if r := e.verify(); r.Reason != "" || r.FromID != 12 || r.ToID != 14 {
		t.Errorf("全部到期清理后 %+v", r)
	}
}

// 链断了不清理；清理到一半断开，再执行时接着删。
func TestPruneBrokenAndResume(t *testing.T) {
	e := newChain(t, 0)
	ctx := context.Background()
	e.at(time.Now().AddDate(-1, 0, 0), 5)
	e.at(time.Now(), 1)
	e.exec("UPDATE audit_log SET ip = '' WHERE id = 2")
	if n, err := e.c.Prune(ctx, 6, "root", "h1", nil); err == nil || n != 0 || !strings.Contains(err.Error(), "没有清理") {
		t.Errorf("断裂时删了 %d 条，%v", n, err)
	}
	if all, _ := e.c.anchors.load(); len(all) != 0 {
		t.Errorf("断裂时写了清理记录 %+v", all)
	}
	e.exec("UPDATE audit_log SET ip = '10.0.0.1' WHERE id = 2")
	if err := e.c.anchors.add(anchor{At: time.Now(), LogID: 5, Hash: e.row(5).Hash, Pruned: true}); err != nil {
		t.Fatal(err)
	}
	e.c.pruneBatch = 2
	e.exec("CREATE TRIGGER stop BEFORE DELETE ON audit_log FOR EACH ROW BEGIN IF OLD.id = 4 THEN SIGNAL SQLSTATE '45000'; END IF; END")
	if n, err := e.c.Prune(ctx, 6, "root", "h1", nil); err == nil || n != 2 {
		t.Errorf("中途出错时删了 %d 条，%v", n, err)
	}
	if r := e.row(7); r.Action != "ops.audit_prune" || !strings.Contains(r.Detail, `"deleted":2`) || !strings.Contains(r.Detail, `"ok":false`) ||
		!strings.Contains(r.Summary, "没删完") {
		t.Errorf("中途出错的操作日志 %+v", r)
	}
	if r := e.verify(); r.Reason != "" || r.FromID != 6 {
		t.Errorf("没删完时 %+v", r)
	}
	e.exec("DROP TRIGGER stop")
	if n, err := e.c.Prune(ctx, 6, "root", "h1", nil); err != nil || n != 3 {
		t.Errorf("接着删了 %d 条，%v", n, err)
	}
	if r := e.row(8); !strings.Contains(r.Detail, `"deleted":3`) || !strings.Contains(r.Detail, `"ok":true`) {
		t.Errorf("接着删的操作日志 %+v", r)
	}
}

// 删到一半按 Ctrl+C：MySQL 会把这条 DELETE 做完，没有提交的要回滚，返回的条数、日志和库里剩下的才对得上。
func TestPruneInterrupted(t *testing.T) {
	e := newChain(t, 0)
	e.at(time.Now().AddDate(-1, 0, 0), 5)
	e.at(time.Now(), 1)
	e.c.pruneBatch = 2
	e.exec("CREATE TRIGGER slow BEFORE DELETE ON audit_log FOR EACH ROW BEGIN IF OLD.id = 4 THEN DO SLEEP(1); END IF; END")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	count := func(where string) (n int) {
		if err := e.db.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM audit_log WHERE "+where).Scan(&n); err != nil {
			t.Error(err)
		}
		return n
	}
	go func() {
		for i := 0; i < 500 && count("id = 1") > 0; i++ { // 等第一批提交，第二批停在第 4 条
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	if n, err := e.c.Prune(ctx, 6, "root", "h1", nil); !errors.Is(err, context.Canceled) || n != 2 {
		t.Errorf("中断时删了 %d 条，%v", n, err)
	}
	if r := e.row(7); r.Action != "ops.audit_prune" || !strings.Contains(r.Detail, `"deleted":2`) || !strings.Contains(r.Detail, `"ok":false`) {
		t.Errorf("中断的操作日志 %+v", r)
	}
	if left := count("id <= 5 FOR UPDATE"); left != 3 { // FOR UPDATE 等被中断的那条 DELETE 结束
		t.Errorf("中断后还剩 %d 条过期的，应为 3 条", left)
	}
	e.exec("DROP TRIGGER slow")
	if n, err := e.c.Prune(context.Background(), 6, "root", "h1", nil); err != nil || n != 3 {
		t.Errorf("接着删了 %d 条，%v", n, err)
	}
}
