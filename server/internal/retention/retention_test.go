package retention

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/settings"
	"im/server/internal/task"
)

type recorder struct{ got []auth.AuditEntry }

func (r *recorder) Record(_ context.Context, e auth.AuditEntry) { r.got = append(r.got, e) }

type fakeIndex struct {
	before []time.Time
	err    error
	frozen bool // 不回应
}

func (x *fakeIndex) Purge(ctx context.Context, before time.Time) (int64, int64, error) {
	x.before = append(x.before, before)
	if x.frozen {
		<-ctx.Done()
		return 0, 0, ctx.Err()
	}
	return 7, 1, x.err
}

type env struct {
	conn    *sql.DB
	set     *settings.Service
	c       *Cleaner
	log     *recorder
	index   *fakeIndex
	gone    []int64
	goneErr error
	seq     int64
	run     *task.JobRun // 定在 due 的那一次
	due     time.Time
	saved   time.Time // 设置是什么时候保存的
}

func newEnv(t *testing.T) *env {
	t.Helper()
	conn := mysqltest.New(t)
	e := &env{conn: conn, set: settings.New(conn), log: &recorder{}, index: &fakeIndex{}, run: task.NewJobRun(conn, 1),
		due: time.Date(2027, 1, 12, 1, 0, 0, 0, time.Local), saved: time.Date(2027, 1, 11, 12, 0, 0, 0, time.Local)}
	e.run.ScheduledFor = time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)
	e.c = New(Config{DB: conn, Settings: e.set, Index: e.index, Auditor: e.log,
		FilesGone: func(_ context.Context, _ *db.Queries, ids []int64) error {
			e.gone = append(e.gone, ids...)
			return e.goneErr
		}})
	e.c.now = func() time.Time { return e.due }
	return e
}

func (e *env) exec(t *testing.T, q string, args ...any) int64 {
	t.Helper()
	res, err := e.conn.Exec(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

// keep 在 e.saved 保存保留期限，0 是不清理。
func (e *env) keep(t *testing.T, messages, files int) {
	t.Helper()
	v := settings.DefaultMessages()
	v.MessageRetention = protocol.AdminRetention{Enabled: messages > 0, KeepYears: max(messages, 1)}
	v.FileRetention = protocol.AdminRetention{Enabled: files > 0, KeepYears: max(files, 1)}
	if _, err := e.set.SetMessages(context.Background(), 1, v); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "UPDATE settings SET updated_at = ? WHERE name = 'messages'", e.saved.UTC())
}

// message 写一条消息，带补传的原始字节，返回消息 ID。
func (e *env) message(t *testing.T, at time.Time) []byte {
	t.Helper()
	e.seq++
	id := []byte(fmt.Sprintf("message-%08d", e.seq))
	e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at)
		VALUES (1, ?, ?, 'user', 1, 'text', '{}', '正文', 0, ?)`, e.seq, id, at.UTC())
	e.exec(t, "INSERT INTO message_p2p (msg_id, raw, sig, cert_serial, created_at) VALUES (?, '正文', 'x', 'x', ?)", id, at.UTC())
	return id
}

// file 写一条文件记录；msg 为 nil 时没有用在消息里。
func (e *env) file(t *testing.T, purpose string, msg []byte, at time.Time) int64 {
	t.Helper()
	var conv any
	if msg != nil {
		conv = 1
	}
	return e.exec(t, `INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, conv_id, msg_id, created_at)
		VALUES ('0123456789abcdef', '值班表.pdf', 'application/pdf', 'user', 1, ?, ?, ?, ?)`, purpose, conv, msg, at.UTC())
}

func (e *env) list(t *testing.T, q string, args ...any) (out []int64) {
	t.Helper()
	rows, err := e.conn.Query(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (e *env) clean(t *testing.T) task.Result {
	t.Helper()
	res, err := e.c.run(context.Background(), e.run)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// 验收：到期的消息和聊天文件删掉，文件库和公告附件保留；只差一毫秒没到期的不删。
func TestRun(t *testing.T) {
	e := newEnv(t)
	e.c.batch = 2 // 分几批
	e.keep(t, 3, 5)
	cut := settings.RetentionCutoff(e.due, 3)
	filesCut := settings.RetentionCutoff(e.due, 5)
	var files []int64
	for i := range 5 {
		files = append(files, e.file(t, "chat", e.message(t, cut.Add(-time.Duration(i*400)*24*time.Hour-time.Millisecond)), cut.Add(-time.Hour)))
	}
	gone := e.message(t, cut.AddDate(-1, 0, 0))
	e.exec(t, "INSERT INTO expired_files (id, conv_id, msg_id, created_at) VALUES (900, 1, ?, ?)", gone, e.due.UTC())
	kept := e.message(t, cut) // 正好在截止时间，留下
	old := e.file(t, "chat", kept, filesCut.Add(-time.Millisecond))
	unsent := e.file(t, "open", nil, filesCut.AddDate(-1, 0, 0))
	keep := []int64{e.file(t, "chat", kept, filesCut)}
	for _, p := range []string{"space", "notice", "avatar", "sticker"} {
		keep = append(keep, e.file(t, p, nil, filesCut.AddDate(-3, 0, 0)))
	}

	for i, at := range []time.Time{cut.AddDate(-1, 0, 0), cut.Add(-time.Hour), cut.Add(-time.Millisecond), cut, e.due} {
		e.exec(t, "INSERT INTO ai_public_logs (usage_id, request, response, created_at) VALUES (?, '{}', '', ?)", i+1, at.UTC())
		e.usage(t, at)
	}

	res := e.clean(t)
	for _, q := range []string{"SELECT usage_id FROM ai_public_logs ORDER BY usage_id", "SELECT id FROM ai_usage ORDER BY id"} {
		if got := e.list(t, q); !slices.Equal(got, []int64{4, 5}) {
			t.Errorf("%s = %v", q, got)
		}
	}
	if got := e.list(t, "SELECT seq FROM messages"); !slices.Equal(got, []int64{7}) {
		t.Errorf("留下的消息 = %v", got)
	}
	if n := e.list(t, "SELECT COUNT(*) FROM message_p2p"); n[0] != 1 {
		t.Errorf("留下的原始字节 = %v", n)
	}
	if got := e.list(t, "SELECT id FROM files ORDER BY id"); !slices.Equal(got, keep) {
		t.Errorf("留下的文件 = %v，应为 %v（随消息删的 %v）", got, keep, files)
	}
	if got := e.list(t, "SELECT id FROM expired_files"); !slices.Equal(got, []int64{old}) {
		t.Errorf("记下的过期文件 = %v，应为 %d", got, old)
	}
	if !slices.Equal(e.gone, []int64{old, unsent}) || len(e.index.before) != 1 || !e.index.before[0].Equal(cut) {
		t.Errorf("清索引 = %v，%v", e.gone, e.index.before)
	}
	want := `{"ai_logs_deleted":3,"ai_usage_deleted":3,"files_before":"` + filesCut.UTC().Format(timeStyle) + `","files_cleared_before":"` + filesCut.UTC().Format(timeStyle) + `","files_deleted":7,"indices_dropped":1,"messages_before":"` +
		cut.UTC().Format(timeStyle) + `","messages_cleared_before":"` + cut.UTC().Format(timeStyle) + `","messages_deleted":6,"search_docs_deleted":9}`
	if got, _ := json.Marshal(res.Stats); string(got) != want || res.Partial || res.Summary != "删除消息 6 条、聊天文件 7 个" {
		t.Errorf("结果 = %s，%+v", got, res)
	}
	if len(e.log.got) != 1 || e.log.got[0].Action != "admin.retention.run" || e.log.got[0].Role != protocol.AuditActorSystem {
		t.Errorf("操作日志 = %+v", e.log.got)
	}
	if res = e.clean(t); res.Stats["messages_deleted"] != int64(0) || res.Stats["files_deleted"] != int64(0) || len(e.log.got) != 2 {
		t.Errorf("再运行一次 = %+v", res)
	}
}

// 只开了一类时另一类不动；都没开、或者设置是 01:00 以后才保存的，当天不清理；01:00 以前保存的当天就清理。
func TestPlan(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	on := func(due time.Time) bool {
		t.Helper()
		ok, err := e.c.enabled(ctx, due)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if on(e.due) {
		t.Error("默认不清理")
	}
	msg := e.message(t, e.due.AddDate(-20, 0, 0))
	file := e.file(t, "chat", msg, e.due.AddDate(-20, 0, 0))
	e.keep(t, 0, 5)
	if today := e.due.AddDate(0, 0, -1); on(today) || !on(e.due) {
		t.Error("刚保存的设置要从下一次 01:00 开始生效")
	}
	e.saved = e.due.Add(-30 * time.Minute)
	if e.keep(t, 0, 5); !on(e.due) {
		t.Error("00:30 保存的，当天 01:00 就清理")
	}
	e.saved = e.due.Add(-13 * time.Hour)
	e.keep(t, 0, 5)
	e.run.ScheduledFor = e.run.ScheduledFor.AddDate(0, 0, -1) // 今天的那一次排着队，轮到时设置已经改了
	if res := e.clean(t); res.Stats != nil || len(e.log.got) != 0 || len(e.list(t, "SELECT id FROM files")) != 1 {
		t.Errorf("设置刚改过，今天不该清理：%+v", res)
	}
	e.run.ScheduledFor = e.run.ScheduledFor.AddDate(0, 0, 1)
	res := e.clean(t)
	if _, ok := res.Stats[statMessagesBefore]; ok || len(e.index.before) != 0 || len(e.list(t, "SELECT seq FROM messages")) != 1 {
		t.Errorf("没开消息清理时 = %+v", res)
	}
	if got := e.list(t, "SELECT id FROM expired_files"); !slices.Equal(got, []int64{file}) {
		t.Errorf("过期的文件 = %v", got)
	}
}

// changing 在读了 n 次保存时间以后，变成刚刚改过。
type changing struct {
	Settings
	n int
}

func (s *changing) MessagesUpdated(ctx context.Context) (time.Time, error) {
	at, err := s.Settings.MessagesUpdated(ctx)
	if s.n--; s.n < 0 {
		at = at.Add(time.Second)
	}
	return at, err
}

// 清理途中改了设置，剩下的不再删，已经删掉的照样从索引里删；索引清理失败时下次继续；聊天文件没删完不影响清索引。
func TestStopsAndRetries(t *testing.T) {
	e := newEnv(t)
	e.c.batch = 2
	e.keep(t, 3, 3)
	for i := range 5 {
		e.message(t, e.due.AddDate(-4, 0, i))
	}
	e.c.Settings = &changing{Settings: e.set, n: 2} // 算计划一次、第一批之前一次
	res := e.clean(t)
	if n := e.list(t, "SELECT COUNT(*) FROM messages"); n[0] != 3 || !res.Partial || res.Stats[statMessagesCleared] != nil ||
		!slices.Equal(res.Stats[statUnfinished].([]string), []string{"messages"}) {
		t.Errorf("还剩 %v 条，%+v", n, res)
	}
	if len(e.index.before) != 1 || !e.index.before[0].Equal(e.due.AddDate(-4, 0, 2)) {
		t.Errorf("只能清到还在的最早一条：%v", e.index.before)
	}
	e.c.Settings, e.index.err = e.set, errors.New("连不上")
	res = e.clean(t)
	if n := e.list(t, "SELECT COUNT(*) FROM messages"); n[0] != 0 || !res.Partial || !slices.Equal(res.Stats[statUnfinished].([]string), []string{"search"}) {
		t.Errorf("还剩 %v 条，%+v", n, res)
	}
	if e.index.err = nil; e.clean(t).Partial {
		t.Error("索引恢复后应当做完")
	}
	e.message(t, e.due.AddDate(-4, 0, 0))
	e.file(t, "chat", nil, e.due.AddDate(-4, 0, 0))
	e.goneErr, e.index.before = errors.New("写不进去"), nil
	res, err := e.c.run(context.Background(), e.run)
	if err == nil || len(e.index.before) != 1 || !slices.Equal(res.Stats[statUnfinished].([]string), []string{"files"}) || res.Stats["messages_deleted"] != int64(1) {
		t.Errorf("聊天文件没删完时 = %+v %v，清索引 %v", res, err, e.index.before)
	}
	e.goneErr, e.index.frozen, e.c.purgeTimeout = nil, true, 10*time.Millisecond
	if res = e.clean(t); !slices.Equal(res.Stats[statUnfinished].([]string), []string{"search"}) || e.list(t, "SELECT COUNT(*) FROM files")[0] != 0 {
		t.Errorf("Elasticsearch 不回应时，聊天文件照样删 = %+v", res)
	}
}

// stopping 在读了 n 次保存时间以后让进程“停掉”。
type stopping struct {
	Settings
	n int
}

func (s *stopping) MessagesUpdated(ctx context.Context) (time.Time, error) {
	if s.n--; s.n < 0 {
		panic("im-worker 被杀")
	}
	return s.Settings.MessagesUpdated(ctx)
}

// im-worker 中途被杀后重新执行，操作日志和运行记录里是两次加起来的数量；重新执行前又改了设置的，剩下的不删，删掉的照样记。
func TestResume(t *testing.T) {
	for _, changed := range []bool{false, true} {
		e := newEnv(t)
		e.c.batch = 2
		e.keep(t, 3, 3)
		for i := range 5 {
			e.message(t, e.due.AddDate(-4, 0, i))
		}
		e.exec(t, "INSERT INTO job_runs (id, kind, `trigger`, status, started_at, stats) VALUES (1, 'retention', 'schedule', 'running', ?, '{}')", e.due.UTC())
		e.c.Settings = &stopping{Settings: e.set, n: 3} // 算计划一次，两批之前各一次
		func() {
			defer func() { _ = recover() }()
			e.clean(t)
		}()
		e.c.Settings = e.set
		if err := e.conn.QueryRow("SELECT stats FROM job_runs WHERE id = 1").Scan(&e.run.Stats); err != nil || len(e.log.got) != 0 {
			t.Fatalf("停掉以后 = %v，日志 %v", err, e.log.got)
		}
		total, left := int64(5), int64(0)
		if changed {
			total, left, e.saved = 4, 1, e.due.Add(time.Hour)
			e.keep(t, 0, 0)
		}
		res := e.clean(t)
		if res.Stats["messages_deleted"] != total || res.Partial != changed || len(e.log.got) != 1 || e.list(t, "SELECT COUNT(*) FROM messages")[0] != left || len(e.index.before) != 1 {
			t.Errorf("改过设置 %v：%+v，日志 %+v，清索引 %v", changed, res, e.log.got, e.index.before)
		}
	}
}

func (e *env) usage(t *testing.T, at time.Time) {
	t.Helper()
	e.exec(t, "INSERT INTO ai_usage (user_id, feature, provider_id, model, tokens_in, tokens_out, is_public, status, ttft_ms, latency_ms, created_at) VALUES (1, 'chat', 1, 'm', 1, 1, TRUE, 'ok', 1, 1, ?)", at.UTC())
}

// 消息、AI 公网留存和调用记录都删完了，停在聊天文件，重新执行前又改了设置：消息这一类照样算清完了。只删过留存或调用记录的也接着数，留下记录。
func TestResumeAfterLogs(t *testing.T) {
	for _, c := range []struct {
		name         string
		msgs         int
		logs, usage  int
		reads        int
		left         []string
		deleted, log int64
		cleared      bool
	}{
		{"停在聊天文件", 1, 1, 1, 5, []string{unfinishedFiles}, 1, 0, true}, // 算计划、消息、留存、调用记录、第一批文件各读一次
		{"没有留存和调用记录", 1, 0, 0, 3, []string{unfinishedFiles}, 1, 0, true},
		{"只删过留存", 0, 3, 0, 2, []string{unfinishedMessages, unfinishedFiles}, 0, 1, false},
		{"只删过调用记录", 0, 0, 3, 2, []string{unfinishedMessages, unfinishedFiles}, 0, 1, false},
	} {
		e := newEnv(t)
		e.c.batch = 2
		e.keep(t, 3, 3)
		for i := range 3 {
			if i < c.msgs {
				e.message(t, e.due.AddDate(-4, 0, i))
			}
			if i < c.logs {
				e.exec(t, "INSERT INTO ai_public_logs (usage_id, request, response, created_at) VALUES (?, '{}', '', ?)", i+1, e.due.AddDate(-4, 0, i).UTC())
			}
			if i < c.usage {
				e.usage(t, e.due.AddDate(-4, 0, i))
			}
			e.file(t, "chat", nil, e.due.AddDate(-4, 0, i))
		}
		e.exec(t, "INSERT INTO job_runs (id, kind, `trigger`, status, started_at, stats) VALUES (1, 'retention', 'schedule', 'running', ?, '{}')", e.due.UTC())
		e.c.Settings = &stopping{Settings: e.set, n: c.reads}
		func() {
			defer func() { _ = recover() }()
			e.clean(t)
		}()
		e.c.Settings, e.saved = e.set, e.due.Add(time.Hour)
		e.keep(t, 5, 5)
		if err := e.conn.QueryRow("SELECT stats FROM job_runs WHERE id = 1").Scan(&e.run.Stats); err != nil {
			t.Fatal(err)
		}
		res := e.clean(t)
		if left, _ := res.Stats[statUnfinished].([]string); !slices.Equal(left, c.left) || !res.Partial || res.Stats["messages_deleted"] != c.deleted ||
			e.list(t, "SELECT (SELECT COUNT(*) FROM ai_public_logs) + (SELECT COUNT(*) FROM ai_usage)")[0] != c.log || (res.Stats[statMessagesCleared] != nil) != c.cleared || len(e.log.got) != 1 {
			t.Errorf("%s：%+v，日志 %+v", c.name, res, e.log.got)
		}
	}
}

// 没做完就进了死信的，运行记录里是中途存的那份：只有删完的一类算数，终端不跟着没删完的一类删。
func TestDeadHalfway(t *testing.T) {
	for reads, want := range map[int]string{2: "", 4: "", 5: "", 6: "messages"} { // 算计划一次，每批之前一次：删到一半的消息，消息删完、没删 AI 公网留存或调用记录，和聊天文件删到一半
		e := newEnv(t)
		e.c.batch = 2
		e.keep(t, 3, 3)
		for i := range 3 {
			e.message(t, e.due.AddDate(-4, 0, i))
			e.file(t, "chat", nil, e.due.AddDate(-4, 0, i))
		}
		e.exec(t, "INSERT INTO ai_public_logs (usage_id, request, response, created_at) VALUES (1, '{}', '', ?)", e.due.AddDate(-4, 0, 0).UTC())
		e.usage(t, e.due.AddDate(-4, 0, 0))
		e.exec(t, "INSERT INTO job_runs (id, kind, `trigger`, status, started_at, stats) VALUES (1, 'retention', 'schedule', 'running', ?, '{}')", e.due.UTC())
		e.c.Settings = &stopping{Settings: e.set, n: reads}
		func() {
			defer func() { _ = recover() }()
			e.clean(t)
		}()
		ctx, q, cut := context.Background(), db.New(e.conn), settings.RetentionCutoff(e.due, 3)
		if err := q.FailJobRun(ctx, db.FailJobRunParams{FinishedAt: sql.NullTime{Time: e.due.UTC(), Valid: true}, ID: 1}); err != nil {
			t.Fatal(err)
		}
		_, messages, files, err := cleared(ctx, q)
		if err != nil || !files.IsZero() || (want == "" && !messages.IsZero()) || (want != "" && !messages.Equal(cut)) {
			t.Errorf("读了 %d 次后停下：消息清到 %v，文件清到 %v，%v", reads, messages, files, err)
		}
	}
}

func TestCleanupForwards(t *testing.T) {
	e := newEnv(t)
	now := e.due.UTC()
	for i, at := range []time.Time{now.Add(-25 * time.Hour), now.Add(-23 * time.Hour)} {
		e.exec(t, "INSERT INTO forward_requests (user_id, id, digest, response, created_at) VALUES (?, 'x', 'x', '{}', ?)", i, at)
	}
	if n, err := e.c.Cleanup(context.Background(), now); n != 1 || err != nil {
		t.Errorf("清理转发结果 = %d, %v", n, err)
	}
}
