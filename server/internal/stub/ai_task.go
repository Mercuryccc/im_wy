package stub

// AI 助手的任务：docs/api/http/ai.md「ai.delta」「任务」「对话助手」「转发」的接口桩。
// 生成过程用 time.AfterFunc 按 aiState.interval 逐段推送，回调里先加 mu 再推。

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// aiTask 是一个 AI 任务。
type aiTask struct {
	id       string
	userID   int64
	deviceID string // 不为空时只推给这个终端（总结、写作、问这个文件）
	feature  string
	action   string
	convID   int64
	replyTo  *protocol.AIReplyTo
	writes   bool // 结束后把回答写入 convID
	group    bool // 群里 @AI 助手：生成过程推给在会话中的在线成员，出错只推给提问人
	discard  bool // 所在 AI 对话已删除：已生成的部分不写入
	gone     bool // 提问已撤回：已生成的不写入，也不再返回
	noModel  bool // 知识库没检索到片段，不调用模型，不计用量

	modelID  string // 用户选的模型，没有选为空
	ref      aiRef
	pkind    string
	model    protocol.AIModelUsed
	state    string
	queuePos int
	running  bool
	started  bool // 已推过开始帧
	shown    bool // 已推过第一帧（排队或开始）
	msgID    string

	pieces     []string
	chunkNo    int
	text       string
	tokensIn   int64
	meta       protocol.AIMessageMeta // 结束前不含 finish
	err        *protocol.Error
	createdAt  time.Time
	finishedAt *time.Time
	timer      *time.Timer
}

// aiSplit 把回答切成每段 aiPieceLen 字的片段。
func aiSplit(text string) []string {
	r := []rune(text)
	var out []string
	for len(r) > 0 {
		n := min(aiPieceLen, len(r))
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	return out
}

// aiLaunch 建立任务并开始（或排队）；prompt 是发给模型的内容（只用来计输入 token），answer 是模板生成的完整回答。
// 第一帧在回调里推，所以 msg.send 的 res、REST 的响应总是先于 ai.delta 排进队列。调用方持有 mu。
func (s *Server) aiLaunch(t *aiTask, plan *aiPlan, prompt, answer string) protocol.AITaskStarted {
	st := aiSt(s)
	now := s.aiNow()
	t.id = "ait_" + rand.Text()
	t.createdAt, t.modelID = now, plan.modelID
	t.pieces = aiSplit(answer)
	t.tokensIn = int64(aiRunes(prompt))
	t.meta.TaskID, t.meta.Feature = t.id, t.feature
	if t.replyTo != nil {
		r := *t.replyTo
		t.meta.ReplyTo = &r
	}
	st.tasks[t.id] = t
	st.taskStarts[t.userID] = append(st.taskStarts[t.userID], now)
	s.aiPlace(t, plan)
	time.AfterFunc(0, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.aiShow(t)
	})
	return protocol.AITaskStarted{TaskID: t.id, State: t.state, QueuePos: t.queuePos}
}

// aiPlace 把 t 放到选好的模型上：占一个位置，或者排到队尾。调用方持有 mu。
func (s *Server) aiPlace(t *aiTask, plan *aiPlan) {
	st, c := aiSt(s), plan.cands[plan.pick]
	t.ref, t.pkind, t.model = c.ref, c.p.kind, plan.used()
	t.meta.Model, t.meta.Sensitive = t.model, plan.hit
	if plan.queued {
		t.state = protocol.AITaskQueued
		st.queues[t.ref.pid] = append(st.queues[t.ref.pid], t)
		t.queuePos = len(st.queues[t.ref.pid])
	} else {
		t.state, t.running, t.queuePos = protocol.AITaskStreaming, true, 0
		st.running[t.ref.pid]++
	}
}

// aiReroute 给已经移出队列的 t 按现在的设置重新选模型，没有能用的按出错结束。调用方持有 mu。
func (s *Server) aiReroute(t *aiTask) {
	plan, e := s.aiRoute(s.users[t.userID], t.feature, t.modelID, "")
	if e == nil {
		e = s.aiAssign(plan)
	}
	if e != nil {
		s.aiFinish(t, protocol.AITaskError, &e.Error)
		return
	}
	s.aiPlace(t, plan)
	if t.shown { // 还没有推过第一帧的，等着的回调会推
		t.shown = false
		s.aiShow(t)
	}
}

// aiShow 推第一帧：排队帧或开始帧。调用方持有 mu。
func (s *Server) aiShow(t *aiTask) {
	if t.shown || t.finishedAt != nil {
		return
	}
	t.shown = true
	if t.state == protocol.AITaskQueued {
		d := t.delta()
		d.QueuePos, d.ReplyTo = t.queuePos, t.replyTo
		s.aiPush(t, d)
		return
	}
	s.aiBegin(t)
}

// aiBegin 推开始帧并安排第一个片段。调用方持有 mu。
func (s *Server) aiBegin(t *aiTask) {
	t.started = true
	if t.writes {
		t.msgID = newUUIDv7(s.aiNow())
	}
	d := t.delta()
	m := t.model
	d.ReplyTo, d.Model = t.replyTo, &m
	s.aiPush(t, d)
	s.aiSchedule(t)
}

func (s *Server) aiSchedule(t *aiTask) {
	t.timer = time.AfterFunc(aiSt(s).interval, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.aiStep(t)
	})
}

// aiStep 推下一个片段；片段推完后正常结束。调用方持有 mu。
func (s *Server) aiStep(t *aiTask) {
	if t.state != protocol.AITaskStreaming || t.finishedAt != nil {
		return
	}
	if t.chunkNo < len(t.pieces) {
		piece := t.pieces[t.chunkNo]
		t.chunkNo++
		t.text += piece
		d := t.delta()
		d.Text = piece
		s.aiPush(t, d)
		s.aiSchedule(t)
		return
	}
	s.aiFinish(t, protocol.AITaskDone, nil)
}

// delta 是本任务当前状态的 ai.delta 基本字段。
func (t *aiTask) delta() protocol.AIDelta {
	return protocol.AIDelta{TaskID: t.id, Feature: t.feature, Action: t.action, ConvID: t.convID, MsgID: t.msgID,
		State: t.state, ChunkNo: t.chunkNo}
}

// aiPush 按「推给谁」推一帧 ai.delta。调用方持有 mu。
func (s *Server) aiPush(t *aiTask, d protocol.AIDelta) {
	f := protocol.Frame{T: protocol.FrameAIDelta, D: mustJSON(d)}
	for _, c := range s.aiTargets(t, d.State == protocol.AITaskError) {
		c.push(f)
	}
}

func (s *Server) aiTargets(t *aiTask, isErr bool) []*wsConn {
	if t.deviceID != "" {
		if c := s.conns[t.deviceID]; c != nil && c.userID == t.userID {
			return []*wsConn{c}
		}
		return nil
	}
	if t.group && !isErr {
		var out []*wsConn
		if cv := s.convs[t.convID]; cv != nil {
			for _, c := range s.conns {
				if m := cv.members[c.userID]; m != nil && convActive(m) {
					out = append(out, c)
				}
			}
		}
		return out
	}
	return s.connsOf(t.userID)
}

// aiFinish 结束任务：释放并发、计用量、推结束帧；写入会话的任务生成过文字时写正式消息。调用方持有 mu。
func (s *Server) aiFinish(t *aiTask, state string, e *protocol.Error) {
	if t.finishedAt != nil {
		return
	}
	st := aiSt(s)
	now := s.aiNow()
	if t.timer != nil {
		t.timer.Stop()
	}
	wasRunning := t.running
	t.state, t.err, t.finishedAt, t.queuePos, t.running, t.shown = state, e, &now, 0, false, true
	if wasRunning {
		s.aiRelease(t.ref.pid)
	} else {
		st.queues[t.ref.pid] = slices.DeleteFunc(st.queues[t.ref.pid], func(x *aiTask) bool { return x == t })
		s.aiRequeue(t.ref.pid)
	}
	if wasRunning && !t.noModel {
		if e != nil && t.text == "" { // 什么都没有写出来就断了，只记请求次数
			t.tokensIn = 0
		}
		st.usage = append(st.usage, aiUsage{date: aiDay(now), userID: t.userID, feature: t.feature, ref: t.ref,
			pkind: t.pkind, in: t.tokensIn, out: int64(aiRunes(t.text))})
		if q := s.aiQuota(t.userID); q.Used >= q.DailyLimit {
			st.hits[aiHitKey{aiDay(now), t.userID}] = true
		}
	}
	t.meta.Finish = state
	d := t.delta()
	pct := s.aiQuota(t.userID).UsedPct
	d.QuotaUsedPct, d.Err = &pct, e
	if state == protocol.AITaskError {
		d.ReplyTo = t.replyTo
	}
	if !t.writes && t.started {
		d.Result = &protocol.AITaskResult{Text: t.text, AI: t.meta}
	}
	s.aiPush(t, d)
	if t.writes && t.chunkNo > 0 && !t.discard && !t.gone {
		s.aiWriteAnswer(t)
	}
}

// aiQuestionRecalled 停下正在回答提问 id 的任务。调用方持有 mu。
func (s *Server) aiQuestionRecalled(id string) {
	for _, t := range aiSt(s).tasks {
		if t.finishedAt == nil && t.replyTo != nil && t.replyTo.MsgID == id {
			t.gone = true
			s.aiFinish(t, protocol.AITaskStopped, nil)
		}
	}
}

// aiWriteAnswer 以 AI 助手的身份把回答写入会话，按正常流程 msg.push。调用方持有 mu。
func (s *Server) aiWriteAnswer(t *aiTask) {
	cv := s.convs[t.convID]
	if cv == nil || t.group && len(convActiveIDs(cv)) == 0 { // 群解散了
		return
	}
	msg := s.newMsg(cv, aiAppID, protocol.MsgKindMarkdown, mustJSON(protocol.MarkdownContent{Text: t.text}))
	msg.SenderKind, msg.ID = protocol.SenderApp, t.msgID
	meta := t.meta
	msg.AI = &meta
	var remind []int64
	if t.group {
		remind = []int64{t.userID} // 按 reply_to.sender_id 提醒提问人，与被 @ 相同
	}
	s.appendMsg(cv, msg, remind, nil)
}

// aiRelease 释放一个并发，把排队的任务依次开始。调用方持有 mu。
func (s *Server) aiRelease(pid int64) {
	st := aiSt(s)
	st.running[pid]--
	limit := 1 << 30
	if p := st.provider(pid); p != nil {
		limit = p.maxConc
	}
	q := st.queues[pid]
	for len(q) > 0 && st.running[pid] < limit {
		t := q[0]
		q = q[1:]
		t.state, t.running, t.queuePos = protocol.AITaskStreaming, true, 0
		st.running[pid]++
		if t.shown {
			s.aiBegin(t)
		}
	}
	st.queues[pid] = q
	s.aiRequeue(pid)
}

// aiRequeue 更新排队位置，位置变了的推一帧排队帧。调用方持有 mu。
func (s *Server) aiRequeue(pid int64) {
	for i, t := range aiSt(s).queues[pid] {
		if t.queuePos != i+1 {
			t.queuePos = i + 1
			if t.shown {
				d := t.delta()
				d.QueuePos, d.ReplyTo = t.queuePos, t.replyTo
				s.aiPush(t, d)
			}
		}
	}
}

// ---- 查询与停止 ----

// aiTaskFor 返回 uid 能查看的任务；任务结束超过 1 小时后当作不存在。群里的任务，能看到提问的成员也能查。
func (s *Server) aiTaskFor(id string, uid int64, allowGroup bool) *aiTask {
	t := aiSt(s).tasks[id]
	if t == nil || (t.finishedAt != nil && s.aiNow().Sub(*t.finishedAt) >= aiTaskKeep) {
		return nil
	}
	if t.userID == uid {
		return t
	}
	if allowGroup && t.group {
		if cv := s.convs[t.convID]; cv != nil {
			if m := cv.members[uid]; m != nil && convActive(m) && t.replyTo != nil && m.joinedSeq < t.replyTo.Seq {
				return t
			}
		}
	}
	return nil
}

func (s *Server) aiTaskView(t *aiTask) protocol.AITask {
	v := protocol.AITask{TaskID: t.id, Feature: t.feature, Action: t.action, ConvID: t.convID, ReplyTo: t.replyTo,
		MsgID: t.msgID, State: t.state, QueuePos: t.queuePos, ChunkNo: t.chunkNo, Text: t.text, Err: t.err,
		CreatedAt: t.createdAt, FinishedAt: t.finishedAt}
	if t.meta.KB != nil && t.writes {
		spaces := append([]int64{}, t.meta.KB.SpaceIDs...) // 没有指定的是空列表
		v.SpaceIDs = &spaces
	}
	if t.started {
		m := t.model
		v.Model = &m
	}
	if t.finishedAt != nil {
		ref, ok := s.msgByID[t.msgID]
		if t.gone || ok && s.convs[ref.convID].msgs[ref.seq-1].Recalled != nil {
			v.Text = "" // 提问或回答撤回了
			return v
		}
		meta := t.meta
		v.AI = &meta
	}
	return v
}

func (s *Server) aiHandleTaskGet(c *gin.Context) {
	t := s.aiTaskFor(c.Param("task_id"), s.curUser(c).id, true)
	if t == nil {
		reply(c, 0, nil, notFoundMsg("任务不存在或已过保留时间"))
		return
	}
	reply(c, http.StatusOK, s.aiTaskView(t), nil)
}

func (s *Server) aiHandleTaskStop(c *gin.Context) {
	t := s.aiTaskFor(c.Param("task_id"), s.curUser(c).id, false)
	if t == nil {
		reply(c, 0, nil, notFoundMsg("任务不存在"))
		return
	}
	if t.finishedAt == nil {
		s.aiFinish(t, protocol.AITaskStopped, nil)
	}
	reply(c, http.StatusOK, s.aiTaskView(t), nil)
}

// ---- 对话助手 ----

// aiMsgText 是消息里带给模型的文字：图片和文件只带“[图片]”“[文件] 文件名”，卡片带标题和字段；已撤回、系统事件为空。
func aiMsgText(m protocol.Message) string {
	if m.Recalled != nil || m.Kind == protocol.MsgKindSystem {
		return ""
	}
	switch m.Kind {
	case protocol.MsgKindText:
		var t protocol.TextContent
		_ = json.Unmarshal(m.Content, &t)
		return t.Text
	case protocol.MsgKindMarkdown:
		var t protocol.MarkdownContent
		_ = json.Unmarshal(m.Content, &t)
		return t.Text
	case protocol.MsgKindLink, protocol.MsgKindCard:
		var t protocol.CardContent
		_ = json.Unmarshal(m.Content, &t)
		out := t.Title
		for _, f := range t.Fields {
			out += "\n" + f.Label + "：" + f.Value
		}
		return out
	}
	return summary(m)
}

// aiVisible 返回 uid 在会话里能看到的消息（入群后、未撤回、不是系统事件），序号在 (from, to) 之间。
func aiVisible(cv *conv, mem *member, from, to int64) []protocol.Message {
	var out []protocol.Message
	for _, m := range cv.msgs {
		if m.Seq > max(from, mem.joinedSeq) && m.Seq < to && aiMsgText(m) != "" {
			out = append(out, m)
		}
	}
	return out
}

// aiSentAt 是消息发出的时间：降级时发的，入库时间是补传的时间，发出的时间在 HLC 里。
func aiSentAt(m protocol.Message) time.Time {
	if m.Origin == protocol.MsgOriginP2P {
		return convHLCTime(m.HLC)
	}
	return m.CreatedAt
}

// aiBySent 按发出的先后排。
func aiBySent(msgs []protocol.Message) {
	slices.SortStableFunc(msgs, func(a, b protocol.Message) int { return aiSentAt(a).Compare(aiSentAt(b)) })
}

// aiContext 把消息拼成带发送人和时间的上下文（只用来计 token 和判断敏感词）。
func (s *Server) aiContext(msgs []protocol.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&b, "[%s %s] %s\n", s.aiSenderName(m), aiSentAt(m).In(aiCST).Format("01-02 15:04"), aiMsgText(m))
	}
	return b.String()
}

// aiChatAnswer 是对话助手的模板回答（Markdown）。
func aiChatAnswer(question, basis string) string {
	return fmt.Sprintf("关于“%s”，下面是接口桩生成的示例回答，不是模型的输出：\n\n"+
		"1. 先确认问题涉及的时间、地点和负责人，必要时与相关同事核对。\n"+
		"2. 涉及单位制度的，可以切换到**知识库模式**，让 AI 依据文件库里的制度回答并给出出处。\n"+
		"3. 需要形成正式文字的，可以用输入框里的“AI 写作”润色后再发出。\n\n%s",
		truncate(strings.TrimSpace(question), 40), basis)
}

// aiChatPrompt 是在 AI 对话里提问时发给模型的内容：本对话最近 context_rounds 轮（每轮一问一答）和提问。
func (s *Server) aiChatPrompt(cv *conv, uid, beforeSeq int64, question string) string {
	msgs := aiVisible(cv, cv.members[uid], 0, beforeSeq)
	if n := 2 * aiSt(s).settings.contextRounds; len(msgs) > n {
		msgs = msgs[len(msgs)-n:]
	}
	return s.aiContext(msgs) + question
}

// aiStartChat 为 AI 对话里的一个提问建立回答任务（对话模式或知识库模式），检查已在调用方做过。调用方持有 mu。
func (s *Server) aiStartChat(u *user, cv *conv, q protocol.Message, plan *aiPlan, prompt, answer string,
	kb *protocol.AIKBMeta, sources []protocol.AISource, noModel bool) protocol.AITaskStarted {
	feature := protocol.AIFeatureChat
	if kb != nil {
		feature = protocol.AIFeatureKB
	}
	t := &aiTask{userID: u.id, feature: feature, convID: cv.id, writes: true, noModel: noModel,
		replyTo: &protocol.AIReplyTo{MsgID: q.ID, Seq: q.Seq, SenderID: q.SenderID}}
	t.meta.KB, t.meta.Sources = kb, sources
	return s.aiLaunch(t, plan, prompt, answer)
}

// aiChatPlan 准备 AI 对话里对话模式的回答：检查并给出模板回答。
func (s *Server) aiChatPlan(u *user, cv *conv, beforeSeq int64, question, modelID string) (*aiPlan, string, string, *apiError) {
	prompt := s.aiChatPrompt(cv, u.id, beforeSeq, question)
	plan, e := s.aiPrepare(u, protocol.AIFeatureChat, modelID, prompt)
	if e != nil {
		return nil, "", "", e
	}
	basis := fmt.Sprintf("（真实环境会带上本对话最近 %d 轮内容。）", aiSt(s).settings.contextRounds)
	return plan, prompt, aiChatAnswer(question, basis), nil
}

// aiCheckMsgSend 是 msg.send 发往 AI 对话时、写入提问之前的检查（docs/api/http/ai.md「在 AI 对话里提问」）：
// 只能发 text；AI 可用、所选模型可选、额度、排队、频率都通过才写入。不是 AI 对话时返回 nil。调用方持有 mu。
// 由 ws.go 的 msgSend 调用。
func (s *Server) aiCheckMsgSend(cv *conv, userID int64, req protocol.MsgSendRequest) *apiError {
	if aiSt(s).chats[cv.id] == nil {
		return nil
	}
	if req.Kind != protocol.MsgKindText {
		return badField("kind", "ai_text_only")
	}
	var t protocol.TextContent
	_ = json.Unmarshal(req.Content, &t)
	_, _, _, e := s.aiChatPlan(s.users[userID], cv, int64(len(cv.msgs))+1, t.Text, req.ModelID)
	return e
}

// aiOnMsgSent 在 msg.send 写入消息之后调用：AI 对话里的提问开始回答并自动取标题；群里 @AI 助手 的消息开始回答。
// 调用方持有 mu；同一条消息只触发一次。由 ws.go 的 msgSend 调用。
func (s *Server) aiOnMsgSent(cv *conv, msg protocol.Message, modelID string) {
	st := aiSt(s)
	if msg.SenderKind != protocol.SenderUser || msg.Kind != protocol.MsgKindText || st.triggered[msg.ID] {
		return
	}
	var t protocol.TextContent
	_ = json.Unmarshal(msg.Content, &t)
	u := s.users[msg.SenderID]
	if ch := st.chats[cv.id]; ch != nil {
		st.triggered[msg.ID] = true
		s.aiAutoTitle(cv, ch, t.Text)
		plan, prompt, answer, e := s.aiChatPlan(u, cv, msg.Seq, t.Text, modelID)
		if e == nil {
			s.aiStartChat(u, cv, msg, plan, prompt, answer, nil, nil, false)
		}
		return
	}
	if cv.typ == protocol.ConvTypeGroup && slices.Contains(t.MentionApps, aiAppID) {
		st.triggered[msg.ID] = true
		s.aiAskInGroup(u, cv, msg, t.Text)
	}
}

// aiMentionAppsErr 校验 msg.send 文字里的 mention_apps：只能在群聊里 @AI 助手。合法时返回空串，
// 否则返回 details.fields 里 content.mention_apps 的原因。由 ws.go 的 checkContent 调用。
func aiMentionAppsErr(cv *conv, apps []int64) string {
	for _, id := range apps {
		if id != aiAppID {
			return "not_found"
		}
	}
	if len(apps) > 0 && cv.typ != protocol.ConvTypeGroup {
		return "not_group"
	}
	return ""
}

// aiAskInGroup 处理群里 @AI 助手：不能回答时只给提问人推一帧 error（不保存），否则回答写入本群。调用方持有 mu。
func (s *Server) aiAskInGroup(u *user, cv *conv, q protocol.Message, question string) {
	mem := cv.members[u.id]
	ctx := aiVisible(cv, mem, 0, q.Seq)
	aiBySent(ctx)
	if len(ctx) > aiGroupContext {
		ctx = ctx[len(ctx)-aiGroupContext:]
	}
	prompt := s.aiContext(ctx) + question
	replyTo := &protocol.AIReplyTo{MsgID: q.ID, Seq: q.Seq, SenderID: u.id}
	plan, e := s.aiPrepare(u, protocol.AIFeatureChat, "", prompt)
	if e != nil {
		d := protocol.AIDelta{TaskID: "ait_" + rand.Text(), Feature: protocol.AIFeatureChat, ConvID: cv.id, ReplyTo: replyTo,
			State: protocol.AITaskError, Err: &e.Error}
		f := protocol.Frame{T: protocol.FrameAIDelta, D: mustJSON(d)}
		for _, c := range s.connsOf(u.id) {
			c.push(f)
		}
		return
	}
	basis := fmt.Sprintf("（参考了本群最近 %d 条消息。）", len(ctx))
	t := &aiTask{userID: u.id, feature: protocol.AIFeatureChat, convID: cv.id, writes: true, group: true, replyTo: replyTo}
	t.meta.ContextMsgCount = len(ctx)
	s.aiLaunch(t, plan, prompt, aiChatAnswer(question, basis))
}

// ---- 重新生成 ----

func (s *Server) aiHandleRegenerate(c *gin.Context) {
	var req protocol.AIRegenerateRequest
	if !bindJSON(c, &req) {
		return
	}
	u := s.curUser(c)
	fields := map[string]any{}
	if req.MsgID == "" {
		fields["msg_id"] = "required"
	}
	if req.Feature == "" {
		req.Feature = protocol.AIFeatureChat
	}
	if req.Feature != protocol.AIFeatureChat && req.Feature != protocol.AIFeatureKB {
		fields["feature"] = "invalid"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	ref, ok := s.msgByID[req.MsgID]
	var cv *conv
	if ok {
		cv, _ = s.aiOwnChat(ref.convID, u.id)
	}
	if cv == nil {
		reply(c, 0, nil, notFoundMsg("提问不存在"))
		return
	}
	q := cv.msgs[ref.seq-1]
	if q.SenderKind != protocol.SenderUser || q.SenderID != u.id || q.Kind != protocol.MsgKindText || q.Recalled != nil {
		reply(c, 0, nil, notFoundMsg("提问不存在"))
		return
	}
	question := aiMsgText(q)
	if req.Feature == protocol.AIFeatureKB {
		res, e := s.aiKBSearch(u, question, req.SpaceIDs, 0)
		if e != nil {
			reply(c, 0, nil, e)
			return
		}
		plan, e := s.aiPrepare(u, protocol.AIFeatureKB, req.ModelID, res.prompt)
		if e != nil {
			aiReply(c, 0, nil, e)
			return
		}
		reply(c, http.StatusOK, s.aiStartChat(u, cv, q, plan, res.prompt, res.answer, &res.kb, res.sources, res.noModel), nil)
		return
	}
	plan, prompt, answer, e := s.aiChatPlan(u, cv, q.Seq, question, req.ModelID)
	if e != nil {
		aiReply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, s.aiStartChat(u, cv, q, plan, prompt, answer, nil, nil, false), nil)
}

// ---- 转发 ----

func (s *Server) aiHandleForward(c *gin.Context) {
	var req protocol.AIForwardRequest
	if !bindJSON(c, &req) {
		return
	}
	u := s.curUser(c)
	st := aiSt(s)
	fields := map[string]any{}
	if (req.TaskID == "") == (req.MsgID == "") {
		fields["task_id"] = "one_of_task_id_msg_id"
	}
	switch {
	case len(req.Targets) == 0:
		fields["targets"] = "required"
	case len(req.Targets) > aiForwardMax:
		fields["targets"] = "too_many"
	}
	convs, ids := map[int64]bool{}, map[string]bool{}
	for i, tg := range req.Targets {
		if tg.ConvID <= 0 {
			fields[fmt.Sprintf("targets[%d].conv_id", i)] = "required"
		} else if convs[tg.ConvID] {
			fields[fmt.Sprintf("targets[%d].conv_id", i)] = "duplicate"
		}
		if !uuidV7.MatchString(tg.MsgID) {
			fields[fmt.Sprintf("targets[%d].msg_id", i)] = "invalid"
		} else if ids[tg.MsgID] {
			fields[fmt.Sprintf("targets[%d].msg_id", i)] = "duplicate"
		}
		convs[tg.ConvID], ids[tg.MsgID] = true, true
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}

	// 要转发的内容。
	var kind string
	var content json.RawMessage
	var meta protocol.AIMessageMeta
	if req.TaskID != "" {
		t := s.aiTaskFor(req.TaskID, u.id, false)
		if t == nil {
			reply(c, 0, nil, notFoundMsg("总结不存在或已过保留时间"))
			return
		}
		if t.feature != protocol.AIFeatureSummary || t.finishedAt == nil {
			reply(c, 0, nil, badField("task_id", "not_finished_summary"))
			return
		}
		kind, content, meta = protocol.MsgKindText, mustJSON(protocol.TextContent{Text: t.text}), t.meta
	} else {
		m, ok := s.aiSeeMsg(req.MsgID, u.id)
		if !ok || m.AI == nil {
			reply(c, 0, nil, notFoundMsg("消息不存在"))
			return
		}
		kind, content, meta = m.Kind, m.Content, *m.AI
	}
	meta.Forwarded, meta.ReplyTo = true, nil

	// 先逐个校验目标，全部通过再写。
	for i, tg := range req.Targets {
		cv, mem := s.convs[tg.ConvID], (*member)(nil)
		if cv != nil {
			mem = cv.members[u.id]
		}
		switch {
		case mem == nil:
			reply(c, 0, nil, aiNotMember())
			return
		case !convActive(mem):
			reply(c, 0, nil, convNotMember(mem))
			return
		case cv.typ == protocol.ConvTypeApp:
			reply(c, 0, nil, badField(fmt.Sprintf("targets[%d].conv_id", i), "app_conv"))
			return
		case cv.muteAll && mem.role == protocol.ConvRoleMember:
			reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeConvMuted, "全员禁言中，只有群主和群管理员可以发言", nil))
			return
		case cv.typ == protocol.ConvTypeDirect && s.aiPeerDisabled(cv, u.id):
			reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeConvPeerDisabled, "对方账号已停用，不能发消息", nil))
			return
		}
		if ref, ok := s.msgByID[tg.MsgID]; ok {
			old := s.convs[ref.convID].msgs[ref.seq-1]
			if ref.convID != tg.ConvID || old.SenderKind != protocol.SenderUser || old.SenderID != u.id {
				reply(c, 0, nil, conflictMsg("消息 ID 已被使用"))
				return
			}
		}
	}
	now := s.aiNow()
	if retry, ok := aiAllow(st.forwards, u.id, now); !ok {
		aiReply(c, 0, nil, aiRateLimited(retry))
		return
	}
	st.forwards[u.id] = append(st.forwards[u.id], now)
	resp := protocol.AIForwardResponse{Items: []protocol.Message{}}
	for _, tg := range req.Targets {
		if ref, ok := s.msgByID[tg.MsgID]; ok { // 重发同一 ID 只写一次
			resp.Items = append(resp.Items, s.convs[ref.convID].msgs[ref.seq-1])
			continue
		}
		cv := s.convs[tg.ConvID]
		msg := s.newMsg(cv, u.id, kind, content)
		msg.ID = tg.MsgID
		m := meta
		msg.AI = &m
		s.appendMsg(cv, msg, nil, nil)
		resp.Items = append(resp.Items, msg)
	}
	reply(c, http.StatusOK, resp, nil)
}

// aiSeeMsg 找 uid 能看到的一条消息：是会话成员、入群后的、未撤回。
func (s *Server) aiSeeMsg(msgID string, uid int64) (protocol.Message, bool) {
	ref, ok := s.msgByID[msgID]
	if !ok {
		return protocol.Message{}, false
	}
	cv := s.convs[ref.convID]
	mem := cv.members[uid]
	if mem == nil || ref.seq <= mem.joinedSeq {
		return protocol.Message{}, false
	}
	m := cv.msgs[ref.seq-1]
	return m, m.Recalled == nil
}

func (s *Server) aiPeerDisabled(cv *conv, uid int64) bool {
	for _, id := range cv.order {
		if id != uid && s.users[id] != nil && s.users[id].disabled {
			return true
		}
	}
	return false
}
