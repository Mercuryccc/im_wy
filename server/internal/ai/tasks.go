package ai

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"im/server/internal/db"
	"im/server/internal/im"
	"im/server/internal/kv"
	"im/server/internal/protocol"
	"im/server/internal/search"
)

// 任务（docs/api/http/ai.md「任务」「ai.delta」）：每让 AI 生成一次就是一个任务。
// 没结束的只在内存里，服务重启就没有了；结束的在 Redis 里留 1 小时。

const (
	tasksMax   = 3 // 每人同时没结束的
	taskKeep   = time.Hour
	pieceEvery = 100 * time.Millisecond // 模型的输出隔这么久合并成一个片段
	saveMax    = 30 * time.Second       // 写回答最多这么久
	briefMax   = 5 * time.Second        // 结束时查额度、存 Redis 各最多这么久
)

// limitTasks 是每人每分钟发起 20 次。
var limitTasks = kv.Limit{Count: 20, Per: time.Minute}

// tasks 是没结束的任务。
type tasks struct {
	mu   sync.Mutex
	held map[int64]int // 每人占着几个名额：没结束的，和正在写入提问的
	live map[string]*task
}

func (r *tasks) get(id string) *task {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[id]
}

func (r *tasks) free(uid int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.held[uid]--; r.held[uid] <= 0 {
		delete(r.held, uid)
	}
}

// of 返回还没结束的任务里符合条件的；is 只能看开始以后不再变的内容。
func (r *tasks) of(is func(*task) bool) (list []*task) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.live {
		if is(t) {
			list = append(list, t)
		}
	}
	return list
}

// task 是一个任务。推送都在 mu 里做，终端收到的顺序和生成的一致。
type task struct {
	s    *Service
	uid  int64
	stop context.CancelFunc
	done chan struct{} // 写完正式消息以后关闭

	mu    sync.Mutex
	v     protocol.AITask // GET 返回的就是它
	buf   string          // 还没推的文字
	timer *time.Timer
	in    taint
	drop  bool // 对话删除了，已经生成的不写进去
	gone  bool // 提问撤回了，已经生成的不推、不写、不留

	// 没有提问的任务才有：结果只给一个终端，不写进会话。
	device string
	sum    *protocol.AISummaryMeta

	// 知识库问答才有。
	kb    *protocol.AIKBMeta
	found []search.Passage // 送给模型的片段，回答里的编号是它们的顺序

	// 群里的提问才有。
	asker   *im.Member  // 提问人在群里的身份
	lines   int         // 带上了几条群消息
	members []int64     // 群里的成员
	fresh   atomic.Bool // members 是最新的
}

// kept 是存在 Redis 里的任务。
type kept struct {
	UserID int64           `json:"user_id"`
	Task   protocol.AITask `json:"task"`
}

// Ask 检查 uid 现在能不能在 AI 对话里问 text，能就占住一个任务的名额。提问写好以后调返回的函数开始回答；没有写成时传 nil，让出名额。
func (s *Service) Ask(ctx context.Context, uid int64, modelID, text string) (func(q *im.Message), error) {
	call := Call{UserID: uid, Feature: protocol.AIFeatureChat, ModelID: modelID, Text: text}
	if err := s.reserve(ctx, call); err != nil {
		return nil, err
	}
	return func(q *im.Message) {
		if q == nil {
			s.tasks.free(uid)
			return
		}
		s.launch(q, call, nil)
	}, nil
}

// reserve 检查能不能再发起一个任务，能就占住一个名额，结束或不用了要 free。
func (s *Service) reserve(ctx context.Context, call Call) error {
	uid := call.UserID
	if err := s.Check(ctx, uid, call.Feature, call.ModelID, call.Text); err != nil {
		return err
	}
	s.tasks.mu.Lock()
	full := s.tasks.held[uid] >= tasksMax
	if !full {
		s.tasks.held[uid]++
	}
	s.tasks.mu.Unlock()
	if full {
		return tooFast("前面的问题还没有回答完，请稍后再试", 5*time.Second)
	}
	ok, wait, err := s.Limiter.Allow(ctx, "ai.task", strconv.FormatInt(uid, 10), limitTasks, s.Now())
	if err != nil {
		s.Log.WarnContext(ctx, "限频出错，放行", "name", "ai.task", "err", err)
	} else if !ok {
		s.tasks.free(uid)
		return tooFast("问得太快了，请稍后再试", wait)
	}
	return nil
}

func tooFast(msg string, wait time.Duration) *Error {
	return fail(http.StatusTooManyRequests, protocol.CodeRateLimited, msg, map[string]any{"retry_after": max(1, int(math.Ceil(wait.Seconds())))})
}

// launch 开始回答 q，名额已经占好。asker 只有群里的提问才有。
func (s *Service) launch(q *im.Message, call Call, asker *im.Member) *protocol.AITaskStarted {
	t := &task{asker: asker, v: protocol.AITask{ConvID: q.ConvID, ReplyTo: replyTo(q)}}
	return s.start(t, call, func(ctx context.Context) error { return t.run(ctx, q, call) })
}

// start 开始任务 t，名额已经占好。
func (s *Service) start(t *task, call Call, run func(context.Context) error) *protocol.AITaskStarted {
	ctx, cancel := context.WithCancel(context.Background()) // 提问的人断线了也继续
	t.s, t.uid, t.stop, t.done = s, call.UserID, cancel, make(chan struct{})
	t.v.TaskID, t.v.Feature, t.v.State, t.v.CreatedAt = cmp.Or(t.v.TaskID, newTaskID()), call.Feature, protocol.AITaskQueued, s.now()
	s.tasks.mu.Lock()
	s.tasks.live[t.v.TaskID] = t
	s.tasks.mu.Unlock()
	go func() {
		defer cancel()
		err := guard(func() error { return run(ctx) })
		t.finish(err, ctx.Err() != nil)
	}()
	return &protocol.AITaskStarted{TaskID: t.v.TaskID, State: protocol.AITaskQueued}
}

// guard 把 fn 里的崩溃变成错误：只结束这一个任务，聊天不受影响。
func guard(fn func() error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("崩溃：%v\n%s", p, debug.Stack())
		}
	}()
	return fn()
}

// run 拼好要发的内容再生成。
func (t *task) run(ctx context.Context, q *im.Message, call Call) (err error) {
	if t.asker != nil {
		call.Prompt = func(ctx context.Context, p *pick) ([]Message, error) { return t.groupPrompt(ctx, q, p) }
	} else {
		call, err = t.chatPrompt(ctx, q, call)
	}
	if err == nil {
		err = t.s.Run(ctx, call, t.sink())
	}
	if t.asker == nil && call.Prompt != nil && errors.Is(err, errRefused) {
		return interrupted("模型没有接受这次请求，可能是这个对话太长了，请新开一个对话")
	}
	return err
}

func (t *task) sink() Sink { return Sink{Queued: t.queued, Start: t.started, Text: t.wrote} }

func (t *task) queued(pos int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.v.State, t.v.QueuePos, t.v.Model, t.v.MsgID = protocol.AITaskQueued, pos, nil, ""
	d := t.delta()
	d.QueuePos, d.ReplyTo = pos, t.v.ReplyTo
	t.push(d)
}

// started 在交给一个模型时调；它没有输出就失败、换了一个时再调一次。
func (t *task) started(used protocol.AIModelUsed, in taint) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.in = in
	t.v.State, t.v.QueuePos, t.v.Model = protocol.AITaskStreaming, 0, &used
	if t.v.ReplyTo != nil {
		t.v.MsgID = im.NewMsgID(t.s.now()).String()
	}
	d := t.delta()
	d.Model, d.ReplyTo = t.v.Model, t.v.ReplyTo
	t.push(d)
}

func (t *task) wrote(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.gone {
		return
	}
	if t.buf += text; t.timer == nil {
		t.timer = time.AfterFunc(pieceEvery, func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.flush()
		})
	}
}

// flush 把攒着的文字作为一个片段推出去。
func (t *task) flush() {
	if t.timer = nil; t.buf == "" {
		return
	}
	t.v.ChunkNo++
	t.v.Text += t.buf
	d := t.delta()
	d.Text, t.buf = t.buf, ""
	t.push(d)
}

func (t *task) delta() protocol.AIDelta {
	return protocol.AIDelta{TaskID: t.v.TaskID, Feature: t.v.Feature, Action: t.v.Action, ConvID: t.v.ConvID, MsgID: t.v.MsgID, State: t.v.State, ChunkNo: t.v.ChunkNo}
}

func (t *task) push(d protocol.AIDelta) {
	if t.v.ReplyTo == nil {
		t.s.Pusher.PushDevices([]string{t.device}, protocol.FrameAIDelta, d)
		return
	}
	t.s.Pusher.Push(t.audience(d.State), protocol.FrameAIDelta, d, nil)
}

func (t *task) view() *protocol.AITask {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := t.v
	return &v
}

// finish 推结束帧，把回答写成正式消息，存下结果。没有提问的，结果放在结束帧里。
func (t *task) finish(err error, stopped bool) {
	defer close(t.done)
	s := t.s
	ctx := context.Background() // 三步各有各的时限：写库卡住时结果还能存进 Redis
	pct := s.usedPct(ctx, t.uid)

	t.mu.Lock()
	t.flush()
	at := s.now()
	t.v.State, t.v.QueuePos, t.v.FinishedAt = protocol.AITaskDone, 0, &at
	if t.gone || stopped && err != nil {
		t.v.State = protocol.AITaskStopped
	} else if err != nil {
		t.v.State, t.v.Err = protocol.AITaskError, s.problem(ctx, t.v.TaskID, err)
	}
	if t.v.Model != nil && !t.gone {
		t.v.AI = &protocol.AIMessageMeta{TaskID: t.v.TaskID, Feature: t.v.Feature, Model: *t.v.Model, Finish: t.v.State, ReplyTo: t.v.ReplyTo,
			ContextMsgCount: t.lines, Summary: t.sum, Sensitive: t.in.hit, FromKB: t.in.kb}
		t.cite()
	}
	d := t.delta()
	if d.Err, d.QuotaUsedPct = t.v.Err, pct; d.Err != nil {
		d.ReplyTo = t.v.ReplyTo // 可能还没有推过别的帧
	}
	if t.v.ReplyTo == nil && t.v.AI != nil {
		d.Result = &protocol.AITaskResult{Text: t.v.Text, AI: *t.v.AI}
	}
	s.tasks.free(t.uid) // 收到结束帧就能接着问
	t.push(d)
	v, drop := t.v, t.drop
	t.mu.Unlock()

	if !drop && v.ReplyTo != nil && strings.TrimSpace(v.Text) != "" && !t.answer(ctx, v) {
		v.Text, v.AI = "", nil
		t.mu.Lock()
		t.v.Text, t.v.AI = "", nil
		t.mu.Unlock()
	}
	raw, err := json.Marshal(kept{t.uid, v})
	ctx, cancel := context.WithTimeout(ctx, briefMax)
	defer cancel()
	if err = cmp.Or(err, s.KV.Set(ctx, taskKey(v.TaskID), string(raw), taskKeep)); err != nil {
		s.Log.WarnContext(ctx, "没有存下 AI 任务的结果", "task_id", v.TaskID, "err", err)
	}
	s.tasks.mu.Lock()
	delete(s.tasks.live, v.TaskID)
	s.tasks.mu.Unlock()
}

// problem 是给提问人看的出错原因；不是预料中的错误时记日志。
func (s *Service) problem(ctx context.Context, taskID string, err error) *protocol.Error {
	if e := asError(err); e != nil {
		return &e.Body
	}
	s.Log.ErrorContext(ctx, "AI 任务出错", "task_id", taskID, "err", err)
	return &protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"}
}

// usedPct 是结束帧里的今日额度，查不到时不带。
func (s *Service) usedPct(ctx context.Context, uid int64) *int {
	ctx, cancel := context.WithTimeout(ctx, briefMax)
	defer cancel()
	set, err := s.Settings.AISettings(ctx, s.q)
	if err == nil {
		var q protocol.AIQuota
		if q, err = s.quota(ctx, uid, set.DailyTokenLimit); err == nil {
			return &q.UsedPct
		}
	}
	s.Log.WarnContext(ctx, "没有查到今天的额度", "user_id", uid, "err", err)
	return nil
}

// forget 在提问撤回以后停下任务，已经生成的不要了。已经生成完、正在写回答的由 answer 自己查。
func (t *task) forget() {
	t.mu.Lock()
	if t.v.FinishedAt == nil {
		t.drop, t.gone, t.v.Text, t.buf = true, true, "", ""
	}
	t.mu.Unlock()
	t.stop()
}

// QuestionRecalled 停下正在回答消息 id 的任务。
func (s *Service) QuestionRecalled(id im.MsgID) {
	for _, t := range s.tasks.of(func(t *task) bool { return t.v.ReplyTo != nil && t.v.ReplyTo.MsgID == id.String() }) {
		t.forget()
	}
}

// answer 把回答写成 AI 助手的正式消息，推给会话里的人；群里的提醒提问人，群解散了就不写。没写成时回答只在任务里留 1 小时。
// 提问已经撤回时不写，返回 false。
func (t *task) answer(ctx context.Context, v protocol.AITask) bool {
	s := t.s
	ctx, cancel := context.WithTimeout(ctx, s.saving)
	defer cancel()
	content, err := json.Marshal(protocol.MarkdownContent{Text: v.Text})
	id, _ := im.ParseMsgID(v.MsgID)
	var m im.Message
	var remind, to []int64
	if t.asker != nil {
		remind = []int64{t.uid}
	}
	if err == nil {
		m, err = s.Sender.Send(ctx, im.AppMessage{ID: id, AppID: protocol.AppIDAIAssistant, GroupID: v.ConvID, Kind: protocol.MsgKindMarkdown,
			Content: content, Text: v.Text, AI: v.AI, Mentions: remind, Pushed: true, Prepare: func(ctx context.Context, q *db.Queries, _ *im.Message) (err error) {
				if to, err = q.ActiveMemberIDs(ctx, v.ConvID); err == nil && len(to) == 0 {
					return errDissolved
				} else if err != nil {
					return err
				}
				asked, _ := im.ParseMsgID(v.ReplyTo.MsgID)
				if m, err := q.GetMessageByID(ctx, asked[:]); err != nil {
					return err
				} else if m.RecalledAt.Valid {
					return errRecalled
				}
				return nil
			}})
	}
	switch {
	case err == nil:
		s.Pusher.Push(to, protocol.FrameMsgPush, m.View(), nil)
	case errors.Is(err, errRecalled):
		return false
	case !errors.Is(err, errDissolved):
		s.Log.ErrorContext(ctx, "没有写入 AI 的回答", "task_id", v.TaskID, "conv_id", v.ConvID, "err", err)
	}
	return true
}

var errRecalled = errors.New("提问已撤回")

func taskKey(id string) string { return "ai_task:" + id }

func errNoTask() *Error {
	return fail(http.StatusNotFound, protocol.CodeNotFound, "任务不存在或已经过了保留时间", nil)
}

// Task 返回任务的状态和已经生成的全部文字，只给发起人和群里能看到提问的人。
func (s *Service) Task(ctx context.Context, uid int64, id string) (*protocol.AITask, error) {
	k, err := s.find(ctx, id)
	if err != nil {
		return nil, err
	}
	if ok, err := s.canSee(ctx, uid, k.UserID, &k.Task); err != nil {
		return nil, err
	} else if !ok {
		return nil, errNoTask()
	}
	return &k.Task, nil
}

func (s *Service) find(ctx context.Context, id string) (k kept, err error) {
	if t := s.tasks.get(id); t != nil {
		k = kept{t.uid, *t.view()}
	} else if len(id) > 64 {
		return k, errNoTask()
	} else if raw, ok, err := s.KV.Get(ctx, taskKey(id)); err != nil {
		return k, err
	} else if !ok || json.Unmarshal([]byte(raw), &k) != nil {
		return k, errNoTask()
	}
	return k, s.redact(ctx, &k.Task)
}

// redact 去掉已经撤回的回答。没有写成消息的照原样。
func (s *Service) redact(ctx context.Context, v *protocol.AITask) error {
	id, ok := im.ParseMsgID(v.MsgID)
	if !ok || v.FinishedAt == nil {
		return nil
	}
	m, err := s.Chats.MessageByID(ctx, id)
	if errors.Is(err, im.ErrNotFound) {
		return nil
	} else if err == nil && m.RecalledAt != nil {
		v.Text, v.AI = "", nil
	}
	return err
}

// Summary 返回 uid 的一份已经结束的会话总结，供转发。
func (s *Service) Summary(ctx context.Context, uid int64, id string) (string, *protocol.AIMessageMeta, error) {
	k, err := s.find(ctx, id)
	if err == nil && k.UserID != uid {
		err = errNoTask()
	}
	if err != nil {
		return "", nil, err
	}
	if t := k.Task; t.Feature == protocol.AIFeatureSummary && t.AI != nil && t.Text != "" {
		return t.Text, t.AI, nil
	}
	return "", nil, invalidFields(map[string]string{"task_id": "not_finished_summary"})
}

// StopTask 停止本人的任务，已经生成的部分写好以后返回；已经结束的返回当前状态。
func (s *Service) StopTask(ctx context.Context, uid int64, id string) (*protocol.AITask, error) {
	if t := s.tasks.get(id); t != nil && t.uid == uid {
		t.stop()
		t.wait(ctx)
		v := t.view()
		return v, s.redact(ctx, v)
	}
	k, err := s.find(ctx, id)
	if err == nil && k.UserID != uid {
		err = errNoTask()
	}
	return &k.Task, err
}

func (t *task) wait(ctx context.Context) {
	select {
	case <-t.done:
	case <-ctx.Done():
	}
}

// StopChat 停下 uid 在这个对话里没结束的任务，已经生成的不写进对话；都停下以后才返回。
func (s *Service) StopChat(ctx context.Context, uid, convID int64) {
	list := s.tasks.of(func(t *task) bool { return t.uid == uid && t.v.ConvID == convID })
	for _, t := range list {
		t.mu.Lock()
		t.drop = true
		t.mu.Unlock()
		t.stop()
	}
	for _, t := range list {
		t.wait(ctx)
	}
}
