package ai

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"im/server/internal/im"
	"im/server/internal/protocol"
)

// 任务（docs/api/http/ai.md「任务」「ai.delta」）：每让 AI 生成一次就是一个任务。
// 没结束的只在内存里，服务重启就没有了；结束的在 Redis 里留 1 小时。

const (
	taskKeep   = time.Hour
	pieceEvery = 100 * time.Millisecond // 模型的输出隔这么久合并成一个片段
	finishMax  = 30 * time.Second       // 结束时查额度、写回答最多这么久
)

// tasks 是没结束的任务。
type tasks struct {
	mu   sync.Mutex
	live map[string]*task
}

func (r *tasks) get(id string) *task {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[id]
}

// task 是一个任务。推送都在 mu 里做，终端收到的顺序和生成的一致。
type task struct {
	s    *Service
	uid  int64
	stop context.CancelFunc

	mu    sync.Mutex
	v     protocol.AITask // GET 返回的就是它
	buf   string          // 还没推的文字
	timer *time.Timer
}

// kept 是存在 Redis 里的任务。
type kept struct {
	UserID int64           `json:"user_id"`
	Task   protocol.AITask `json:"task"`
}

// launch 开始回答 q，马上返回。
func (s *Service) launch(q *im.Message, call Call) *task {
	ctx, cancel := context.WithCancel(context.Background()) // 提问的人断线了也继续
	t := &task{s: s, uid: call.UserID, stop: cancel, v: protocol.AITask{TaskID: "ait_" + rand.Text(), Feature: call.Feature, ConvID: q.ConvID,
		ReplyTo: &protocol.AIReplyTo{MsgID: q.ID.String(), Seq: q.Seq, SenderID: q.SenderID}, State: protocol.AITaskQueued, CreatedAt: s.now()}}
	s.tasks.mu.Lock()
	s.tasks.live[t.v.TaskID] = t
	s.tasks.mu.Unlock()
	go func() {
		defer cancel()
		err := s.run(ctx, call, Sink{Queued: t.queued, Start: t.started, Text: t.wrote})
		t.finish(err, ctx.Err() != nil)
	}()
	return t
}

// run 和 Run 一样，崩溃时只结束这一个任务，聊天不受影响。
func (s *Service) run(ctx context.Context, call Call, out Sink) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("崩溃：%v\n%s", p, debug.Stack())
		}
	}()
	return s.Run(ctx, call, out)
}

func (t *task) queued(pos int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.v.State, t.v.QueuePos, t.v.Model, t.v.MsgID = protocol.AITaskQueued, pos, nil, ""
	d := t.delta()
	d.QueuePos, d.ReplyTo = pos, t.v.ReplyTo
	t.push(d)
}

// started 在交给一个模型时调；它没有输出就失败、换了一个时再调一次。
func (t *task) started(used protocol.AIModelUsed) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.v.State, t.v.QueuePos, t.v.Model, t.v.MsgID = protocol.AITaskStreaming, 0, &used, im.NewMsgID(t.s.now()).String()
	d := t.delta()
	d.Model, d.ReplyTo = t.v.Model, t.v.ReplyTo
	t.push(d)
}

func (t *task) wrote(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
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
	return protocol.AIDelta{TaskID: t.v.TaskID, Feature: t.v.Feature, ConvID: t.v.ConvID, MsgID: t.v.MsgID, State: t.v.State, ChunkNo: t.v.ChunkNo}
}

func (t *task) push(d protocol.AIDelta) {
	t.s.Pusher.Push([]int64{t.uid}, protocol.FrameAIDelta, d, nil)
}

func (t *task) view() *protocol.AITask {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := t.v
	return &v
}

// finish 推结束帧，把回答写成正式消息，存下结果。
func (t *task) finish(err error, stopped bool) {
	s := t.s
	ctx, cancel := context.WithTimeout(context.Background(), finishMax)
	defer cancel()
	pct := s.usedPct(ctx, t.uid)

	t.mu.Lock()
	t.flush()
	at := s.now()
	t.v.State, t.v.QueuePos, t.v.FinishedAt = protocol.AITaskDone, 0, &at
	var e *Error
	switch {
	case err == nil:
	case stopped:
		t.v.State = protocol.AITaskStopped
	case errors.As(err, &e):
		t.v.State, t.v.Err = protocol.AITaskError, &e.Body
	default:
		s.Log.ErrorContext(ctx, "AI 任务出错", "task_id", t.v.TaskID, "feature", t.v.Feature, "err", err)
		t.v.State, t.v.Err = protocol.AITaskError, &protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"}
	}
	if t.v.Model != nil {
		t.v.AI = &protocol.AIMessageMeta{TaskID: t.v.TaskID, Feature: t.v.Feature, Model: *t.v.Model, Finish: t.v.State, ReplyTo: t.v.ReplyTo}
	}
	d := t.delta()
	d.Err, d.QuotaUsedPct = t.v.Err, pct
	t.push(d)
	v := t.v
	t.mu.Unlock()

	if strings.TrimSpace(v.Text) != "" {
		s.answer(ctx, t.uid, v)
	}
	raw, err := json.Marshal(kept{t.uid, v})
	if err = cmp.Or(err, s.KV.Set(ctx, taskKey(v.TaskID), string(raw), taskKeep)); err != nil {
		s.Log.WarnContext(ctx, "没有存下 AI 任务的结果", "task_id", v.TaskID, "err", err)
	}
	s.tasks.mu.Lock()
	delete(s.tasks.live, v.TaskID)
	s.tasks.mu.Unlock()
}

// usedPct 是结束帧里的今日额度，查不到时不带。
func (s *Service) usedPct(ctx context.Context, uid int64) *int {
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

// answer 把回答写成 AI 助手的正式消息，推给本人的全部在线终端。没写成时回答只在任务里留 1 小时。
func (s *Service) answer(ctx context.Context, uid int64, v protocol.AITask) {
	content, err := json.Marshal(protocol.MarkdownContent{Text: v.Text})
	id, _ := im.ParseMsgID(v.MsgID)
	var m im.Message
	if err == nil {
		m, err = s.Sender.Send(ctx, im.AppMessage{ID: id, AppID: protocol.AppIDAIAssistant, GroupID: v.ConvID, Kind: protocol.MsgKindMarkdown,
			Content: content, Text: v.Text, AI: v.AI, Pushed: true})
	}
	if err != nil {
		s.Log.ErrorContext(ctx, "没有写入 AI 的回答", "task_id", v.TaskID, "conv_id", v.ConvID, "err", err)
		return
	}
	s.Pusher.Push([]int64{uid}, protocol.FrameMsgPush, m.View(), nil)
}

func taskKey(id string) string { return "ai_task:" + id }

func errNoTask() *Error {
	return fail(http.StatusNotFound, protocol.CodeNotFound, "任务不存在或已经过了保留时间", nil)
}

// Task 返回任务的状态和已经生成的全部文字，只给发起人。
func (s *Service) Task(ctx context.Context, uid int64, id string) (*protocol.AITask, error) {
	if t := s.tasks.get(id); t != nil && t.uid == uid {
		return t.view(), nil
	}
	if len(id) > 64 {
		return nil, errNoTask()
	}
	raw, ok, err := s.KV.Get(ctx, taskKey(id))
	if err != nil {
		return nil, err
	}
	var k kept
	if !ok || json.Unmarshal([]byte(raw), &k) != nil || k.UserID != uid {
		return nil, errNoTask()
	}
	return &k.Task, nil
}
