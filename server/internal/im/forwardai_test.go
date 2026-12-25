package im

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// asked 往 AI 对话里写一个提问和它的回答（带出处和 reply_to），返回回答。
func (e *sendEnv) asked(t *testing.T, conv int64) Message {
	t.Helper()
	m := e.answer(t, conv)
	m.ID, m.AI.ReplyTo = NewMsgID(e.svc.now()), &protocol.AIReplyTo{MsgID: testID(1).String(), Seq: 1, SenderID: 1}
	m, _, err := e.svc.store.Append(context.Background(), m, nil, e.svc.stamp)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// 在会话里多选转发 AI 的回答：逐条、合并都带着标识和出处，转发出去的还能再转发。
func TestForwardAnswers(t *testing.T) {
	e := newChatEnv(t)
	e.svc.apps = appNames{protocol.AppIDAIAssistant: "AI 助手"}
	chat := e.newChat(t, 1, 0)
	m := e.asked(t, chat)
	g := newGroup(t, e.svc.store, 1, 2)
	fwd := func(n int, from int64, id, mode string) protocol.Message {
		t.Helper()
		e.push.pushes = nil
		_, err := e.svc.Forward(context.Background(), 1, from, protocol.ConvForwardRequest{ID: testID(n).String(), MsgIDs: []string{id}, Mode: mode, TargetConvIDs: []int64{g}})
		if err != nil {
			t.Fatal(err)
		}
		return e.push.pushes[0].msg
	}
	marked := func(a *protocol.AIMessageMeta) bool {
		return a != nil && a.Forwarded && a.ReplyTo == nil && a.TaskID == "ait_1" && len(a.Sources) == 1
	}
	one := fwd(11, chat, m.ID.String(), "each")
	if one.Kind != "markdown" || one.SenderKind != "user" || one.SenderID != 1 || string(one.Content) != `{"text": "答"}` || !marked(one.AI) {
		t.Errorf("逐条 = %+v %s", one, jsonString(one.AI))
	}
	if two := fwd(12, g, one.ID, "each"); two.Kind != "markdown" || !marked(two.AI) {
		t.Errorf("再转发 = %+v", two)
	}
	var rec protocol.ChatRecordContent
	all := fwd(13, chat, m.ID.String(), "merged")
	if err := json.Unmarshal(all.Content, &rec); err != nil || all.AI != nil || len(rec.Items) != 1 || rec.Items[0].SenderName != "AI 助手" || !marked(rec.Items[0].AI) {
		t.Errorf("合并 = %s %v", all.Content, err)
	}
	if old, err := e.svc.store.MessageByID(context.Background(), m.ID); err != nil || old.AI.Forwarded || old.AI.ReplyTo == nil {
		t.Errorf("原来的回答被改了：%s %v", jsonString(old.AI), err)
	}
}

func TestForwardAI(t *testing.T) {
	e := newChatEnv(t)
	ctx := context.Background()
	chat := e.newChat(t, 1, 0)
	m := e.asked(t, chat)
	g, muted, other, off := newGroup(t, e.svc.store, 1, 2), newGroup(t, e.svc.store, 3, 1), newGroup(t, e.svc.store, 5, 6), newGroup(t, e.svc.store, 1, 7)
	e.exec(t, "UPDATE conversations SET mute_all = 1 WHERE id = ?", muted)
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 0 WHERE conv_id = ? AND user_id = 1", off)
	direct, _, err := e.svc.Direct(ctx, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	// fwd 把来源 from（"task_id":"…" 或 "msg_id":"…"）转发到各“会话:消息序号”，返回错误，写成“错误码 字段”。
	fwd := func(uid int64, from string, targets ...string) (*protocol.AIForwardResponse, string) {
		t.Helper()
		for i, v := range targets {
			conv, n, _ := strings.Cut(v, ":")
			id, _ := strconv.Atoi(n)
			targets[i] = fmt.Sprintf(`{"conv_id":%s,"msg_id":%q}`, conv, testID(id))
		}
		var req protocol.AIForwardRequest
		if err := json.Unmarshal([]byte("{"+from+`"targets":[`+strings.Join(targets, ",")+"]}"), &req); err != nil {
			t.Fatal(err)
		}
		e.push.pushes = nil
		r, err := e.svc.ForwardAI(ctx, uid, req)
		if x, ok := err.(*Error); ok { //nolint:errorlint // 直接返回的就是它
			return r, x.Body.Code + " " + jsonString(x.Body.Details["fields"])
		} else if err != nil {
			t.Fatal(err)
		}
		return r, ""
	}
	to := func(conv int64, n int) string { return fmt.Sprintf("%d:%d", conv, n) }
	answer := `"msg_id":"` + m.ID.String() + `",`

	// 写进每个目标，推给它的成员；重发同样的 ID 返回同样的消息，不再写、不再推。
	r, bad := fwd(1, answer, to(g, 21), to(direct.ID, 22))
	if bad != "" || len(r.Items) != 2 || r.Items[0].ConvID != g || r.Items[1].ConvID != direct.ID || r.Items[0].ID != testID(21).String() || len(e.push.pushes) != 2 {
		t.Fatalf("转发 = %s %s，推送 %d", bad, jsonString(r), len(e.push.pushes))
	}
	if v := r.Items[0]; v.Kind != "markdown" || v.SenderKind != "user" || v.SenderID != 1 || string(v.Content) != `{"text": "答"}` || !v.AI.Forwarded || v.AI.ReplyTo != nil || len(v.AI.Sources) != 1 {
		t.Errorf("写入 %s", jsonString(v))
	}
	if again, bad := fwd(1, answer, to(g, 21), to(direct.ID, 22)); bad != "" || jsonString(again) != jsonString(r) || len(e.push.pushes) != 0 {
		t.Errorf("重发 = %s %s，推送 %d", bad, jsonString(again), len(e.push.pushes))
	}

	// 有一个目标不能发就一条都不写。
	for want, targets := range map[string][]string{
		"not_member null":  {to(g, 31), to(other, 32)},
		"not_member null ": {to(g, 31), to(off, 32)},
		"conv_muted null":  {to(g, 31), to(muted, 32)},
		"conflict null":    {to(g, 31), to(direct.ID, 21)},
		`invalid_request {"targets[1].conv_id":"app_conv"}`:  {to(g, 31), to(chat, 32)},
		`invalid_request {"targets[1].conv_id":"required"}`:  {to(g, 31), "0:32"},
		`invalid_request {"targets[1].conv_id":"duplicate"}`: {to(g, 31), to(g, 32)},
		`invalid_request {"targets[2].msg_id":"duplicate"}`:  {to(g, 31), to(direct.ID, 32), to(muted, 31)},
		`invalid_request {"targets":"required"}`:             {},
		`invalid_request {"targets":"too_many"}`:             strings.Split(strings.Repeat(to(g, 31)+",", 9)+to(g, 31), ","),
	} {
		if _, got := fwd(1, answer, targets...); got != strings.TrimSpace(want) || len(e.push.pushes) != 0 {
			t.Errorf("%v = %s，应该是 %s，推送 %d", targets, got, want, len(e.push.pushes))
		}
	}
	e.dir.disabled[2] = true
	if _, got := fwd(1, answer, to(direct.ID, 33)); got != "peer_disabled null" {
		t.Errorf("对方停用 = %s", got)
	}

	// 只能转发自己看得到的 AI 消息。
	if _, err := e.send(1, g, 40, "text", `{"text":"不是 AI 的"}`); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{`"msg_id":"` + testID(40).String() + `",`, `"msg_id":"` + testID(41).String() + `",`, `"msg_id":"x",`} {
		if _, got := fwd(1, from, to(g, 34)); got != "not_found null" {
			t.Errorf("%s = %s", from, got)
		}
	}
	if _, got := fwd(2, answer, to(g, 34)); got != "not_found null" {
		t.Errorf("别人的 AI 对话 = %s", got)
	}
	e.exec(t, "UPDATE conversation_members SET joined_seq = 1 WHERE conv_id = ? AND user_id = 2", g)
	if _, got := fwd(2, `"msg_id":"`+testID(21).String()+`",`, to(g, 34)); got != "not_found null" {
		t.Errorf("进群以前的 = %s", got)
	}
	for _, from := range []string{"", answer + `"task_id":"ait_2",`} {
		if _, got := fwd(1, from, to(g, 34)); got != `invalid_request {"task_id":"one_of_task_id_msg_id"}` {
			t.Errorf("%s = %s", from, got)
		}
	}

	// 会话总结写成 text。
	if _, got := fwd(1, `"task_id":"ait_2",`, to(g, 35)); got != "not_found null" {
		t.Errorf("没有接上 AI = %s", got)
	}
	ai := &fakeAssistant{}
	e.svc.ai = ai
	if r, got := fwd(1, `"task_id":"ait_2",`, to(g, 35)); got != "" || r.Items[0].Kind != "text" || string(r.Items[0].Content) != `{"text":"今天的总结"}` || r.Items[0].AI.Feature != "summary" || !r.Items[0].AI.Forwarded || ai.take() != "总结 1 ait_2" {
		t.Errorf("转发总结 = %s %s", got, jsonString(r))
	}
	ai.err = invalid("task_id", "not_finished_summary")
	if _, got := fwd(1, `"task_id":"ait_2",`, to(g, 36)); got != `invalid_request {"task_id":"not_finished_summary"}` {
		t.Errorf("不是总结 = %s", got)
	}

	if _, err := e.svc.Recall(ctx, 1, protocol.MsgRecallRequest{ConvID: g, MsgID: testID(21).String()}); err != nil {
		t.Fatal(err)
	}
	if _, got := fwd(1, `"msg_id":"`+testID(21).String()+`",`, to(g, 37)); got != "not_found null" {
		t.Errorf("撤回了的 = %s", got)
	}
	deny := &denyLimiter{}
	e.svc.limiter = deny
	if _, got := fwd(1, answer, to(g, 38)); got != "rate_limited null" {
		t.Errorf("太频繁 = %s", got)
	}
}
