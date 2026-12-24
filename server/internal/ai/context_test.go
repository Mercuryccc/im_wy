package ai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"im/server/internal/im"
	"im/server/internal/protocol"
)

// rows 往对话里写消息：“问”开头的是李想的提问；“答3:”开头的是 AI 对序号 3 的提问的回答；“引3:”开头的是引用了序号 3 的提问。返回序号从 1 起的 ID。
func (e *env) rows(t *testing.T, conv int64, list ...string) []im.MsgID {
	t.Helper()
	ids := make([]im.MsgID, len(list)+1)
	ids[0] = im.NewMsgID(time.Now()) // 没有这条消息
	for i, s := range list {
		m := im.Message{ConvID: conv, ID: im.NewMsgID(time.Now()), SenderKind: protocol.SenderUser, SenderID: li, Kind: protocol.MsgKindText, ContentText: s, Origin: protocol.MsgOriginOnline}
		c := protocol.TextContent{Text: s}
		var n int
		if _, err := fmt.Sscanf(s, "答%d:", &n); err == nil {
			m.SenderKind, m.SenderID, m.Kind, m.AI = protocol.SenderApp, protocol.AppIDAIAssistant, protocol.MsgKindMarkdown, &protocol.AIMessageMeta{ReplyTo: &protocol.AIReplyTo{Seq: int64(n)}}
		} else if _, err := fmt.Sscanf(s, "引%d:", &n); err == nil {
			c.Quote = &protocol.MsgQuote{MsgID: ids[n].String(), Summary: "摘"}
		}
		m.Content, _ = json.Marshal(c)
		if _, _, err := e.chats.Append(t.Context(), m, nil, func(m *im.Message) { m.CreatedAt = t0 }); err != nil {
			t.Fatal(err)
		}
		ids[i+1] = m.ID
	}
	return ids
}

// turns 是 n 轮：问1、答1:、问3、答3:……
func turns(n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf("问%d", 2*i+1), fmt.Sprintf("答%d:", 2*i+1))
	}
	return out
}

// sent 是模型收到的内容，去掉给它的说明：用户的写成“>文字”，AI 的写成“<文字”，换行写成“/”。
func sent(t *testing.T, m *fakeModel) string {
	t.Helper()
	select {
	case r := <-m.got:
		var b strings.Builder
		for _, x := range r.Messages {
			if x.Role != "system" {
				b.WriteString(map[string]string{"user": ">", "assistant": "<"}[x.Role] + strings.ReplaceAll(x.Content, "\n", "/"))
			}
		}
		return b.String()
	case <-time.After(5 * time.Second):
		t.Fatal("模型没有收到请求")
		return ""
	}
}

func (e *env) tenRounds(t *testing.T) {
	t.Helper()
	e.api(t, "PUT", "/settings", `{"daily_token_limit":200000,"on_overload":"queue","context_rounds":10,"proxy_url":""}`, 200, nil)
}

func (e *env) recall(t *testing.T, conv int64, seq int) {
	t.Helper()
	e.exec(t, "UPDATE messages SET recalled_at = ?, recalled_by = ?, recalled_by_kind = 'user' WHERE conv_id = ? AND seq = ?", e.now, li, conv, seq)
}

func TestContext(t *testing.T) {
	e, conv, first, _ := newTaskEnv(t)
	model := newModel(t, says("好"))
	e.at(t, first, model, "")
	other := e.chat(t, li)
	e.rows(t, other, "问别的对话", "答1:")
	// 没有回答的提问和下一个并在一起；重新生成过的用最新的回答；撤回的提问、它的回答、引用它的内容都不带。
	e.rows(t, conv, "问1", "答1:旧", "问3", "问4", "答4:", "问6", "答6:", "答1:新", "引1:", "引6:", "引0:")
	e.recall(t, conv, 6)
	if err := e.ask(t, conv, "新问题"); err != nil {
		t.Fatal(err)
	}
	if got := sent(t, model); got != ">问1<答1:新>问3//问4<答4:>（引用本对话里的一条消息）/<引用>/问1/</引用>/引1://引6://引0://新问题" {
		t.Errorf("上下文 = %q", got)
	}
	e.idle(t)
}

func TestSummary(t *testing.T) {
	e, conv, first, second := newTaskEnv(t)
	e.tenRounds(t)
	var fail bool
	model := newModel(t, func(w http.ResponseWriter, r *http.Request) {
		if fail {
			fail = false
			status4(500, "")(w, r)
			return
		}
		says("概要")(w, r)
	})
	e.at(t, first, model, "")
	e.at(t, second, newModel(t, status4(500, "")), "")
	e.rows(t, conv, turns(14)...)
	ask := func(q string) string {
		t.Helper()
		if err := e.ask(t, conv, q); err != nil {
			t.Fatal(err)
		}
		got := e.frames.until(t, "消息")
		e.idle(t)
		return got
	}
	recent := func(from, to int) string { // 序号从 from 到 to 的每一轮
		var b strings.Builder
		for i := from; i <= to; i += 2 {
			fmt.Fprintf(&b, ">问%d<答%d:", i, i)
		}
		return b.String()
	}
	const note = ">（这是本对话更早内容的摘要，只供参考）/概要//"

	// 多出来的不到 5 轮：都原样带入。
	if got := ask("甲"); got != "21 开始 big，21 片段1 概要，21 done 1 0%，21 消息 app 概要" {
		t.Errorf("不用摘要 = %q", got)
	}
	if got := sent(t, model); got != recent(1, 27)+">甲" {
		t.Errorf("不用摘要，发出 %q", got)
	}
	// 满 5 轮：先摘要最早的 5 轮，这时推一帧没有位置的排队帧；摘要不当作回答。
	if got := ask("乙"); got != "21 排0，21 开始 big，21 片段1 概要，21 done 1 0%，21 消息 app 概要" {
		t.Errorf("摘要 = %q", got)
	}
	if got := sent(t, model); got != "><对话>/用户：问1/AI：答1://用户：问3/AI：答3://用户：问5/AI：答5://用户：问7/AI：答7://用户：问9/AI：答9:/</对话>" {
		t.Errorf("摘要的内容 %q", got)
	}
	rest := strings.TrimPrefix(recent(11, 27), ">")
	if got := sent(t, model); got != note+rest+">甲<概要>乙" {
		t.Errorf("带摘要，发出 %q", got)
	}
	if n := len(e.usage(t)); n != 3 {
		t.Errorf("摘要也记用量：%d 条", n)
	}
	// 存着的接着用，不重做。
	ask("丙")
	if got := sent(t, model); got != note+rest+">甲<概要>乙<概要>丙" {
		t.Errorf("用存着的摘要，发出 %q", got)
	}
	// 摘要里的提问撤回了：重做，不含它。
	e.recall(t, conv, 3)
	e.now = e.now.Add(2 * recallMargin)
	ask("丁")
	if got := sent(t, model); !strings.Contains(got, "<对话>/用户：问1/AI：答1://用户：问5/") || strings.Contains(got, "更早的摘要") {
		t.Errorf("撤回后重做 %q", got)
	}
	sent(t, model)
	// 再攒够 5 轮：和原来的摘要并在一起。
	var last string
	for _, q := range []string{"戊", "己", "庚", "辛", "壬"} {
		ask(q)
		if last = sent(t, model); strings.Contains(last, "<对话>") {
			break
		}
	}
	if !strings.Contains(last, "<对话>/更早的摘要：概要//用户：") || strings.Contains(last, "问1/") {
		t.Errorf("并进原来的摘要 %q", last)
	}
	sent(t, model)

	// 摘要没有做成：照样回答，只带最近 10 轮。
	e.kv.text = map[string]string{}
	fail = true
	ask("癸")
	sent(t, model)
	if got := sent(t, model); strings.Contains(got, "摘要") || strings.Count(got, ">") != 11 {
		t.Errorf("没有摘要 %q", got)
	}
	// 用到的第一条过了保留期、清理掉了：重做。
	ask("子")
	sent(t, model)
	sent(t, model)
	e.exec(t, "DELETE FROM messages WHERE conv_id = ? AND seq = 1", conv)
	ask("丑")
	if got := sent(t, model); !strings.Contains(got, "<对话>/用户：问5/") {
		t.Errorf("清理后重做 %q", got)
	}
	// 摘要期间能停止，不再回答。
	e.kv.text = map[string]string{}
	model = newModel(t, hang)
	e.at(t, first, model, "")
	if err := e.ask(t, conv, "寅"); err != nil {
		t.Fatal(err)
	}
	e.frames.until(t, "排0")
	sent(t, model)
	var v protocol.AITask
	e.call(t, li, "POST", "/api/v1/ai/tasks/"+e.frames.last+"/stop", "", 200, &v)
	if got := e.frames.until(t, "stopped"); v.State != "stopped" || strings.Contains(got, "开始") || !strings.HasSuffix(e.last(t, conv), " user 寅") {
		t.Errorf("摘要时停止 = %+v %q %s", v, got, e.last(t, conv))
	}
	e.idle(t)
	// Redis 停着：不摘要，照样回答最近 10 轮（寅没有回答，和新的提问并在一起）。
	model = newModel(t, says("概要"))
	e.at(t, first, model, "")
	e.kv.down = true
	ask("卯")
	if got := sent(t, model); strings.Contains(got, "对话>") || strings.Count(got, ">") != 10 || !strings.HasSuffix(got, ">寅//卯") {
		t.Errorf("Redis 停着 %q", got)
	}
}

func TestRegenerate(t *testing.T) {
	e, conv, first, _ := newTaskEnv(t)
	e.tenRounds(t)
	model := newModel(t, says("重答"))
	e.at(t, first, model, "")
	ids := e.rows(t, conv, append(turns(16), "问33")...)
	regen := func(uid int64, body string, want any) (v protocol.AITaskStarted) {
		t.Helper()
		e.call(t, uid, "POST", "/api/v1/ai/chat/regenerate", body, want, &v)
		return v
	}
	msg := func(n int) string { return `{"msg_id":"` + ids[n].String() + `"}` }
	v := regen(li, msg(33), 200)
	if got := e.frames.until(t, "消息"); v.State != "queued" || v.TaskID != e.frames.last || !strings.HasSuffix(got, "21 消息 app 重答") {
		t.Errorf("重新生成 = %+v %q", v, got)
	}
	e.idle(t)
	if got := e.last(t, conv); got != "34 app 重答 done big false 33" {
		t.Errorf("新的回答 = %q", got)
	}
	sent(t, model) // 摘要
	sent(t, model)
	saved := e.kv.text[summaryKey(conv)]
	// 较早的提问：只带它之前的内容；存着的摘要在它以后，不用也不改。
	regen(li, msg(5), 200)
	e.idle(t)
	if got := sent(t, model); got != ">问1<答1:>问3<答3:>问5" || saved == "" || e.kv.text[summaryKey(conv)] != saved {
		t.Errorf("较早的提问，发出 %q，存着 %q", got, e.kv.text[summaryKey(conv)])
	}
	e.recall(t, conv, 7)
	regen(li, msg(7), "not_found null")
	regen(li, msg(2), "not_found null") // 是回答
	regen(wang, msg(5), "not_found null")
	regen(li, `{"msg_id":"x"}`, "not_found null")
	regen(li, `{}`, `invalid_request {"fields":{"msg_id":"required"}}`)
	regen(li, strings.Replace(msg(5), "}", `,"feature":"kb"}`, 1), `invalid_request {"fields":{"feature":"unsupported"}}`)
	regen(li, strings.Replace(msg(5), "}", `,"feature":"summary"}`, 1), `invalid_request {"fields":{"feature":"invalid"}}`)
	regen(li, strings.Replace(msg(5), "}", `,"model_id":"9:x"}`, 1), `ai_model_not_allowed {"model_id":"9:x"}`)
	e.idle(t)
}
