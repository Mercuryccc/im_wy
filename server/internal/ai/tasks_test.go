package ai

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/im"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// frames 是假的网关和限频：推送按先后写成一行，如“21 开始 big”“21 片段1 你好”“21 done 0%”“21 消息 app 你好”。
type frames struct {
	mu   sync.Mutex
	list []string
	last string // 最近的任务 ID
	// answer 是最近一帧给出的正式消息 ID。
	answer string
	deny   bool
	done   func() // 推完成的结束帧时调用
}

func (f *frames) Allow(context.Context, string, string, kv.Limit, time.Time) (bool, time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.deny, 1500 * time.Millisecond, nil
}

func (f *frames) AllowN(ctx context.Context, name, subject string, lim kv.Limit, _ int, now time.Time) (bool, time.Duration, error) {
	return f.Allow(ctx, name, subject, lim, now)
}

func (*frames) Refund(context.Context, string, string, kv.Limit, time.Time) error { return nil }

func (f *frames) Push(to []int64, _ string, d any, _ *gateway.Conn) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	var s string
	switch v := d.(type) {
	case protocol.AIDelta:
		pct := "没有额度"
		if v.QuotaUsedPct != nil {
			pct = strconv.Itoa(*v.QuotaUsedPct) + "%"
		}
		switch f.last = v.TaskID; {
		case v.State == protocol.AITaskQueued:
			s = fmt.Sprintf("排%d", v.QueuePos)
		case v.Model != nil:
			s = "开始 " + v.Model.Name
		case v.Text != "":
			s = fmt.Sprintf("片段%d %s", v.ChunkNo, v.Text)
		case v.Err != nil && v.QuotaUsedPct == nil:
			s = "不能回答 " + v.Err.Code
		case v.Err != nil:
			s = "error " + v.Err.Code + " " + pct
		default:
			s = fmt.Sprintf("%s %d %s", v.State, v.ChunkNo, pct)
			if f.done != nil && v.State == protocol.AITaskDone {
				f.done()
			}
		}
		f.answer = cmp.Or(v.MsgID, f.answer)
		if first := v.State == protocol.AITaskQueued || v.Model != nil || v.Err != nil; first != (v.ReplyTo != nil) || v.State == protocol.AITaskStreaming && v.MsgID == "" {
			s += fmt.Sprintf(" 不对：%+v", v)
		}
	case protocol.Message:
		var c protocol.TextContent
		_ = json.Unmarshal(v.Content, &c)
		s = "消息 " + v.SenderKind + " " + c.Text
		if v.SenderKind == protocol.SenderApp && v.ID != f.answer {
			s += " ID 不对"
		}
	case protocol.AIChatUpdatedEvent:
		s = "标题 " + v.Title
	default:
		s = fmt.Sprintf("%T", d)
	}
	f.list = append(f.list, strings.Trim(fmt.Sprint(to), "[]")+" "+s)
	return 0
}

// PushDevices 记下只给一个终端的帧，结束帧后面写结果和总结的范围、条数。
func (f *frames) PushDevices(to []string, _ string, d any) {
	v := d.(protocol.AIDelta)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = v.TaskID
	s := fmt.Sprintf("%s %d %s", v.State, v.ChunkNo, v.Text)
	if v.State == protocol.AITaskQueued {
		s = fmt.Sprintf("排%d", v.QueuePos)
	} else if v.Model != nil {
		s = "开始 " + v.Model.Name
	}
	if v.Err != nil {
		s += v.Err.Code
	}
	if r := v.Result; r != nil {
		s += fmt.Sprintf("“%s” %s", r.Text, r.AI.Finish)
		if x := r.AI.Summary; x != nil {
			s += fmt.Sprintf(" %s %d %d %t", x.Range, x.ConvID, x.MsgCount, x.Truncated)
		}
	}
	if v.ReplyTo != nil || v.MsgID != "" {
		s += fmt.Sprintf(" 不对：%+v", v)
	}
	f.list = append(f.list, strings.Join(to, " ")+" "+s)
}

// until 等到推了含有 want 的一帧，取出并清空到现在为止的全部推送。
func (f *frames) until(t *testing.T, want string) string {
	t.Helper()
	for range 1500 { // TestSummaryTime 要等的本来就要 5 秒
		f.mu.Lock()
		if slices.ContainsFunc(f.list, func(s string) bool { return strings.Contains(s, want) }) {
			out := strings.Join(f.list, "，")
			f.list = nil
			f.mu.Unlock()
			return out
		}
		f.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("没有等到“%s”：%q", want, f.list)
	return ""
}

func (f *frames) PushWatchers(int64, string, func(int64) (any, bool)) {}

// idle 等任务都结束。
func (e *env) idle(t *testing.T) {
	t.Helper()
	for range 500 {
		e.svc.tasks.mu.Lock()
		live, held := len(e.svc.tasks.live), len(e.svc.tasks.held)
		e.svc.tasks.mu.Unlock()
		if live == 0 {
			if held != 0 {
				t.Errorf("没有任务了还占着名额：%d", held)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("任务没有结束")
}

func (e *env) chat(t *testing.T, uid int64) int64 {
	t.Helper()
	id, err := e.chats.CreateConv(t.Context(), im.Conv{Type: protocol.ConvTypeApp, PeerAppID: protocol.AppIDAIAssistant, CreatedAt: t0},
		[]im.Member{{UserID: uid, Role: protocol.ConvRoleMember, JoinedAt: t0}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// ask 以李想的身份在 conv 里提问。
func (e *env) ask(t *testing.T, conv int64, text string) error {
	t.Helper()
	begin, err := e.svc.Ask(t.Context(), li, "", text)
	if err != nil {
		return err
	}
	content, _ := json.Marshal(protocol.TextContent{Text: text})
	m, _, err := e.chats.Append(t.Context(), im.Message{ConvID: conv, ID: im.NewMsgID(time.Now()), SenderKind: protocol.SenderUser, SenderID: li, Kind: protocol.MsgKindText,
		Content: content, ContentText: text, Origin: protocol.MsgOriginOnline}, nil, func(m *im.Message) { m.CreatedAt = t0 })
	begin(&m)
	return err
}

// last 是对话里的最后一条，写成“序号 发送者 文字”，AI 的后面加上“结果 模型 回答的序号”。
func (e *env) last(t *testing.T, conv int64) string {
	t.Helper()
	it, err := e.chats.ConvItem(t.Context(), conv, li)
	if err != nil {
		t.Fatal(err)
	}
	s := fmt.Sprintf("%d %s %s", it.Last.Seq, it.Last.SenderKind, it.Last.ContentText)
	if a := it.Last.AI; a != nil {
		s += fmt.Sprintf(" %s %s %t %d", a.Finish, a.Model.Name, a.Model.Fallback, a.ReplyTo.Seq)
	}
	return s
}

func newTaskEnv(t *testing.T) (e *env, conv, first, second int64) {
	e = newEnv(t)
	first, second = e.provider(t, "First", "intranet", "big"), e.provider(t, "Second", "intranet", "old")
	e.setRoute(t, "chat", ref{first, "big"}.id(), ref{second, "old"}.id(), "")
	return e, e.chat(t, li), first, second
}

func TestTasks(t *testing.T) {
	e, conv, first, second := newTaskEnv(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	task := func() (v protocol.AITask) {
		t.Helper()
		e.call(t, li, "GET", "/api/v1/ai/tasks/"+e.frames.last, "", 200, &v)
		return v
	}
	more := make(chan struct{})
	model := newModel(t, func(w http.ResponseWriter, r *http.Request) {
		send(w, `{"choices":[{"delta":{"content":"你"}}]}`)
		<-more
		says("好", "吗")(w, r)
	})
	e.at(t, first, model, "")
	must(e.ask(t, conv, "问题"))
	if got := e.frames.until(t, "片段1"); got != "21 开始 big，21 片段1 你" {
		t.Errorf("开始 = %q", got)
	}
	if r := <-model.got; len(r.Messages) != 2 || r.Messages[0].Role != "system" || r.Messages[1] != (Message{"user", "问题"}) {
		t.Errorf("发给模型的 = %+v", r.Messages)
	}
	if v := task(); v.State != "streaming" || v.Text != "你" || v.ChunkNo != 1 || v.MsgID == "" || v.Model.Name != "big" || v.AI != nil || v.FinishedAt != nil || !v.CreatedAt.Equal(t0) {
		t.Errorf("生成中 = %+v", v)
	}
	close(more)
	if got := e.frames.until(t, "消息"); got != "21 片段2 好吗，21 done 2 0%，21 消息 app 你好吗" { // 挨着的两段合并
		t.Errorf("结束 = %q", got)
	}
	e.idle(t)
	if got := e.last(t, conv); got != "2 app 你好吗 done big false 1" {
		t.Errorf("正式消息 = %q", got)
	}
	var again int
	if err := e.conn.QueryRow("SELECT COUNT(*) FROM message_pushes").Scan(&again); err != nil || again != 0 {
		t.Errorf("已经推过的不该再排队推送：%d %v", again, err)
	}
	if v := task(); v.State != "done" || v.Text != "你好吗" || v.AI == nil || v.AI.TaskID != v.TaskID || v.FinishedAt == nil {
		t.Errorf("结束后 = %+v", v)
	}
	path := "/api/v1/ai/tasks/" + e.frames.last
	e.call(t, li, "POST", path+"/stop", "", 200, nil)
	e.call(t, wang, "GET", path, "", "not_found null", nil)
	e.call(t, wang, "POST", path+"/stop", "", "not_found null", nil)
	e.call(t, li, "GET", "/api/v1/ai/tasks/"+strings.Repeat("a", 65), "", "not_found null", nil)

	// 首选没有输出就失败：再推一次开始帧，以后一次为准。
	e.at(t, first, newModel(t, status4(500, "")), "")
	e.at(t, second, newModel(t, says("好")), "")
	must(e.ask(t, conv, "再问"))
	if got := e.frames.until(t, "消息"); got != "21 开始 big，21 开始 old，21 片段1 好，21 done 1 0%，21 消息 app 好" {
		t.Errorf("换备选 = %q", got)
	}
	e.idle(t)
	if got := e.last(t, conv); got != "4 app 好 done old true 3" {
		t.Errorf("换备选的消息 = %q", got)
	}

	// 都不能用：只推出错，不写消息。
	e.at(t, second, newModel(t, status4(500, "")), "")
	must(e.ask(t, conv, "又问"))
	if got := e.frames.until(t, "error"); got != "21 开始 big，21 开始 old，21 error ai_unavailable 0%" {
		t.Errorf("都不能用 = %q", got)
	}
	e.idle(t)
	if v := task(); v.State != "error" || v.Err == nil || v.Err.Code != protocol.CodeAIUnavailable || e.last(t, conv) != "5 user 又问" {
		t.Errorf("出错后 = %+v %s", v, e.last(t, conv))
	}

	// 崩溃只结束这一个任务；Redis 停了查不到结果，不说任务不存在。
	e.at(t, first, newModel(t, says("不该用到")), "")
	e.svc.models, e.kv.down = nil, true
	must(e.ask(t, conv, "崩溃"))
	e.frames.until(t, "error internal")
	e.idle(t)
	e.call(t, li, "GET", "/api/v1/ai/tasks/"+e.frames.last, "", "internal null", nil)
}

// 能转发的只有本人已经结束的会话总结。
func TestSummaryForForward(t *testing.T) {
	e := newEnv(t)
	put := func(id, task string) {
		e.kv.text[taskKey(id)] = `{"user_id":21,"task":{"task_id":"` + id + `",` + task + `}}`
	}
	put("ait_1", `"feature":"summary","text":"今天的总结","ai":{"feature":"summary"}`)
	put("ait_2", `"feature":"summary","text":""`)
	put("ait_3", `"feature":"chat","text":"回答","ai":{"feature":"chat"}`)
	for _, c := range []struct {
		uid      int64
		id, want string
	}{{li, "ait_1", "今天的总结 summary"}, {li, "ait_2", "invalid_request"}, {li, "ait_3", "invalid_request"}, {wang, "ait_1", "not_found"}, {li, "ait_4", "not_found"}} {
		got, meta, err := e.svc.Summary(t.Context(), c.uid, c.id)
		if x := (*Error)(nil); errors.As(err, &x) {
			got = x.Body.Code
		} else if err != nil {
			t.Fatal(err)
		} else {
			got += " " + meta.Feature
		}
		if got != c.want {
			t.Errorf("%d 转发 %s = %q，应该是 %q", c.uid, c.id, got, c.want)
		}
	}
}

func TestStopTask(t *testing.T) {
	e, conv, first, _ := newTaskEnv(t)
	start := func(text, until string) string {
		t.Helper()
		if err := e.ask(t, conv, text); err != nil {
			t.Fatal(err)
		}
		e.frames.until(t, until)
		return "/api/v1/ai/tasks/" + e.frames.last + "/stop"
	}
	stop := func(path, want, last string) {
		t.Helper()
		var v protocol.AITask
		e.call(t, li, "POST", path, "", 200, &v)
		if got := e.frames.until(t, "stopped"); v.State != "stopped" || got != want || e.last(t, conv) != last { // 返回时正式消息已经写好
			t.Errorf("停止 = %+v %q %q，应为 %q %q", v, got, e.last(t, conv), want, last)
		}
	}
	model := newModel(t, starts("一二三"), hang, starts("四"), starts("五"))
	e.at(t, first, model, `,"max_concurrency":1`)
	stop(start("问一", "片段1"), "21 stopped 1 0%，21 消息 app 一二三", "2 app 一二三 stopped big false 1")
	<-model.got
	two := start("问二", "开始")
	<-model.got // 开始帧在请求发出以前就推了：等模型收到再停，后面的回答才对得上
	stop(two, "21 stopped 0 0%", "3 user 问二")
	busy := start("问三", "片段1")
	waiting := start("问四", "排1")
	e.call(t, wang, "POST", waiting, "", "not_found null", nil)
	stop(waiting, "21 stopped 0 0%", "5 user 问四")
	stop(busy, "21 stopped 1 0%，21 消息 app 四", "6 app 四 stopped big false 4")
	e.idle(t)

	// 对话删除了：都停下，已经生成的不写。
	start("问五", "片段1")
	other := e.chat(t, li)
	if err := e.ask(t, other, "别的对话"); err != nil {
		t.Fatal(err)
	}
	e.frames.until(t, "排1")
	e.svc.StopChat(t.Context(), li, conv)
	if got := e.frames.until(t, "stopped"); !strings.Contains(got, "21 stopped 1 0%") || strings.Contains(got, "消息") || e.last(t, conv) != "7 user 问五" {
		t.Errorf("删除对话 = %q %q", got, e.last(t, conv))
	}
	e.svc.StopChat(t.Context(), li, other)
	e.idle(t)
}

func TestAskRefused(t *testing.T) {
	e, conv, first, second := newTaskEnv(t)
	e.at(t, first, newModel(t, hang), "")
	refused := func(what, want string) {
		t.Helper()
		_, err := e.svc.Ask(t.Context(), li, "", "")
		var x *Error
		if !errors.As(err, &x) || fmt.Sprintf("%s %v", x.Body.Code, x.Body.Details) != want {
			t.Errorf("%s = %v，应为 %s", what, err, want)
		}
	}
	for range tasksMax - 1 {
		if err := e.ask(t, conv, "问"); err != nil {
			t.Fatal(err)
		}
	}
	begin, err := e.svc.Ask(t.Context(), li, "", "") // 正在写入的也占着名额
	if err != nil {
		t.Fatal(err)
	}
	refused("没结束的太多", "rate_limited map[retry_after:5]")
	begin(nil)
	e.frames.deny = true
	refused("太频繁", "rate_limited map[retry_after:2]")
	e.frames.deny = false
	for _, id := range []int64{first, second} {
		e.svc.pool.lane(id).busy, e.svc.pool.lane(id).queue = 2, make([]waiter, queueMax)
	}
	refused("排队满了", "ai_queue_full map[retry_after:30]")
	for _, id := range []int64{first, second} {
		e.svc.pool.lane(id).queue = nil
	}
	e.svc.StopChat(t.Context(), li, conv)
	e.idle(t)
}

// people 是假的通讯录和应用名称。
type people struct{}

func (people) CanSee(context.Context, int64, int64) (bool, error) { return false, nil }

func (people) Users(context.Context, []int64) (map[int64]im.Person, error) {
	return map[int64]im.Person{li: {Name: "李想"}, wang: {Name: "王强"}, boss: {Name: "周敏"}}, nil
}

func (people) Names(context.Context, []int64) (map[int64]string, error) {
	return map[int64]string{1: "AI 助手", 1001: "考勤"}, nil
}

func (people) RobotNames(context.Context, []int64) (map[int64]string, error) {
	return map[int64]string{5: "告警"}, nil
}

// 和聊天模块接起来：用 msg.send 提问，两个模块推送的先后，生成中删除对话。
func TestAskBySending(t *testing.T) {
	e, _, first, second := newTaskEnv(t)
	chats := im.New(im.Config{Store: e.chats, Directory: people{}, Pusher: &e.frames, Limiter: &e.frames, AI: e.svc, Now: e.svc.Now})
	c, _, err := chats.NewAIChat(t.Context(), li)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(text string) error {
		content, _ := json.Marshal(protocol.TextContent{Text: text})
		_, err := chats.Send(t.Context(), gateway.Identity{UserID: li, DeviceID: "dv_1"},
			protocol.MsgSendRequest{ID: im.NewMsgID(time.Now()).String(), ConvID: c.ID, Kind: protocol.MsgKindText, Content: content}, nil)
		return err
	}
	e.at(t, first, newModel(t, says("好"), starts("一半")), "")
	if err := ask("报销标准"); err != nil {
		t.Fatal(err)
	}
	if got := e.frames.until(t, "消息 app"); got != "21 消息 user 报销标准，21 标题 报销标准，21 开始 big，21 片段1 好，21 done 1 0%，21 消息 app 好" {
		t.Errorf("提问 = %q", got)
	}
	if err := ask("再问"); err != nil {
		t.Fatal(err)
	}
	e.frames.until(t, "片段1")
	if err := chats.DeleteAIChat(t.Context(), li, c.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := chats.AIChats(t.Context(), li, protocol.AIChatListQuery{}); err != nil || len(list.Items) != 0 || e.last(t, c.ID) != "3 user 再问" {
		t.Errorf("删除后 = %+v %v %s", list, err, e.last(t, c.ID))
	}
	// 不能用时提问不写入，错误原样回给客户端；聊天照常。
	for _, id := range []int64{first, second} {
		e.api(t, "PATCH", "/providers/"+strconv.FormatInt(id, 10), `{"enabled":false}`, 200, nil)
	}
	var x interface{ ProtocolError() protocol.Error }
	if err := ask("停用了"); !errors.As(err, &x) || x.ProtocolError().Code != protocol.CodeAIUnavailable || e.last(t, c.ID) != "3 user 再问" {
		t.Errorf("停用了 = %v %s", err, e.last(t, c.ID))
	}
	e.idle(t)
}

// 写库卡到时限时，正式消息没写成，结果还能存进 Redis、查得到。
func TestAnswerNotSaved(t *testing.T) {
	e, conv, first, _ := newTaskEnv(t)
	e.svc.saving = 300 * time.Millisecond
	more := make(chan struct{})
	e.at(t, first, newModel(t, func(w http.ResponseWriter, r *http.Request) { <-more; says("好")(w, r) }), "")
	if err := e.ask(t, conv, "问题"); err != nil {
		t.Fatal(err)
	}
	e.frames.until(t, "开始")
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("UPDATE conversations SET mute_all = NOT mute_all WHERE id = ?", conv); err != nil {
		t.Fatal(err)
	}
	close(more)
	e.idle(t)
	var v protocol.AITask
	e.call(t, li, "GET", "/api/v1/ai/tasks/"+e.frames.last, "", 200, &v)
	if v.State != "done" || v.Text != "好" || e.last(t, conv) != "1 user 问题" {
		t.Errorf("没写成 = %+v %s", v, e.last(t, conv))
	}
}
