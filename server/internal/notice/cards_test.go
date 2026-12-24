package notice

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/im"
	"im/server/internal/mq/mqtest"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// jobs 返回 outbox 里等着发卡片的任务，按投递的顺序。
func (e *env) jobs(t *testing.T) (list []cardJob) {
	t.Helper()
	rows, err := e.conn.Query("SELECT payload FROM outbox WHERE kind = ? ORDER BY id", KindCards.Name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw []byte
		var job cardJob
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &job); err != nil {
			t.Fatal(err)
		}
		list = append(list, job)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return list
}

func (e *env) cards() *Cards {
	return NewCards(e.conn, e.svc.org, im.NewAppSender(im.NewStore(e.conn), func() time.Time { return e.now }))
}

// sent 返回此人与“公告助手”的会话里的消息，每条写成“标签 标题”，撤回的写“已撤回”，撤回事件不算。
func (e *env) sent(t *testing.T, user int64) (list []string) {
	t.Helper()
	rows, err := e.conn.Query(`SELECT m.content, m.recalled_at IS NOT NULL FROM messages m JOIN conversations c ON c.id = m.conv_id
		WHERE c.direct_key = ? AND m.kind = 'card' ORDER BY m.seq`, fmt.Sprintf("app:%d:%d", protocol.AppIDNoticeAssistant, user))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw []byte
		var gone bool
		var c protocol.CardContent
		if err := rows.Scan(&raw, &gone); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		if gone {
			list = append(list, "已撤回")
		} else {
			list = append(list, c.Status.Text+" "+c.Title)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return list
}

func TestCards(t *testing.T) {
	e := newEnv(t)
	ctx, c := context.Background(), e.cards()
	var n protocol.NoticeDetail
	req := protocol.NoticeCreateRequest{Title: "停电", BodyHTML: "<p>周六停电</p>", Important: true, Scope: depts(32), RequestID: "r1"}
	e.call(t, li, "POST", "", req, 201, &n)
	e.call(t, li, "POST", "", req, 201, nil) // 重试不再安排一次
	jobs := e.jobs(t)
	if len(jobs) != 1 || jobs[0].Remind || len(jobs[0].Key) < 20 || !slices.Equal(jobs[0].Users, []int64{wang, qian}) {
		t.Fatalf("发布后的任务 = %+v", jobs)
	}
	for range 2 { // 重复投递不重复发
		if err := c.send(ctx, jobs[0]); err != nil {
			t.Fatal(err)
		}
	}
	var raw []byte
	if err := e.conn.QueryRow("SELECT content FROM messages WHERE kind = 'card' LIMIT 1").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var got protocol.CardContent
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Title != "停电" || *got.Status != (protocol.CardStatus{Text: "重要公告", Tone: "warn"}) ||
		!slices.Equal(got.Fields, []protocol.CardField{{Label: "发布部门", Value: "信息技术部"}, {Label: "发布人", Value: "李娜"}, {Label: "摘要", Value: "周六停电"}}) ||
		!slices.Equal(got.Buttons, []protocol.CardButton{{Text: "查看全文", URL: fmt.Sprintf("https://im.example.local/notices/%d", n.ID)}}) {
		t.Errorf("卡片 = %+v", got)
	}

	e.now = t0.Add(time.Hour)
	e.call(t, wang, "POST", fmt.Sprintf("/%d/read", n.ID), nil, 200, nil)
	e.call(t, li, "POST", fmt.Sprintf("/%d/remind", n.ID), nil, 200, nil)
	remind := e.jobs(t)[1]
	if remind.Key == jobs[0].Key {
		t.Error("每次发布、提醒的随机串要不一样")
	}
	if err := c.send(ctx, remind); err != nil {
		t.Fatal(err)
	}
	if a, b := e.sent(t, wang), e.sent(t, qian); !slices.Equal(a, []string{"重要公告 停电"}) || !slices.Equal(b, []string{"重要公告 停电", "提醒 停电"}) {
		t.Errorf("王强 %v，钱敏 %v", a, b)
	}

	// 撤回公告：发过的卡片都撤回；撤回后才轮到的提醒不再发。
	e.call(t, li, "POST", fmt.Sprintf("/%d/recall", n.ID), nil, 200, nil)
	if k := e.count(t, "outbox WHERE kind = 'notice.recall_cards'"); k != 1 {
		t.Errorf("撤回后有 %d 个撤回卡片的任务", k)
	}
	late := remind
	late.Users, late.At = []int64{zhang, wang}, e.now.Add(time.Minute)
	if err := c.send(ctx, late); err != nil {
		t.Errorf("撤回后的提醒 = %v", err)
	}
	e.exec(t, "DELETE FROM messages WHERE kind = 'card' AND conv_id = (SELECT id FROM conversations WHERE direct_key = ?) AND seq = 1", fmt.Sprintf("app:2:%d", qian))
	for range 2 {
		if err := c.recall(ctx, n.ID); err != nil {
			t.Fatal(err)
		}
	}
	if a, b, z := e.sent(t, wang), e.sent(t, qian), e.sent(t, zhang); !slices.Equal(a, []string{"已撤回"}) || !slices.Equal(b, []string{"已撤回"}) || len(z) != 0 {
		t.Errorf("撤回后：王强 %v，钱敏 %v（第一条已被清理），张伟 %v", a, b, z)
	}
	if k := e.count(t, "notice_cards"); k != 0 {
		t.Errorf("撤回后还记着 %d 张卡片", k)
	}
}

func TestCardStatus(t *testing.T) {
	for want, v := range map[string]struct{ important, remind bool }{"公告 info": {}, "重要公告 warn": {true, false}, "提醒 warn": {true, true}} {
		if s := card(db.Announcement{Important: v.important}, "", "", cardJob{Remind: v.remind}).Status; s.Text+" "+s.Tone != want {
			t.Errorf("%+v = %+v，应为 %s", v, s, want)
		}
	}
}

// 接收人多时分成几个任务，一个不漏。
func TestCardBatches(t *testing.T) {
	e := newEnv(t)
	users := make([]int64, 2*cardBatch+1)
	for i := range users {
		users[i] = int64(1000 + i)
	}
	if err := enqueueCards(context.Background(), e.svc.q, "https://im.example.local", 5, users, false, t0); err != nil {
		t.Fatal(err)
	}
	var got []int64
	jobs := e.jobs(t)
	for _, j := range jobs {
		got = append(got, j.Users...)
	}
	if len(jobs) != 3 || !slices.Equal(got, users) || !jobs[0].At.Equal(t0) {
		t.Errorf("%d 个任务，%d 人", len(jobs), len(got))
	}
	if s := KindCards.Summary([]byte(`{"notice":5}`)); s != "公告 5" {
		t.Errorf("死信里的说明 = %q", s)
	}
}

// 走一遍真实的任务队列：发布后经 RabbitMQ 交给 im-worker 发卡片，撤回后撤回。
func TestCardsThroughQueue(t *testing.T) {
	conn, prefix := mqtest.New(t)
	e := newEnv(t)
	topo := task.Topology{Prefix: prefix, Delays: task.DefaultTopology().Delays}
	reg := task.NewRegistry()
	e.cards().RegisterTasks(reg)
	t.Cleanup(func() {
		ch, err := conn.Channel(context.Background())
		if err != nil {
			return
		}
		defer func() { _ = ch.Close() }()
		_ = topo.DeleteQueues(ch, cardQueue)
		_, _ = ch.QueueDelete(topo.DeadQueue(), false, false, false)
	})
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	wg.Go(func() { task.NewPublisher(e.conn, conn, topo, nil).Run(ctx) })
	wg.Go(func() { task.NewWorker(e.conn, conn, topo, reg, nil).Run(ctx) })
	wait := func(want string) {
		t.Helper()
		deadline := time.Now().Add(time.Minute)
		for strings.Join(e.sent(t, wang), "，") != want {
			if time.Now().After(deadline) {
				t.Fatalf("1 分钟内没有等到 %q：%v", want, e.sent(t, wang))
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	var n protocol.NoticeDetail
	e.call(t, li, "POST", "", protocol.NoticeCreateRequest{Title: "停电", BodyHTML: "<p>周六停电</p>", Scope: depts(32)}, 201, &n)
	wait("公告 停电")
	e.call(t, li, "POST", fmt.Sprintf("/%d/recall", n.ID), nil, 200, nil)
	wait("已撤回")
}
