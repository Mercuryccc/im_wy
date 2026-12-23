package audit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// chainEnv 是写了 n 条日志的库和它的 Chain。
type chainEnv struct {
	t    *testing.T
	db   *sql.DB
	l    *Log
	c    *Chain
	logs bytes.Buffer // 服务日志
}

func newChain(t *testing.T, n int) *chainEnv {
	t.Helper()
	conn := mysqltest.New(t)
	e := &chainEnv{t: t, db: conn, l: New(conn, nil)}
	e.c = NewChain(conn, e.l, t.TempDir(), slog.New(slog.NewJSONHandler(&e.logs, nil)))
	e.write(n)
	return e
}

func (e *chainEnv) write(n int) {
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			e.l.Record(context.Background(), auth.AuditEntry{Action: "file.download", ActorID: 9, Target: fmt.Sprintf("file:%d", i),
				Summary: "下载文件", IP: "10.0.0.1", Detail: map[string]any{"file_id": i, "name": "a.txt"}})
		})
	}
	wg.Wait()
}

func (e *chainEnv) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.ExecContext(context.Background(), query, args...); err != nil {
		e.t.Fatalf("%s：%v", query, err)
	}
}

func (e *chainEnv) verify() *Result {
	e.t.Helper()
	r, err := e.c.Verify(context.Background(), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// daily 执行一次每天的任务，返回运行结果。
func (e *chainEnv) daily() task.Result {
	e.t.Helper()
	r := task.NewJobRun(e.db, 1)
	r.Trigger = protocol.MonitorTriggerSchedule
	res, err := e.c.run(context.Background(), r)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

// rehash 模拟知道算法的人：从 id 起把后面每条的哈希都重算一遍。
func (e *chainEnv) rehash(from int64) {
	e.t.Helper()
	ctx := context.Background()
	rows, err := e.c.q.AuditLogBatch(ctx, db.AuditLogBatchParams{AfterID: from - 2, ToID: 1 << 40, Limit: 1000})
	if err != nil {
		e.t.Fatal(err)
	}
	prev := zeroHash
	for _, r := range rows {
		if r.ID < from {
			prev = r.Hash
			continue
		}
		p := db.InsertAuditLogParams(r)
		p.PrevHash = prev
		if prev, err = chainHash(p); err != nil {
			e.t.Fatal(err)
		}
		e.exec("UPDATE audit_log SET prev_hash = ?, hash = ? WHERE id = ?", p.PrevHash, prev, r.ID)
	}
}

// forge 插一条 ID 不在链上的日志。
const forge = `INSERT INTO audit_log (id, at, actor_role, actor_id, action, target, target_label, summary, detail, ip, prev_hash, hash)
	VALUES (?, NOW(3), 'sysadmin', 9, 'admin.user.disable', 'user:12', '', '禁用账号', '{}', '', REPEAT('0', 64), REPEAT('0', 64))`

// 验收：直接在数据库里改日志，校验报出断裂的位置和原因。
func TestVerifyFindsTampering(t *testing.T) {
	for _, c := range []struct {
		name   string
		tamper func(e *chainEnv)
		at     int64
		reason string
	}{
		{"没有改动", func(*chainEnv) {}, 0, ""},
		{"改来源 IP", func(e *chainEnv) { e.exec("UPDATE audit_log SET ip = '10.0.0.2' WHERE id = 4") }, 4, protocol.AuditBreakHashMismatch},
		{"改操作人", func(e *chainEnv) { e.exec("UPDATE audit_log SET actor_id = 10 WHERE id = 1") }, 1, protocol.AuditBreakHashMismatch},
		{"改时间", func(e *chainEnv) { e.exec("UPDATE audit_log SET at = at + INTERVAL 1 DAY WHERE id = 8") }, 8, protocol.AuditBreakHashMismatch},
		{"改摘要", func(e *chainEnv) { e.exec("UPDATE audit_log SET summary = '预览文件' WHERE id = 5") }, 5, protocol.AuditBreakHashMismatch},
		{"改详情", func(e *chainEnv) { e.exec(`UPDATE audit_log SET detail = '{"file_id":1}' WHERE id = 6`) }, 6, protocol.AuditBreakHashMismatch},
		{"详情改得不是 JSON", func(e *chainEnv) { e.exec("UPDATE audit_log SET detail = 'x' WHERE id = 6") }, 6, protocol.AuditBreakHashMismatch},
		{"删中间一条", func(e *chainEnv) { e.exec("DELETE FROM audit_log WHERE id = 5") }, 6, protocol.AuditBreakIDGap},
		{"删最前面的", func(e *chainEnv) { e.exec("DELETE FROM audit_log WHERE id <= 2") }, 3, protocol.AuditBreakIDGap},
		{"改一条并重算它的哈希", func(e *chainEnv) {
			e.exec("UPDATE audit_log SET actor_id = 10 WHERE id = 4")
			p := e.row(4)
			h, _ := chainHash(p)
			e.exec("UPDATE audit_log SET hash = ? WHERE id = 4", h)
		}, 5, protocol.AuditBreakPrevMismatch},
		{"从中间起整段重算", func(e *chainEnv) {
			e.exec("UPDATE audit_log SET actor_id = 10 WHERE id = 4")
			e.rehash(4)
		}, 10, protocol.AuditBreakAnchorMismatch},
		{"整段重算后又锚定了一次", func(e *chainEnv) {
			e.exec("UPDATE audit_log SET actor_id = 10 WHERE id = 4")
			e.rehash(4)
			if err := e.c.anchors.add(anchor{At: e.c.now(), LogID: 10, Hash: e.row(10).Hash}); err != nil {
				e.t.Fatal(err)
			}
		}, 10, protocol.AuditBreakAnchorMismatch},
		{"在第 1 条之前插一条", func(e *chainEnv) {
			if _, err := e.db.Exec(forge, -1); err == nil {
				e.t.Error("应当插不进去")
			}
			e.exec("ALTER TABLE audit_log DROP CHECK chk_audit_log_id")
			e.exec(forge, -1)
		}, -1, protocol.AuditBreakPrevMismatch},
		{"截掉链尾", func(e *chainEnv) { e.exec("DELETE FROM audit_log WHERE id > 7") }, 10, protocol.AuditBreakAnchorMismatch},
		{"全部删掉", func(e *chainEnv) { e.exec("DELETE FROM audit_log") }, 10, protocol.AuditBreakAnchorMismatch},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newChain(t, 10)
			e.daily() // 锚定第 10 条，自己再写一条
			e.write(3)
			if r := e.verify(); r.Reason != "" || r.Checked != 14 || r.FromID != 1 || r.ToID != 14 {
				t.Fatalf("改之前就不对：%+v", r)
			}
			c.tamper(e)
			r := e.verify()
			if r.BrokenAt != c.at || r.Reason != c.reason {
				t.Errorf("断在 %d（%s），应为 %d（%s）", r.BrokenAt, r.Reason, c.at, c.reason)
			}
			if c.at > 0 && (r.Status() != protocol.AuditChainBroken || !strings.Contains(r.Msg(), fmt.Sprintf("第 %d 条", c.at))) {
				t.Errorf("说明 %s：%s", r.Status(), r.Msg())
			}
		})
	}
}

func (e *chainEnv) row(id int64) db.InsertAuditLogParams {
	e.t.Helper()
	rows, err := e.c.q.AuditLogBatch(context.Background(), db.AuditLogBatchParams{AfterID: id - 1, ToID: id, Limit: 1})
	if err != nil || len(rows) != 1 {
		e.t.Fatalf("读第 %d 条：%v", id, err)
	}
	return db.InsertAuditLogParams(rows[0])
}

// 每天的任务：锚点写进文件和服务日志，结果写进运行记录和操作日志；发现断裂时服务日志里有错误，锚点照写。
func TestDailyAnchor(t *testing.T) {
	e := newChain(t, 5)
	res := e.daily()
	if res.Stats["checked"] != 5.0 || res.Summary != "哈希链完整，共校验 5 条" {
		t.Errorf("运行结果 %+v", res)
	}
	last := e.row(5)
	all, err := e.c.anchors.load()
	if err != nil || len(all) != 1 || all[0].LogID != 5 || all[0].Hash != last.Hash || all[0].Pruned {
		t.Fatalf("锚点 %+v，%v", all, err)
	}
	if s := e.logs.String(); !strings.Contains(s, `"event":"audit_anchor"`) || !strings.Contains(s, last.Hash) {
		t.Errorf("服务日志里没有锚点：%s", s)
	}
	entry := e.row(6)
	var d struct {
		Status string `json:"status"`
		Anchor anchor `json:"anchor"`
	}
	if err := json.Unmarshal([]byte(entry.Detail), &d); err != nil || entry.Action != "audit.chain.verify" || entry.ActorRole != protocol.AuditActorSystem ||
		d.Status != protocol.AuditChainOK || d.Anchor.LogID != 5 || d.Anchor.Hash != last.Hash {
		t.Errorf("操作日志 %+v，%v", entry, err)
	}

	e.exec("UPDATE audit_log SET ip = '' WHERE id = 3")
	if res = e.daily(); res.Stats["broken_at_id"] != 3.0 || res.Stats["broken_reason"] != protocol.AuditBreakHashMismatch {
		t.Errorf("断裂的运行结果 %+v", res)
	}
	if !strings.Contains(e.logs.String(), `"event":"audit_chain_broken"`) {
		t.Errorf("服务日志里没有断裂：%s", e.logs.String())
	}
	if all, _ = e.c.anchors.load(); len(all) != 2 || all[1].LogID != 6 {
		t.Errorf("断裂后的锚点 %+v", all)
	}
}

// 按保留期清理过的日志从清理记录接上；清理记录之前的锚点不再比对。
func TestVerifyAfterPrune(t *testing.T) {
	e := newChain(t, 6)
	e.daily()
	e.write(3)
	cut := e.row(8)
	if err := e.c.anchors.add(anchor{At: e.c.now(), LogID: 8, Hash: cut.Hash, Pruned: true}); err != nil {
		t.Fatal(err)
	}
	e.exec("DELETE FROM audit_log WHERE id <= 8")
	if r := e.verify(); r.Reason != "" || r.FromID != 9 || r.ToID != 10 || r.Checked != 2 {
		t.Errorf("清理后 %+v", r)
	}
	e.exec(forge, 3) // 清理后空出来的 ID
	if r := e.verify(); r.BrokenAt != 3 || r.Reason != protocol.AuditBreakPrevMismatch {
		t.Errorf("在清理过的地方插一条 %+v", r)
	}
	e.exec("DELETE FROM audit_log WHERE id = 3")
	e.exec("DELETE FROM audit_log WHERE id = 9")
	if r := e.verify(); r.BrokenAt != 10 || r.Reason != protocol.AuditBreakIDGap {
		t.Errorf("清理后又删一条 %+v", r)
	}
}

// 没删完的旧日志也校验；校验途中正好在清理时从新的起点重来，不误报断裂。
func TestVerifyWhilePruning(t *testing.T) {
	e := newChain(t, 10)
	e.c.batch = 2
	prune := func(to int64) {
		if err := e.c.anchors.add(anchor{At: e.c.now(), LogID: to, Hash: e.row(to).Hash, Pruned: true}); err != nil {
			t.Fatal(err)
		}
	}
	prune(5)
	e.exec("UPDATE audit_log SET ip = '' WHERE id = 2")
	if r := e.verify(); r.BrokenAt != 2 || r.Reason != protocol.AuditBreakHashMismatch {
		t.Errorf("没删完的被改 %+v", r)
	}
	e.exec("DELETE FROM audit_log WHERE id <= 2")
	pruned := false
	r, err := e.c.Verify(context.Background(), func(int) {
		if !pruned {
			pruned = true
			prune(9)
			e.exec("DELETE FROM audit_log WHERE id <= 8")
		}
	})
	if err != nil || r.Reason != "" || r.FromID != 10 || r.ToID != 10 {
		t.Errorf("校验途中清理 %+v，%v", r, err)
	}
}

// 没有日志时算完整；超过一批时进度走到 100；锚点文件被改坏时报错，不当成没有锚点。
func TestVerifyEdges(t *testing.T) {
	e := newChain(t, 0)
	if r := e.verify(); r.Status() != protocol.AuditChainOK || r.ToID != 0 {
		t.Errorf("空表 %+v", r)
	}
	if res := e.daily(); res.Stats["checked"] != 0.0 {
		t.Errorf("空表的任务 %+v", res)
	}
	e.write(verifyBatch + 100)
	last := 0
	r, err := e.c.Verify(context.Background(), func(pct int) { last = pct })
	if err != nil || r.Reason != "" || r.Checked != verifyBatch+101 || last != 100 {
		t.Errorf("两批 %+v，进度 %d，%v", r, last, err)
	}
	path := string(e.c.anchors)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"log_id\":3}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.c.Verify(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "第 1 行") {
		t.Errorf("锚点文件不对时 %v", err)
	}
}
